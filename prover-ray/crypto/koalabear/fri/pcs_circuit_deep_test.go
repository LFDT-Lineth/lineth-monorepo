package fri

import (
	"fmt"
	"math/rand/v2"
	"testing"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/utils"
	"github.com/stretchr/testify/require"
)

// This file checks the grouped DEEP reconstruction of VerifyGnark (see
// gnarkDeepGroup) against the native verifier on a layout that the default
// fixture of pcs_circuit_test.go does not reach: base columns, several shifts
// per column, several sizes, and claim points shared by base and extension
// columns of different batches, or held by extension columns only.

// newDeepGroupingFixture builds two batches over three sizes whose claims
// produce, per level, groups that are:
//   - mixed: base and extension columns of both batches at one point;
//   - base only: a base column alone at its point;
//   - extension only: an extension column alone at its point;
//
// with base columns opened at two shifts each, so that one column feeds two
// groups. The native verifier must accept it before any circuit runs.
func newDeepGroupingFixture(t *testing.T) pcsOpenVerifyFixture {
	t.Helper()
	fx, _ := newDeepGroupingFixtureWithWitnesses(t)
	return fx
}

// newDeepGroupingFixtureWithWitnesses is [newDeepGroupingFixture] that also
// returns the committed witnesses, for tests that recompute claims at another
// point.
func newDeepGroupingFixtureWithWitnesses(t *testing.T) (pcsOpenVerifyFixture, []Batch) {
	t.Helper()

	params, err := NewParams(4, 3, pcsCircuitNumQueries)
	require.NoError(t, err, "fixture params")
	params.MerkleCapHeight = pcsCircuitCapHeight
	pcs, err := NewPCS(params, makeEncoders(int(params.numRounds()+1), 2))
	require.NoError(t, err, "fixture PCS")

	prng := rand.New(utils.NewRandSource(20261203))
	witness := make(Batch, 4)
	witness[1] = SizedTable{
		Base: [][]field.Element{field.VecPseudoRandBase(prng, 2)},
		Ext:  [][]field.Ext{field.VecPseudoRandExt(prng, 2)},
	}
	witness[2] = SizedTable{
		Base: [][]field.Element{field.VecPseudoRandBase(prng, 4), field.VecPseudoRandBase(prng, 4)},
		Ext:  [][]field.Ext{field.VecPseudoRandExt(prng, 4)},
	}
	witness[3] = SizedTable{
		Base: [][]field.Element{field.VecPseudoRandBase(prng, 8), field.VecPseudoRandBase(prng, 8)},
		Ext:  [][]field.Ext{field.VecPseudoRandExt(prng, 8)},
	}
	otherWitness := make(Batch, 4)
	otherWitness[1] = SizedTable{Ext: [][]field.Ext{field.VecPseudoRandExt(prng, 2)}}
	otherWitness[2] = SizedTable{Base: [][]field.Element{field.VecPseudoRandBase(prng, 4)}}
	otherWitness[3] = SizedTable{
		Base: [][]field.Element{field.VecPseudoRandBase(prng, 8)},
		Ext:  [][]field.Ext{field.VecPseudoRandExt(prng, 8)},
	}
	witnesses := []Batch{witness, otherWitness}
	committed := []CommitterState{pcs.Commit(witness), pcs.Commit(otherWitness)}

	// Groups per size (shift: members):
	//   size 2: 0: base A0, ext A0          1: base A0, ext B0
	//   size 4: 0: base A0, ext A0          1: base A0, base A1, base B0, ext A0
	//           3: base A1 (base only)
	//   size 8: 0: base A0, base B0, ext A0 2: base A0
	//           1: base A1                  5: ext B0 (extension only)
	batchShifts := make(BatchShifts, 4)
	batchShifts[1] = SizedShifts{Base: [][]int{{0, 1}}, Ext: [][]int{{0}}}
	batchShifts[2] = SizedShifts{Base: [][]int{{0, 1}, {1, 3}}, Ext: [][]int{{0, 1}}}
	batchShifts[3] = SizedShifts{Base: [][]int{{0, 2}, {1}}, Ext: [][]int{{0}}}
	otherBatchShifts := make(BatchShifts, 4)
	otherBatchShifts[1] = SizedShifts{Ext: [][]int{{1}}}
	otherBatchShifts[2] = SizedShifts{Base: [][]int{{1}}}
	otherBatchShifts[3] = SizedShifts{Base: [][]int{{0}}, Ext: [][]int{{5}}}
	shifts := []BatchShifts{batchShifts, otherBatchShifts}

	zeta := field.UintsToExt(19, 2, 3, 5, 7, 11)
	challenges := Challenges{
		FoldAlphas: []field.Ext{
			field.UintsToExt(29, 1, 0, 0, 0, 0),
			field.UintsToExt(31, 0, 1, 0, 0, 0),
			field.UintsToExt(37, 0, 0, 1, 0, 0),
		},
		QueryPositions: []int{3, 9, 12, 6},
	}
	proof, claimed := openForTest(t, pcs, openInputs{
		Witnesses:  witnesses,
		Committed:  committed,
		Shifts:     shifts,
		Zeta:       zeta,
		Challenges: challenges,
	})

	fx := pcsOpenVerifyFixture{
		pcs:       pcs,
		committed: committed,
		input: VerifyInputs{
			Roots:         utils.Map(func(c CommitterState) field.Octuplet { return c.Tree.Root() }, committed),
			Shapes:        utils.Map(Batch.Shape, witnesses),
			Shifts:        shifts,
			ClaimedValues: claimed,
			Zeta:          zeta,
			Challenges:    challenges,
		},
		proof: proof,
	}
	require.NoError(t, fx.pcs.Verify(fx.input, fx.proof), "native verifier must accept the fixture")
	return fx, witnesses
}

// TestPCSVerifyGnarkDeepGroupingMatchesNative is the honest path on the
// grouping fixture, and checks that the fixture really yields the group kinds
// it is meant to exercise.
func TestPCSVerifyGnarkDeepGroupingMatchesNative(t *testing.T) {
	fx := newDeepGroupingFixture(t)

	plan, err := fx.pcs.VerifierPlan(fx.input.Shapes, fx.input.Shifts)
	require.NoError(t, err, "verifier plan")
	var mixed, baseOnly, extOnly, multiBatch, multiShiftCols int
	for _, bundle := range plan.layout {
		type col struct {
			batch, row int
			isExt      bool
		}
		type key struct {
			sizeLog2 uint8
			shift    int
		}
		members := make(map[key][]col)
		for _, e := range bundle.Entries {
			if len(e.Shifts) > 1 {
				multiShiftCols++
			}
			for _, s := range e.Shifts {
				k := key{e.SizeLog2, s}
				members[k] = append(members[k], col{e.BatchIdx, e.RowIdx, e.IsExt})
			}
		}
		for _, cols := range members {
			var hasBase, hasExt bool
			batches := make(map[int]bool)
			for _, c := range cols {
				hasBase = hasBase || !c.isExt
				hasExt = hasExt || c.isExt
				batches[c.batch] = true
			}
			switch {
			case hasBase && hasExt:
				mixed++
			case hasBase:
				baseOnly++
			default:
				extOnly++
			}
			if len(batches) > 1 {
				multiBatch++
			}
		}
	}
	require.Positive(t, mixed, "fixture must have a group mixing base and extension columns")
	require.Positive(t, baseOnly, "fixture must have a base-only group")
	require.Positive(t, extOnly, "fixture must have an extension-only group")
	require.Positive(t, multiBatch, "fixture must have a group spanning both batches")
	require.Positive(t, multiShiftCols, "fixture must open a column at several shifts")

	template, assignment := circuitFor(fx, fx.proof)
	require.NoError(t, solvePCSCircuit(t, template, assignment),
		"honest proof must satisfy the verifier circuit")
}

// TestPCSVerifyGnarkDeepGroupingRejectsTamperedClaim changes one claimed value
// at a time, base and extension columns, every shift: each must break the
// grouped reconstruction exactly as it breaks the native verifier.
func TestPCSVerifyGnarkDeepGroupingRejectsTamperedClaim(t *testing.T) {
	fx := newDeepGroupingFixture(t)
	one := field.UintsToExt(1, 0, 0, 0, 0, 0)

	for b, batch := range fx.input.ClaimedValues {
		for sizeLog2, sized := range batch {
			for kind, rows := range map[string][][]field.Ext{"base": sized.Base, "ext": sized.Ext} {
				for row := range rows {
					for s := range rows[row] {
						input := fx.input
						input.ClaimedValues = cloneClaimedValues(fx.input.ClaimedValues)
						target := input.ClaimedValues[b][sizeLog2].Base
						if kind == "ext" {
							target = input.ClaimedValues[b][sizeLog2].Ext
						}
						target[row][s].Add(&target[row][s], &one)

						require.Error(t, fx.pcs.Verify(input, fx.proof),
							"native verifier must reject batch %d size %d %s row %d shift %d", b, sizeLog2, kind, row, s)
						tampered := fx
						tampered.input = input
						template, assignment := circuitFor(tampered, fx.proof)
						require.Error(t, solvePCSCircuit(t, template, assignment),
							"circuit must reject batch %d size %d %s row %d shift %d", b, sizeLog2, kind, row, s)
					}
				}
			}
		}
	}
	require.NoError(t, fx.pcs.Verify(fx.input, fx.proof), "tampering must not mutate the original claims")
}

func cloneClaimedValues(c []BatchClaimedValues) []BatchClaimedValues {
	cloneRows := func(rows [][]field.Ext) [][]field.Ext {
		if rows == nil {
			return nil
		}
		res := make([][]field.Ext, len(rows))
		for i := range rows {
			res[i] = append([]field.Ext(nil), rows[i]...)
		}
		return res
	}
	res := make([]BatchClaimedValues, len(c))
	for b, batch := range c {
		res[b] = make(BatchClaimedValues, len(batch))
		for s, sized := range batch {
			res[b][s] = SizedClaimedValues{Base: cloneRows(sized.Base), Ext: cloneRows(sized.Ext)}
		}
	}
	return res
}

// requireBothReject checks that the native verifier and the circuit both
// reject input against the fixture's proof.
func requireBothReject(t *testing.T, fx pcsOpenVerifyFixture, input VerifyInputs, what string) {
	t.Helper()
	require.Error(t, fx.pcs.Verify(input, fx.proof), "native verifier must reject %s", what)
	tampered := fx
	tampered.input = input
	template, assignment := circuitFor(tampered, fx.proof)
	require.Error(t, solvePCSCircuit(t, template, assignment), "circuit must reject %s", what)
}

// TestPCSVerifyGnarkDeepGroupingRejectsZetaInDomain moves zeta into the
// codeword domain, with claims recomputed honestly at the new point so that
// only the position of zeta is wrong. The native verifier must fail on the
// domain check itself, and the circuit must reject.
//
// zeta = 1 also makes a group's claim point (shift 0) equal to a queried
// domain point: position 0 is 1 in every domain, and query position 3 reaches
// level position 0 by round 2. That is the only way to get x == z, since every
// query point lies in the codeword domain; the circuit's DEEP division is the
// second line of defence behind the domain check there.
func TestPCSVerifyGnarkDeepGroupingRejectsZetaInDomain(t *testing.T) {
	fx, witnesses := newDeepGroupingFixtureWithWitnesses(t)
	largest := fx.pcs.Encoders[len(fx.pcs.Encoders)-1].Domain.Generator

	for name, zeta := range map[string]field.Ext{
		"one (collides with a query point)": field.Lift(field.One()),
		"largest domain generator":          field.Lift(largest),
	} {
		t.Run(name, func(t *testing.T) {
			input := fx.input
			input.Zeta = zeta
			input.ClaimedValues = make([]BatchClaimedValues, len(witnesses))
			for b := range witnesses {
				input.ClaimedValues[b] = claimedValuesForTest(t, fx.pcs, witnesses[b], input.Shifts[b], zeta)
			}
			require.ErrorContains(t, fx.pcs.Verify(input, fx.proof), "claim point on domain",
				"native verifier must reject zeta %s on the domain check", name)
			requireBothReject(t, fx, input, "zeta "+name)
		})
	}
}

// TestPCSVerifyGnarkDeepGroupingRejectsTamperedChallenges changes zeta and
// each fold alpha (alpha_DEEP of a level is the square of its fold alpha) with
// the claims left as they are: the group points and the cached weights must be
// bound to the challenges, not only to the claims.
func TestPCSVerifyGnarkDeepGroupingRejectsTamperedChallenges(t *testing.T) {
	fx := newDeepGroupingFixture(t)
	delta := field.UintsToExt(0, 0, 1, 0, 0, 0)

	input := fx.input
	input.Zeta.Add(&input.Zeta, &delta)
	requireBothReject(t, fx, input, "a tampered zeta")

	for j := range fx.input.Challenges.FoldAlphas {
		input := fx.input
		input.Challenges.FoldAlphas = append([]field.Ext(nil), fx.input.Challenges.FoldAlphas...)
		input.Challenges.FoldAlphas[j].Add(&input.Challenges.FoldAlphas[j], &delta)
		requireBothReject(t, fx, input, fmt.Sprintf("a tampered fold alpha %d", j))
	}
	require.NoError(t, fx.pcs.Verify(fx.input, fx.proof), "tampering must not mutate the original challenges")
}
