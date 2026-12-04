package fri

import (
	"errors"
	"fmt"
	"math/bits"
	"runtime"
	"sync"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/utils"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/utils/parallel"
	gnarkposeidon2 "github.com/consensys/gnark-crypto/field/koalabear/poseidon2"
)

// minParallelTreeLevel avoids paying goroutine scheduling costs for the small
// levels near the root. Larger levels contain independent nodes and benefit
// from using all available CPUs.
const minParallelTreeLevel = 512

// batchLanes is the width of the batched Poseidon2 compression.
const batchLanes = 16

var batchPoseidon2 = gnarkposeidon2.NewPermutation(16, 6, 21)

// Tree is a Merkle tree for multi-size FRI. Every internal node hashes its two
// children, then each digest injected at its level, in order:
//
//	Nodes[k] = C(…C(C(Nodes[2k+1], Nodes[2k+2]), a_1)…, a_m)
//
// where a_1, …, a_m are the auxiliary digests injected into node k. A level
// with no injection has m = 0; a single injection is the classic 3-ary node.
type Tree struct {
	// Nodes stores the nodes of the tree. The first node is the root. The
	// children of node k are at indices 2k+1 and 2k+2.
	Nodes []field.Octuplet
	// Injections lists, per level of internal nodes, the auxiliary digests
	// injected into that level, in injection order. Level l holds the 2^l
	// nodes Nodes[2^l-1 : 2^(l+1)-1], and Injections[l][i][j] is the i-th
	// digest injected into the j-th node of that level.
	Injections [][][]field.Octuplet
	// hash is the Merkle hash the tree is built with; the zero value is
	// KoalaBear Poseidon2.
	hash MerkleHash
	// lazy, when set, holds the nodes instead of Nodes (nil): see
	// [NewLazyTree].
	lazy *lazyNodes
}

// TreeNodes is the nodes of a [Tree] held elsewhere, a commit backend's
// device memory, and read on demand.
type TreeNodes interface {
	// Len is the number of nodes.
	Len() int
	// Get returns the nodes idx.
	Get(idx []int) []field.Octuplet
	// Release frees the nodes.
	Release()
}

// lazyNodes caches the nodes of a [TreeNodes] read so far.
type lazyNodes struct {
	src   TreeNodes
	mu    sync.Mutex
	cache map[int]field.Octuplet
}

// NewLazyTree returns the KoalaBear Poseidon2 tree whose nodes src holds;
// the methods of the tree read the few nodes they need (see
// [Tree.PrefetchBranches]). Nodes stays nil.
func NewLazyTree(src TreeNodes, injections [][][]field.Octuplet) *Tree {
	return &Tree{Injections: injections, hash: MerkleHashKoalaBear, lazy: &lazyNodes{src: src, cache: map[int]field.Octuplet{}}}
}

// fetch caches the nodes idx not cached yet. The caller holds mu.
func (l *lazyNodes) fetch(idx []int) {
	var missing []int
	seen := map[int]bool{}
	for _, i := range idx {
		if _, ok := l.cache[i]; !ok && !seen[i] {
			seen[i] = true
			missing = append(missing, i)
		}
	}
	if len(missing) == 0 {
		return
	}
	for j, o := range l.src.Get(missing) {
		l.cache[missing[j]] = o
	}
}

// numNodes is the number of nodes of t.
func (t *Tree) numNodes() int {
	if t.lazy != nil {
		return t.lazy.src.Len()
	}
	return len(t.Nodes)
}

// nodes returns the nodes idx of t.
func (t *Tree) nodes(idx ...int) []field.Octuplet {
	res := make([]field.Octuplet, len(idx))
	if t.lazy == nil {
		for j, i := range idx {
			res[j] = t.Nodes[i]
		}
		return res
	}
	t.lazy.mu.Lock()
	defer t.lazy.mu.Unlock()
	t.lazy.fetch(idx)
	for j, i := range idx {
		res[j] = t.lazy.cache[i]
	}
	return res
}

// nodeRange returns a copy of the nodes [start, end).
func (t *Tree) nodeRange(start, end int) []field.Octuplet {
	if t.lazy == nil {
		return append([]field.Octuplet(nil), t.Nodes[start:end]...)
	}
	idx := make([]int, end-start)
	for i := range idx {
		idx[i] = start + i
	}
	return t.nodes(idx...)
}

// branchNodes returns the indices of the leaf and of the siblings that
// OpenBranchToDepth(idx, depth) reads.
func (t *Tree) branchNodes(idx, depth int) []int {
	current := t.NumLeaves() - 1 + idx
	res := []int{current}
	for level := t.NumLevel() - 2; level >= depth; level-- {
		parent := (current - 1) / 2
		res = append(res, 2*parent+2-(idx&1))
		idx >>= 1
		current = parent
	}
	return res
}

// PrefetchBranches reads, in one go, the nodes that OpenBranchToDepth reads
// for the leaves idx; it does nothing on a tree held in host memory.
func (t *Tree) PrefetchBranches(idx []int, depth int) {
	if t.lazy == nil {
		return
	}
	var all []int
	for _, i := range idx {
		all = append(all, t.branchNodes(i, depth)...)
	}
	t.lazy.mu.Lock()
	defer t.lazy.mu.Unlock()
	t.lazy.fetch(all)
}

// release frees the nodes of t: to the octuplet pool, or the lazy source.
func (t *Tree) release() {
	if t.lazy != nil {
		t.lazy.src.Release()
		return
	}
	field.OctupletPool.Put(t.Nodes)
}

// Branch is a Merkle opening proof for a single leaf. The branch does  not open
// a particular position but all the leaves targeted by a FRI IOP query. Unlike
// usual Merkle proof construction, the Branch contains the leaf. The reason is
// that it is used to open all the leaves in the same branch in practice.
//
// The root may be reconstructed from the branch thanks to the following
// pseudo-code
//
// ```
// curPos := idx
// curr := Leaf
//
//	for i := len(Siblings) - 1; i >= 0; i-- {
//			left, right = curr, leaf[i]
//			if currPos & 1 > 0:
//				left, right = right, left
//			curr = Hash(left, right, aux[i])
//			currPos = currPos >> 1
//	}
//
// return curr // now equal to the root
// ```
type Branch struct {
	// Leaf is the deepest leaf that could be queried in the tree.
	Leaf field.Octuplet
	// Siblings stores the siblings of the opened branch. The first sibling
	// corresponds to the greatest uncle of the opened leaf, just below of the
	// root. The last entry corresponds to the
	Siblings []field.Octuplet
	// AuxSiblings are the digests injected into each parent on the path, in
	// injection order (empty for a parent without injection). We have
	// `len(Siblings) == len(AuxSiblings)`.
	AuxSiblings [][]field.Octuplet
}

// MerkleCap authenticates the shared upper part of a Merkle tree. Nodes are
// the frontier, from left to right; Aux is the heap-order prefix above it.
// An empty cap represents depth zero and carries no copy of the known root.
//
// A cap carries at most one injected digest per node: it is the serialized
// form of the running FRI trees' caps, which have none. Trees with several
// injections per node (input trees) rebuild their caps from revealed rows
// instead, see [capRoot].
type MerkleCap struct {
	Nodes []field.Octuplet
	Aux   []*field.Octuplet
}

// OptimalMerkleCapHeight returns the cap height that minimises the proof's
// digest count for numQueries queries. The cap holds the 2^height frontier
// nodes; every branch meets that frontier in exactly one node, so each branch
// is opened only below the frontier and drops its top `height` siblings.
// Descending one more level doubles the cap and saves one sibling on each of
// the numQueries branches, so the cost balances at 2^height = numQueries.
func OptimalMerkleCapHeight(numQueries uint) uint8 {
	if numQueries <= 1 {
		return 0
	}
	return uint8(bits.Len(numQueries - 1))
}

// merkleCapDepth returns the depth of the frontier shared by all query
// branches of a tree of the given height: [Params.MerkleCapHeight], clamped to
// height-1 so that every query keeps at least one branch step and value
// extraction stays uniform.
func (p Params) merkleCapDepth(height int) int {
	if height <= 1 {
		return 0
	}
	return min(int(p.MerkleCapHeight), height-1)
}

// NewTree builds a new Tree from the given leaves. The leaves must be  provided
// in increasing-size order, from the top of the tree (smallest) down to the
// bottom layer (largest):
//
//	for all 0 <= i < len(leaves): len(leaves[i]) = 2**i or 0
//
// The nodes are hashed with the given Merkle hash.
func NewTree(hash MerkleHash, leaves [][]field.Octuplet) *Tree {

	if len(leaves) == 0 {
		panic("at least one level must be provided")
	}

	// The bottom layer (the largest, deepest leaves) must be non-empty.
	bottom := len(leaves) - 1
	if len(leaves[bottom]) == 0 {
		panic("the bottom level must be non-empty")
	}

	for i := range leaves {
		n := len(leaves[i])
		if n != 0 && n != 1<<i {
			panic("leaves must be provided in the following order: " +
				"for all 0 <= i < len(leaves): leaves[i] = 2**i")
		}
	}

	injections := make([][][]field.Octuplet, bottom)
	for i := range injections {
		if len(leaves[i]) != 0 {
			injections[i] = [][]field.Octuplet{leaves[i]}
		}
	}

	t := allocTree(hash, len(leaves[bottom]))
	copy(t.Nodes[len(leaves[bottom])-1:], leaves[bottom])
	t.buildLevels(injections)
	return t
}

// allocTree allocates the node and aux storage for a tree with the given
// power-of-two number of bottom leaves. The caller must fill
// Nodes[numLeaves-1:] with the bottom leaves and then call buildLevels.
func allocTree(hash MerkleHash, numLeaves int) *Tree {
	if numLeaves <= 0 || numLeaves&(numLeaves-1) != 0 {
		panic("fri: allocTree: number of leaves must be a positive power of two")
	}
	return &Tree{
		Nodes:      make([]field.Octuplet, 2*numLeaves-1),
		Injections: make([][][]field.Octuplet, utils.Log2Ceil(numLeaves)),
		hash:       hash,
	}
}

// allocPooledTree is [allocTree] with its nodes taken from the octuplet pool.
// The commitment trees ([MultiSizeTable.Merkleize]) go back to the pool
// through [CommitterState.Release], the FRI layer trees ([buildTreeExt])
// through [ProverState.Release]. Every node is written by the leaf
// hashing and buildLevels, so the stale nodes of a pooled slice are fine; its
// capacity, 2·numLeaves, is the pool's power-of-two class.
func allocPooledTree(hash MerkleHash, numLeaves int) *Tree {
	if numLeaves <= 0 || numLeaves&(numLeaves-1) != 0 {
		panic("fri: allocPooledTree: number of leaves must be a positive power of two")
	}
	return &Tree{
		Nodes:      field.OctupletPool.Get(2 * numLeaves)[:2*numLeaves-1],
		Injections: make([][][]field.Octuplet, utils.Log2Ceil(numLeaves)),
		hash:       hash,
	}
}

// buildLevels computes every internal level bottom-up; Nodes[NumLeaves()-1:]
// must already hold the bottom leaves. injections, if non-nil, lists the
// digests injected into each level of internal nodes, in injection order and
// indexed as [Tree.Injections]: every injected slice of level l has 2^l
// digests.
func (t *Tree) buildLevels(injections [][][]field.Octuplet) {
	n := t.NumLeaves()
	maxSteps := 1
	for levelSize := n / 2; levelSize > 0; levelSize /= 2 {
		level := utils.Log2Ceil(levelSize)
		if injections != nil {
			t.Injections[level] = injections[level]
		}
		checkInjections(t.Injections[level], levelSize)
		maxSteps = max(maxSteps, 1+len(t.Injections[level]))
	}
	injectionsOf := func(levelSize int) [][]field.Octuplet {
		return t.Injections[utils.Log2Ceil(levelSize)]
	}

	// The deep levels are hashed subtree by subtree, in one parallel pass:
	// the nodes of subtree s at a level are the s-th of numSubtrees equal
	// slices of it, whose children are the s-th slice of the level below, so
	// each subtree only depends on itself. A worker hashes whole subtrees,
	// their nodes staying in cache, with no synchronisation between levels.
	// A level joins the pass when each subtree holds at least one group of
	// batchLanes nodes of it.
	numSubtrees := 1
	for numSubtrees < 4*runtime.GOMAXPROCS(0) && 2*numSubtrees*batchLanes <= n/2 {
		numSubtrees *= 2
	}
	top := n / 2 // the largest level left to the per-level loop below
	if numSubtrees > 1 && n/2 >= minParallelTreeLevel && t.hash.batched() {
		floor := numSubtrees * batchLanes
		parallel.Execute(numSubtrees, func(sStart, sEnd int) {
			sc := newGroupScratch(maxSteps)
			for s := sStart; s < sEnd; s++ {
				for levelSize := n / 2; levelSize >= floor; levelSize /= 2 {
					groups := levelSize / batchLanes / numSubtrees
					hashLevelGroups(t.Nodes, injectionsOf(levelSize), levelSize, s*groups, (s+1)*groups, sc)
				}
			}
		})
		top = floor / 2
	}

	for levelSize := top; levelSize > 0; levelSize /= 2 {
		hashTreeLevel(t.hash, t.Nodes, injectionsOf(levelSize), levelSize)
	}

	// as the tree cannot be empty (as per our sanity-checks), the root cannot
	// be zero.
	if n > 1 && t.Nodes[0] == (field.Octuplet{}) {
		panic("sanity-check failed : the root is zero.")
	}
}

// checkInjections panics unless every slice of injections holds exactly one
// digest per node of a level of levelSize nodes.
func checkInjections(injections [][]field.Octuplet, levelSize int) {
	for _, injected := range injections {
		if len(injected) != levelSize {
			panic("fri: buildLevels: invalid auxiliary leaf count")
		}
	}
}

// hashTreeLevel computes the complete level of levelSize internal nodes at
// heap positions [levelSize-1, 2*levelSize-1). Children belong to
// already-computed lower levels, so the writes are independent. Every slice of
// injections holds exactly one digest per node of this level (checked by
// [Tree.buildLevels]); they are chained into each node in order.
func hashTreeLevel(
	hash MerkleHash,
	nodes []field.Octuplet,
	injections [][]field.Octuplet,
	levelSize int,
) {
	levelStart := levelSize - 1

	// Levels smaller than one batch (only the topmost few nodes) are hashed
	// with the scalar compression, as are all levels of a hash without a
	// batched path.
	scalar := func(jStart, jEnd int) {
		for j := jStart; j < jEnd; j++ {
			k := levelStart + j
			res := hash.compress(nodes[2*k+1], nodes[2*k+2])
			for _, injected := range injections {
				res = hash.compress(res, injected[j])
			}
			nodes[k] = res
		}
	}
	if levelSize < batchLanes {
		scalar(0, levelSize)
		return
	}
	if !hash.batched() {
		if levelSize < minParallelTreeLevel {
			scalar(0, levelSize)
		} else {
			parallel.Execute(levelSize, scalar)
		}
		return
	}

	// Levels are powers of two, so levelSize is a multiple of batchLanes.
	nbGroups := levelSize / batchLanes
	nbSteps := 1 + len(injections)
	if levelSize < minParallelTreeLevel {
		hashLevelGroups(nodes, injections, levelSize, 0, nbGroups, newGroupScratch(nbSteps))
		return
	}
	parallel.Execute(nbGroups, func(gStart, gEnd int) {
		hashLevelGroups(nodes, injections, levelSize, gStart, gEnd, newGroupScratch(nbSteps))
	})
}

// groupScratch stages the 16 sibling pairs (and injected digests) of one
// group.
type groupScratch struct {
	state, matrix []field.Element
}

// newGroupScratch returns a scratch for up to maxSteps compression blocks:
// the right children plus maxSteps-1 injections.
func newGroupScratch(maxSteps int) groupScratch {
	return groupScratch{
		state:  make([]field.Element, 8*batchLanes),
		matrix: make([]field.Element, maxSteps*8*batchLanes),
	}
}

// hashLevelGroups hashes groups [gStart, gEnd) of batchLanes nodes of the
// level of levelSize ≥ batchLanes internal nodes. Each group of 16 sibling
// pairs is staged column-major and hashed by one batched Poseidon2
// compression, writing the 16 parents directly into nodes[k0:k0+16].
// Bit-identical to the scalar hashNode loop: each injection is one more block
// of the same C(…C(C(left,right),a_1)…,a_m) chain.
func hashLevelGroups(
	nodes []field.Octuplet,
	injections [][]field.Octuplet,
	levelSize, gStart, gEnd int,
	sc groupScratch,
) {
	var (
		levelStart = levelSize - 1
		nbSteps    = 1 + len(injections)
	)
	state, matrix := sc.state, sc.matrix[:nbSteps*8*batchLanes]
	for g := gStart; g < gEnd; g++ {
		var (
			j        = g * batchLanes
			k0       = levelStart + j
			children = nodes[2*k0+1 : 2*k0+1+2*batchLanes]
		)
		// Stage both buffers in one pass per lane.
		for lane := range batchLanes {
			left, right := &children[2*lane], &children[2*lane+1]
			for pos := range 8 {
				state[pos*batchLanes+lane] = left[pos]
				matrix[pos*batchLanes+lane] = right[pos]
			}
		}
		for step, injected := range injections {
			row := 8 * (1 + step)
			for lane := range batchLanes {
				auxLeaf := &injected[j+lane]
				for pos := range 8 {
					matrix[(row+pos)*batchLanes+lane] = auxLeaf[pos]
				}
			}
		}
		batchPoseidon2.Compressx16ColumnsWithState(
			state,
			matrix,
			nbSteps*8,
			nodes[k0:k0+batchLanes],
		)
	}
}

// Root returns the Merkle root digest. Build must be called first.
func (t *Tree) Root() field.Octuplet {
	return t.nodes(0)[0]
}

// NumLevel returns the number of levels in the tree. It verifies
// that numNode = 2^numLevel - 1
func (t *Tree) NumLevel() int {
	// 2n−1 nodes for n leaves: log2(2n) levels, including n = 1.
	return utils.Log2Ceil(t.numNodes() + 1)
}

// NumLeaves returns the number of leaves in the tree
func (t *Tree) NumLeaves() int {
	return (t.numNodes() + 1) / 2
}

// injectedInto returns the digests injected into internal node k, in
// injection order, or nil if there is none.
func (t *Tree) injectedInto(k int) []field.Octuplet {
	level := bits.Len(uint(k+1)) - 1
	injections := t.Injections[level]
	if len(injections) == 0 {
		return nil
	}
	j := k - (1<<level - 1)
	res := make([]field.Octuplet, len(injections))
	for i, injected := range injections {
		res[i] = injected[j]
	}
	return res
}

// OpenBranch returns the Merkle opening proof for the leaf at 0-based index idx.
// The function panics if the requested position is not openable.
func (t *Tree) OpenBranch(idx int) Branch {
	return t.OpenBranchToDepth(idx, 0)
}

// OpenBranchToDepth opens idx only up to a depth-c cap frontier. The returned
// branch retains the lower path, in the same shallowest-to-deepest order as
// OpenBranch. The caller must authenticate that frontier separately.
func (t *Tree) OpenBranchToDepth(idx, depth int) Branch {

	if idx < 0 || idx >= t.NumLeaves() {
		panic("out of bound opening")
	}
	if depth < 0 || depth > t.NumLevel()-1 {
		panic("fri: cap depth out of bounds")
	}

	// The branch is computed from the bottom-up. current initially points to
	// the position of the leaf in Node and is updated to its parent position
	// iteratively until we reach the top of the tree. idxRemBit helps tracking
	// the current node is a left or a right child to its parent throughout the
	// iteration.

	var (
		current     = t.NumLeaves() - 1 + idx
		numSiblings = t.NumLevel() - 1
		branch      = Branch{
			Siblings:    make([]field.Octuplet, numSiblings-depth),
			AuxSiblings: make([][]field.Octuplet, numSiblings-depth),
		}
		path = t.nodes(t.branchNodes(idx, depth)...)
	)
	branch.Leaf = path[0]

	for level := numSiblings - 1; level >= depth; level-- {

		parent := (current - 1) / 2
		branch.AuxSiblings[level-depth] = t.injectedInto(parent)
		branch.Siblings[level-depth] = path[numSiblings-level]
		current = parent
	}

	return branch
}

// OpenCap copies the shared prefix above a depth-c frontier. Auxiliary
// digests are deep-copied so later proof mutation cannot alter the tree. It
// panics if a node of the prefix has more than one injection, which a
// [MerkleCap] cannot carry.
func (t *Tree) OpenCap(depth int) MerkleCap {
	if depth < 0 || depth > t.NumLevel()-1 {
		panic("fri: treeCap depth out of bounds")
	}
	if depth == 0 {
		return MerkleCap{}
	}

	frontierStart := 1<<depth - 1
	frontierEnd := 2*frontierStart + 1
	treeCap := MerkleCap{
		Nodes: t.nodeRange(frontierStart, frontierEnd),
		Aux:   make([]*field.Octuplet, frontierStart),
	}
	for i := range frontierStart {
		switch injected := t.injectedInto(i); len(injected) {
		case 0:
		case 1:
			treeCap.Aux[i] = &injected[0]
		default:
			panic(fmt.Sprintf("fri: OpenCap: node %d has %d injections, a MerkleCap carries at most one", i, len(injected)))
		}
	}
	return treeCap
}

// Validate checks that cap is the canonical representation for depth.
func (cap MerkleCap) Validate(depth int) error {
	if depth < 0 {
		return errors.New("negative cap depth")
	}
	if depth == 0 {
		if len(cap.Nodes) != 0 || len(cap.Aux) != 0 {
			return errors.New("depth-zero cap must be empty")
		}
		return nil
	}
	if depth >= bits.UintSize-1 {
		return errors.New("cap depth too large")
	}
	wantNodes := 1 << depth
	if len(cap.Nodes) != wantNodes {
		return fmt.Errorf("cap has %d nodes, want %d", len(cap.Nodes), wantNodes)
	}
	if len(cap.Aux) != wantNodes-1 {
		return fmt.Errorf("cap has %d auxiliary digests, want %d", len(cap.Aux), wantNodes-1)
	}
	return nil
}

// RecoverRoot rebuilds the root from a structurally valid nonempty cap, with
// the given Merkle hash.
func (cap MerkleCap) RecoverRoot(hash MerkleHash, depth int) (field.Octuplet, error) {
	if err := cap.Validate(depth); err != nil {
		return field.Octuplet{}, err
	}
	if depth == 0 {
		return field.Octuplet{}, errors.New("empty cap has no root")
	}

	injections := make([][]field.Octuplet, len(cap.Aux))
	for i, aux := range cap.Aux {
		if aux != nil {
			injections[i] = []field.Octuplet{*aux}
		}
	}
	return capRoot(hash, cap.Nodes, injections), nil
}

// capRoot rebuilds the root above a frontier of nodes, a nonempty power of two
// left to right. injections[i] lists the digests injected into the i-th node of
// the heap-order prefix above the frontier, in injection order, and may be
// empty.
func capRoot(hash MerkleHash, nodes []field.Octuplet, injections [][]field.Octuplet) field.Octuplet {
	work := make([]field.Octuplet, 2*len(nodes)-1)
	copy(work[len(nodes)-1:], nodes)
	for i := len(nodes) - 2; i >= 0; i-- {
		work[i] = hashNode(hash, work[2*i+1], work[2*i+2], injections[i]...)
	}
	return work[0]
}

// Authenticate checks a cap once against the caller's trusted root. A
// depth-zero cap is empty and represents the trusted root directly. The cap
// is hashed with the given Merkle hash.
func (cap MerkleCap) Authenticate(hash MerkleHash, depth int, root field.Octuplet) error {
	if depth == 0 {
		return cap.Validate(depth)
	}
	recovered, err := cap.RecoverRoot(hash, depth)
	if err != nil {
		return err
	}
	if recovered != root {
		return errors.New("invalid Merkle cap")
	}
	return nil
}

// AuthenticateToCap checks this lower branch against a previously
// authenticated frontier, with the given Merkle hash.
func (branch *Branch) AuthenticateToCap(hash MerkleHash, idx int, frontier []field.Octuplet) error {
	if idx < 0 {
		return errors.New("negative opening index")
	}
	if len(frontier) == 0 || len(frontier)&(len(frontier)-1) != 0 {
		return errors.New("frontier size is not a power of two")
	}
	if len(branch.AuxSiblings) != len(branch.Siblings) {
		return errors.New("malformed proof")
	}
	if len(branch.Siblings) >= bits.UintSize ||
		len(frontier) > int(^uint(0)>>1)>>len(branch.Siblings) ||
		idx >= len(frontier)<<len(branch.Siblings) {
		return errors.New("opening index outside capped tree")
	}

	ancestor := branch.Leaf
	currPos := idx
	for i := len(branch.Siblings) - 1; i >= 0; i-- {
		left, right := ancestor, branch.Siblings[i]
		if currPos&1 > 0 {
			left, right = right, left
		}
		ancestor = hashNode(hash, left, right, branch.AuxSiblings[i]...)
		currPos >>= 1
	}
	if ancestor != frontier[currPos] {
		return errors.New("invalid Merkle proof")
	}
	return nil
}

// hashNode hashes two field.Octuplets, then chains the injected digests in
// order. It calls the compression function C directly (not MD hashing):
// res = C(…C(C(left, right), injected_1)…, injected_m).
func hashNode(hash MerkleHash, left, right field.Octuplet, injected ...field.Octuplet) field.Octuplet {
	res := hash.compress(left, right)
	for i := range injected {
		res = hash.compress(res, injected[i])
	}
	return res
}
