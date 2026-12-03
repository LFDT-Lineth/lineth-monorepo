package recursion

import (
	"testing"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers/pcs"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/zkcdriver/risc5"
	"github.com/stretchr/testify/require"
)

// programVKProof proves a size-oblivious system shaped as a RISCV-ZKC shard
// system: a program column in round 0, whose commitment is the program VK
// (risc5.RegisterProgramVK), and a dynamic trace column in round 1. With
// forged >= 0, the prover adds one to that limb of the public program VK.
func programVKProof(t *testing.T, forged int) innerCase {
	t.Helper()
	sys := wiop.NewSystemf("program-vk")
	r0, r1 := sys.NewRound(), sys.NewRound()
	sys.DynamicSizeRound = r1.ID
	ctx := sys.Context
	program := sys.NewSizedModule(ctx.Childf("program"), 8, wiop.PaddingDirectionNone)
	trace := sys.NewDynamicModule(ctx.Childf("trace"), wiop.PaddingDirectionRight)
	p := program.NewColumn(ctx.Childf("p"), r0)
	a := trace.NewColumn(ctx.Childf("a"), r1)
	program.NewVanishing(ctx.Childf("p-bool"), wiop.Sub(p.View(), wiop.Mul(p.View(), p.View())))
	trace.NewVanishing(ctx.Childf("a-bool"), wiop.Sub(a.View(), wiop.Mul(a.View(), a.View())))
	r1.RegisterAction(assignColumn{a, func(*wiop.Runtime) *wiop.ConcreteVector { return vec(1, 0, 1, 1) }})
	risc5.RegisterProgramVK(sys)
	require.NoError(t, compilers.CompileFull(sys,
		compilers.ConfigurePCS(pcs.WithSizeOblivious(), pcs.WithFRINumQueries(2))), "the system should compile")
	if forged >= 0 {
		cell, _ := sys.LookupPublicInputByTag(risc5.ProgramVKPI, forged)
		// After the round's commitment, which the honest cell reads.
		r0.ProverActions = append(r0.ProverActions, forgedAction{cell, plusOne})
	}
	proof, pub := sys.Prove(func(rt *wiop.Runtime) { rt.AssignColumn(p, vec(0, 1, 0, 1, 1, 0, 0, 1)) })
	return innerCase{"program-vk", sys, proof, pub}
}

// TestVerifierProgramVK: the machine checks risc5.ProgramVKChecker, the
// public program VK against the program round's commitment.
func TestVerifierProgramVK(t *testing.T) {
	c := programVKProof(t, -1)
	require.NoError(t, c.sys.Verify(c.proof, c.pub), "the honest proof should verify natively")
	_, err := pcsOuter(t, c).run(c.proof, c.pub)
	require.NoError(t, err, "the honest proof should verify in the machine")

	for _, limb := range []int{0, risc5.NumProgramVK - 1} {
		bad := programVKProof(t, limb)
		require.ErrorIs(t, bad.sys.Verify(bad.proof, bad.pub), risc5.ErrProgramVKMismatch,
			"the program VK check should reject limb %d natively", limb)
		_, err := pcsOuter(t, bad).run(bad.proof, bad.pub)
		require.Error(t, err, "a program VK with limb %d forged should be rejected in the machine", limb)
	}
}
