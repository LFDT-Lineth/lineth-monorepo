package fri

import (
	"math/bits"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/utils"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/utils/bufpool"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/utils/parallel"
	"github.com/consensys/gnark-crypto/field/koalabear/fft"
)

// LeafDomainTag domain-separates Merkle leaves so a table with the same row
// values but a different (BaseWidth, ExtWidth) shape hashes to a different
// digest. Without this, e.g. an all-zero base row and an all-zero ext row
// collide, letting two structurally distinct commitments share a Merkle root.
// It is the first element of every leaf hash, before the widths; it is
// exported for verifiers written in another proof system, which hash leaves
// as fri does.
//
// With [MerkleHashBNPacked] the tag also separates leaves from internal
// nodes in the trees fri builds: it is reduced mod p to 1667989395 >= 2^30,
// so the first packed block of a leaf has a 31-bit slot that no digest has
// (the limbs of a digest are below 2^30 by construction), and that block can
// never be read as a child digest. A new tag must keep this property
// (TestLeafDomainTagIsNotADigestLimb).
//
// The gnark verifier does not preserve this separation and does not need it.
// Only its cap nodes are range-checked ([poseidon2.BNPackDigestGnark]); it
// packs Merkle siblings without the check ([poseidon2.BNPackSiblingGnark]),
// so a sibling may pack to any value, including the first block of a leaf.
// The circuit fixes the tree's shape instead (the length of every path and
// the level of every leaf), so a path that reaches the committed cap matches
// the honest one at every position, by collision resistance of the
// compression.
const LeafDomainTag uint64 = 0x4c66_7269_5f6c_6631 // "Lfri_lf1"

// absorbLeafHeader writes the domain tag and (baseWidth, extWidth) into h
// before any row values. Prover ([MultiSizeTable.Merkleize]) and verifier
// ([hashRowOpening]) MUST call this identically or roots will not
// reconstruct.
//
// The widths make a leaf's element stream decode in one way only: exactly
// baseWidth base values, then extWidth blocks of 6 extension coordinates (see
// [writeRowElements]). The header encodes the shape but not the order in which
// the columns were declared; see writeRowElements for why that is not needed.
func absorbLeafHeader(h leafHasher, baseWidth, extWidth int) {
	var tag, b, e field.Element
	tag.SetUint64(LeafDomainTag)
	b.SetUint64(uint64(baseWidth))
	e.SetUint64(uint64(extWidth))
	h.WriteElement(tag)
	h.WriteElement(b)
	h.WriteElement(e)
}

// CommitterState collects the data that are built during the commitment phase
// of FRI. This includes the RS codewords and their Merkle tree.
type CommitterState struct {
	// EncodedTable is the list of the codewords sorted in tables.
	EncodedTable MultiSizeTable
	// Tree is the Merkle tree for the EncodeTable.
	Tree *Tree
	// Device, when set, holds the codewords in a backend's memory; the
	// columns of EncodedTable may then be nil (see [DeviceCodewords]).
	Device DeviceCodewords
}

// Commit commits to a sorted list of tables. The table must satisfy the format
// expected by [MultiSizeTable.checkWellFormedness] with a K of 1.
func Commit(encoders []*RSEncoder, witness MultiSizeTable) CommitterState {
	return CommitWithHash(MerkleHashKoalaBear, encoders, witness)
}

// CommitWithHash is [Commit] with the given Merkle hash. The verifier must use
// a PCS whose [Params.MerkleHash] is the same.
func CommitWithHash(hash MerkleHash, encoders []*RSEncoder, witness MultiSizeTable) CommitterState {

	k, err := witness.checkWellFormedness()
	if err != nil {
		panic(err)
	}

	if k != 1 {
		panic("k must be one")
	}

	if commitBackend != nil && hash == MerkleHashKoalaBear && rateTwoStandard(encoders) {
		if st, ok := commitBackend(witness); ok {
			return st
		}
	}

	encoded := witness.Encode(encoders)
	tree := encoded.Merkleize(hash)

	return CommitterState{
		EncodedTable: encoded,
		Tree:         tree,
	}
}

// Encode encodes all the subtable of the MultiSizeTable using the provided
// list of encoder.
//
// The function expects that the encoder is well-formed: see
// [assertValidMultiEncoder].
func (table MultiSizeTable) Encode(encoders []*RSEncoder) MultiSizeTable {
	assertValidMultiEncoder(encoders)
	encoded := make([]SizedTable, len(table))
	for i := range table {
		// The codewords come from the field pools, to which
		// [CommitterState.Release] returns them, so that commits reuse their
		// memory. They hold stale values; the encoders overwrite every element.
		N := int(encoders[i].Domain.Cardinality)
		encoded[i].Base = pooledColumns(&field.BasePool, len(table[i].Base), N)
		encoded[i].Ext = pooledColumns(&field.ExtPool, len(table[i].Ext), N)
		encoded[i].Groups = table[i].Groups
	}

	// Each row's RS encode is an independent FFT writing a disjoint output
	// slice. Row costs span several orders of magnitude (sizes 2^0 .. 2^22,
	// base or extension), so the rows are encoded largest first, each FFT
	// getting a share of the CPUs proportional to its cost.
	type encodeItem struct {
		i, k int
		ext  bool
	}
	var (
		work  []encodeItem
		costs []int
	)
	for i := range table {
		N := int(encoders[i].Domain.Cardinality)
		cost := N * max(1, bits.Len(uint(N)))
		for k := range table[i].Ext {
			work = append(work, encodeItem{i: i, k: k, ext: true})
			costs = append(costs, 6*cost)
		}
		for k := range table[i].Base {
			work = append(work, encodeItem{i: i, k: k})
			costs = append(costs, cost)
		}
	}
	parallel.ExecuteLargestFirst(costs, func(w, workers int) {
		it := work[w]
		if it.ext {
			encoders[it.i].EncodeExtInto(table[it.i].Ext[it.k], encoded[it.i].Ext[it.k], workers)
		} else {
			encoders[it.i].EncodeInto(table[it.i].Base[it.k], encoded[it.i].Base[it.k], workers)
		}
	})

	return encoded
}

// pooledColumns takes count columns of n elements from pool, in parallel:
// columns allocated afresh are zeroed by the goroutine allocating them.
func pooledColumns[T any](pool *bufpool.Pool[T], count, n int) [][]T {
	columns := make([][]T, count)
	parallel.Execute(count, func(start, end int) {
		for k := start; k < end; k++ {
			columns[k] = pool.Get(n)
		}
	})
	return columns
}

// Release returns the codewords and the Merkle tree nodes of st to the field
// pools. st must not be used afterwards, and none of its slices may still be
// referenced. An opening proof only holds copies of them: the functions that
// read a committed state into a proof, [openEncodedRow] (rows, also for the
// revealed input tables), [Tree.OpenBranchToDepth] (siblings), [Tree.OpenCap]
// and [PCS.openInputCaps] (cap nodes), copy what they return. A change that
// makes one of them return a sub-slice of the codewords or of Tree.Nodes
// breaks pooling: the next proof would overwrite the earlier proof's data.
func (st *CommitterState) Release() {
	for _, sized := range st.EncodedTable {
		for _, col := range sized.Base {
			if col != nil {
				field.BasePool.Put(col)
			}
		}
		for _, col := range sized.Ext {
			if col != nil {
				field.ExtPool.Put(col)
			}
		}
	}
	if st.Tree != nil {
		st.Tree.release()
	}
	if st.Device != nil {
		st.Device.Release()
	}
	st.EncodedTable, st.Tree, st.Device = nil, nil, nil
}

// Merkleize merkleizes the table using Poseidon2. Every table but the bottom
// (largest) one is digested as conjugate pairs, one tree depth shallower than
// its own size, so it folds the same way the bottom table's leaf pairs do.
//
// An ungrouped table (no size declares [SizedTable.Groups]) hashes its bottom
// table one row per leaf.
//
// A grouped table digests every group of every size on its own, with its own
// leaf header, as conjugate row pairs, the bottom table included: a group's
// digest is H(header, row[2j] ‖ row[2j+1]) whether its size is the largest or
// not. The group digests of a size are injected into their level in group
// order, and the bottom table's level becomes the leaves, each one the first
// group's digest with the other groups' digests chained after it,
// C(…C(h_1, h_2)…, h_m). The tree is then one level shorter, and the opening
// proof keeps its shape.
//
// The nodes are hashed with the given Merkle hash.
func (table MultiSizeTable) Merkleize(hash MerkleHash) *Tree {

	bottom := len(table) - 1
	if table[bottom].NumRows() == 0 {
		panic("the bottom level must be non-empty")
	}
	pairLeaves := table.grouped()

	// Leaf hashing dominates Commit; it is parallel over leaf index and
	// vectorizes 16-wide with AVX-512, so hashSizedLeaves handles each size.
	// The bottom leaves are hashed directly into the tree's node storage,
	// which saves allocating and copying a leaf array as large as the encoded
	// bottom table's height.
	size := table[bottom].Size()
	numLeaves := size
	if pairLeaves {
		if size < 2 {
			panic("fri: pair leaves need a largest size of at least two encoded rows")
		}
		numLeaves = size / 2
	}
	tree := allocPooledTree(hash, numLeaves)
	leaves := tree.Nodes[numLeaves-1:]
	if pairLeaves {
		hashPairLeaves(hash, table[bottom].groupViews(), leaves)
	} else {
		hashSizedLeaves(hash, table[bottom], false, leaves)
	}

	// Every table but the bottom is digested as conjugate pairs, one tree
	// depth shallower than its own size: a table of encoded height s yields,
	// per group, s/2 auxiliary leaves attached at the level holding s/2 nodes.
	// The tables of the other sizes are independent: they are digested
	// concurrently, largest first, each over the CPUs as well, so that the
	// many small ones do not each wait for a parallel pass of their own.
	injections := make([][][]field.Octuplet, utils.Log2Ceil(numLeaves))
	var sizes []int
	for i := bottom - 1; i >= 0; i-- {
		if table[i].NumRows() != 0 && table[i].Size() > 1 {
			sizes = append(sizes, i)
		}
	}
	parallel.ExecuteDynamic(len(sizes), func(k int) {
		i := sizes[k]
		s := table[i].Size()
		// Each size owns its own level, so only this task writes it.
		groups := table[i].groupViews()
		level := make([][]field.Octuplet, len(groups))
		for g, group := range groups {
			level[g] = make([]field.Octuplet, s/2)
			hashSizedLeaves(hash, group, true, level[g])
		}
		injections[utils.Log2Ceil(s/2)] = level
	})

	tree.buildLevels(injections)
	return tree
}

// hashPairLeaves writes the pair-leaf digests of the bottom groups into leaves:
// leaf j is the first group's digest of rows (2j, 2j+1), with the next groups'
// digests chained after it.
func hashPairLeaves(hash MerkleHash, groups []SizedTable, leaves []field.Octuplet) {
	hashSizedLeaves(hash, groups[0], true, leaves)
	if len(groups) == 1 {
		return
	}
	digests := make([]field.Octuplet, len(leaves))
	for _, group := range groups[1:] {
		hashSizedLeaves(hash, group, true, digests)
		compressInto(hash, leaves, digests)
	}
}

// chainDigests is the pair-leaf node of one position: the first digest with
// the others chained after it, C(…C(d_1, d_2)…, d_m).
func chainDigests(hash MerkleHash, digests []field.Octuplet) field.Octuplet {
	res := digests[0]
	for _, d := range digests[1:] {
		res = hash.compress(res, d)
	}
	return res
}

// writeRowElements absorbs one row into hasher without resetting or summing,
// so a caller can digest several rows into one combined value.
//
// All base values come first, then the 6 coordinates of each extension value
// (see [extLimbs]), whatever order the columns were declared in: the table
// only has a Base and an Ext list (the wiop PCS compiler splits a round's
// columns by kind, see its commitVectors). Rounds declared [a, E] and [E, a]
// therefore hash identically. This is not an ambiguity a prover can use: the
// verifier does not learn the column order from the digest, it derives every
// column's slot from the compiled layout, which the proof cannot change. A
// second reading of the same digest would need a second layout inside the same
// verifier. The one place a verifier compares different tables against one
// root, root dedup in inputOpeningRoots, is covered by the shape in the leaf
// header (see [absorbLeafHeader]).
func writeRowElements(hasher leafHasher, t SizedTable, row int) {
	for k := range t.Base {
		hasher.WriteElement(t.Base[k][row])
	}
	for k := range t.Ext {
		hasher.WriteExt(t.Ext[k][row])
	}
}

// Shape returns the per-size row counts of the batch, discarding the
// polynomial values. It is the verifier-side view of a committed batch: a
// caller that holds the committed table builds VerifyInputs.Shapes from it,
// without needing the witness data.
func (table MultiSizeTable) Shape() Shape {
	shape := make(Shape, len(table))
	for sizeLog2 := range table {
		shape[sizeLog2] = SizedShape{
			BaseWidth: len(table[sizeLog2].Base),
			ExtWidth:  len(table[sizeLog2].Ext),
			Groups:    table[sizeLog2].Groups,
		}
	}
	return shape
}

// assertValidMultiEncoder checks that the provided list of encoder:
//   - share the same inverse rate
//   - coder[i].PlainTextSize == 2**i
//
// It panics on failure.
func assertValidMultiEncoder(encoders []*RSEncoder) {

	inverseRate := encoders[0].InverseRate()

	for i := range encoders {

		if inverseRate != encoders[i].InverseRate() {
			panic("the encoder do not all have the same rate")
		}

		if encoders[i].PlainTextSize != 1<<i {
			panic("the encoder does not have the right plaintext size")
		}
	}
}

// CommitBackend computes [Commit] of witness elsewhere (a GPU), for rate-2
// encoders built by [NewEncoder], with the same result bit for bit. It
// returns false to leave the commit to the CPU.
type CommitBackend func(witness MultiSizeTable) (CommitterState, bool)

// commitBackend is set at most once, at init, by [SetCommitBackend].
var commitBackend CommitBackend

// SetCommitBackend installs b for the commits of the process. It is meant to
// be called once from an init function (the gpu package does, under the `gpu`
// build tag, when PROVER_ACCEL=gpu); a second call panics.
func SetCommitBackend(b CommitBackend) {
	if commitBackend != nil {
		panic("fri: SetCommitBackend called twice")
	}
	commitBackend = b
}

// rateTwoStandard reports whether every encoder is the rate-2 encoder of
// [NewEncoder]: codeword domain fft.NewDomain(2^(i+1)), plaintext 2^i.
func rateTwoStandard(encoders []*RSEncoder) bool {
	for i, e := range encoders {
		if e.PlainTextSize != 1<<i || e.Domain.Cardinality != 2<<i || e.cosetSmallDomain == nil {
			return false
		}
		if e.Domain.FrMultiplicativeGen != fft.GeneratorFullMultiplicativeGroup() {
			return false
		}
	}
	return true
}

// NewTreeFromLevels returns the KoalaBear Poseidon2 tree of the given nodes
// (heap order, root first) and per-level injections, as [Tree] holds them.
// It does not check them: it is for a [CommitBackend], which built them.
func NewTreeFromLevels(nodes []field.Octuplet, injections [][][]field.Octuplet) *Tree {
	return &Tree{Nodes: nodes, Injections: injections, hash: MerkleHashKoalaBear}
}
