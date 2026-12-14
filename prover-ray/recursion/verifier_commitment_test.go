package recursion

import (
	"slices"
	"testing"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers/pcs"
	"github.com/stretchr/testify/require"
)

// commitmentSystem is a size-oblivious system publishing the commitment to
// its first round, as package risc5 publishes the program VK: lazy cells of
// the round, public inputs, checked by a pcs.CommitmentCheck of ncheck of
// them.
func commitmentSystem(t *testing.T, ncheck int) (*wiop.System, *wiop.Column) {
	t.Helper()
	sys := wiop.NewSystemf("commitment")
	r0, r1 := sys.NewRound(), sys.NewRound()
	ctx := sys.Context
	mod := sys.NewSizedModule(ctx.Childf("mod"), 8, wiop.PaddingDirectionNone)
	a := mod.NewColumn(ctx.Childf("a"), r0)
	b := mod.NewColumn(ctx.Childf("b"), r1)
	mod.NewVanishing(ctx.Childf("square"), wiop.Sub(b.View(), wiop.Mul(a.View(), a.View())))
	r1.RegisterAction(assignColumn{b, func(*wiop.Runtime) *wiop.ConcreteVector {
		vals := make([]uint64, 8)
		for i := range vals {
			vals[i] = uint64((i + 1) * (i + 1))
		}
		return vec(vals...)
	}})
	cells := make([]*wiop.Cell, len(field.Octuplet{}))
	for i := range cells {
		cells[i] = r0.NewLazyCell(ctx.Childf("c-%d", i), false, func(rt *wiop.Runtime) field.Gen {
			return field.ElemFromBase(rt.Commitments[r0.ID][i])
		})
		sys.RegisterPublicInputs("commitment", cells[i], i)
	}
	r0.RegisterVerifierAction(&pcs.CommitmentCheck{Round: r0.ID, Cells: cells[:ncheck]})
	require.NoError(t, compilers.CompileFull(sys,
		compilers.ConfigurePCS(pcs.WithSizeOblivious(), pcs.WithFRINumQueries(2))), "the system should compile")
	return sys, a
}

// TestVerifierCommitmentCheck: the machine checks the published commitment
// against the round's commitment input, and rejects another one, as the
// native verifier does.
func TestVerifierCommitmentCheck(t *testing.T) {
	sys, a := commitmentSystem(t, len(field.Octuplet{}))
	proof, pub := sys.Prove(func(rt *wiop.Runtime) { rt.AssignColumn(a, vec(1, 2, 3, 4, 5, 6, 7, 8)) })
	require.NoError(t, sys.Verify(proof, pub), "the honest proof should verify natively")
	require.NotEqual(t, field.Octuplet{}, proof.Commitments[0], "the round should be committed")
	o := pcsOuter(t, innerCase{"commitment", sys, proof, pub})
	_, err := o.run(proof, pub)
	require.NoError(t, err, "the honest proof should verify in the machine")

	// a prover publishing another commitment: the cell is forged before the
	// transcript absorbs it, so that the commitment check alone fails
	for i := range len(field.Octuplet{}) {
		sys, a := commitmentSystem(t, len(field.Octuplet{}))
		r0 := sys.Rounds[0]
		cell := r0.Cells[slices.IndexFunc(r0.Cells, func(c *wiop.Cell) bool { return c == sys.PublicInputs[i] })]
		r0.ProverActions = append(r0.ProverActions, forgedAction{cell, plusOne})
		proof, pub := sys.Prove(func(rt *wiop.Runtime) { rt.AssignColumn(a, vec(1, 2, 3, 4, 5, 6, 7, 8)) })
		require.ErrorIs(t, sys.Verify(proof, pub), pcs.ErrCommitmentMismatch, "limb %d", i)
		require.Equal(t, []string{"*pcs.CommitmentCheck"}, nativeFailures(sys, proof, pub), "limb %d", i)
		_, err := pcsOuter(t, innerCase{"forged", sys, proof, pub}).run(proof, pub)
		require.Error(t, err, "limb %d of another commitment should not verify in the machine", i)
	}
}

// TestVerifierCommitmentCheck_Rejects: a check without a cell per limb does
// not build.
func TestVerifierCommitmentCheck_Rejects(t *testing.T) {
	sys, _ := commitmentSystem(t, 7)
	_, err := NewVerifier(&Machine{}, sys)
	require.ErrorContains(t, err, "has 7 cells, want 8")
}
