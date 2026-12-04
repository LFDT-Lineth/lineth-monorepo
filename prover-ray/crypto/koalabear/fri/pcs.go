// Package fri's PCS layer wraps the existing multi-degree FRI primitives
// (Commit / RSEncoder / Tree / ProverState / Proof) into a batch
// polynomial-commitment scheme.
//
// This file defines the PCS-facing types and the canonical column layout.
//
// =============================================================================
// Design overview
// =============================================================================
//
// Fiat-Shamir is the caller's responsibility, matching the convention
// already established by [fri.ProverState]: every PCS method that "needs a
// challenge" takes that challenge as an explicit parameter. The PCS never
// reaches into a transcript.
//
// The PCS speaks the same data shapes as the underlying FRI primitives:
//   - One Batch == one MultiSizeTable. A batch's polynomials are
//     committed via [Commit] into a single CommitterState (Merkle tree
//     over the multi-size aux-leaf structure).
//   - The verifier sees only Shape (per-size row counts) for each
//     batch, since it doesn't hold the witness data.
//   - Shifts describe which rotation shifts each row must be opened at; the
//     canonical layout enumerates columns as (size desc, batch declaration order,
//     base-then-ext, row declaration order). All shifts of one column share the
//     same alpha_DEEP power.
//
// During the opening flow the prover:
//
//  1. Caller computes the claimed value of every (batch, size, row, shift) at
//     zeta * omega_N^shift and hands them to AddOpening. zeta is shared by
//     every batch of a single opening proof.
//  2. Caller absorbs the claimed values into its transcript.
//  3. PCS gathers, per distinct native size, the per-column DEEP-quotient data
//     and seeds the existing FRI ProverState with those levels. There is no
//     separate alpha_DEEP squeeze: each level's own alpha_DEEP is the square
//     of that level's own introduction-round fold challenge (round 0 for the
//     main degree-D polynomial), derived inside ProverState.Fold once that
//     challenge is sampled -- see [fri.Level.EvalsAt].
//  4. Caller derives the first FRI fold challenge alpha_0.
//  5. The FRI prover folds, returns the new layer's root; caller derives
//     alpha_{j+1} from it; repeat.
//  6. After the last fold, PCS reveals the final polynomial; caller
//     absorbs it and derives the query positions.
//  7. PCS opens every batch at every query position and produces the
//     final OpeningProof.
//
// Verify mirrors steps 2-7: same zeta and challenges in, authenticates the
// opened backing trees, and reconstructs the virtual quotients inside FRI.
//
// The prover-side staged API returns the existing [ProverState] rather than
// introduce a second PCS-specific opener state machine.
//
// Canonical prover call sequence:
//
//	pcs := NewPCS(params, encoders)
//
//	// Commit each batch; absorb each root into the transcript.
//	state0 := pcs.Commit(witness0)
//	transcript.Absorb(state0.Root())
//	state1 := pcs.Commit(witness1)
//	transcript.Absorb(state1.Root())
//
//	// Squeeze the single opening point shared by every batch. For each batch,
//	// compute its claimed evaluations, absorb them, and register the opening.
//	zeta       := transcript.Squeeze()
//	claims0    := computeClaims(witness0, shifts0, zeta) // caller-side evaluation
//	transcript.Absorb(claims0)
//	pcs.AddOpening(state0, zeta, shifts0, claims0)
//	claims1    := computeClaims(witness1, shifts1, zeta)
//	transcript.Absorb(claims1)
//	pcs.AddOpening(state1, zeta, shifts1, claims1)
//
//	// Seed the FRI prover: no alpha_DEEP squeeze, each level derives its own
//	// from its own introduction round's fold challenge.
//	friState, _ := pcs.NewProverState()
//
//	// FRI folding rounds: fold, absorb the new layer root, squeeze the next alpha.
//	for range numFoldingRounds {
//	    alpha := transcript.Squeeze()
//	    root  := friState.Fold(alpha) // zero octuplet on the final round
//	    transcript.Absorb(root)
//	}
//
//	// Absorb the final polynomial; squeeze query positions; open.
//	transcript.Absorb(friState.FinalPoly)
//	queries    := transcript.Squeeze()
//	proof      := pcs.Open(friState, queries)
//
// The verifier calls pcs.Verify with the same zeta, fold alphas, and query
// positions it derived from its own transcript replay.
//
// =============================================================================
// Canonical layout (frozen)
// =============================================================================
//
// For each native size N == 2^sizeLog2 in DESCENDING order, within each
// size:
//
//	for batch b in DECLARATION order:
//	  for the size-N SizedTable in batch b (skip if absent):
//	    for row r in g.Base then g.Ext (declaration order):
//	      emit a deepEntry, with the column's alpha_DEEP power.
//
// The alpha_DEEP powers come from deepPowers. Ungrouped commitments number each
// size on its own, from 0, in the order above; grouped commitments number all
// the columns once, in module (group ordinal) order, whatever their sizes, so
// that a module keeps its powers when its size changes. All shifts on a column
// are carried by its one deepEntry and share that alpha_DEEP power.
//
// Decision matrix:
//   - (i)   per-size numbering, or global numbering for grouped commitments.
//   - (ii)  per-column batching, all shifts of a column sharing one alpha_DEEP power.
//   - (iii) empty shift list is an error (every committed row is
//     opened at least once).
//   - (iv)  duplicate shifts inside a row's shift list is an error.
//   - (v)   every batch gets its own input tree, even when roots coincide;
//     batches are never merged.
//   - (vi)  caller picks batch order. Convention: setup batches at
//     the front, AIR-quotient batch at the back, witness rounds
//     in between -- though the PCS itself doesn't care, only
//     that prover and verifier agree on the order.

package fri

import (
	"fmt"
	"math/big"
	"math/bits"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/utils/parallel"
	"github.com/consensys/gnark-crypto/field/koalabear/fft"
)

// =============================================================================
// PCS construction
// =============================================================================

// PCS bundles the FRI configuration and the per-size encoders into one
// receiver for Commit / AddOpening / Verify. Built once at startup, reused
// across many proofs.
//
// Invariants (enforced by NewPCS):
//   - len(Encoders) == Params.LogPlainTextSize + 1 (one encoder per size
//     in the multi-size schedule, sizes 2^0 .. 2^Params.LogPlainTextSize).
//   - Encoders[i].PlainTextSize == 1 << i.
//   - All Encoders share the same inverse rate, equal to
//     2^(Params.LogCodewordSize - Params.LogPlainTextSize).
type PCS struct {
	Params   Params
	Encoders []*RSEncoder
	// FixedDomain runs FRI over the full Params domain, of plaintext size
	// 2^Params.LogPlainTextSize, whatever the sizes opened. Otherwise the
	// schedule is restricted to the largest size opened (see restrictTo).
	// With FixedDomain, the number of fold rounds, of running-layer roots and
	// of transcript steps is fixed by Params, which a size-oblivious verifier
	// needs: when the largest size opened is smaller, the top rounds fold the
	// zero codeword, whose layers the prover commits at a constant cost (see
	// zeroLayerTree). The prover and the verifier must agree on it.
	FixedDomain bool
	openings    []pcsOpening
	zeta        field.Ext
}

type pcsOpening struct {
	committed CommitterState
	shifts    BatchShifts
	claimed   BatchClaimedValues
}

// Reset clears pending opening registrations and the shared opening point.
func (pcs *PCS) Reset() {
	pcs.openings = pcs.openings[:0]
	pcs.zeta = field.Ext{}
}

// NewPCS validates the encoder schedule against Params and returns a
// ready-to-use PCS.
func NewPCS(params Params, encoders []*RSEncoder) (*PCS, error) {
	wantEncoders := params.LogPlainTextSize + 1
	if len(encoders) != int(wantEncoders) {
		return nil, fmt.Errorf("fri: NewPCS: got %d encoders, want %d", len(encoders), wantEncoders)
	}
	if len(encoders) == 0 {
		return nil, fmt.Errorf("fri: NewPCS: no encoders")
	}

	for i, encoder := range encoders {
		if encoder == nil {
			return nil, fmt.Errorf("fri: NewPCS: encoders[%d] is nil", i)
		}
		if encoder.Domain == nil {
			return nil, fmt.Errorf("fri: NewPCS: encoders[%d].Domain is nil", i)
		}
		if encoder.PlainTextSize != 1<<i {
			return nil, fmt.Errorf("fri: NewPCS: encoders[%d].PlainTextSize=%d, want %d",
				i, encoder.PlainTextSize, 1<<i)
		}
	}

	inverseRate := encoders[0].InverseRate()
	wantInverseRate := 1 << (params.LogCodewordSize - params.LogPlainTextSize)
	if inverseRate != wantInverseRate {
		return nil, fmt.Errorf("fri: NewPCS: inverse rate %d, want %d", inverseRate, wantInverseRate)
	}

	for i, encoder := range encoders {
		if encoder.InverseRate() != inverseRate {
			return nil, fmt.Errorf("fri: NewPCS: encoders[%d] inverse rate %d, want %d",
				i, encoder.InverseRate(), inverseRate)
		}
	}

	return &PCS{Params: params, Encoders: encoders}, nil
}

// =============================================================================
// Batch / Shape / Shifts -- caller-facing types
// =============================================================================

// Batch is one batch of polynomials committed via a single [Commit]
// call. It's an alias for MultiSizeTable so callers see the same
// witness shape they already build for commitment.
type Batch = MultiSizeTable

// Shape describes one Batch's per-size row counts WITHOUT the
// polynomial values -- the verifier-side input, since the verifier
// holds only roots and not the witness data. Indexed parallel to a
// MultiSizeTable: Shape[i] applies to size_log2 = i.
type Shape []SizedShape

// SizedShape carries the row counts of one SizedTable in a Batch. A
// SizedTable is "present" iff BaseWidth + ExtWidth > 0; otherwise that
// size_log2 index is empty for this batch. Groups mirrors [SizedTable.Groups]:
// it only changes how the rows are hashed into the commitment, not the claims
// or the DEEP layout, which stay per size.
type SizedShape struct {
	BaseWidth int
	ExtWidth  int
	Groups    []GroupShape
}

// grouped reports whether the shape declares groups at any size, like
// [MultiSizeTable.grouped]: such a commitment hashes every size, the largest
// one included, as row pairs.
func (shape Shape) grouped() bool {
	for _, sized := range shape {
		if sized.Groups != nil {
			return true
		}
	}
	return false
}

// groups returns the groups of this size (one group of every row by default).
func (s SizedShape) groups() []GroupShape {
	return sizeGroups(s.BaseWidth, s.ExtWidth, s.Groups)
}

// BatchShifts describes which rotation shifts each row of each
// SizedTable in a Batch must be opened at. Indexed parallel to the
// Batch / Shape: BatchShifts[i] applies to size_log2 = i.
//
// A shift s is the integer such that the row is opened at zeta *
// omega_N^s, where omega_N is the generator of the size-N = 2^i
// domain. Shift lists must be non-empty and contain no duplicates.
type BatchShifts []SizedShifts

// SizedShifts is the per-row shift schedule for one SizedTable. The
// shape MUST align with the matching SizedTable / SizedShape (Base
// width × Ext width).
type SizedShifts struct {
	Base [][]int
	Ext  [][]int
}

// =============================================================================
// Layout -- internal canonical enumeration
// =============================================================================
//
// Producer of the alpha_DEEP power schedule consumed by both AddOpening and
// Verify. Made package-internal; callers don't need to look inside.
type deepEntry struct {
	BatchIdx   int
	SizeLog2   uint8
	RowIdx     int
	IsExt      bool
	AlphaPower int
	Shifts     []int
}

type sizeBundle struct {
	SizeLog2 uint8
	Entries  []deepEntry
	// RunningPower is the power of a weighting the running codeword in the
	// level, above every entry's AlphaPower (see deepPowers).
	RunningPower int
}

type layout []sizeBundle

// canonicalLayout walks shapes + shifts and produces the canonical
// enumeration. Validates shape alignment, per-row shift invariants
// (non-empty, no duplicates), and per-batch distinct sizes.
//
// Used by both AddOpening (with shapes derived from the committed encoded
// table) and Verify (with shapes passed in directly).
func canonicalLayout(shapes []Shape, shifts []BatchShifts) (layout, error) {
	if len(shapes) != len(shifts) {
		return nil, fmt.Errorf("fri: canonicalLayout: got %d shapes, %d shifts", len(shapes), len(shifts))
	}

	maxSizeLog2 := -1
	for b := range shapes {
		if len(shifts[b]) != len(shapes[b]) {
			return nil, fmt.Errorf("fri: canonicalLayout: batch %d has shape length %d, shifts length %d",
				b, len(shapes[b]), len(shifts[b]))
		}
		if len(shapes[b]) > maxSizeLog2+1 {
			maxSizeLog2 = len(shapes[b]) - 1
		}
	}

	powers, err := newDeepPowers(shapes)
	if err != nil {
		return nil, err
	}

	res := make(layout, 0, maxSizeLog2+1)
	for sizeLog2 := maxSizeLog2; sizeLog2 >= 0; sizeLog2-- {
		bundle := sizeBundle{SizeLog2: uint8(sizeLog2), RunningPower: powers.running[sizeLog2]}

		for batchIdx := range shapes {
			if sizeLog2 >= len(shapes[batchIdx]) {
				continue
			}

			sizedShape := shapes[batchIdx][sizeLog2]
			sizedShifts := shifts[batchIdx][sizeLog2]
			if err := validateSizedLayout(batchIdx, sizeLog2, sizedShape, sizedShifts); err != nil {
				return nil, err
			}

			for rowIdx := range sizedShape.BaseWidth {
				bundle.Entries = append(bundle.Entries, deepEntry{
					BatchIdx:   batchIdx,
					SizeLog2:   uint8(sizeLog2),
					RowIdx:     rowIdx,
					AlphaPower: powers.column(batchIdx, sizeLog2, false, rowIdx),
					Shifts:     cloneInts(sizedShifts.Base[rowIdx]),
				})
			}
			for rowIdx := range sizedShape.ExtWidth {
				bundle.Entries = append(bundle.Entries, deepEntry{
					BatchIdx:   batchIdx,
					SizeLog2:   uint8(sizeLog2),
					RowIdx:     rowIdx,
					IsExt:      true,
					AlphaPower: powers.column(batchIdx, sizeLog2, true, rowIdx),
					Shifts:     cloneInts(sizedShifts.Ext[rowIdx]),
				})
			}
		}

		if len(bundle.Entries) > 0 {
			res = append(res, bundle)
		}
	}

	return res, nil
}

func validateSizedLayout(batchIdx, sizeLog2 int, shape SizedShape, shifts SizedShifts) error {
	if shape.BaseWidth < 0 || shape.ExtWidth < 0 {
		return fmt.Errorf("fri: canonicalLayout: batch %d size %d has negative width", batchIdx, sizeLog2)
	}
	if len(shifts.Base) != shape.BaseWidth {
		return fmt.Errorf("fri: canonicalLayout: batch %d size %d has %d base shift rows, want %d",
			batchIdx, sizeLog2, len(shifts.Base), shape.BaseWidth)
	}
	if len(shifts.Ext) != shape.ExtWidth {
		return fmt.Errorf("fri: canonicalLayout: batch %d size %d has %d ext shift rows, want %d",
			batchIdx, sizeLog2, len(shifts.Ext), shape.ExtWidth)
	}
	if sizeLog2 > 255 {
		return fmt.Errorf("fri: canonicalLayout: batch %d size %d is too large", batchIdx, sizeLog2)
	}
	size := 1 << sizeLog2
	for rowIdx, rowShifts := range shifts.Base {
		if err := validateColumnShifts(rowShifts, size); err != nil {
			return fmt.Errorf("fri: canonicalLayout: batch %d size %d base row %d: %w",
				batchIdx, sizeLog2, rowIdx, err)
		}
	}
	for rowIdx, rowShifts := range shifts.Ext {
		if err := validateColumnShifts(rowShifts, size); err != nil {
			return fmt.Errorf("fri: canonicalLayout: batch %d size %d ext row %d: %w",
				batchIdx, sizeLog2, rowIdx, err)
		}
	}
	return nil
}

func validateColumnShifts(shifts []int, size int) error {
	if len(shifts) == 0 {
		return fmt.Errorf("empty shift list")
	}
	seen := make(map[int]struct{}, len(shifts))
	for _, shift := range shifts {
		if shift < 0 || shift >= size {
			return fmt.Errorf("shift %d outside [0,%d)", shift, size)
		}
		if _, ok := seen[shift]; ok {
			return fmt.Errorf("duplicate shift %d", shift)
		}
		seen[shift] = struct{}{}
	}
	return nil
}

func cloneInts(values []int) []int {
	cloned := make([]int, len(values))
	copy(cloned, values)
	return cloned
}

// =============================================================================
// Level reconstruction
// =============================================================================

type quotientClaim struct {
	Point field.Ext
	Value field.Ext
}

// claimRotation is the prover-only E2 data for one claim point ζ·ω_n^s: its
// inverse column is Scale · rotate(level's DenomBaseInv, Rot), with
// Rot = (r·s) mod N (r = inverse rate, N = codeword-domain size) and
// Scale = ω_N^{−(r·s)}.
type claimRotation struct {
	Rot   int
	Scale field.Element
}

// quotientColumn is prover-only (built in reconstructLevels, consumed by
// Level.EvalsAt). Rotations runs parallel to Claims and lives here — rather than
// on quotientClaim — so the verifier's claim type (which also instantiates
// quotientClaim, via claimsForEntry) stays free of prover-only state.
// quotientColumn holds one opened column's codeword over the domain. To avoid
// allocating (and, for base columns, widening) a fresh 4N-length []E6 per
// column in reconstructLevels — the dominant cost of Open — the codeword is
// aliased directly from the committed table: ext columns keep their []field.Ext
// in EvalsExt, base columns keep their []field.Element in EvalsBase. Exactly one
// is non-nil; isBase reports which. Level.EvalsAt lifts base elements to E6 on
// the stack as it reads them.
type quotientColumn struct {
	EvalsExt  []field.Ext     // set for ext columns; nil for base
	EvalsBase []field.Element // set for base columns; nil for ext
	// Device is set, and EvalsExt / EvalsBase may both be nil, when the
	// codeword is in a commit backend's memory (see [DeviceCodewords]).
	Device    *DeviceColumn
	Claims    []quotientClaim
	Rotations []claimRotation
}

// isBase reports whether this column's codeword is stored as base elements.
func (c *quotientColumn) isBase() bool {
	if c.Device != nil {
		return !c.Device.IsExt
	}
	return c.EvalsBase != nil
}

// codewordLen returns the number of evaluations in the column's codeword,
// regardless of whether it is stored as base or ext.
func (c *quotientColumn) codewordLen() int {
	if c.Device != nil {
		return c.Device.Len
	}
	if c.EvalsBase != nil {
		return len(c.EvalsBase)
	}
	return len(c.EvalsExt)
}

func reconstructDomainSize(domain domainLight) (int, error) {
	if domain.cardinality == 0 || domain.cardinality&(domain.cardinality-1) != 0 {
		return 0, fmt.Errorf("fri: reconstructLevels: domain cardinality %d is not a positive power of two",
			domain.cardinality)
	}
	return int(domain.cardinality), nil
}

func checkColumnClaimPoints(columnIdx int, claims []quotientClaim) error {
	seen := make(map[field.Ext]struct{}, len(claims))
	for claimIdx, claim := range claims {
		if _, ok := seen[claim.Point]; ok {
			return fmt.Errorf("fri: reconstructLevels: column %d has duplicate claim point at claim %d",
				columnIdx, claimIdx)
		}
		seen[claim.Point] = struct{}{}
	}
	return nil
}

// denominatorInverses is the pre-E2 dense builder: 1/(x − z) for every (domain
// position x, claim point z). Retained as the reference implementation the E2
// rotation identity is validated against in fri_e2_test.go.
func denominatorInverses(domainPoints, claimPoints []field.Ext) ([]field.Ext, error) {
	if len(claimPoints) == 0 {
		return nil, nil
	}

	denominators := make([]field.Ext, len(domainPoints)*len(claimPoints))
	for pos, x := range domainPoints {
		for pointIdx, point := range claimPoints {
			denominator := &denominators[pos*len(claimPoints)+pointIdx]
			denominator.Sub(&x, &point)
			if denominator.IsZero() {
				return nil, fmt.Errorf("fri: reconstructLevels: claim point %d lands on domain position %d",
					pointIdx, pos)
			}
		}
	}
	return field.BatchInvertExt(denominators), nil
}

// newLevelDenoms returns the denominators 1/(ω^e − ζ), e < n, of a level, to
// be built on first use (see [Level.denomBaseInv]). ω generates the n-th
// roots of unity, so a denominator is zero exactly when ζ is a base element
// with ζ^n = 1: that soundness violation is reported here, as
// [denomBaseInverses] reports it.
func newLevelDenoms(generator field.Element, n int, zeta field.Ext) (*levelDenoms, error) {
	if isBaseExt(zeta) {
		var p field.Element
		p.ExpInt64(zeta.B0.A0, int64(n))
		if p.IsOne() {
			if _, err := denomBaseInverses(generator, n, zeta); err != nil {
				return nil, err
			}
		}
	}
	return &levelDenoms{gen: generator, n: n, zeta: zeta}, nil
}

func isBaseExt(v field.Ext) bool {
	return v.B0.A1.IsZero() && v.B1.A0.IsZero() && v.B1.A1.IsZero() && v.B2.A0.IsZero() && v.B2.A1.IsZero()
}

// denomBaseInverses returns the length-N vector 1/(ω^e − ζ) in natural order
// (index e = exponent), where ω = generator is the codeword-domain generator.
// This single vector backs every claim point of the level via the rotation
// identity in Level.EvalsAt, replacing a dense N×P denominator table (P =
// distinct claim points) with one N-element batch inversion. A zero denominator
// means ζ (hence every ζ·ω_n^s claim point) lands on the domain, which is a
// soundness violation.
func denomBaseInverses(generator field.Element, n int, zeta field.Ext) ([]field.Ext, error) {
	// Positions are independent: each chunk starts from its own power of the
	// generator and batch-inverts its own denominators in place, with one
	// field inversion per chunk.
	const chunk = 1 << 12
	inv := make([]field.Ext, n)
	bad := make([]int, (n+chunk-1)/chunk)
	parallel.Execute(len(bad), func(first, last int) {
		scratch := field.ExtPool.Get(min(chunk, n))
		defer field.ExtPool.Put(scratch)
		for c := first; c < last; c++ {
			lo, hi := c*chunk, min((c+1)*chunk, n)
			denoms := inv[lo:hi]
			bad[c] = -1
			var pow field.Element
			pow.ExpInt64(generator, int64(lo))
			for e := range denoms {
				x := field.Lift(pow)
				denoms[e].Sub(&x, &zeta)
				if denoms[e].IsZero() && bad[c] < 0 {
					bad[c] = lo + e
				}
				pow.Mul(&pow, &generator)
			}
			if bad[c] < 0 {
				field.BatchInvertExtScratch(denoms, denoms, scratch)
			}
		}
	})
	for _, e := range bad {
		if e >= 0 {
			return nil, fmt.Errorf("fri: reconstructLevels: claim point lands on domain position %d", e)
		}
	}
	return inv, nil
}

// =============================================================================
// OpeningProof
// =============================================================================

// OpeningProof bundles everything PCS verification needs to check the claimed
// evaluations against the committed batches and the underlying FRI proof.
type OpeningProof struct {
	// InputQueries[k] contains one row-carrying opening per input tree for query k.
	InputQueries []InputQuery
	// InputCaps contains one authenticated cap per input tree (one per opened
	// batch), in the same canonical order as the tree openings inside
	// InputQueries.
	InputCaps []InputCap

	// FRIProof is checked through PCS verification, which reconstructs virtual
	// level values from ClaimedValues and InputQueries.
	FRIProof Proof
}

// InputCap is the input-tree cap plus complete encoded tables whose auxiliary
// leaves lie above the cap. Tables are ordered by SizeLog2 and are authenticated
// by hashing adjacent rows into the cap reconstruction.
type InputCap struct {
	Nodes  []field.Octuplet
	Tables []InputCapTable
}

// InputCapTable is one fully revealed encoded table above an input cap.
type InputCapTable struct {
	SizeLog2 uint8
	Rows     []RowOpening
}

// InputQuery holds the PCS input-tree openings for one FRI query.
type InputQuery []InputTreeOpening

// InputTreeOpening is a Merkle branch whose path leaves are opened as row
// preimages.
type InputTreeOpening struct {
	Siblings []field.Octuplet
	// Leaves is indexed by tree level, from the root down to the bottom. Slots
	// below the authenticated cap are required to be nil; the bottom slot is
	// always populated because its pair supplies the queried value and sibling.
	Leaves []*RowPair
}

type inputQuerySource struct {
	opening           InputQuery
	caps              []InputCap
	frontiers         [][]field.Octuplet
	capInfos          []inputCapInfo
	shapes            []Shape
	inputIndexByBatch []int
	params            Params
	queryPosition     int
}

func (source inputQuerySource) pairAtLevel(batchIdx, levelSize int) (*RowPair, error) {
	branchIdx := source.inputIndexByBatch[batchIdx]
	if branchIdx < 0 || branchIdx >= len(source.opening) || branchIdx >= len(source.caps) {
		return nil, fmt.Errorf("batch %d has no input tree opening", batchIdx)
	}
	branch := source.opening[branchIdx]
	info := source.capInfos[branchIdx]
	height := info.height
	capDepth := info.depth
	rateLog := info.rateLog
	levelLog := bits.TrailingZeros(uint(levelSize))
	sizeLog2 := levelLog - rateLog
	auxDepth, isAux := inputAuxDepth(rateLog, sizeLog2, height-rateLog)
	if isAux && auxDepth < capDepth {
		for _, table := range source.caps[branchIdx].Tables {
			if int(table.SizeLog2) != sizeLog2 {
				continue
			}
			numLeaves := 1 << height
			codewordSize := 1 << source.params.LogCodewordSize
			if levelSize > numLeaves || codewordSize%numLeaves != 0 || numLeaves%levelSize != 0 {
				return nil, fmt.Errorf("level size %d is incompatible with input tree", levelSize)
			}
			leafIndex := source.queryPosition / (codewordSize / numLeaves)
			base := leafIndex / (numLeaves / levelSize)
			if base < 0 || base >= len(table.Rows) || base^1 >= len(table.Rows) {
				return nil, fmt.Errorf("revealed table row %d is out of bounds", base)
			}
			pair := RowPair{table.Rows[base], table.Rows[base^1]}
			return &pair, nil
		}
		return nil, fmt.Errorf("revealed table for size %d is absent", sizeLog2)
	}
	return branch.pairAtLevel(levelSize)
}

func (source inputQuerySource) authenticate() error {
	if len(source.opening) != len(source.frontiers) || len(source.opening) != len(source.capInfos) {
		return fmt.Errorf("input query has %d tree openings, want %d", len(source.opening), len(source.frontiers))
	}
	for i, branch := range source.opening {
		info := source.capInfos[i]
		if len(branch.Leaves) != info.height {
			return fmt.Errorf("input tree %d: has %d row levels, want %d", i, len(branch.Leaves), info.height)
		}
		if branch.Leaves[info.height-1] == nil {
			return fmt.Errorf("input tree %d: missing bottom level", i)
		}
		for level, pair := range branch.Leaves {
			if level < info.depth {
				if pair != nil {
					return fmt.Errorf("input tree %d: query supplied a revealed row pair at level %d", i, level)
				}
				continue
			}
			if (pair != nil) != info.queryRows[level] {
				return fmt.Errorf("input tree %d: unexpected row pair at level %d", i, level)
			}
		}
		codewordSize := 1 << source.params.LogCodewordSize
		if 1<<info.height > codewordSize || codewordSize%(1<<info.height) != 0 {
			return fmt.Errorf("input tree %d: tree size %d incompatible with domain size %d", i, 1<<info.height, codewordSize)
		}
		leafIndex := source.queryPosition / (codewordSize / (1 << info.height))
		err := branch.AuthenticateToCap(source.params.MerkleHash, leafIndex, source.frontiers[i], info.levelGroups)
		if err != nil {
			return fmt.Errorf("input tree %d: %w", i, err)
		}
	}
	return nil
}

// RowPair holds one level's conjugate row pair (see MultiSizeTable.Merkleize):
type RowPair [2]RowOpening

// splitRowOpening cuts a row of a size into one row per group of that size.
func splitRowOpening(row RowOpening, groups []GroupShape) []RowOpening {
	res := make([]RowOpening, len(groups))
	var base, ext int
	for i, g := range groups {
		res[i] = RowOpening{Base: row.Base[base : base+g.BaseWidth], Ext: row.Ext[ext : ext+g.ExtWidth]}
		base += g.BaseWidth
		ext += g.ExtWidth
	}
	return res
}

// hashAuxPairGroups digests a level's conjugate pair one group at a time, in
// group order: these are the digests injected into that level's node. A nil
// groups is the single group of every row. Both rows must have the groups'
// widths; the pair comes from the proof, so a mismatch is an error.
func hashAuxPairGroups(hash MerkleHash, pair RowPair, groups []GroupShape, selfIsEven bool) ([]field.Octuplet, error) {
	groups = sizeGroups(len(pair[0].Base), len(pair[0].Ext), groups)
	var baseWidth, extWidth int
	for _, g := range groups {
		baseWidth += g.BaseWidth
		extWidth += g.ExtWidth
	}
	for i, row := range pair {
		if len(row.Base) != baseWidth || len(row.Ext) != extWidth {
			return nil, fmt.Errorf("row %d of the pair has widths (%d, %d), want (%d, %d)",
				i, len(row.Base), len(row.Ext), baseWidth, extWidth)
		}
	}
	self := splitRowOpening(pair[0], groups)
	sibling := splitRowOpening(pair[1], groups)
	res := make([]field.Octuplet, len(groups))
	for i := range groups {
		res[i] = hashAuxPair(hash, RowPair{self[i], sibling[i]}, selfIsEven)
	}
	return res, nil
}

// RowOpening is one MultiSizeTable.Merkleize row preimage.
type RowOpening struct {
	Base []field.Element
	Ext  []field.Ext
}

// BatchClaimedValues is one Batch's per-size claimed evaluations,
// indexed parallel to the matching BatchShifts.
type BatchClaimedValues []SizedClaimedValues

// SizedClaimedValues holds claimed evaluations for one SizedTable.
// Base[k][m] == row_k(zeta * omega_N^shifts.Base[k][m]) where N =
// 2^sizeLog2. Same for Ext[k][m].
type SizedClaimedValues struct {
	Base [][]field.Ext
	Ext  [][]field.Ext
}

// =============================================================================
// Prover API
// =============================================================================

// Challenges bundles the Fiat-Shamir values supplied by the caller. There is
// no separate DEEP-batching challenge (see the package doc's step 3).
type Challenges struct {
	FoldAlphas     []field.Ext // length == Params.numRounds
	QueryPositions []int       // length == Params.NumQueries
}

// Commit encodes and Merkle-commits witness using this PCS's encoder schedule.
// It is a convenience wrapper around the package-level Commit. It does not
// register an opening; pass the returned state to AddOpening when this
// commitment should contribute to the next opening proof.
func (pcs *PCS) Commit(witness MultiSizeTable) CommitterState {
	return CommitWithHash(pcs.Params.MerkleHash, pcs.Encoders, witness)
}

// AddOpening registers one committed batch to be opened at zeta with the given
// shift schedule and claimed evaluations. It records the commitment, layout,
// and claims as pending input to the virtual DEEP quotient later built by
// NewProverState.
//
// The PCS no longer computes the claimed evaluations: the caller (the outer
// protocol) evaluates every opened (size, row, shift) at zeta * omega^shift,
// absorbs the claims into its transcript before deriving alpha_DEEP, and passes
// them here. zeta is shared across every opening of a single proof; the first
// AddOpening fixes it and later calls must supply the same value.
//
// The plaintext witness is no longer needed: the column layout is derived from
// the committed encoded table, which carries the same per-size row widths.
func (pcs *PCS) AddOpening(
	committed CommitterState,
	zeta field.Ext,
	shifts BatchShifts,
	claimed BatchClaimedValues,
) error {
	if len(pcs.openings) > 0 && !pcs.zeta.Equal(&zeta) {
		return fmt.Errorf("fri: AddOpening: zeta mismatch")
	}
	if committed.Tree == nil {
		return fmt.Errorf("fri: AddOpening: commitment has nil tree")
	}
	if committed.Tree.hash != pcs.Params.MerkleHash {
		return fmt.Errorf("fri: AddOpening: commitment built with Merkle hash %v, PCS uses %v",
			committed.Tree.hash, pcs.Params.MerkleHash)
	}
	// Validate the opening on its own; the alpha_DEEP powers are assigned over
	// all the openings at once (see openingsLayout).
	shape := committed.EncodedTable.Shape()
	if _, err := canonicalLayout([]Shape{shape}, []BatchShifts{shifts}); err != nil {
		return err
	}
	if err := validateBatchClaimShape(claimed, shifts, zeta); err != nil {
		return fmt.Errorf("fri: AddOpening: %w", err)
	}

	pcs.zeta = zeta
	pcs.openings = append(pcs.openings, pcsOpening{
		committed: committed,
		shifts:    shifts,
		claimed:   claimed,
	})
	return nil
}

// validateBatchClaimShape checks that a caller-supplied BatchClaimedValues
// aligns exactly with the shift schedule it is meant to answer: one claimed
// value per (size, row, shift). It guards against empty or misshapen claims
// slipping through to NewProverState, where the mismatch would otherwise
// surface as an opaque reconstruction error.
func validateBatchClaimShape(claimed BatchClaimedValues, shifts BatchShifts, zeta field.Ext) error {
	if len(claimed) != len(shifts) {
		return fmt.Errorf("got %d claimed sizes, want %d", len(claimed), len(shifts))
	}
	for sizeLog2, sizedShifts := range shifts {
		sizedClaimed := claimed[sizeLog2]
		if len(sizedClaimed.Base) != len(sizedShifts.Base) {
			return fmt.Errorf("size %d has %d base claim rows, want %d",
				sizeLog2, len(sizedClaimed.Base), len(sizedShifts.Base))
		}
		if len(sizedClaimed.Ext) != len(sizedShifts.Ext) {
			return fmt.Errorf("size %d has %d ext claim rows, want %d",
				sizeLog2, len(sizedClaimed.Ext), len(sizedShifts.Ext))
		}
		for rowIdx, rowShifts := range sizedShifts.Base {
			if zeta.IsZero() && len(rowShifts) > 1 {
				return fmt.Errorf("size %d base row %d has %d shifts with zero zeta", sizeLog2, rowIdx, len(rowShifts))
			}
			if len(sizedClaimed.Base[rowIdx]) != len(rowShifts) {
				return fmt.Errorf("size %d base row %d has %d claims, want %d",
					sizeLog2, rowIdx, len(sizedClaimed.Base[rowIdx]), len(rowShifts))
			}
		}
		for rowIdx, rowShifts := range sizedShifts.Ext {
			if zeta.IsZero() && len(rowShifts) > 1 {
				return fmt.Errorf("size %d ext row %d has %d shifts with zero zeta", sizeLog2, rowIdx, len(rowShifts))
			}
			if len(sizedClaimed.Ext[rowIdx]) != len(rowShifts) {
				return fmt.Errorf("size %d ext row %d has %d claims, want %d",
					sizeLog2, rowIdx, len(sizedClaimed.Ext[rowIdx]), len(rowShifts))
			}
		}
	}
	return nil
}

// NewProverState gathers the virtual DEEP quotient levels' per-column data and
// returns the existing FRI prover state. It does not fold or open: each
// level's batched evaluations are computed later, at fold time (see
// Level.EvalsAt), once that level's own alphaDeep is known.
//
// Unless FixedDomain is set, the FRI schedule is restricted to the largest
// size actually opened, so the fold count follows the witness rather than the
// (possibly larger, static) Params: a size-2^k top level folds k times
// regardless of Params.LogPlainTextSize >= k.
func (pcs *PCS) NewProverState() (*ProverState, error) {
	if len(pcs.openings) == 0 {
		return nil, fmt.Errorf("fri: NewProverState: AddOpening must be called first")
	}

	pcs, err := pcs.restrictToOpenings()
	if err != nil {
		return nil, err
	}
	openingsLayout, err := pcs.openingsLayout()
	if err != nil {
		return nil, err
	}
	if err := pcs.checkFoldedSchedule(openingsLayout); err != nil {
		return nil, fmt.Errorf("fri: NewProverState: %w", err)
	}

	levels, err := pcs.reconstructLevels()
	if err != nil {
		return nil, err
	}

	state, err := NewProverState(pcs.Params, levels)
	if err != nil {
		return nil, err
	}
	return state, nil
}

// maxSizeLog2 returns the largest size (log2) present in a canonical
// layout, i.e. the top of the FRI schedule the verifier needs.
func (l layout) maxSizeLog2() uint8 {
	maxIdx := uint8(0)
	for _, bundle := range l {
		if bundle.SizeLog2 > maxIdx {
			maxIdx = bundle.SizeLog2
		}
	}
	return maxIdx
}

// checkFoldedSchedule rejects a schedule without any fold (D = 1: Params
// itself folds nothing, see restrictTo) over more than one column. With no fold
// there is no fold challenge, so alphaDeep is zero and only the column of
// power 0 would enter the DEEP combination: the claims of the others would go
// unchecked.
func (pcs *PCS) checkFoldedSchedule(l layout) error {
	if pcs.Params.numRounds() > 0 {
		return nil
	}
	columns := 0
	for _, bundle := range l {
		columns += len(bundle.Entries)
	}
	if columns > 1 {
		return fmt.Errorf("fri: %d columns opened with no FRI fold (largest size 2^%d, final polynomial 2^%d): "+
			"only one can be checked", columns, pcs.Params.LogPlainTextSize, pcs.Params.logFinalPolySize)
	}
	return nil
}

// openingsLayout returns the canonical layout of all the pending openings, the
// openings being the batches in registration order: the same layout Verify
// builds from the declared shapes and shifts, so the prover and the verifier
// share its alpha_DEEP powers (deepEntry.AlphaPower, sizeBundle.RunningPower).
func (pcs *PCS) openingsLayout() (layout, error) {
	shapes := make([]Shape, len(pcs.openings))
	shifts := make([]BatchShifts, len(pcs.openings))
	for b, opening := range pcs.openings {
		shapes[b] = opening.committed.EncodedTable.Shape()
		shifts[b] = opening.shifts
	}
	return canonicalLayout(shapes, shifts)
}

// maxOpeningSizeLog2 returns the largest size (log2) opened across all pending
// openings, i.e. the top of the FRI schedule this proof actually needs.
func (pcs *PCS) maxOpeningSizeLog2() (uint8, error) {
	l, err := pcs.openingsLayout()
	if err != nil {
		return 0, err
	}
	return l.maxSizeLog2(), nil
}

// restrictToOpenings returns a view of this PCS whose Params are restricted to
// the largest opened size, sharing the (immutable) encoders and pending
// openings. Prover-side entry points use it so the fold count tracks the witness.
func (pcs *PCS) restrictToOpenings() (*PCS, error) {
	maxSizeLog2, err := pcs.maxOpeningSizeLog2()
	if err != nil {
		return nil, err
	}
	return pcs.restrictTo(maxSizeLog2)
}

// restrictTo returns a view of this PCS with Params restricted to top size
// 2^topSizeLog2, sharing the encoders, openings, and zeta. With FixedDomain,
// it returns the PCS itself, after checking that 2^topSizeLog2 fits its
// domain.
//
// The schedule keeps at least one fold when Params has one: a top size at or
// below the final polynomial's is raised to 2^MinFoldedSizeLog2, so that round
// 0 folds the zero codeword and the levels join at the boundary round with a
// nonzero alphaDeep. Without any fold, alphaDeep would be zero and only one
// column could be checked (see checkFoldedSchedule).
func (pcs *PCS) restrictTo(topSizeLog2 uint8) (*PCS, error) {
	if pcs.FixedDomain {
		if topSizeLog2 > pcs.Params.LogPlainTextSize {
			return nil, fmt.Errorf("fri: size 2^%d exceeds the fixed FRI domain's plaintext size 2^%d",
				topSizeLog2, pcs.Params.LogPlainTextSize)
		}
		return pcs, nil
	}
	if minFolded := pcs.Params.MinFoldedSizeLog2(); topSizeLog2 < minFolded && minFolded <= pcs.Params.LogPlainTextSize {
		topSizeLog2 = minFolded
	}
	restrictedParams, err := pcs.Params.restrictTo(topSizeLog2)
	if err != nil {
		return nil, err
	}
	return &PCS{
		Params:   restrictedParams,
		Encoders: pcs.Encoders,
		openings: pcs.openings,
		zeta:     pcs.zeta,
	}, nil
}

func (pcs *PCS) shiftedPoint(sizeLog2 uint8, shift int, zeta field.Ext) (field.Ext, error) {
	if int(sizeLog2) >= len(pcs.Encoders) {
		return field.Ext{}, fmt.Errorf("size %d has no encoder", sizeLog2)
	}
	encoder := pcs.Encoders[sizeLog2]
	if encoder == nil {
		return field.Ext{}, fmt.Errorf("encoder %d is nil", sizeLog2)
	}
	size := encoder.PlainTextSize
	if size <= 0 {
		return field.Ext{}, fmt.Errorf("encoder %d has invalid plaintext size %d", sizeLog2, size)
	}

	if shift < 0 || shift >= size {
		return field.Ext{}, fmt.Errorf("shift %d outside [0,%d)", shift, size)
	}

	var rotation field.Element
	rotation.Exp(encoder.smallDomain.Generator, big.NewInt(int64(shift)))

	var point field.Ext
	point.MulByElement(&zeta, &rotation)
	return point, nil
}

// reconstructLevels gathers, for each distinct committed size, the per-column
// DEEP-quotient data (columns and every distinct denominator inverse 1/(x-z),
// precomputed via one Montgomery batch inversion) that batches into
//
//	F(X) = Σ_i alpha_DEEP^{p(i)} · Σ_j (f_i(X) - y_ij)/(X - z_ij)
//
// over input.Domain's bit-reversed evaluation order, p(i) being column i's
// power (see deepPowers). alpha_DEEP is not known
// yet (it is the square of this level's own introduction round's fold
// challenge), so the batched evaluations themselves are computed later, by
// Level.EvalsAt.
func (pcs *PCS) reconstructLevels() ([]Level, error) {
	logD := pcs.Params.LogPlainTextSize
	// The domain schedule drives which sizes can host a level: domainsLight
	// (length numRounds()+1, further sliced for a restricted PCS) holds exactly
	// the sizes 2^logD down to 2^logFinalPolySize. Iterating it directly makes
	// it structurally impossible to reach a size below the final-poly floor
	// (which could never host a FRI level anyway).
	// The canonical layout of all the openings carries every column's
	// alpha_DEEP power, as in Verify.
	openingsLayout, err := pcs.openingsLayout()
	if err != nil {
		return nil, err
	}

	levels := make([]Level, 0, len(pcs.Params.domainsLight))
	for di := range pcs.Params.domainsLight {
		sizeLog2 := int(logD) - di
		domain := pcs.Params.domainsLight[di]
		size, err := reconstructDomainSize(domain)
		if err != nil {
			return nil, err
		}
		// r is the inverse rate: the codeword domain (size N) is the r-fold
		// blowup of the size-2^sizeLog2 plaintext domain, so ω_n = ω_N^r.
		r := size >> sizeLog2

		var powers []int
		var trees []*Tree
		var runningPower int
		type levelEntry struct {
			opening pcsOpening
			entry   deepEntry
		}
		var entries []levelEntry
		for _, bundle := range openingsLayout {
			if bundle.SizeLog2 != uint8(sizeLog2) {
				continue
			}
			runningPower = bundle.RunningPower
			lastBatch := -1
			for _, entry := range bundle.Entries {
				opening := pcs.openings[entry.BatchIdx]
				if entry.BatchIdx != lastBatch {
					trees = append(trees, opening.committed.Tree)
					lastBatch = entry.BatchIdx
				}
				entries = append(entries, levelEntry{opening, entry})
				powers = append(powers, entry.AlphaPower)
			}
		}
		// The columns of a level are independent: they are set up
		// concurrently, in their level order.
		columns := make([]quotientColumn, len(entries))
		errs := make([]error, len(entries))
		parallel.Execute(len(entries), func(start, end int) {
			for c := start; c < end; c++ {
				opening, entry := entries[c].opening, entries[c].entry
				column, err := encodedColumnEvals(opening.committed, entry)
				if err != nil {
					errs[c] = err
					continue
				}
				column.Claims, err = pcs.openingClaimsForEntry(opening, entry)
				if err != nil {
					errs[c] = err
					continue
				}
				// Precompute the E2 rotation offset and base-field prefactor
				// of each claim point for Level.EvalsAt, parallel to claims
				// (entry.Shifts is aligned with claims).
				rotations := make([]claimRotation, len(entry.Shifts))
				for i, shift := range entry.Shifts {
					rot := (r * shift) & (size - 1)
					rotations[i].Rot = rot
					// Scale = ω_N^{-rot} = ω_N^{(N-rot) mod N}.
					expo := (size - rot) & (size - 1)
					rotations[i].Scale.Exp(domain.generator, big.NewInt(int64(expo)))
				}
				column.Rotations = rotations
				columns[c] = column
			}
		})
		for _, err := range errs {
			if err != nil {
				return nil, err
			}
		}
		if len(columns) == 0 {
			continue
		}

		for columnIdx, column := range columns {
			if column.codewordLen() != size {
				return nil, fmt.Errorf("fri: reconstructLevels: column %d has %d evals, want %d",
					columnIdx, column.codewordLen(), size)
			}
			if err = checkColumnClaimPoints(columnIdx, column.Claims); err != nil {
				return nil, err
			}
		}

		denoms, err := newLevelDenoms(domain.generator, size, pcs.zeta)
		if err != nil {
			return nil, err
		}

		levels = append(levels, Level{
			Trees:        trees,
			Columns:      columns,
			Powers:       powers,
			RunningPower: runningPower,
			denoms:       denoms,
		})
	}
	return levels, nil
}

func (pcs *PCS) roundForSize(sizeLog2 uint8) (uint8, error) {
	logD := pcs.Params.LogPlainTextSize
	if sizeLog2 > logD {
		return 0, fmt.Errorf("fri: reconstructLevels: size %d is outside params schedule", sizeLog2)
	}
	return logD - sizeLog2, nil
}

// encodedColumnEvals aliases the entry's codeword from the committed table into
// a quotientColumn (populating exactly one of EvalsExt / EvalsBase). The
// committed table is not mutated until [CommitterState.Release] returns it to
// the pools, after the opening, and both consumers of these slices --
// Level.EvalsAt during folding and the query phase -- only read them during
// the opening, so aliasing rather than copying is safe. This avoids allocating a
// fresh 4N-length []E6 per column (and, for base columns, widening every
// element to E6) — the dominant cost of reconstructLevels. EvalsAt lifts base
// elements to E6 on the stack as it reads them.
func encodedColumnEvals(committed CommitterState, entry deepEntry) (quotientColumn, error) {
	table := committed.EncodedTable
	if int(entry.SizeLog2) >= len(table) {
		return quotientColumn{}, fmt.Errorf("fri: reconstructLevels: missing encoded size %d", entry.SizeLog2)
	}
	sized := table[entry.SizeLog2]
	var dev *DeviceColumn
	if committed.Device != nil {
		dev = &DeviceColumn{Codewords: committed.Device, SizeLog2: int(entry.SizeLog2), IsExt: entry.IsExt,
			Index: entry.RowIdx, Len: committed.Device.CodewordLen(int(entry.SizeLog2))}
	}
	if entry.IsExt {
		if entry.RowIdx >= len(sized.Ext) {
			return quotientColumn{}, fmt.Errorf("fri: reconstructLevels: size %d missing ext row %d",
				entry.SizeLog2, entry.RowIdx)
		}
		return quotientColumn{EvalsExt: sized.Ext[entry.RowIdx], Device: dev}, nil
	}

	if entry.RowIdx >= len(sized.Base) {
		return quotientColumn{}, fmt.Errorf("fri: reconstructLevels: size %d missing base row %d",
			entry.SizeLog2, entry.RowIdx)
	}
	return quotientColumn{EvalsBase: sized.Base[entry.RowIdx], Device: dev}, nil
}

func (pcs *PCS) claimsForEntry(
	claimed []BatchClaimedValues,
	entry deepEntry,
	zeta field.Ext,
) ([]quotientClaim, error) {
	if entry.BatchIdx >= len(claimed) {
		return nil, fmt.Errorf("fri: reconstructLevels: missing claims for batch %d", entry.BatchIdx)
	}
	return pcs.claimsForBatchEntry(claimed[entry.BatchIdx], entry, zeta)
}

func (pcs *PCS) openingClaimsForEntry(opening pcsOpening, entry deepEntry) ([]quotientClaim, error) {
	return pcs.claimsForBatchEntry(opening.claimed, entry, pcs.zeta)
}

func (pcs *PCS) claimsForBatchEntry(
	claimed BatchClaimedValues,
	entry deepEntry,
	zeta field.Ext,
) ([]quotientClaim, error) {
	if int(entry.SizeLog2) >= len(claimed) {
		return nil, fmt.Errorf("fri: reconstructLevels: missing claims for size %d", entry.SizeLog2)
	}
	var values []field.Ext
	sized := claimed[entry.SizeLog2]
	if entry.IsExt {
		if entry.RowIdx >= len(sized.Ext) {
			return nil, fmt.Errorf("fri: reconstructLevels: size %d missing ext claims row %d",
				entry.SizeLog2, entry.RowIdx)
		}
		values = sized.Ext[entry.RowIdx]
	} else {
		if entry.RowIdx >= len(sized.Base) {
			return nil, fmt.Errorf("fri: reconstructLevels: size %d missing base claims row %d",
				entry.SizeLog2, entry.RowIdx)
		}
		values = sized.Base[entry.RowIdx]
	}

	if len(values) != len(entry.Shifts) {
		return nil, fmt.Errorf("fri: reconstructLevels: size %d row %d has %d claims, want %d",
			entry.SizeLog2, entry.RowIdx, len(values), len(entry.Shifts))
	}

	claims := make([]quotientClaim, len(entry.Shifts))
	for i, shift := range entry.Shifts {
		point, err := pcs.shiftedPoint(entry.SizeLog2, shift, zeta)
		if err != nil {
			return nil, err
		}
		claims[i] = quotientClaim{Point: point, Value: values[i]}
	}
	return claims, nil
}

// Open runs the PCS query phase for the already-folded FRI state.
func (pcs *PCS) Open(state *ProverState, queryPositions []int) OpeningProof {
	restricted, err := pcs.restrictToOpenings()
	if err != nil {
		panic(err)
	}
	inputs, err := restricted.inputOpeningCommitments()
	if err != nil {
		panic(err)
	}
	// The queries open the restricted inputs: their rows follow its domain.
	for i := range inputs {
		inputs[i].prefetchRows(int(restricted.Params.LogCodewordSize), queryPositions)
	}
	return OpeningProof{
		InputQueries: restricted.openInputQueries(inputs, queryPositions),
		InputCaps:    restricted.openInputCaps(inputs),
		FRIProof:     state.Open(queryPositions),
	}
}

func (pcs *PCS) openInputQueries(inputs []CommitterState, queryPositions []int) []InputQuery {
	// Queries only read the committed trees and tables, so they are opened
	// concurrently.
	// A tree held in device memory reads the nodes of every branch at once.
	for _, committed := range inputs {
		depth := pcs.Params.merkleCapDepth(committed.Tree.NumLevel() - 1)
		idx := make([]int, len(queryPositions))
		for k, q := range queryPositions {
			idx[k] = inputBranchLeaf(pcs.Params, committed, q)
		}
		committed.Tree.PrefetchBranches(idx, depth)
	}
	res := make([]InputQuery, len(queryPositions))
	parallel.Execute(len(queryPositions), func(start, end int) {
		for queryIdx := start; queryIdx < end; queryIdx++ {
			res[queryIdx] = make(InputQuery, len(inputs))
			for inputIdx, committed := range inputs {
				height := committed.Tree.NumLevel() - 1
				depth := pcs.Params.merkleCapDepth(height)
				res[queryIdx][inputIdx] = openInputTreeOpeningToDepth(pcs.Params, committed, queryPositions[queryIdx], depth)
			}
		}
	})
	return res
}

func (pcs *PCS) openInputCaps(inputs []CommitterState) []InputCap {
	caps := make([]InputCap, len(inputs))
	parallel.ExecuteDynamic(len(inputs), func(i int) {
		committed := inputs[i]
		info, err := inputCapShapeInfo(pcs.Params, committed.EncodedTable.Shape())
		if err != nil {
			panic(err)
		}
		if info.treeHeight() != committed.Tree.NumLevel()-1 {
			panic("fri: openInputCaps: table shape and tree height differ")
		}
		if info.depth == 0 {
			return
		}
		frontierStart := (1 << info.depth) - 1
		frontierEnd := 2*frontierStart + 1
		caps[i].Nodes = committed.Tree.nodeRange(frontierStart, frontierEnd)
		caps[i].Tables = revealedInputTables(&committed, info)
	})
	return caps
}

func revealedInputTables(committed *CommitterState, info inputCapInfo) []InputCapTable {
	res := make([]InputCapTable, len(info.revealed))
	for i, sizeLog2 := range info.revealed {
		rows := make([]RowOpening, max(committed.codewordSize(sizeLog2), 0))
		for row := range rows {
			rows[row] = committed.row(sizeLog2, row)
		}
		res[i] = InputCapTable{
			SizeLog2: uint8(sizeLog2),
			Rows:     rows,
		}
	}
	return res
}

func (pcs *PCS) inputOpeningCommitments() ([]CommitterState, error) {
	openingsLayout, err := pcs.openingsLayout()
	if err != nil {
		return nil, err
	}
	// Sizes in decreasing order (canonicalLayout's order), batches in order
	// within a size: one input tree per batch, in order of first appearance.
	// Batches are never merged, even when their roots coincide.
	seen := make(map[int]bool)
	var inputs []CommitterState
	for _, bundle := range openingsLayout {
		for _, entry := range bundle.Entries {
			committed := pcs.openings[entry.BatchIdx].committed
			if !seen[entry.BatchIdx] {
				seen[entry.BatchIdx] = true
				inputs = append(inputs, committed)
			}
		}
	}
	return inputs, nil
}

func openInputTreeOpening(p Params, committed CommitterState, queryPosition int) InputTreeOpening {
	return openInputTreeOpeningToDepth(p, committed, queryPosition, 0)
}

// inputBranchLeaf is the leaf of committed's tree whose branch
// openInputTreeOpeningToDepth opens for queryPosition.
func inputBranchLeaf(p Params, committed CommitterState, queryPosition int) int {
	numLeaves := committed.Tree.NumLeaves()
	pair := committed.EncodedTable.grouped()
	if pair {
		numLeaves *= 2
	}
	codewordSize := 1 << p.LogCodewordSize
	if numLeaves > codewordSize || codewordSize%numLeaves != 0 {
		panic("fri: openInputTreeOpening: tree size incompatible with domain size")
	}
	leafIndex := queryPosition / (codewordSize / numLeaves)
	if pair {
		return leafIndex >> 1
	}
	return leafIndex
}

func openInputTreeOpeningToDepth(p Params, committed CommitterState, queryPosition, capDepth int) InputTreeOpening {
	tree := committed.Tree
	// numLeaves counts the rows of the largest size: the tree leaves, or twice
	// as many for a grouped table, where a leaf digests a row pair.
	pairLeaves := committed.EncodedTable.grouped()
	numLeaves := tree.NumLeaves()
	if pairLeaves {
		numLeaves *= 2
	}
	codewordSize := 1 << p.LogCodewordSize
	if numLeaves > codewordSize || codewordSize%numLeaves != 0 {
		panic("fri: openInputTreeOpening: tree size incompatible with domain size")
	}
	leafIndex := queryPosition / (codewordSize / numLeaves)
	var siblings []field.Octuplet
	if pairLeaves {
		// The leaf digests the bottom pair, which is sent below.
		siblings = tree.OpenBranchToDepth(leafIndex>>1, capDepth).Siblings
	} else {
		// The bottom level's own sibling digest is derived from its pair
		// (below) rather than transmitted.
		branch := tree.OpenBranchToDepth(leafIndex, capDepth)
		siblings = branch.Siblings[:len(branch.Siblings)-1]
	}
	input := InputTreeOpening{
		Siblings: siblings,
		// The last slot is otherwise always vacant (see Merkleize: nothing
		// shifts to the depth just above the bottom level), so it is
		// repurposed for the bottom level's own mandatory pair. With pair
		// leaves, that is exactly the level the bottom pair enters at.
		Leaves: make([]*RowPair, bits.TrailingZeros(uint(numLeaves))),
	}
	input.Leaves[len(input.Leaves)-1] = &RowPair{
		openEncodedRowAtSize(&committed, numLeaves, leafIndex),
		openEncodedRowAtSize(&committed, numLeaves, leafIndex^1),
	}
	rateLog := int(p.LogCodewordSize) - int(p.LogPlainTextSize)
	bottomSizeLog2 := len(committed.EncodedTable) - 1
	for sizeLog2 := range committed.EncodedTable {
		if committed.EncodedTable[sizeLog2].NumRows() == 0 {
			continue
		}
		auxDepth, isAux := inputAuxDepth(rateLog, sizeLog2, bottomSizeLog2)
		if !isAux {
			continue
		}
		levelSize := committed.codewordSize(sizeLog2)
		if levelSize > numLeaves || numLeaves%levelSize != 0 {
			panic("fri: openInputTreeOpening: level size incompatible with tree size")
		}
		levelLog := bits.TrailingZeros(uint(levelSize)) - 1 // one depth shallower than levelSize (see Merkleize)
		if levelLog != auxDepth || levelLog >= len(input.Leaves)-1 {
			panic("fri: openInputTreeOpening: level size absent from branch")
		}
		if levelLog < capDepth {
			continue
		}
		base := leafIndex / (numLeaves / levelSize)
		input.Leaves[levelLog] = &RowPair{
			committed.row(sizeLog2, base),
			committed.row(sizeLog2, base^1),
		}
	}
	return input
}

func openEncodedRowAtSize(committed *CommitterState, size, row int) RowOpening {
	for sizeLog2 := range committed.EncodedTable {
		if committed.codewordSize(sizeLog2) == size {
			return committed.row(sizeLog2, row)
		}
	}
	panic("fri: openEncodedRowAtSize: size absent from table")
}

func batchOrders(layout layout) [][]int {
	orders := make([][]int, len(layout))
	for i := range layout {
		prev := -1
		orders[i] = make([]int, 0, len(layout[i].Entries))
		for _, entry := range layout[i].Entries {
			if entry.BatchIdx == prev {
				continue
			}
			orders[i] = append(orders[i], entry.BatchIdx)
			prev = entry.BatchIdx
		}
	}
	return orders
}

func openEncodedRow(table SizedTable, row int) RowOpening {
	opening := RowOpening{
		Base: make([]field.Element, len(table.Base)),
		Ext:  make([]field.Ext, len(table.Ext)),
	}
	for i := range table.Base {
		opening.Base[i] = table.Base[i][row]
	}
	for i := range table.Ext {
		opening.Ext[i] = table.Ext[i][row]
	}
	return opening
}

func hashRowOpening(hash MerkleHash, row RowOpening) field.Octuplet {
	hasher := hash.newLeafHasher()
	absorbLeafHeader(hasher, len(row.Base), len(row.Ext))
	writeRowOpeningElements(hasher, row)
	return hasher.SumDigest()
}

// hashAuxPair must match Merkleize's even-before-odd hash order regardless of
// which one is Self, hence selfIsEven. The domain-separation header is written
// once per leaf (both rows share the same shape).
func hashAuxPair(hash MerkleHash, pair RowPair, selfIsEven bool) field.Octuplet {
	hasher := hash.newLeafHasher()
	absorbLeafHeader(hasher, len(pair[0].Base), len(pair[0].Ext))
	if selfIsEven {
		writeRowOpeningElements(hasher, pair[0])
		writeRowOpeningElements(hasher, pair[1])
	} else {
		writeRowOpeningElements(hasher, pair[1])
		writeRowOpeningElements(hasher, pair[0])
	}
	return hasher.SumDigest()
}

// writeRowOpeningElements mirrors [writeRowElements] on an opened row: base
// values first, then extension coordinates. See writeRowElements for why the
// declaration order of the columns needs no encoding.
func writeRowOpeningElements(hasher leafHasher, row RowOpening) {
	for _, base := range row.Base {
		hasher.WriteElement(base)
	}
	for _, ext := range row.Ext {
		hasher.WriteExt(ext)
	}
}

// AuthenticateToCap checks the bottom pair and the retained lower path
// against an already authenticated input-tree frontier. levelGroups[level]
// lists the groups of the pair opened at that level, each hashed and injected
// on its own; a missing or nil entry is the single group of every row. idx is
// the queried row of the largest size. When levelGroups lists groups for the
// bottom level (a grouped table, see [MultiSizeTable.Merkleize]), the bottom
// pair is digested group by group into its leaf, like the other pairs;
// otherwise each of its rows is a leaf.
func (branch InputTreeOpening) AuthenticateToCap(
	hash MerkleHash, idx int, frontier []field.Octuplet, levelGroups [][]GroupShape,
) error {
	if len(branch.Leaves) == 0 || branch.Leaves[len(branch.Leaves)-1] == nil {
		return fmt.Errorf("missing bottom level")
	}
	height := len(branch.Leaves)
	depth, err := capDepthFromFrontier(frontier)
	if err != nil {
		return err
	}
	if depth > height-1 {
		return fmt.Errorf("cap depth %d outside [0,%d)", depth, height)
	}
	if len(branch.Siblings) != height-1-depth {
		return fmt.Errorf("branch has %d siblings, want %d", len(branch.Siblings), height-1-depth)
	}
	if idx < 0 || idx >= len(frontier)<<(height-depth) {
		return fmt.Errorf("opening index outside capped tree")
	}

	bottom := branch.Leaves[height-1]
	var (
		ancestor field.Octuplet
		currPos  int
	)
	var bottomGroups []GroupShape
	if height-1 < len(levelGroups) {
		bottomGroups = levelGroups[height-1]
	}
	if bottomGroups != nil {
		digests, err := hashAuxPairGroups(hash, *bottom, bottomGroups, idx&1 == 0)
		if err != nil {
			return fmt.Errorf("bottom level: %w", err)
		}
		ancestor, currPos = chainDigests(hash, digests), idx>>1
	} else {
		left, right := hashRowOpening(hash, bottom[0]), hashRowOpening(hash, bottom[1])
		ancestor, currPos, err = foldOneLevel(hash, left, right, nil, nil, idx)
		if err != nil {
			return err
		}
	}
	for level := height - 2; level >= depth; level-- {
		siblingIdx := level - depth
		var groups []GroupShape
		if level < len(levelGroups) {
			groups = levelGroups[level]
		}
		ancestor, currPos, err = foldOneLevel(
			hash, ancestor, branch.Siblings[siblingIdx], branch.Leaves[level], groups, currPos)
		if err != nil {
			return fmt.Errorf("level %d: %w", level, err)
		}
	}
	if ancestor != frontier[currPos] {
		return fmt.Errorf("invalid Merkle proof")
	}
	return nil
}

// foldOneLevel hashes the ancestor with its sibling, then injects the digest
// of each group of the level's conjugate pair, if any.
func foldOneLevel(
	hash MerkleHash, ancestor, sibling field.Octuplet, aux *RowPair, groups []GroupShape, currPos int,
) (field.Octuplet, int, error) {
	selfIsEven := currPos&1 == 0
	left, right := ancestor, sibling
	if !selfIsEven {
		left, right = right, left
	}
	if aux == nil {
		return hashNode(hash, left, right), currPos >> 1, nil
	}
	injected, err := hashAuxPairGroups(hash, *aux, groups, selfIsEven)
	if err != nil {
		return field.Octuplet{}, 0, err
	}
	return hashNode(hash, left, right, injected...), currPos >> 1, nil
}

// levelIndex resolves levelSize to its index into branch.Leaves. The bottom
// level keeps its own (unshifted) depth; every other level's pair attaches
// one depth shallower than its size (see Merkleize).
func (branch InputTreeOpening) levelIndex(levelSize int) (int, error) {
	if levelSize <= 0 || levelSize&(levelSize-1) != 0 {
		return 0, fmt.Errorf("levelSize must be a positive power of two")
	}

	treeLeaves := 1 << len(branch.Leaves)
	if levelSize > treeLeaves {
		return 0, fmt.Errorf("levelSize %d exceeds branch tree size %d", levelSize, treeLeaves)
	}

	if levelSize == treeLeaves {
		return len(branch.Leaves) - 1, nil
	}
	levelLog := bits.TrailingZeros(uint(levelSize)) - 1
	if levelLog < 0 {
		return 0, fmt.Errorf("levelSize %d has no aux sibling in branch", levelSize)
	}
	return levelLog, nil
}

func (branch InputTreeOpening) rowAtLevel(levelSize int) (RowOpening, error) {
	pair, err := branch.pairAtLevel(levelSize)
	if err != nil {
		return RowOpening{}, err
	}
	return pair[0], nil
}

// pairAtLevel returns the full conjugate pair at levelSize, so callers can
// validate (or read) both the on-path row and its conjugate uniformly,
// regardless of whether this level is the top one.
func (branch InputTreeOpening) pairAtLevel(levelSize int) (*RowPair, error) {
	levelLog, err := branch.levelIndex(levelSize)
	if err != nil {
		return nil, err
	}
	if branch.Leaves[levelLog] == nil {
		return nil, fmt.Errorf("levelSize %d is absent from branch", levelSize)
	}
	return branch.Leaves[levelLog], nil
}

// reconstructQueryValueAt combines bundle's columns with running (this
// level's own round's running-codeword value) at x, the same way EvalsAt
// combines a level's columns with the prover's running codeword:
// alphaPow[RunningPower]·running + Σ_i alphaPow[AlphaPower_i]·term_i, where
// alphaPow holds the powers of the level's alphaDeep (see deepPowers).
func reconstructQueryValueAt(
	bundle sizeBundle,
	entryClaims [][]quotientClaim,
	source inputQuerySource,
	levelSize int,
	alphaPow []field.Ext,
	x field.Ext,
	sibling bool,
	running field.Ext,
) (field.Ext, error) {
	var value field.Ext
	value.Mul(&running, &alphaPow[bundle.RunningPower])
	for i := range bundle.Entries {
		entry := bundle.Entries[i]
		claims := entryClaims[i]
		pair, err := source.pairAtLevel(entry.BatchIdx, levelSize)
		if err != nil {
			return field.Ext{}, err
		}
		row := pair[0]
		if sibling {
			row = pair[1]
		}
		entryValue := rowValue(row, entry)
		term, err := quotientAtValue(entryValue, x, claims)
		if err != nil {
			return field.Ext{}, err
		}
		term.Mul(&term, &alphaPow[entry.AlphaPower])
		value.Add(&value, &term)
	}
	return value, nil
}

func rowValue(row RowOpening, entry deepEntry) field.Ext {
	if entry.IsExt {
		return row.Ext[entry.RowIdx]
	}
	return field.Lift(row.Base[entry.RowIdx])
}

func quotientAtValue(value, x field.Ext, claims []quotientClaim) (field.Ext, error) {
	var res field.Ext
	for _, claim := range claims {
		var denominator field.Ext
		denominator.Sub(&x, &claim.Point)
		if denominator.IsZero() {
			return field.Ext{}, fmt.Errorf("claim point lands on query point")
		}
		denominator.Inverse(&denominator)

		var numerator, term field.Ext
		numerator.Sub(&value, &claim.Value)
		term.Mul(&numerator, &denominator)
		res.Add(&res, &term)
	}
	return res, nil
}

// VerifyInputs bundles every parameter pcs.Verify needs.
type VerifyInputs struct {
	Roots  []field.Octuplet
	Shapes []Shape
	Shifts []BatchShifts
	// ClaimedValues[b] mirrors shifts[b] exactly. The outer protocol
	// reads these to evaluate its constraints at zeta and to bind into
	// the alpha_DEEP transcript challenge.
	ClaimedValues []BatchClaimedValues
	Zeta          field.Ext

	Challenges Challenges
}

// Verify checks an OpeningProof under the same zeta, challenges, and query
// positions the prover used.
//
// Performs in sequence:
//
//  1. Shape validation for Roots/Shapes/Shifts and claimed values.
//  2. Canonical-layout build from Shapes + Shifts.
//  3. Per query: authenticate each batch's input opening once, bind top and
//     auxiliary rows from those branches, authenticate each running FRI layer
//     against its committed root, and resolve all fold values.
//  4. checkFolds: pure fold-recurrence arithmetic over the resolved values.
func (pcs *PCS) Verify(in VerifyInputs, proof OpeningProof) error {
	if len(in.Roots) != len(in.Shapes) {
		return fmt.Errorf("fri: pcs.Verify: got %d roots, %d shapes", len(in.Roots), len(in.Shapes))
	}
	layout, err := canonicalLayout(in.Shapes, in.Shifts)
	if err != nil {
		return err
	}
	if err = checkVerifyClaimShapes(in.ClaimedValues, in.Shifts, in.Zeta); err != nil {
		return err
	}
	// Restrict the FRI schedule to the largest opened size so the fold count
	// tracks the witness rather than the (static) Params, unless FixedDomain;
	// mirrors the prover.
	pcs, err = pcs.restrictTo(layout.maxSizeLog2())
	if err != nil {
		return err
	}
	if err = pcs.checkFoldedSchedule(layout); err != nil {
		return fmt.Errorf("fri: pcs.Verify: %w", err)
	}
	if err = pcs.checkClaimPointsOutOfDomain(layout, in.Zeta); err != nil {
		return err
	}
	if len(proof.InputQueries) != int(pcs.Params.NumQueries) {
		return fmt.Errorf("fri: pcs.Verify: proof has %d input queries, want %d",
			len(proof.InputQueries), pcs.Params.NumQueries)
	}
	if len(in.Challenges.QueryPositions) < int(pcs.Params.NumQueries) {
		return fmt.Errorf("fri: pcs.Verify: %d query positions, need at least %d",
			len(in.Challenges.QueryPositions), pcs.Params.NumQueries)
	}
	orders := batchOrders(layout)
	positions := in.Challenges.QueryPositions[:pcs.Params.NumQueries]
	inputRoots, inputIndexByBatch := inputOpeningRoots(layout, orders, in.Roots)
	if len(proof.InputCaps) != len(inputRoots) {
		return fmt.Errorf("fri: pcs.Verify: got %d input caps, want %d", len(proof.InputCaps), len(inputRoots))
	}
	inputShapes := make([]Shape, len(inputRoots))
	for batchIdx, treeIdx := range inputIndexByBatch {
		// The PCS allows empty batches, e.g. a batch whose columns were all
		// elided upstream. Such a batch has no layout entries, hence no input
		// tree, and treeIdx is -1: skip it. Otherwise each tree belongs to
		// exactly one batch.
		if treeIdx >= 0 {
			inputShapes[treeIdx] = in.Shapes[batchIdx]
		}
	}
	inputFrontiers := make([][]field.Octuplet, len(inputRoots))
	inputCapInfos := make([]inputCapInfo, len(inputRoots))
	for treeIdx := range inputRoots {
		info, err := inputCapShapeInfo(pcs.Params, inputShapes[treeIdx])
		if err != nil {
			return fmt.Errorf("fri: pcs.Verify: input cap %d: %w", treeIdx, err)
		}
		inputCapInfos[treeIdx] = info
		frontier, err := authenticateInputCap(
			pcs.Params.MerkleHash, info, proof.InputCaps[treeIdx], inputShapes[treeIdx], inputRoots[treeIdx])
		if err != nil {
			return fmt.Errorf("fri: pcs.Verify: input cap %d: %w", treeIdx, err)
		}
		inputFrontiers[treeIdx] = frontier
	}
	if err = checkOpeningProofShape(pcs.Params, proof.FRIProof, in.Challenges.FoldAlphas, positions); err != nil {
		return err
	}

	runningFrontiers := make([][]field.Octuplet, pcs.Params.numRounds())
	for j := uint8(1); j < pcs.Params.numRounds(); j++ {
		root := proof.FRIProof.RoundRoots[j-1]
		depth := pcs.Params.merkleCapDepth(int(pcs.Params.LogCodewordSize - j))
		treeCap := proof.FRIProof.RoundCaps[j-1]
		if depth == 0 {
			runningFrontiers[j] = []field.Octuplet{root}
			continue
		}
		if err := treeCap.Authenticate(pcs.Params.MerkleHash, depth, root); err != nil {
			return fmt.Errorf("fri: pcs.Verify: round %d cap: %w", j, err)
		}
		runningFrontiers[j] = treeCap.Nodes
	}

	claimed := in.ClaimedValues
	zeta := in.Zeta
	foldAlphas := in.Challenges.FoldAlphas

	finalCodeword := make([]field.Ext, 1<<(pcs.Params.LogCodewordSize-pcs.Params.numRounds()))
	copy(finalCodeword, proof.FRIProof.FinalPoly)
	pcs.Params.domains[pcs.Params.numRounds()].FFTExt6(finalCodeword, fft.DIF)

	// A level's entry claims (claim points + values) do not depend on the
	// query, so precompute them once here rather than rebuilding them — each
	// with a big.Int Exp in shiftedPoint — inside every query × self/sib.
	layoutClaims := make([][][]quotientClaim, len(layout))
	for levelIdx, bundle := range layout {
		layoutClaims[levelIdx] = make([][]quotientClaim, len(bundle.Entries))
		for i, entry := range bundle.Entries {
			entryClaims, err := pcs.claimsForEntry(claimed, entry, zeta)
			if err != nil {
				return err
			}
			layoutClaims[levelIdx][i] = entryClaims
		}
	}

	// A level's alphaDeep, hence its powers, does not depend on the query.
	levelPowers := make([][]field.Ext, len(layout))
	for levelIdx, bundle := range layout {
		round, err := pcs.roundForSize(bundle.SizeLog2)
		if err != nil {
			return err
		}
		levelPowers[levelIdx] = powerTable(levelAlphaDeep(round, foldAlphas), bundle.RunningPower)
	}

	// Each query is authenticated and reconstructed independently (read-only
	// shared inputs, disjoint writes to resolved[queryIdx]); the per-query work
	// — dominated by Merkle branch re-hashing — parallelizes cleanly.
	resolved := make([]resolvedQuery, pcs.Params.NumQueries)
	queryErrs := make([]error, pcs.Params.NumQueries)
	vq := verifyQueryCtx{
		pcs:               pcs,
		layout:            layout,
		proof:             proof,
		inputFrontiers:    inputFrontiers,
		inputCaps:         proof.InputCaps,
		inputCapInfos:     inputCapInfos,
		runningFrontiers:  runningFrontiers,
		layoutClaims:      layoutClaims,
		inputIndexByBatch: inputIndexByBatch,
		orders:            orders,
		shapes:            in.Shapes,
		foldAlphas:        foldAlphas,
		finalCodeword:     finalCodeword,
		levelPowers:       levelPowers,
	}
	parallel.Execute(int(pcs.Params.NumQueries), func(start, end int) {
		for queryIdx := start; queryIdx < end; queryIdx++ {
			rq, err := vq.resolve(queryIdx, positions[queryIdx])
			if err != nil {
				queryErrs[queryIdx] = err
				continue
			}
			resolved[queryIdx] = rq
		}
	})
	for _, err := range queryErrs {
		if err != nil {
			return err
		}
	}

	return checkFolds(pcs.Params, resolved, in.Challenges.FoldAlphas, positions)
}

// levelAlphaDeep returns the alphaDeep of a level introduced at round:
// FoldAlphas[round]², the square of that same round's fold challenge. At the
// boundary round (round == numRounds()) no fold challenge exists, so it is the
// first power of the last fold challenge, distinct from round numRounds()-1's
// alphaDeep = FoldAlphas[numRounds()-1]². With no fold at all, it is zero.
func levelAlphaDeep(round uint8, foldAlphas []field.Ext) field.Ext {
	var alphaDeep field.Ext
	if int(round) < len(foldAlphas) {
		alphaDeep.Square(&foldAlphas[round])
	} else if len(foldAlphas) > 0 {
		alphaDeep = foldAlphas[len(foldAlphas)-1]
	}
	return alphaDeep
}

// verifyQueryCtx bundles the per-Verify, query-independent inputs so a single
// query can be authenticated and reconstructed in isolation (see
// verifyQueryCtx.resolve). All fields are read-only during resolution, which is
// what makes the query loop safe to parallelize.
type verifyQueryCtx struct {
	pcs               *PCS
	layout            layout
	proof             OpeningProof
	inputFrontiers    [][]field.Octuplet
	inputCaps         []InputCap
	inputCapInfos     []inputCapInfo
	runningFrontiers  [][]field.Octuplet
	layoutClaims      [][][]quotientClaim
	inputIndexByBatch []int
	orders            [][]int
	shapes            []Shape
	foldAlphas        []field.Ext
	finalCodeword     []field.Ext
	// levelPowers[l] holds alphaDeep^0 … alphaDeep^RunningPower for level l,
	// alphaDeep being that level's (see levelAlphaDeep).
	levelPowers [][]field.Ext
}

// resolve authenticates one query's Merkle openings and reconstructs its
// per-round fold inputs into a resolvedQuery. It is a straight extraction of
// the former per-query body of Verify.
func (vq verifyQueryCtx) resolve(queryIdx, queryPosition int) (resolvedQuery, error) {
	pcs := vq.pcs
	rq := resolvedQuery{
		// Rounds[0..numRounds()-1] hold running-layer pairs; Rounds[0] is
		// always zero (no committed layer at round 0). An extra slot at
		// index numRounds() holds the zero seed for any level introduced
		// at that boundary round (e.g. a D=1 aux level at the final round).
		Rounds: make([]inputPair, pcs.Params.numRounds()+1),
		Aux:    make(map[uint8]inputPair, len(vq.layout)),
		Final:  vq.finalCodeword[queryPosition>>pcs.Params.numRounds()],
	}

	inputOpening := vq.proof.InputQueries[queryIdx]
	source := inputQuerySource{
		opening:           inputOpening,
		caps:              vq.inputCaps,
		frontiers:         vq.inputFrontiers,
		capInfos:          vq.inputCapInfos,
		shapes:            vq.shapes,
		inputIndexByBatch: vq.inputIndexByBatch,
		params:            pcs.Params,
		queryPosition:     queryPosition,
	}
	if err := source.authenticate(); err != nil {
		return resolvedQuery{}, fmt.Errorf("fri: pcs.Verify: query %d: %w", queryIdx, err)
	}

	// Running layers: authenticate and decode directly from the committed
	// codeword -- no PCS reconstruction involved. Computed before the level
	// loop below, since a level's own reconstruction seeds on this same
	// round's running pair (rq.Rounds[0] is left at its zero value, so
	// round 0 needs no special case).
	for j := uint8(1); j < pcs.Params.numRounds(); j++ {
		opening := vq.proof.FRIProof.RunningQueries[queryIdx][j-1]
		depth := pcs.Params.merkleCapDepth(int(pcs.Params.LogCodewordSize - j))
		if err := checkQueryLayerShape(
			opening, vq.runningFrontiers[j], 1<<(pcs.Params.LogCodewordSize-j), depth); err != nil {
			return resolvedQuery{}, fmt.Errorf("fri: pcs.Verify: query %d round %d: %w", queryIdx, j, err)
		}
		if err := opening.AuthenticateToCap(pcs.Params.MerkleHash, queryPosition>>j, vq.runningFrontiers[j]); err != nil {
			return resolvedQuery{}, fmt.Errorf("fri: pcs.Verify: query %d round %d: %w", queryIdx, j, err)
		}
		if len(opening.Siblings) == 0 {
			return resolvedQuery{}, fmt.Errorf("fri: pcs.Verify: query %d round %d: branch carries no sibling", queryIdx, j)
		}
		self, err := octupletToExt(opening.Leaf)
		if err != nil {
			return resolvedQuery{}, fmt.Errorf("fri: pcs.Verify: query %d round %d: decode leaf: %w", queryIdx, j, err)
		}
		sib, err := octupletToExt(opening.Siblings[len(opening.Siblings)-1])
		if err != nil {
			return resolvedQuery{}, fmt.Errorf("fri: pcs.Verify: query %d round %d: decode sibling: %w", queryIdx, j, err)
		}
		rq.Rounds[j] = inputPair{Self: self, Sibling: sib}
	}

	// Every level -- including the main degree-D polynomial, introduced
	// at round 0 -- binds the same way: authenticate its rows against
	// their declared shape, then reconstruct its conjugate pair at
	// (position, position^1), using alphaDeep = FoldAlphas[round]²: the
	// square of that SAME round's own fold challenge, never an earlier
	// round's (see reconstructQueryValueAt).
	for levelIdx, bundle := range vq.layout {
		round, err := pcs.roundForSize(bundle.SizeLog2)
		if err != nil {
			return resolvedQuery{}, err
		}
		if round > pcs.Params.numRounds() {
			return resolvedQuery{}, fmt.Errorf("fri: pcs.Verify: level %d introduced at round %d, must be <= %d",
				levelIdx, round, pcs.Params.numRounds())
		}
		domain := pcs.Params.domainsLight[round]
		levelSize, err := reconstructDomainSize(domain)
		if err != nil {
			return resolvedQuery{}, err
		}
		label := fmt.Sprintf("level %d", levelIdx)
		if round == 0 {
			label = "round 0"
		}
		if err = bindInputTreeOpenings(label, source, levelSize, vq.orders[levelIdx], bundle); err != nil {
			return resolvedQuery{}, fmt.Errorf("fri: pcs.Verify: query %d: %w", queryIdx, err)
		}
		levelPos := queryPosition >> round
		entryClaims := vq.layoutClaims[levelIdx]
		alphaPow := vq.levelPowers[levelIdx]
		self, err := reconstructQueryValueAt(bundle, entryClaims, source, levelSize,
			alphaPow, domainPointExt(domain, levelPos), false, rq.Rounds[round].Self)
		if err != nil {
			return resolvedQuery{}, err
		}
		sib, err := reconstructQueryValueAt(bundle, entryClaims, source, levelSize,
			alphaPow, domainPointExt(domain, levelPos^1), true, rq.Rounds[round].Sibling)
		if err != nil {
			return resolvedQuery{}, err
		}
		rq.Aux[round] = inputPair{Self: self, Sibling: sib}
	}

	// D=1: numRounds()==0 so checkFolds runs zero iterations and never
	// ties the top-level pair to the final polynomial. Do it explicitly:
	// the revealed FinalPoly IS the constant layer-0 codeword and both
	// conjugate positions must match it exactly.
	if pcs.Params.numRounds() == 0 {
		pair := rq.Aux[0]
		sibFinal := vq.finalCodeword[queryPosition^1]
		if !pair.Self.Equal(&rq.Final) {
			return resolvedQuery{}, fmt.Errorf("fri: pcs.Verify: query %d: round-0 self does not match FinalPoly", queryIdx)
		}
		if !pair.Sibling.Equal(&sibFinal) {
			return resolvedQuery{}, fmt.Errorf("fri: pcs.Verify: query %d: round-0 sibling does not match FinalPoly", queryIdx)
		}
	}

	return rq, nil
}

// inputOpeningRoots assigns every opened batch its own input tree, in order of
// first appearance in the layout. Batches are never merged by root value.
func inputOpeningRoots(layout layout, orders [][]int, roots []field.Octuplet) (QueryLayerRoots, []int) {
	indexByBatch := make([]int, len(roots))
	for i := range indexByBatch {
		indexByBatch[i] = -1
	}
	inputRoots := make(QueryLayerRoots, 0, len(roots))
	for levelIdx := range layout {
		for _, batchIdx := range orders[levelIdx] {
			if indexByBatch[batchIdx] < 0 {
				indexByBatch[batchIdx] = len(inputRoots)
				inputRoots = append(inputRoots, roots[batchIdx])
			}
		}
	}
	return inputRoots, indexByBatch
}

type inputCapInfo struct {
	height    int
	depth     int
	rateLog   int
	revealed  []int
	queryRows []bool
	// levelGroups[level] lists the groups of the table whose conjugate pairs
	// are injected at that tree level, nil for a level without one. For a
	// grouped shape, the last level holds the largest size's groups.
	levelGroups [][]GroupShape
	// grouped records a grouped shape, whose largest size is hashed as row
	// pairs (see [MultiSizeTable.Merkleize]); the tree is then one level
	// shorter than height.
	grouped bool
}

// treeHeight is the height of the input tree: the number of row levels
// (height), minus one for a grouped shape, whose leaves digest row pairs.
func (info inputCapInfo) treeHeight() int {
	if info.grouped {
		return info.height - 1
	}
	return info.height
}

// inputAuxDepth maps a plaintext table size to the tree level carrying its
// conjugate-row auxiliary leaves. It is shared by cap construction,
// verification, and query opening so size-one and bottom tables are handled
// identically everywhere.
func inputAuxDepth(rateLog, sizeLog2, bottom int) (int, bool) {
	if sizeLog2 >= bottom {
		return 0, false
	}
	auxDepth := rateLog + sizeLog2 - 1
	if auxDepth < 0 {
		return 0, false
	}
	return auxDepth, true
}

func capDepthFromFrontier(frontier []field.Octuplet) (int, error) {
	if len(frontier) == 0 || len(frontier)&(len(frontier)-1) != 0 {
		return 0, fmt.Errorf("frontier size is not a power of two")
	}
	return bits.TrailingZeros(uint(len(frontier))), nil
}

func inputCapShapeInfo(p Params, shape Shape) (inputCapInfo, error) {
	rateLog := int(p.LogCodewordSize) - int(p.LogPlainTextSize)
	if rateLog < 0 {
		return inputCapInfo{}, fmt.Errorf("negative inverse-rate log")
	}
	bottom := -1
	for sizeLog2, sized := range shape {
		if err := checkGroups(sized.BaseWidth, sized.ExtWidth, sized.Groups); err != nil {
			return inputCapInfo{}, fmt.Errorf("size %d: %w", sizeLog2, err)
		}
		if sized.BaseWidth+sized.ExtWidth != 0 {
			bottom = sizeLog2
		}
	}
	if bottom < 0 {
		return inputCapInfo{}, fmt.Errorf("shape has no committed size")
	}
	height := rateLog + bottom
	if height <= 0 {
		return inputCapInfo{}, fmt.Errorf("shape has invalid tree height %d", height)
	}
	info := inputCapInfo{
		height:      height,
		rateLog:     rateLog,
		queryRows:   make([]bool, height),
		levelGroups: make([][]GroupShape, height),
		grouped:     shape.grouped(),
	}
	depth := p.merkleCapDepth(info.treeHeight())
	info.depth = depth
	info.queryRows[height-1] = true
	if info.grouped {
		info.levelGroups[height-1] = shape[bottom].groups()
	}
	for sizeLog2, sized := range shape[:bottom] {
		if sized.BaseWidth+sized.ExtWidth == 0 {
			continue
		}
		auxDepth, isAux := inputAuxDepth(rateLog, sizeLog2, bottom)
		if !isAux {
			continue
		}
		info.levelGroups[auxDepth] = sized.groups()
		if auxDepth < depth {
			info.revealed = append(info.revealed, sizeLog2)
			continue
		}
		info.queryRows[auxDepth] = true
	}
	return info, nil
}

func authenticateInputCap(
	hash MerkleHash, info inputCapInfo, treeCap InputCap, shape Shape, root field.Octuplet,
) ([]field.Octuplet, error) {
	depth := info.depth
	if depth == 0 {
		if len(treeCap.Nodes) != 0 || len(treeCap.Tables) != 0 {
			return nil, fmt.Errorf("depth-zero input cap must be empty")
		}
		return []field.Octuplet{root}, nil
	}
	if len(treeCap.Nodes) != 1<<depth {
		return nil, fmt.Errorf("input cap has %d nodes, want %d", len(treeCap.Nodes), 1<<depth)
	}
	if len(treeCap.Tables) != len(info.revealed) {
		return nil, fmt.Errorf("input cap has %d revealed tables, want %d", len(treeCap.Tables), len(info.revealed))
	}

	injections := make([][]field.Octuplet, len(treeCap.Nodes)-1)
	for i, sizeLog2 := range info.revealed {
		table := treeCap.Tables[i]
		if int(table.SizeLog2) != sizeLog2 {
			return nil, fmt.Errorf("revealed table %d has size %d, want %d", i, table.SizeLog2, sizeLog2)
		}
		encodedLog := info.rateLog + sizeLog2
		if len(table.Rows) != 1<<encodedLog {
			return nil, fmt.Errorf("revealed table %d has %d rows, want %d", i, len(table.Rows), 1<<encodedLog)
		}
		shapeAtSize := shape[sizeLog2]
		for rowIdx, row := range table.Rows {
			if !rowOpeningMatchesShape(row, shapeAtSize) {
				return nil, fmt.Errorf("revealed table %d row %d has wrong shape", i, rowIdx)
			}
		}
		auxDepth := encodedLog - 1
		levelStart := (1 << auxDepth) - 1
		groups := shapeAtSize.groups()
		for pairIdx := range len(table.Rows) / 2 {
			pair := RowPair{table.Rows[2*pairIdx], table.Rows[2*pairIdx+1]}
			injected, err := hashAuxPairGroups(hash, pair, groups, true)
			if err != nil {
				return nil, fmt.Errorf("revealed table %d pair %d: %w", i, pairIdx, err)
			}
			injections[levelStart+pairIdx] = injected
		}
	}
	if capRoot(hash, treeCap.Nodes, injections) != root {
		return nil, fmt.Errorf("invalid Merkle cap")
	}
	return treeCap.Nodes, nil
}

// bindInputTreeOpenings validates that each batch's authenticated branch carries
// a conjugate pair matching its declared shape, before reconstructQueryValueAt
// reads those same branches directly. Both rows of the pair are checked, not
// just the on-path one: the conjugate is unread by the fold today but is still
// transmitted, so an unvalidated conjugate would be a malleable proof.
func bindInputTreeOpenings(
	label string, source inputQuerySource,
	levelSize int, order []int, bundle sizeBundle,
) error {
	for _, batchIdx := range order {
		pair, err := source.pairAtLevel(batchIdx, levelSize)
		if err != nil {
			return fmt.Errorf("%s: batch %d level row: %w", label, batchIdx, err)
		}
		shape := source.shapes[batchIdx][bundle.SizeLog2]
		if !rowOpeningMatchesShape(pair[0], shape) {
			return fmt.Errorf("%s: batch %d row shape mismatch", label, batchIdx)
		}
		if !rowOpeningMatchesShape(pair[1], shape) {
			return fmt.Errorf("%s: batch %d conjugate row shape mismatch", label, batchIdx)
		}
	}
	return nil
}

func (pcs *PCS) checkClaimPointsOutOfDomain(layout layout, zeta field.Ext) error {
	// Every claim point of a size-N column is zeta * omega_N^shift, where omega_N
	// generates the size-N subgroup of that column's codeword domain. Because
	// omega_N^card == 1, we have (zeta * omega_N^shift)^card == zeta^card for any
	// shift, so a claim point lands in the codeword domain iff zeta itself does --
	// independent of the shift. It therefore suffices to test zeta once per
	// distinct size present in the layout.
	for _, bundle := range layout {
		if int(bundle.SizeLog2) >= len(pcs.Encoders) {
			return fmt.Errorf("fri: pcs.Verify: size %d is outside params schedule", bundle.SizeLog2)
		}
		encoder := pcs.Encoders[bundle.SizeLog2]
		if pointInDomain(zeta, encoder.Domain.Cardinality) {
			return fmt.Errorf("fri: pcs.Verify: size %d claim point on domain", bundle.SizeLog2)
		}
	}
	return nil
}

// checkVerifyClaimShapes fails fast when the caller-supplied ClaimedValues do
// not align with the shift schedule, one claimed value per (batch, size, row,
// shift). Without it an empty or truncated ClaimedValues would surface only
// deep inside the per-query reconstruction as an opaque error.
func checkVerifyClaimShapes(claimed []BatchClaimedValues, shifts []BatchShifts, zeta field.Ext) error {
	if len(claimed) != len(shifts) {
		return fmt.Errorf("fri: pcs.Verify: got %d claimed batches, want %d", len(claimed), len(shifts))
	}
	for batchIdx := range shifts {
		if err := validateBatchClaimShape(claimed[batchIdx], shifts[batchIdx], zeta); err != nil {
			return fmt.Errorf("fri: pcs.Verify: batch %d: %w", batchIdx, err)
		}
	}
	return nil
}

func pointInDomain(point field.Ext, size uint64) bool {
	base, ok := field.GetBase(&point)
	if !ok {
		return false
	}
	var powered field.Element
	powered.Exp(base, new(big.Int).SetUint64(size))
	one := field.One()
	return powered.Equal(&one)
}

func rowOpeningMatchesShape(row RowOpening, shape SizedShape) bool {
	return len(row.Base) == shape.BaseWidth && len(row.Ext) == shape.ExtWidth
}
