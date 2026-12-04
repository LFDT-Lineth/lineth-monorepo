package fri

import (
	"fmt"
	"slices"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/utils/parallel"
	"github.com/consensys/gnark-crypto/field/koalabear/fft"
)

// ProverState drives the FRI commit and query phases as a coin-fed state
// machine. Instead of consuming every folding challenge up front, the caller
// feeds one challenge at a time via [ProverState.Fold]: each call folds the
// current layer into the next, commits the new layer, and returns its Merkle
// root so the caller can derive the next challenge from it (Fiat-Shamir). After
// numRounds folds the running polynomial has collapsed to the final polynomial,
// and [ProverState.Open] consumes the query positions to produce the Proof.
//
// Lifecycle:
//
//	st, _ := NewProverState(p, levels)
//	for st.HasNext() {              // numRounds iterations
//	    root := st.Fold(alpha_j)    // commits layer j+1, returns its root
//	    // absorb root, derive alpha_{j+1} …
//	}
//	proof := st.Open(positions)
//
// The embedded Proof is the in-progress proof; it is fully populated only once
// Open returns.
type ProverState struct {
	// Proof is the in-progress proof. Roots are filled as folds happen, the
	// final polynomial on the last fold, and the queries by Open.
	Proof

	p      Params
	plan   provePlan
	levels []Level

	// round is the next folding round to run; equivalently the number of folds
	// performed so far and the index of the current running layer.
	round uint8

	// running holds the evaluations of layer[round], nil for the zero
	// codeword: the running codeword is zero until the first level joins, and
	// is never materialized before (see zeroLayerTree).
	running []field.Ext
	// runningDev holds the running codeword instead of running when the
	// layer backend computed it (see [LayerBackend]); at most one of the two
	// is set.
	runningDev DeviceLayer
	trees      []layerTree // trees[1..min(round, numRounds-1)]; the final layer has no tree
}

// runningToHost brings a running codeword the layer backend holds to the
// host.
func (st *ProverState) runningToHost() {
	if st.runningDev != nil {
		st.running = st.runningDev.Download()
		st.runningDev.Release()
		st.runningDev = nil
	}
}

// NewProverState validates the levels, builds the folding schedule, and seeds
// the machine with the zero codeword. The first level (at round 0, unless a
// FixedDomain PCS opens no size at its top) folds in as described in
// [ProverState.Fold] against this zero seed -- there being no round -1 to fold
// a real codeword from. The rounds before it fold the zero codeword.
func NewProverState(p Params, levels []Level) (*ProverState, error) {

	plan, err := buildProvePlan(p, levels)
	if err != nil {
		return nil, fmt.Errorf("fri: NewProverState: %w", err)
	}

	st := &ProverState{
		p:      p,
		plan:   plan,
		levels: levels,
		trees:  make([]layerTree, p.numRounds()),
	}

	if p.numRounds() > 1 {
		st.RoundRoots = make([]field.Octuplet, p.numRounds()-1)
	}

	// D=1: HasNext is false from the start so Fold is never called and
	// FinalPoly is never populated. Apply the top level directly (alphaDeep
	// is irrelevant when there is only one column) and extract coefficients
	// via IFFT, matching the logic in Fold's final-round branch.
	if p.numRounds() == 0 {
		if l, ok := plan.levelAtRound[0]; ok {
			var alphaDeep field.Ext
			st.running = st.levels[l].EvalsAt(alphaDeep, st.running)
		}
		coeffs := append([]field.Ext(nil), st.running...)
		p.domains[0].FFTInverseExt6(coeffs, fft.DIT)
		f := 1 << p.logFinalPolySize
		for i, c := range coeffs[f:] {
			if !c.IsZero() {
				panic(fmt.Sprintf("fri: ProverState: D=1 final layer has nonzero coefficient %d", f+i))
			}
		}
		st.FinalPoly = coeffs[:f]
	}

	return st, nil
}

// HasNext reports whether another folding challenge is expected.
func (st *ProverState) HasNext() bool {
	return st.round < st.p.numRounds()
}

// Fold consumes one folding challenge. If a level is introduced at this round,
// it is combined via alphaDeep (= alpha²) seeded by the running codeword
// from the preceding round (see EvalsAt); Fold commits the
// new layer and returns its Merkle root; on the final fold the running
// polynomial becomes the final polynomial — revealed in the clear rather
// than committed — and the returned root is the zero octuplet.
func (st *ProverState) Fold(alpha field.Ext) field.Octuplet {

	if !st.HasNext() {
		panic("fri: ProverState.Fold: all folding rounds already consumed")
	}

	j := st.round
	tree := j+1 < st.p.numRounds() // the last fold's layer gets no tree
	// The layer backend keeps the layers on the device while it takes them.
	device := layerBackend != nil && st.p.MerkleHash == MerkleHashKoalaBear

	primary := st.running
	var primaryDev DeviceLayer
	want := 1 << (st.p.LogCodewordSize - j)
	if l, ok := st.plan.levelAtRound[j]; ok {
		var alphaDeep field.Ext
		alphaDeep.Square(&alpha)
		if device && st.running == nil {
			primaryDev, _ = st.levels[l].evalsAtDevice(alphaDeep, st.runningDev)
		}
		if primaryDev == nil {
			st.runningToHost()
			primary = st.levels[l].EvalsAt(alphaDeep, st.running)
			if len(primary) != want {
				panic(fmt.Sprintf("fri: ProverState.Fold: levels[%d].EvalsAt returned %d values, want %d", l, len(primary), want))
			}
		} else if primaryDev.Len() != want {
			panic(fmt.Sprintf("fri: ProverState.Fold: levels[%d].EvalsAt returned %d values, want %d", l, primaryDev.Len(), want))
		}
	} else {
		primaryDev = st.runningDev
	}

	// The zero codeword (nil) folds into the zero codeword. The layer folded
	// from, and the running codeword it was combined from, are dead once
	// folded: the tree committing to the running codeword holds its own copy
	// of the values, which is what the queries open.
	previous, previousDev := st.running, st.runningDev
	st.running, st.runningDev = nil, nil
	var foldedTree layerTree
	if primaryDev != nil {
		next, t, ok := layerBackend.Fold(primaryDev, alpha, st.p.domains[j].GeneratorInv, tree)
		if ok {
			if deepCheck {
				st.checkDeviceFold(primaryDev, next, t, alpha, j, tree)
			}
			st.runningDev = next
			if tree {
				foldedTree = t
			}
		} else {
			primary = primaryDev.Download()
		}
		primaryDev.Release()
	}
	if previousDev != nil && previousDev != primaryDev {
		previousDev.Release()
	}
	if primary != nil {
		var t *Tree
		st.running, t = foldAndTree(st.p.MerkleHash, primary, alpha, st.p.domains[j], tree)
		if t != nil {
			foldedTree = t
		}
		field.ExtPool.Put(primary)
	}
	if previous != nil && (primary == nil || &previous[0] != &primary[0]) {
		field.ExtPool.Put(previous)
	}
	st.round = j + 1
	if j+1 == st.p.numRounds() {
		st.runningToHost() // the final polynomial is revealed
	}

	if j+1 == st.p.numRounds() && st.running == nil {
		st.FinalPoly = make([]field.Ext, 1<<st.p.logFinalPolySize)
		return field.Octuplet{}
	}
	if j+1 == st.p.numRounds() {
		// Final layer: revealed directly, no Merkle commitment, as its
		// 2^logFinalPolySize coefficients rather than its codeword. The
		// inverse FFT (DIT undoes the DIF forward encode without a separate
		// bit-reverse step -- see EncodeExt) must leave every higher
		// coefficient zero for a sufficiently low-degree witness.
		coeffs := append([]field.Ext(nil), st.running...)
		st.p.domains[j+1].FFTInverseExt6(coeffs, fft.DIT)
		f := 1 << st.p.logFinalPolySize
		for i, c := range coeffs[f:] {
			if !c.IsZero() {
				panic(fmt.Sprintf("fri: ProverState.Fold: final layer has nonzero coefficient %d, not low-degree enough", f+i))
			}
		}
		st.FinalPoly = coeffs[:f]
		field.ExtPool.Put(st.running)
		st.running = nil
		return field.Octuplet{}
	}

	var lt layerTree
	if st.running == nil && st.runningDev == nil {
		lt = zeroLayerTree{height: int(st.p.LogCodewordSize - j - 1), hash: st.p.MerkleHash}
	} else {
		lt = foldedTree
	}
	st.trees[j+1] = lt
	root := lt.Root()
	st.RoundRoots[j] = root // root of layer j+1 → RoundRoots[(j+1)-1]
	return root
}

// Open runs the query phase for the given query positions and returns the
// completed Proof. It must be called after all numRounds folds.
func (st *ProverState) Open(openedPositions []int) Proof {

	if st.round != st.p.numRounds() {
		panic("fri: ProverState.Open: called before all folding rounds were consumed")
	}

	st.RunningQueries = make([]RunningQuery, st.p.NumQueries)
	capDepths := make([]int, st.p.numRounds())
	if st.p.numRounds() > 1 {
		st.RoundCaps = make([]MerkleCap, st.p.numRounds()-1)
		for j := uint8(1); j < st.p.numRounds(); j++ {
			depth := st.p.merkleCapDepth(int(st.p.LogCodewordSize - j))
			capDepths[j] = depth
			st.RoundCaps[j-1] = st.trees[j].OpenCap(depth)
		}
	}

	// The device trees fetch the nodes of every branch at once.
	for j := 1; j < len(st.trees); j++ {
		if dt, ok := st.trees[j].(DeviceTree); ok {
			idx := make([]int, len(openedPositions))
			for k, pos := range openedPositions {
				idx[k] = pos >> j
			}
			dt.Prefetch(idx, capDepths[j])
		}
	}

	// Queries only read the committed layers, so they are opened concurrently.
	parallel.Execute(int(st.p.NumQueries), func(start, end int) {
		for k := start; k < end; k++ {
			st.RunningQueries[k] = st.openRunningQueryExt(openedPositions[k], capDepths)
		}
	})

	return st.Proof
}

// Release returns the Merkle trees of the committed folding layers to the
// octuplet pool, and the running codeword, if one is still held (D=1, or an
// abort before the final Fold), to the extension pool. It must be called only
// once the proof is opened, and the state must not be used afterwards; the
// Proof returned by Open holds copies of everything it took from the trees.
func (st *ProverState) Release() {
	if st.running != nil {
		field.ExtPool.Put(st.running)
		st.running = nil
	}
	if st.runningDev != nil {
		st.runningDev.Release()
		st.runningDev = nil
	}
	for j, tree := range st.trees {
		switch t := tree.(type) {
		case *Tree:
			field.OctupletPool.Put(t.Nodes)
		case DeviceTree:
			t.Release()
		}
		st.trees[j] = nil
	}
}

// checkDeviceFold compares a fold of the layer backend with the CPU's.
func (st *ProverState) checkDeviceFold(layer, next DeviceLayer, t DeviceTree, alpha field.Ext, j uint8, tree bool) {
	host := layer.Download()
	want := foldLayerInternally(host, alpha, st.p.domains[j])
	got := next.Download()
	if !slices.Equal(want, got) {
		panic("fri: the layer backend's fold differs from the CPU's")
	}
	if tree {
		wt := buildTreeExt(st.p.MerkleHash, want)
		gotNodes := t.Nodes()
		if !slices.Equal(wt.Nodes, gotNodes) {
			panic("fri: the layer backend's layer tree differs from the CPU's")
		}
		field.OctupletPool.Put(wt.Nodes)
	}
	field.ExtPool.Put(host)
	field.ExtPool.Put(want)
	field.ExtPool.Put(got)
}
