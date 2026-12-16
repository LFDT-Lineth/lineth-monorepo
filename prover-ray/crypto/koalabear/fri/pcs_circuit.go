package fri

import (
	"fmt"
	"math/big"
	"math/bits"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/crypto/koalabear/poseidon2"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/circuit"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/consensys/gnark/frontend"
)

// This file is the in-circuit counterpart of pcs.Verify. Every function here
// mirrors a native one of the same name (minus the Gnark suffix) and must be
// kept in lock-step with it: the native verifier is the specification.
//
// Structural facts (proof geometry, layout, shapes, which Merkle levels carry
// an auxiliary row pair) are compile-time and are checked with panics.
// Value facts (roots, fold values, claims) become constraints. Query positions
// are circuit variables: every position-dependent selection is expressed on
// their bit decomposition, so the circuit shape does not depend on them.

// GnarkOpeningProof mirrors [OpeningProof].
type GnarkOpeningProof struct {
	InputQueries []GnarkInputQuery
	InputCaps    []GnarkInputCap
	FRIProof     GnarkProof
}

// GnarkInputCap mirrors [InputCap]: the input tree's frontier, plus the tables
// whose auxiliary rows sit above it and are therefore revealed in full rather
// than opened per query.
type GnarkInputCap struct {
	Nodes  []circuit.Octuplet
	Tables []GnarkInputCapTable
}

// GnarkInputCapTable mirrors [InputCapTable]. SizeLog2 is structural and stays
// native; only the rows are circuit variables.
type GnarkInputCapTable struct {
	SizeLog2 uint8
	Rows     []GnarkRowOpening
}

// GnarkInputQuery mirrors [InputQuery].
type GnarkInputQuery []GnarkInputTreeOpening

// GnarkInputTreeOpening mirrors [InputTreeOpening]. A level without an
// auxiliary pair (a nil entry natively) is a zero-width [GnarkRowPair]; a
// present level always has at least one row, so the encoding is unambiguous.
type GnarkInputTreeOpening struct {
	Siblings []circuit.Octuplet
	Leaves   []GnarkRowPair
}

// GnarkRowPair mirrors [RowPair].
type GnarkRowPair [2]GnarkRowOpening

// GnarkRowOpening mirrors [RowOpening].
type GnarkRowOpening struct {
	Base []circuit.Element
	Ext  []circuit.Ext
}

func (r GnarkRowOpening) isAbsent() bool { return len(r.Base) == 0 && len(r.Ext) == 0 }

// GnarkProof mirrors [Proof]. RunningQueries[k][j-1] is the branch of folding
// round j for query k (running layers are backed by exactly one tree), opened
// only down to the depth-d frontier that RoundCaps[j-1] authenticates against
// RoundRoots[j-1].
type GnarkProof struct {
	RoundRoots     []circuit.Octuplet
	RoundCaps      []GnarkMerkleCap
	FinalPoly      []circuit.Ext
	RunningQueries []GnarkRunningQuery
}

// GnarkRunningQuery mirrors [RunningQuery] with the one-tree layer flattened.
type GnarkRunningQuery []GnarkBranch

// GnarkBranch mirrors [Branch] for the running trees, which carry no auxiliary
// siblings.
type GnarkBranch struct {
	Leaf     circuit.Octuplet
	Siblings []circuit.Octuplet
}

// GnarkBatchClaimedValues mirrors [BatchClaimedValues].
type GnarkBatchClaimedValues []GnarkSizedClaimedValues

// GnarkSizedClaimedValues mirrors [SizedClaimedValues].
type GnarkSizedClaimedValues struct {
	Base [][]circuit.Ext
	Ext  [][]circuit.Ext
}

// GnarkVerifyInputs mirrors [VerifyInputs] minus the shapes and shifts, which
// are structural and come from the [VerifierPlan]; everything here is a
// circuit variable.
type GnarkVerifyInputs struct {
	Roots          []circuit.Octuplet
	ClaimedValues  []GnarkBatchClaimedValues
	Zeta           circuit.Ext
	FoldAlphas     []circuit.Ext
	QueryPositions []frontend.Variable
}

// =============================================================================
// Witness conversion
// =============================================================================

// NewGnarkOpeningProof converts a native opening proof into its witness
// assignment.
func NewGnarkOpeningProof(p OpeningProof) GnarkOpeningProof {
	return convertOpeningProof(p, true)
}

// AllocateGnarkOpeningProof returns an unassigned proof with the same geometry
// as p, for circuit compilation.
func AllocateGnarkOpeningProof(p OpeningProof) GnarkOpeningProof {
	return convertOpeningProof(p, false)
}

func convertOpeningProof(p OpeningProof, withValues bool) GnarkOpeningProof {
	res := GnarkOpeningProof{
		InputQueries: make([]GnarkInputQuery, len(p.InputQueries)),
		InputCaps:    make([]GnarkInputCap, len(p.InputCaps)),
		FRIProof: GnarkProof{
			RoundRoots:     make([]circuit.Octuplet, len(p.FRIProof.RoundRoots)),
			RoundCaps:      make([]GnarkMerkleCap, len(p.FRIProof.RoundCaps)),
			FinalPoly:      make([]circuit.Ext, len(p.FRIProof.FinalPoly)),
			RunningQueries: make([]GnarkRunningQuery, len(p.FRIProof.RunningQueries)),
		},
	}
	for k, q := range p.InputQueries {
		res.InputQueries[k] = make(GnarkInputQuery, len(q))
		for i, branch := range q {
			res.InputQueries[k][i] = convertInputTreeOpening(branch, withValues)
		}
	}
	for i, root := range p.FRIProof.RoundRoots {
		res.FRIProof.RoundRoots[i] = convertOctuplet(root, withValues)
	}
	for i, c := range p.FRIProof.FinalPoly {
		res.FRIProof.FinalPoly[i] = convertExt(c, withValues)
	}
	for i, c := range p.InputCaps {
		res.InputCaps[i] = convertInputCap(c, withValues)
	}
	for j, c := range p.FRIProof.RoundCaps {
		res.FRIProof.RoundCaps[j] = convertMerkleCap(c, withValues)
	}
	for k, rq := range p.FRIProof.RunningQueries {
		res.FRIProof.RunningQueries[k] = make(GnarkRunningQuery, len(rq))
		for j, branch := range rq {
			res.FRIProof.RunningQueries[k][j] = GnarkBranch{
				Leaf:     convertOctuplet(branch.Leaf, withValues),
				Siblings: convertOctuplets(branch.Siblings, withValues),
			}
		}
	}
	return res
}

func convertInputCap(c InputCap, withValues bool) GnarkInputCap {
	res := GnarkInputCap{
		Nodes:  convertOctuplets(c.Nodes, withValues),
		Tables: make([]GnarkInputCapTable, len(c.Tables)),
	}
	for i, table := range c.Tables {
		rows := make([]GnarkRowOpening, len(table.Rows))
		for j, row := range table.Rows {
			rows[j] = convertRowOpening(row, withValues)
		}
		res.Tables[i] = GnarkInputCapTable{SizeLog2: table.SizeLog2, Rows: rows}
	}
	return res
}

func convertInputTreeOpening(b InputTreeOpening, withValues bool) GnarkInputTreeOpening {
	res := GnarkInputTreeOpening{
		Siblings: convertOctuplets(b.Siblings, withValues),
		Leaves:   make([]GnarkRowPair, len(b.Leaves)),
	}
	for i, pair := range b.Leaves {
		if pair == nil {
			continue
		}
		for s := range pair {
			res.Leaves[i][s] = convertRowOpening(pair[s], withValues)
		}
	}
	return res
}

func convertRowOpening(r RowOpening, withValues bool) GnarkRowOpening {
	res := GnarkRowOpening{
		Base: make([]circuit.Element, len(r.Base)),
		Ext:  make([]circuit.Ext, len(r.Ext)),
	}
	for i := range r.Base {
		if withValues {
			res.Base[i] = circuit.NewElementFromKoala(r.Base[i])
		}
	}
	for i := range r.Ext {
		res.Ext[i] = convertExt(r.Ext[i], withValues)
	}
	return res
}

func convertOctuplets(os []field.Octuplet, withValues bool) []circuit.Octuplet {
	res := make([]circuit.Octuplet, len(os))
	for i := range os {
		res[i] = convertOctuplet(os[i], withValues)
	}
	return res
}

func convertOctuplet(o field.Octuplet, withValues bool) circuit.Octuplet {
	if !withValues {
		return circuit.Octuplet{}
	}
	return poseidon2.NewKoalagnarkOctuplet(o)
}

func convertExt(e field.Ext, withValues bool) circuit.Ext {
	if !withValues {
		return circuit.Ext{}
	}
	return circuit.NewExt(e)
}

// =============================================================================
// Verify
// =============================================================================

// VerifyGnark is the in-circuit counterpart of [PCS.Verify] for the plan's
// opening. Everything Verify derives from the shapes and shifts is the plan's,
// computed once by [PCS.VerifierPlan]; structural mismatches of the inputs
// and proof panic at circuit-definition time, and every value check is a
// constraint.
func (plan VerifierPlan) VerifyGnark(api frontend.API, in GnarkVerifyInputs, proof GnarkOpeningProof) {
	pcs, layout := plan.pcs, plan.layout
	if pcs == nil {
		panic("fri: VerifierPlan.VerifyGnark: plan not built by PCS.VerifierPlan")
	}
	if len(in.Roots) != len(plan.shapes) {
		panic(fmt.Sprintf("fri: pcs.VerifyGnark: got %d roots, %d shapes", len(in.Roots), len(plan.shapes)))
	}
	checkGnarkClaimShapes(in.ClaimedValues, plan.shifts)
	if len(proof.InputQueries) != int(pcs.Params.NumQueries) {
		panic(fmt.Sprintf("fri: pcs.VerifyGnark: proof has %d input queries, want %d",
			len(proof.InputQueries), pcs.Params.NumQueries))
	}
	if len(in.QueryPositions) < int(pcs.Params.NumQueries) {
		panic(fmt.Sprintf("fri: pcs.VerifyGnark: %d query positions, need at least %d",
			len(in.QueryPositions), pcs.Params.NumQueries))
	}
	checkGnarkOpeningProofShape(pcs.Params, proof.FRIProof, in.FoldAlphas)

	kapi := circuit.NewAPI(api)
	pcs.assertClaimPointsOutOfDomainGnark(kapi, layout, in.Zeta)

	if len(proof.InputCaps) != len(plan.Trees) {
		panic(fmt.Sprintf("fri: pcs.VerifyGnark: got %d input caps, want %d", len(proof.InputCaps), len(plan.Trees)))
	}
	// One cap authentication per input tree, outside the query loop. Mirrors
	// the inputFrontiers block of [PCS.Verify].
	// The frontiers are packed here too (BLS-packed hash), not in every query.
	inputFrontiers := make([]gnarkFrontier, len(plan.Trees))
	for t, tree := range plan.Trees {
		nodes := authenticateInputCapGnark(
			kapi, pcs.Params.MerkleHash, plan.capInfos[t], proof.InputCaps[t], tree.Shape, in.Roots[tree.Batch],
		)
		inputFrontiers[t] = newGnarkFrontier(kapi, pcs.Params.MerkleHash, nodes)
	}

	// Authenticate each round's cap against its root once, outside the query
	// loop: the frontier is shared by every query's branch, which is exactly
	// what capping buys. Mirrors the runningFrontiers loop in [PCS.Verify].
	runningFrontiers := make([]gnarkFrontier, pcs.Params.numRounds())
	for j := uint8(1); j < pcs.Params.numRounds(); j++ {
		depth := pcs.Params.merkleCapDepth(int(pcs.Params.LogCodewordSize - j))
		nodes := authenticateCapGnark(
			kapi, pcs.Params.MerkleHash, proof.FRIProof.RoundCaps[j-1], depth, proof.FRIProof.RoundRoots[j-1],
		)
		runningFrontiers[j] = newGnarkFrontier(kapi, pcs.Params.MerkleHash, nodes)
	}

	levelPowers := pcs.levelPowersGnark(kapi, layout, in.FoldAlphas)
	vq := gnarkVerifyQueryCtx{
		api:               kapi,
		pcs:               pcs,
		layout:            layout,
		proof:             proof,
		inputFrontiers:    inputFrontiers,
		inputCapInfos:     plan.capInfos,
		runningFrontiers:  runningFrontiers,
		inputIndexByBatch: plan.inputIndexByBatch,
		orders:            plan.orders,
		shapes:            plan.shapes,
		foldAlphas:        in.FoldAlphas,
		finalPoly:         proof.FRIProof.FinalPoly,
		levelPowers:       levelPowers,
		deepGroups:        pcs.deepGroupsGnark(kapi, layout, in.ClaimedValues, in.Zeta, levelPowers),
	}

	resolved := make([]gnarkResolvedQuery, pcs.Params.NumQueries)
	for k := range resolved {
		// ToBinary constrains the position into [0, 2^LogCodewordSize).
		posBits := api.ToBinary(in.QueryPositions[k], int(pcs.Params.LogCodewordSize))
		resolved[k] = vq.resolve(k, posBits)
	}
	checkFoldsGnark(kapi, pcs.Params, resolved, in.FoldAlphas)
}

func checkGnarkClaimShapes(claimed []GnarkBatchClaimedValues, shifts []BatchShifts) {
	if len(claimed) != len(shifts) {
		panic(fmt.Sprintf("fri: pcs.VerifyGnark: got %d claimed batches, want %d", len(claimed), len(shifts)))
	}
	for b := range shifts {
		if len(claimed[b]) != len(shifts[b]) {
			panic(fmt.Sprintf("fri: pcs.VerifyGnark: batch %d has %d claimed sizes, want %d",
				b, len(claimed[b]), len(shifts[b])))
		}
		for s, sizedShifts := range shifts[b] {
			sized := claimed[b][s]
			if len(sized.Base) != len(sizedShifts.Base) || len(sized.Ext) != len(sizedShifts.Ext) {
				panic(fmt.Sprintf("fri: pcs.VerifyGnark: batch %d size %d claim rows mismatch", b, s))
			}
			for r := range sizedShifts.Base {
				if len(sized.Base[r]) != len(sizedShifts.Base[r]) {
					panic(fmt.Sprintf("fri: pcs.VerifyGnark: batch %d size %d base row %d claims mismatch", b, s, r))
				}
			}
			for r := range sizedShifts.Ext {
				if len(sized.Ext[r]) != len(sizedShifts.Ext[r]) {
					panic(fmt.Sprintf("fri: pcs.VerifyGnark: batch %d size %d ext row %d claims mismatch", b, s, r))
				}
			}
		}
	}
}

// checkGnarkOpeningProofShape mirrors [checkOpeningProofShape] minus the
// position range check, which ToBinary enforces on the variable positions.
func checkGnarkOpeningProofShape(p Params, prf GnarkProof, foldAlphas []circuit.Ext) {
	var wantRoundRoots uint8
	if p.numRounds() > 0 {
		wantRoundRoots = p.numRounds() - 1
	}
	if len(prf.RoundRoots) != int(wantRoundRoots) {
		panic(fmt.Sprintf("fri: pcs.VerifyGnark: proof has %d round roots, want %d", len(prf.RoundRoots), wantRoundRoots))
	}
	if len(prf.RunningQueries) != int(p.NumQueries) {
		panic(fmt.Sprintf("fri: pcs.VerifyGnark: proof has %d running queries, want %d",
			len(prf.RunningQueries), p.NumQueries))
	}
	if want := 1 << p.logFinalPolySize; len(prf.FinalPoly) != want {
		panic(fmt.Sprintf("fri: pcs.VerifyGnark: FinalPoly has %d entries, want %d", len(prf.FinalPoly), want))
	}
	if len(foldAlphas) < int(p.numRounds()) {
		panic(fmt.Sprintf("fri: pcs.VerifyGnark: %d folding challenges, need at least %d", len(foldAlphas), p.numRounds()))
	}
	for k, q := range prf.RunningQueries {
		if len(q) != int(wantRoundRoots) {
			panic(fmt.Sprintf("fri: pcs.VerifyGnark: query %d has %d running layers, want %d", k, len(q), wantRoundRoots))
		}
	}
}

// assertClaimPointsOutOfDomainGnark mirrors [PCS.checkClaimPointsOutOfDomain].
// zeta lies in a codeword domain of cardinality c iff zeta^c == 1 (the roots
// of X^c - 1 are exactly that base-field subgroup), so the base-field test of
// the native version is not needed.
func (pcs *PCS) assertClaimPointsOutOfDomainGnark(api *circuit.KoalaBearAPI, layout layout, zeta circuit.Ext) {
	for _, bundle := range layout {
		if int(bundle.SizeLog2) >= len(pcs.Encoders) {
			panic(fmt.Sprintf("fri: pcs.VerifyGnark: size %d is outside params schedule", bundle.SizeLog2))
		}
		card := pcs.Encoders[bundle.SizeLog2].Domain.Cardinality
		pow := zeta
		for i := 0; i < bits.TrailingZeros64(card); i++ {
			pow = api.SquareExt(pow)
		}
		diff := api.SubExt(pow, api.OneExt())
		api.Frontend().AssertIsEqual(api.IsZeroExt(diff), 0)
	}
}

// gnarkDeepTerm is one column of a [gnarkDeepGroup]: its entry in the level's
// bundle and its alpha_DEEP weight, reduced once per proof so that the
// per-query Eval does not reduce it again.
type gnarkDeepTerm struct {
	Entry  int
	Weight circuit.Ext
}

// gnarkDeepGroup gathers the columns of a level that are claimed at the same
// point z = zeta·ω^shift. Their DEEP quotients share the denominator x − z,
// so they are summed before a single division:
//
//	( Σ_i a^{p_i}·f_i(x) − CombinedClaim ) / (x − z),   CombinedClaim = Σ_i a^{p_i}·v_{i,z}.
//
// Point, CombinedClaim and the weights do not depend on the query.
type gnarkDeepGroup struct {
	Point         circuit.Ext
	CombinedClaim circuit.Ext
	// Columns are split by field (deepEntry.IsExt) so base-field ones go through one cheap InnerProductBaseExt.
	Base []gnarkDeepTerm
	Ext  []gnarkDeepTerm
}

// deepGroupsGnark groups, for every level, its (entry, claim) pairs by claim
// point, keyed by shift, and computes each group's point,
// CombinedClaim and reduced weights once for all queries. Claim points are
// zeta scaled by a constant root of unity. Groups are ordered by first
// appearance, which keeps the circuit deterministic.
func (pcs *PCS) deepGroupsGnark(
	api *circuit.KoalaBearAPI, layout layout, claimed []GnarkBatchClaimedValues, zeta circuit.Ext,
	levelPowers [][]circuit.Ext,
) [][]gnarkDeepGroup {
	res := make([][]gnarkDeepGroup, len(layout))
	for levelIdx, bundle := range layout {
		alphaPow := levelPowers[levelIdx]
		weights := make(map[int]circuit.Ext)
		weightOf := func(power int) circuit.Ext {
			w, ok := weights[power]
			if !ok {
				w = api.ModReduceExt(alphaPow[power])
				weights[power] = w
			}
			return w
		}

		// A claim point is z = zeta·ω^shift, with ω the generator of the
		// level's small domain. Every entry of a level has the bundle's size
		// (see canonicalLayout), so the shift alone identifies the point.
		generator := pcs.Encoders[bundle.SizeLog2].smallDomain.Generator
		var groups []gnarkDeepGroup
		var vTerms [][]circuit.Ext
		index := make(map[int]int) // shift → group
		for i, entry := range bundle.Entries {
			// Keying on the shift alone relies on this: the same shift is a
			// different rotation for another size (ω_m = ω_n^(n/m)), so an
			// entry of another size would join a group at the wrong point and
			// the verifier would check the wrong DEEP quotient. canonicalLayout
			// never builds such a level; fail loudly if that ever changes.
			if entry.SizeLog2 != bundle.SizeLog2 {
				panic(fmt.Sprintf("fri: pcs.VerifyGnark: entry of size %d in the level of size %d", entry.SizeLog2, bundle.SizeLog2))
			}
			values := claimedRowGnark(claimed, entry)
			w := weightOf(entry.AlphaPower)
			for s, shift := range entry.Shifts {
				g, ok := index[shift]
				if !ok {
					var rotation field.Element
					rotation.Exp(generator, big.NewInt(int64(shift)))
					g = len(groups)
					index[shift] = g
					groups = append(groups, gnarkDeepGroup{
						Point: api.MulByFpExt(zeta, api.ConstBig(rotation.BigInt(new(big.Int)))),
					})
					vTerms = append(vTerms, nil)
				}
				term := gnarkDeepTerm{Entry: i, Weight: w}
				if entry.IsExt {
					groups[g].Ext = append(groups[g].Ext, term)
				} else {
					groups[g].Base = append(groups[g].Base, term)
				}
				vTerms[g] = append(vTerms[g], api.MulExt(w, values[s]))
			}
		}
		for g := range groups {
			groups[g].CombinedClaim = api.ModReduceExt(api.SumExt(vTerms[g]...))
		}
		res[levelIdx] = groups
	}
	return res
}

func claimedRowGnark(claimed []GnarkBatchClaimedValues, entry deepEntry) []circuit.Ext {
	sized := claimed[entry.BatchIdx][entry.SizeLog2]
	if entry.IsExt {
		return sized.Ext[entry.RowIdx]
	}
	return sized.Base[entry.RowIdx]
}

// gnarkInputPair mirrors [inputPair].
type gnarkInputPair struct {
	Self    circuit.Ext
	Sibling circuit.Ext
}

// gnarkResolvedQuery mirrors [resolvedQuery]; XInv is the inverse of the
// query's layer-0 domain point, needed by the fold recurrence.
type gnarkResolvedQuery struct {
	Rounds []gnarkInputPair
	Aux    map[uint8]gnarkInputPair
	Final  circuit.Ext
	XInv   circuit.Element
}

// gnarkVerifyQueryCtx mirrors [verifyQueryCtx].
type gnarkVerifyQueryCtx struct {
	api               *circuit.KoalaBearAPI
	pcs               *PCS
	layout            layout
	proof             GnarkOpeningProof
	inputFrontiers    []gnarkFrontier
	inputCapInfos     []inputCapInfo
	runningFrontiers  []gnarkFrontier
	inputIndexByBatch []int
	orders            [][]int
	shapes            []Shape
	foldAlphas        []circuit.Ext
	finalPoly         []circuit.Ext
	// levelPowers[l] holds alphaDeep^0 … alphaDeep^RunningPower for level l
	// (see verifyQueryCtx.levelPowers).
	levelPowers [][]circuit.Ext
	// deepGroups[l] holds level l's claims grouped by claim point (see
	// deepGroupsGnark).
	deepGroups [][]gnarkDeepGroup
}

// resolve mirrors [verifyQueryCtx.resolve] for one query whose position is
// given as little-endian bits over the layer-0 codeword domain.
func (vq gnarkVerifyQueryCtx) resolve(queryIdx int, posBits []frontend.Variable) gnarkResolvedQuery {
	pcs, api := vq.pcs, vq.api
	numRounds := pcs.Params.numRounds()

	finalDomain := pcs.Params.domainsLight[numRounds]
	xFinal := domainPointGnark(api, finalDomain, posBits[numRounds:])
	rq := gnarkResolvedQuery{
		Rounds: make([]gnarkInputPair, numRounds+1),
		Aux:    make(map[uint8]gnarkInputPair, len(vq.layout)),
		Final:  api.HornerExt(vq.finalPoly, xFinal),
		XInv:   domainPointInvGnark(api, pcs.Params.domainsLight[0], posBits),
	}
	zero := api.ZeroExt()
	for j := range rq.Rounds {
		rq.Rounds[j] = gnarkInputPair{Self: zero, Sibling: zero}
	}

	inputOpening := vq.proof.InputQueries[queryIdx]
	authenticateInputQueryGnark(api, pcs.Params, inputOpening, vq.inputFrontiers, vq.inputCapInfos, posBits)

	inputSource := gnarkInputQuerySource{
		api:               api,
		opening:           inputOpening,
		caps:              vq.proof.InputCaps,
		capInfos:          vq.inputCapInfos,
		inputIndexByBatch: vq.inputIndexByBatch,
		params:            pcs.Params,
		posBits:           posBits,
	}

	for j := uint8(1); j < numRounds; j++ {
		branch := vq.proof.FRIProof.RunningQueries[queryIdx][j-1]
		// Capping shortens the branch: it stops at the frontier instead of
		// climbing to the root, so it carries height−depth siblings.
		height := int(pcs.Params.LogCodewordSize - j)
		depth := pcs.Params.merkleCapDepth(height)
		if want := height - depth; len(branch.Siblings) != want {
			panic(fmt.Sprintf("fri: pcs.VerifyGnark: query %d round %d: branch has %d siblings, want %d",
				queryIdx, j, len(branch.Siblings), want))
		}
		if len(branch.Siblings) == 0 {
			panic(fmt.Sprintf("fri: pcs.VerifyGnark: query %d round %d: branch carries no sibling", queryIdx, j))
		}
		authenticateToCapGnark(api, pcs.Params.MerkleHash, branch, posBits[j:], vq.runningFrontiers[j])
		rq.Rounds[j] = gnarkInputPair{
			Self:    octupletToExtGnark(api, branch.Leaf),
			Sibling: octupletToExtGnark(api, branch.Siblings[len(branch.Siblings)-1]),
		}
	}

	for levelIdx, bundle := range vq.layout {
		round, err := pcs.roundForSize(bundle.SizeLog2)
		if err != nil {
			panic(err)
		}
		if round > numRounds {
			panic(fmt.Sprintf("fri: pcs.VerifyGnark: level %d introduced at round %d, must be <= %d",
				levelIdx, round, numRounds))
		}
		domain := pcs.Params.domainsLight[round]
		levelSize := int(domain.cardinality)
		bindInputTreeOpeningsGnark(inputSource, levelSize, vq.orders[levelIdx], bundle, vq.shapes)

		alphaPow := vq.levelPowers[levelIdx]
		xSelf := domainPointGnark(api, domain, posBits[round:])
		xSib := api.NegExt(xSelf)
		pairs := levelPairsGnark(inputSource, bundle, levelSize)
		groups := vq.deepGroups[levelIdx]
		running := alphaPow[bundle.RunningPower]
		rq.Aux[round] = gnarkInputPair{
			Self: reconstructQueryValueAtGnark(api, bundle, groups, pairs, running, xSelf, false,
				rq.Rounds[round].Self),
			Sibling: reconstructQueryValueAtGnark(api, bundle, groups, pairs, running, xSib, true,
				rq.Rounds[round].Sibling),
		}
	}

	if numRounds == 0 {
		pair := rq.Aux[0]
		api.AssertIsEqualExt(pair.Self, rq.Final)
		api.AssertIsEqualExt(pair.Sibling, api.HornerExt(vq.finalPoly, api.NegExt(xFinal)))
	}
	return rq
}

// checkFoldsGnark mirrors [checkFolds].
func checkFoldsGnark(api *circuit.KoalaBearAPI, p Params, resolved []gnarkResolvedQuery, foldAlphas []circuit.Ext) {
	halfBig := new(big.Int).Add(field.Modulus(), big.NewInt(1))
	halfBig.Rsh(halfBig, 1)

	for _, rq := range resolved {
		xInv := rq.XInv
		for j := range p.numRounds() {
			self, sib := rq.Rounds[j].Self, rq.Rounds[j].Sibling
			if levelPair, ok := rq.Aux[j]; ok {
				self, sib = levelPair.Self, levelPair.Sibling
			}
			sum := api.AddExt(self, sib)
			diff := api.SubExt(self, sib)
			diff = api.MulByFpExt(diff, xInv)
			diff = api.MulExt(diff, foldAlphas[j])
			sum = api.AddExt(sum, diff)
			sum = api.MulConstExt(sum, halfBig)

			if j < p.numRounds()-1 {
				api.AssertIsEqualExt(sum, rq.Rounds[j+1].Self)
			} else {
				api.AssertIsEqualExt(sum, rq.Final)
			}
			xInv = api.Mul(xInv, xInv)
		}
		if p.numRounds() > 0 {
			if pair, ok := rq.Aux[p.numRounds()]; ok {
				api.AssertIsEqualExt(pair.Self, pair.Sibling)
			}
		}
	}
}

// =============================================================================
// Query reconstruction
// =============================================================================

// levelPowersGnark mirrors the levelPowers of [PCS.Verify]: for every level,
// the powers alphaDeep^0 … alphaDeep^RunningPower of its alphaDeep (see
// levelAlphaDeep), computed once for all queries.
func (pcs *PCS) levelPowersGnark(api *circuit.KoalaBearAPI, l layout, foldAlphas []circuit.Ext) [][]circuit.Ext {
	res := make([][]circuit.Ext, len(l))
	for levelIdx, bundle := range l {
		round, err := pcs.roundForSize(bundle.SizeLog2)
		if err != nil {
			panic(err)
		}
		var alphaDeep circuit.Ext
		switch {
		case int(round) < len(foldAlphas):
			alphaDeep = api.SquareExt(foldAlphas[round])
		case len(foldAlphas) > 0:
			alphaDeep = foldAlphas[len(foldAlphas)-1]
		default:
			alphaDeep = api.ZeroExt()
		}
		table := make([]circuit.Ext, bundle.RunningPower+1)
		table[0] = api.OneExt()
		for i := 1; i < len(table); i++ {
			table[i] = api.MulExt(table[i-1], alphaDeep)
		}
		res[levelIdx] = table
	}
	return res
}

// levelPairsGnark returns, for every batch with an entry in bundle, its row
// pair at levelSize. Each pair is looked up once per level and shared by the
// self and sibling reconstructions, rather than once per entry and side: for
// a revealed table the lookup is a multiplexer over all its rows.
func levelPairsGnark(source gnarkInputQuerySource, bundle sizeBundle, levelSize int) map[int]GnarkRowPair {
	pairs := make(map[int]GnarkRowPair)
	for _, entry := range bundle.Entries {
		if _, ok := pairs[entry.BatchIdx]; !ok {
			pairs[entry.BatchIdx] = source.pairAtLevel(entry.BatchIdx, levelSize)
		}
	}
	return pairs
}

// reconstructQueryValueAtGnark computes the same value as
// [reconstructQueryValueAt],
//
//	a^R·running + Σ_i a^{p_i} Σ_{z ∈ claims(i)} (f_i(x) − v_{i,z}) / (x − z),
//
// regrouped by claim point (see [gnarkDeepGroup]):
//
//	a^R·running + Σ_z ( Σ_{i ∋ z} a^{p_i}·f_i(x) − CombinedClaim_z ) / (x − z).
//
// Each group costs one inner product over its base columns (one Eval per
// coordinate, [circuit.KoalaBearAPI.InnerProductBaseExt]), one MulExt per
// extension column and one division. A claim point equal to the query point
// cannot happen: [PCS.assertClaimPointsOutOfDomainGnark] keeps every claim
// point out of the domain of the query points. The division doesn't reject it
// on its own: with honest claims the numerator is then zero too.
func reconstructQueryValueAtGnark(
	api *circuit.KoalaBearAPI,
	bundle sizeBundle,
	groups []gnarkDeepGroup,
	pairs map[int]GnarkRowPair,
	runningWeight circuit.Ext,
	x circuit.Ext,
	sibling bool,
	running circuit.Ext,
) circuit.Ext {
	side := 0
	if sibling {
		side = 1
	}
	row := func(entry deepEntry) GnarkRowOpening { return pairs[entry.BatchIdx][side] }

	terms := make([]circuit.Ext, 0, len(groups)+1)
	terms = append(terms, api.MulExt(running, runningWeight))
	for _, g := range groups {
		numTerms := make([]circuit.Ext, 0, len(g.Ext)+1)
		if len(g.Base) > 0 {
			coefs := make([]circuit.Ext, len(g.Base))
			xs := make([]circuit.Element, len(g.Base))
			for k, t := range g.Base {
				entry := bundle.Entries[t.Entry]
				coefs[k] = t.Weight
				xs[k] = row(entry).Base[entry.RowIdx]
			}
			numTerms = append(numTerms, api.InnerProductBaseExt(coefs, xs))
		}
		for _, t := range g.Ext {
			entry := bundle.Entries[t.Entry]
			numTerms = append(numTerms, api.MulExt(t.Weight, row(entry).Ext[entry.RowIdx]))
		}
		numerator := api.SubExt(api.SumExt(numTerms...), g.CombinedClaim)
		denominator := api.SubExt(x, g.Point)
		terms = append(terms, api.DivExt(numerator, denominator))
	}
	return api.SumExt(terms...)
}

// bindInputTreeOpeningsGnark mirrors [bindInputTreeOpenings]; it is purely
// structural so every failure is a panic.
func bindInputTreeOpeningsGnark(
	source gnarkInputQuerySource,
	levelSize int, order []int, bundle sizeBundle, shapes []Shape,
) {
	for _, batchIdx := range order {
		branchIdx := source.inputIndexByBatch[batchIdx]
		pair := source.pairAtLevel(batchIdx, levelSize)
		shape := shapes[batchIdx][bundle.SizeLog2]
		for s := range pair {
			if len(pair[s].Base) != shape.BaseWidth || len(pair[s].Ext) != shape.ExtWidth {
				panic(fmt.Sprintf("fri: pcs.VerifyGnark: tree %d row shape mismatch at size %d", branchIdx, levelSize))
			}
		}
	}
}

// gnarkInputQuerySource mirrors [inputQuerySource]: it resolves a batch's row
// pair at a level either from this query's branch, or — when the level's
// auxiliary rows sit above the tree's cap, so the branch does not carry them —
// from the cap's revealed table.
type gnarkInputQuerySource struct {
	api               *circuit.KoalaBearAPI
	opening           GnarkInputQuery
	caps              []GnarkInputCap
	capInfos          []inputCapInfo
	inputIndexByBatch []int
	params            Params
	posBits           []frontend.Variable
}

// pairAtLevel mirrors [inputQuerySource.pairAtLevel].
func (source gnarkInputQuerySource) pairAtLevel(batchIdx, levelSize int) GnarkRowPair {
	branchIdx := source.inputIndexByBatch[batchIdx]
	if branchIdx < 0 || branchIdx >= len(source.opening) || branchIdx >= len(source.caps) {
		panic(fmt.Sprintf("fri: pcs.VerifyGnark: batch %d has no input tree opening", batchIdx))
	}
	info := source.capInfos[branchIdx]
	levelLog := bits.TrailingZeros(uint(levelSize))
	sizeLog2 := levelLog - info.rateLog
	auxDepth, isAux := inputAuxDepth(info.rateLog, sizeLog2, info.height-info.rateLog)
	if !isAux || auxDepth >= info.depth {
		return pairAtLevelGnark(source.opening[branchIdx], levelSize)
	}
	return source.revealedPairAtLevel(branchIdx, sizeLog2, levelLog, levelSize)
}

// revealedPairAtLevel selects the queried row pair out of a fully revealed
// table. The row index is derived from the query position, so unlike the
// branch case the selection is a multiplexer over every row of the table.
func (source gnarkInputQuerySource) revealedPairAtLevel(
	branchIdx, sizeLog2, levelLog, levelSize int,
) GnarkRowPair {
	info := source.capInfos[branchIdx]
	for _, table := range source.caps[branchIdx].Tables {
		if int(table.SizeLog2) != sizeLog2 {
			continue
		}
		numLeaves := 1 << info.height
		codewordSize := 1 << source.params.LogCodewordSize
		if levelSize > numLeaves || codewordSize%numLeaves != 0 || numLeaves%levelSize != 0 {
			panic(fmt.Sprintf("fri: pcs.VerifyGnark: level size %d is incompatible with input tree", levelSize))
		}
		if len(table.Rows) != levelSize {
			panic(fmt.Sprintf("fri: pcs.VerifyGnark: revealed table for size %d has %d rows, want %d",
				sizeLog2, len(table.Rows), levelSize))
		}
		// base = leafIndex / (numLeaves/levelSize): the top levelLog bits of
		// the leaf index, which are the top levelLog bits of the position.
		baseBits := source.posBits[int(source.params.LogCodewordSize)-levelLog:]
		// The sibling is base^1, i.e. the same index with its low bit flipped.
		sibBits := append([]frontend.Variable(nil), baseBits...)
		sibBits[0] = source.api.Frontend().Sub(1, sibBits[0])
		return GnarkRowPair{
			selectRowGnark(source.api, table.Rows, baseBits),
			selectRowGnark(source.api, table.Rows, sibBits),
		}
	}
	panic(fmt.Sprintf("fri: pcs.VerifyGnark: revealed table for size %d is absent", sizeLog2))
}

// selectRowGnark returns rows[idx], idx being the little-endian bits selBits.
// Every row shares the shape checked by [authenticateInputCapGnark], so the
// selection is a per-coordinate multiplexer.
func selectRowGnark(
	api *circuit.KoalaBearAPI, rows []GnarkRowOpening, selBits []frontend.Variable,
) GnarkRowOpening {
	if len(rows) == 1 {
		return rows[0]
	}
	sel := api.Frontend().FromBinary(selBits...)
	res := GnarkRowOpening{
		Base: make([]circuit.Element, len(rows[0].Base)),
		Ext:  make([]circuit.Ext, len(rows[0].Ext)),
	}
	pick := make([]circuit.Element, len(rows))

	for i := range res.Base {
		for r := range rows {
			pick[r] = rows[r].Base[i]
		}
		res.Base[i] = api.Mux(sel, pick...)
	}
	for i := range res.Ext {
		var coords [6]circuit.Element
		for c := range coords {
			for r := range rows {
				pick[r] = extCoordGnark(rows[r].Ext[i], c)
			}
			coords[c] = api.Mux(sel, pick...)
		}
		res.Ext[i] = circuit.Ext{
			B0: circuit.E2{A0: coords[0], A1: coords[1]},
			B1: circuit.E2{A0: coords[2], A1: coords[3]},
			B2: circuit.E2{A0: coords[4], A1: coords[5]},
		}
	}
	return res
}

// extCoordGnark returns the c-th coordinate of an extension element, in the
// canonical order used everywhere else in this file.
func extCoordGnark(e circuit.Ext, c int) circuit.Element {
	b0a0, b0a1, b1a0, b1a1, b2a0, b2a1 := e.Coordinates()
	return [6]circuit.Element{b0a0, b0a1, b1a0, b1a1, b2a0, b2a1}[c]
}

// pairAtLevelGnark mirrors [InputTreeOpening.pairAtLevel].
func pairAtLevelGnark(branch GnarkInputTreeOpening, levelSize int) GnarkRowPair {
	levelIdx, err := levelIndexGnark(len(branch.Leaves), levelSize)
	if err != nil {
		panic(err)
	}
	pair := branch.Leaves[levelIdx]
	if pair[0].isAbsent() {
		panic(fmt.Sprintf("fri: pcs.VerifyGnark: levelSize %d is absent from branch", levelSize))
	}
	return pair
}

// levelIndexGnark mirrors [InputTreeOpening.levelIndex] given the number of
// levels of the branch.
func levelIndexGnark(numLevels, levelSize int) (int, error) {
	if levelSize <= 0 || levelSize&(levelSize-1) != 0 {
		return 0, fmt.Errorf("levelSize must be a positive power of two")
	}
	treeLeaves := 1 << numLevels
	if levelSize > treeLeaves {
		return 0, fmt.Errorf("levelSize %d exceeds branch tree size %d", levelSize, treeLeaves)
	}
	if levelSize == treeLeaves {
		return numLevels - 1, nil
	}
	levelLog := bits.TrailingZeros(uint(levelSize)) - 1
	if levelLog < 0 {
		return 0, fmt.Errorf("levelSize %d has no aux sibling in branch", levelSize)
	}
	return levelLog, nil
}

// =============================================================================
// Merkle authentication
// =============================================================================

// authenticateInputCapGnark mirrors [authenticateInputCap]: rebuild the cap's
// auxiliary digests from the revealed tables, constrain the cap to reconstruct
// the tree's trusted root, and return the frontier every query branch of that
// tree is then checked against.
//
// The revealed tables are proof values, so their rows become constraints; which
// tables are revealed, and the heap slot each of their row pairs occupies, is
// fixed by the shape and stays native.
func authenticateInputCapGnark(
	api *circuit.KoalaBearAPI, hash MerkleHash, info inputCapInfo, treeCap GnarkInputCap, shape Shape,
	root circuit.Octuplet,
) []circuit.Octuplet {
	if info.depth == 0 {
		if len(treeCap.Nodes) != 0 || len(treeCap.Tables) != 0 {
			panic("fri: pcs.VerifyGnark: depth-zero input cap must be empty")
		}
		return []circuit.Octuplet{root}
	}
	if want := 1 << info.depth; len(treeCap.Nodes) != want {
		panic(fmt.Sprintf("fri: pcs.VerifyGnark: input cap has %d nodes, want %d", len(treeCap.Nodes), want))
	}
	if len(treeCap.Tables) != len(info.revealed) {
		panic(fmt.Sprintf("fri: pcs.VerifyGnark: input cap has %d revealed tables, want %d",
			len(treeCap.Tables), len(info.revealed)))
	}

	// selfIsEven is constant true natively: a revealed pair is absorbed in
	// index order, not in the query-dependent order of an opened aux row.
	evenFirst := api.Frontend().FromBinary(0)

	injections := make([][]circuit.Octuplet, len(treeCap.Nodes)-1)
	for i, sizeLog2 := range info.revealed {
		table := treeCap.Tables[i]
		if int(table.SizeLog2) != sizeLog2 {
			panic(fmt.Sprintf("fri: pcs.VerifyGnark: revealed table %d has size %d, want %d",
				i, table.SizeLog2, sizeLog2))
		}
		encodedLog := info.rateLog + sizeLog2
		if len(table.Rows) != 1<<encodedLog {
			panic(fmt.Sprintf("fri: pcs.VerifyGnark: revealed table %d has %d rows, want %d",
				i, len(table.Rows), 1<<encodedLog))
		}
		shapeAtSize := shape[sizeLog2]
		for rowIdx, row := range table.Rows {
			if !gnarkRowMatchesShape(row, shapeAtSize) {
				panic(fmt.Sprintf("fri: pcs.VerifyGnark: revealed table %d row %d has wrong shape", i, rowIdx))
			}
		}
		levelStart := (1 << (encodedLog - 1)) - 1
		groups := shapeAtSize.groups()
		for pairIdx := range len(table.Rows) / 2 {
			pair := GnarkRowPair{table.Rows[2*pairIdx], table.Rows[2*pairIdx+1]}
			injections[levelStart+pairIdx] = hashAuxPairGroupsGnark(api, hash, pair, groups, evenFirst)
		}
	}

	assertOctupletEqual(api, recoverCapRootGnark(api, hash, treeCap.Nodes, injections), root)
	return treeCap.Nodes
}

// gnarkRowMatchesShape mirrors [rowOpeningMatchesShape] on circuit rows.
func gnarkRowMatchesShape(row GnarkRowOpening, sized SizedShape) bool {
	return len(row.Base) == sized.BaseWidth && len(row.Ext) == sized.ExtWidth
}

// authenticateInputQueryGnark mirrors [authenticateInputQuery] under capping:
// each branch is folded up to its tree's frontier rather than to the root.
func authenticateInputQueryGnark(
	api *circuit.KoalaBearAPI, p Params, opening GnarkInputQuery,
	frontiers []gnarkFrontier, infos []inputCapInfo, posBits []frontend.Variable,
) {
	if len(opening) != len(frontiers) {
		panic(fmt.Sprintf("fri: pcs.VerifyGnark: input query has %d tree openings, want %d",
			len(opening), len(frontiers)))
	}
	for i, branch := range opening {
		numLevels := len(branch.Leaves)
		if numLevels == 0 || branch.Leaves[numLevels-1][0].isAbsent() {
			panic(fmt.Sprintf("fri: pcs.VerifyGnark: input tree %d: missing bottom level", i))
		}
		if numLevels > int(p.LogCodewordSize) {
			panic(fmt.Sprintf("fri: pcs.VerifyGnark: input tree %d: tree deeper than the codeword domain", i))
		}
		depth := infos[i].depth
		if len(branch.Siblings) != numLevels-1-depth {
			panic(fmt.Sprintf("fri: pcs.VerifyGnark: input tree %d: branch has %d siblings, want %d",
				i, len(branch.Siblings), numLevels-1-depth))
		}
		// leafIndex = position / (codewordSize / numLeaves): drop the low bits.
		idxBits := posBits[int(p.LogCodewordSize)-numLevels:]
		authenticateInputToCapGnark(api, p.MerkleHash, branch, idxBits, frontiers[i], depth, infos[i].levelGroups)
	}
}

// authenticateInputToCapGnark mirrors [InputTreeOpening.AuthenticateToCap]:
// fold the bottom row pair and the retained lower path, then constrain the
// result to equal the frontier node the leaf index lands on.
//
// idxBits are the little-endian bits of the leaf index, one per level. The fold
// consumes the low numLevels−depth of them; the top depth bits select the
// frontier node, mirroring the native `ancestor == frontier[currPos]`.
// levelGroups[level] lists the groups of the pair opened at that level; groups
// at the bottom level select pair leaves, as in the native method.
func authenticateInputToCapGnark(
	api *circuit.KoalaBearAPI, hash MerkleHash, branch GnarkInputTreeOpening, idxBits []frontend.Variable,
	frontier gnarkFrontier, depth int, levelGroups [][]GroupShape,
) {
	if hash == MerkleHashBLSPacked { // cheaper path on packed BLS12-381 nodes, see bls_native_circuit.go
		blsAuthenticateInputToCap(api, branch, idxBits, frontier.Packed, depth, levelGroups)
		return
	}
	numLevels := len(branch.Leaves)
	bottom := branch.Leaves[numLevels-1]
	var bottomGroups []GroupShape
	if numLevels-1 < len(levelGroups) {
		bottomGroups = levelGroups[numLevels-1]
	}
	var ancestor circuit.Octuplet
	if bottomGroups != nil {
		digests := hashAuxPairGroupsGnark(api, hash, bottom, bottomGroups, idxBits[0])
		ancestor = digests[0]
		for _, digest := range digests[1:] {
			ancestor = hash.compressGnark(api, ancestor, digest)
		}
	} else {
		ancestor = hashRowOpeningGnark(api, hash, bottom[0])
		sibling := hashRowOpeningGnark(api, hash, bottom[1])
		ancestor = foldOneLevelGnark(api, hash, ancestor, sibling, nil, nil, idxBits[0], false)
	}

	for level := numLevels - 2; level >= depth; level-- {
		var aux *GnarkRowPair
		if !branch.Leaves[level][0].isAbsent() {
			aux = &branch.Leaves[level]
		}
		var groups []GroupShape
		if level < len(levelGroups) {
			groups = levelGroups[level]
		}
		ancestor = foldOneLevelGnark(
			api, hash, ancestor, branch.Siblings[level-depth], aux, groups, idxBits[numLevels-1-level], false)
	}
	assertOctupletEqual(api, ancestor, selectFrontierNodeGnark(api, frontier.Nodes, idxBits[numLevels-depth:numLevels]))
}

// foldOneLevelGnark mirrors [foldOneLevel]. isOdd is the current position bit:
// when set, the ancestor is the right child. rawChildren is set when both
// children are raw octuplets rather than digests (see
// [MerkleHash.compressLeavesGnark]).
func foldOneLevelGnark(
	api *circuit.KoalaBearAPI, hash MerkleHash, ancestor, sibling circuit.Octuplet, aux *GnarkRowPair, groups []GroupShape,
	isOdd frontend.Variable, rawChildren bool,
) circuit.Octuplet {
	var left, right circuit.Octuplet
	for i := range left {
		left[i] = api.Select(isOdd, sibling[i], ancestor[i])
		right[i] = api.Select(isOdd, ancestor[i], sibling[i])
	}
	var res circuit.Octuplet
	if rawChildren {
		res = hash.compressLeavesGnark(api, left, right)
	} else {
		res = hash.compressGnark(api, left, right)
	}
	if aux != nil {
		for _, digest := range hashAuxPairGroupsGnark(api, hash, *aux, groups, isOdd) {
			res = hash.compressGnark(api, res, digest)
		}
	}
	return res
}

// splitRowOpeningGnark mirrors [splitRowOpening].
func splitRowOpeningGnark(row GnarkRowOpening, groups []GroupShape) []GnarkRowOpening {
	res := make([]GnarkRowOpening, len(groups))
	var base, ext int
	for i, g := range groups {
		res[i] = GnarkRowOpening{Base: row.Base[base : base+g.BaseWidth], Ext: row.Ext[ext : ext+g.ExtWidth]}
		base += g.BaseWidth
		ext += g.ExtWidth
	}
	return res
}

// pairGroupsGnark returns the groups of pair ([sizeGroups]) and checks that
// both rows have the widths they sum to. Row widths are structural in the
// circuit, so a mismatch panics while the circuit is built.
func pairGroupsGnark(pair GnarkRowPair, groups []GroupShape) []GroupShape {
	groups = sizeGroups(len(pair[0].Base), len(pair[0].Ext), groups)
	var baseWidth, extWidth int
	for _, g := range groups {
		baseWidth += g.BaseWidth
		extWidth += g.ExtWidth
	}
	for i, row := range pair {
		if len(row.Base) != baseWidth || len(row.Ext) != extWidth {
			panic(fmt.Sprintf("fri: pcs.VerifyGnark: row %d of the pair has widths (%d, %d), want (%d, %d)",
				i, len(row.Base), len(row.Ext), baseWidth, extWidth))
		}
	}
	return groups
}

// hashAuxPairGroupsGnark mirrors [hashAuxPairGroups].
func hashAuxPairGroupsGnark(
	api *circuit.KoalaBearAPI, hash MerkleHash, pair GnarkRowPair, groups []GroupShape, isOdd frontend.Variable,
) []circuit.Octuplet {
	groups = pairGroupsGnark(pair, groups)
	self := splitRowOpeningGnark(pair[0], groups)
	sibling := splitRowOpeningGnark(pair[1], groups)
	res := make([]circuit.Octuplet, len(groups))
	for i := range groups {
		res[i] = hashAuxPairGnark(api, hash, GnarkRowPair{self[i], sibling[i]}, isOdd)
	}
	return res
}

// hashRowOpeningGnark mirrors [hashRowOpening].
func hashRowOpeningGnark(api *circuit.KoalaBearAPI, hash MerkleHash, row GnarkRowOpening) circuit.Octuplet {
	h := hash.newLeafHasherGnark(api)
	absorbLeafHeaderGnark(api, h, len(row.Base), len(row.Ext))
	h.Write(rowOpeningElementsGnark(row)...)
	return h.Sum()
}

// hashAuxPairGnark mirrors [hashAuxPair]: rows are absorbed even-first, so the
// order depends on the (variable) position bit and is resolved element-wise.
func hashAuxPairGnark(
	api *circuit.KoalaBearAPI, hash MerkleHash, pair GnarkRowPair, isOdd frontend.Variable,
) circuit.Octuplet {
	h := hash.newLeafHasherGnark(api)
	absorbLeafHeaderGnark(api, h, len(pair[0].Base), len(pair[0].Ext))
	first := rowOpeningElementsGnark(pair[0])
	second := rowOpeningElementsGnark(pair[1])
	if len(first) != len(second) {
		panic("fri: pcs.VerifyGnark: conjugate rows have different widths")
	}
	seq := make([]circuit.Element, 0, 2*len(first))
	for i := range first {
		seq = append(seq, api.Select(isOdd, second[i], first[i]))
	}
	for i := range second {
		seq = append(seq, api.Select(isOdd, first[i], second[i]))
	}
	h.Write(seq...)
	return h.Sum()
}

// absorbLeafHeaderGnark mirrors [absorbLeafHeader].
func absorbLeafHeaderGnark(api *circuit.KoalaBearAPI, h gnarkLeafHasher, baseWidth, extWidth int) {
	h.Write(leafHeaderGnark(api, baseWidth, extWidth)...)
}

// leafHeaderGnark returns the elements [absorbLeafHeader] writes: the domain
// tag, then the row widths. Every in-circuit leaf hash starts with them, the
// BLS-packed one included ([blsLeafPacked]), so that they all stay identical to
// the native leaf hash.
func leafHeaderGnark(api *circuit.KoalaBearAPI, baseWidth, extWidth int) []circuit.Element {
	var tag field.Element
	tag.SetUint64(LeafDomainTag)
	return []circuit.Element{
		api.ConstBig(tag.BigInt(new(big.Int))),
		api.Const(int64(baseWidth)),
		api.Const(int64(extWidth)),
	}
}

// rowOpeningElementsGnark mirrors [writeRowOpeningElements]: base values then
// the six coordinates of every extension value.
func rowOpeningElementsGnark(row GnarkRowOpening) []circuit.Element {
	res := make([]circuit.Element, 0, len(row.Base)+6*len(row.Ext))
	res = append(res, row.Base...)
	for _, e := range row.Ext {
		b0a0, b0a1, b1a0, b1a1, b2a0, b2a1 := e.Coordinates()
		res = append(res, b0a0, b0a1, b1a0, b1a1, b2a0, b2a1)
	}
	return res
}

func assertOctupletEqual(api *circuit.KoalaBearAPI, a, b circuit.Octuplet) {
	for i := range a {
		api.AssertIsEqual(a[i], b[i])
	}
}

// octupletToExtGnark mirrors [octupletToExt]: coordinates 6 and 7 must be zero.
func octupletToExtGnark(api *circuit.KoalaBearAPI, o circuit.Octuplet) circuit.Ext {
	api.AssertIsEqual(o[6], api.Zero())
	api.AssertIsEqual(o[7], api.Zero())
	return circuit.Ext{
		B0: circuit.E2{A0: o[0], A1: o[1]},
		B1: circuit.E2{A0: o[2], A1: o[3]},
		B2: circuit.E2{A0: o[4], A1: o[5]},
	}
}

// =============================================================================
// Domain points
// =============================================================================

// domainPointGnark mirrors [domainPointExt]: the domain point at a
// bit-reversed position, given the position's little-endian bits (at least
// log2(cardinality) of them; extra high bits are ignored, matching the native
// masking through bitReverseExponent). Position bit i is exponent bit
// logSize-1-i, so the point is a product of selected constant powers.
func domainPointGnark(api *circuit.KoalaBearAPI, domain domainLight, posBits []frontend.Variable) circuit.Ext {
	return api.FromBaseExt(domainPointBaseGnark(api, domain.generator, domain.cardinality, posBits))
}

// domainPointInvGnark returns the inverse of [domainPointGnark], built from the
// inverse generator so no in-circuit inversion is needed.
func domainPointInvGnark(api *circuit.KoalaBearAPI, domain domainLight, posBits []frontend.Variable) circuit.Element {
	var genInv field.Element
	genInv.Inverse(&domain.generator)
	return domainPointBaseGnark(api, genInv, domain.cardinality, posBits)
}

func domainPointBaseGnark(
	api *circuit.KoalaBearAPI, generator field.Element, cardinality uint64, posBits []frontend.Variable,
) circuit.Element {
	logSize := bits.TrailingZeros64(cardinality)
	if len(posBits) < logSize {
		panic(fmt.Sprintf("fri: domainPointGnark: %d position bits for a domain of log-size %d", len(posBits), logSize))
	}
	one := api.One()
	acc := one
	pow := generator // generator^(2^e), for e = 0, 1, ...
	for e := 0; e < logSize; e++ {
		// exponent bit e is position bit logSize-1-e
		bit := posBits[logSize-1-e]
		factor := api.Select(bit, api.ConstBig(pow.BigInt(new(big.Int))), one)
		acc = api.Mul(acc, factor)
		pow.Square(&pow)
	}
	return acc
}
