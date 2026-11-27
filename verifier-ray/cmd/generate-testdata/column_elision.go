package main

import (
	"fmt"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	zigcodegen "github.com/LFDT-Lineth/lineth-monorepo/prover-ray/targets/zig"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop"
	pcscompiler "github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers/pcs"
)

// buildColumnElisionCase builds the ColumnElision fixture: a size-16 static
// module compiled with pcs.WithColumnElision() whose round-0 witness contains:
//   - col 0 (a):   non-zero ramp, opened at shifts 0 and 1       -> ManifestPresent
//   - col 1 (z):   identically zero, opened at shift 0           -> ManifestZero
//   - col 2 (dup): duplicate of a, opened at shifts 0 and 1      -> ManifestAlias(0)
//   - col 3 (out): a*dup + z (= a^2), opened at shift 0          -> ManifestPresent
//
// This gives end-to-end Go-to-Zig coverage of reconstructWithManifest (Zero and
// Alias codes), buildEntryClaims pinning, multi-shift alias routing into
// vanishing, and FRI opening over the reduced (Present-only) layout.
func buildColumnElisionCase() (fixtureCase, zigcodegen.CompiledSystem, error) {
	const source, name = "PCS", "ColumnElision"
	const n = 16

	sys := wiop.NewSystemf("column-elision")
	r0 := sys.NewRound()
	mod := sys.NewSizedModule(sys.Context.Childf("mod"), n, wiop.PaddingDirectionNone)
	colA := mod.NewColumn(sys.Context.Childf("a"), r0)
	colZ := mod.NewColumn(sys.Context.Childf("z"), r0)
	colDup := mod.NewColumn(sys.Context.Childf("dup"), r0)
	colOut := mod.NewColumn(sys.Context.Childf("out"), r0)

	// out = a * dup + z: exercises Present, Alias and Zero columns in one vanishing constraint.
	mod.NewVanishing(
		sys.Context.Childf("prod"),
		wiop.Sub(colOut.View(), wiop.Add(wiop.Mul(colA.View(), colDup.View()), colZ.View())),
	)
	// (a[i+1] - a[i] - 1) + (dup[i+1] - dup[i] - 1) = 0 on rows 0..n-2:
	// opens both a and dup at shifts {0, 1} so dup aliases a across multiple shifts.
	one := wiop.NewConstantField(field.One())
	mod.NewVanishingManual(
		sys.Context.Childf("step"),
		wiop.Add(
			wiop.Sub(colA.View().Shift(1), wiop.Add(colA.View(), one)),
			wiop.Sub(colDup.View().Shift(1), wiop.Add(colDup.View(), one)),
		),
		-1,
	)

	if err := compileFullPipeline(
		sys,
		pcscompiler.WithFRINumQueries(4),
		pcscompiler.WithColumnElision(),
	); err != nil {
		return fixtureCase{}, zigcodegen.CompiledSystem{}, fmt.Errorf("compile %s/%s: %w", source, name, err)
	}
	if err := zigcodegen.AssertAllVerifierActionsHandled(sys); err != nil {
		return fixtureCase{}, zigcodegen.CompiledSystem{}, fmt.Errorf("verifier actions %s/%s: %w", source, name, err)
	}
	compiled, err := zigcodegen.BuildCompiledSystem(sys)
	if err != nil {
		return fixtureCase{}, zigcodegen.CompiledSystem{}, fmt.Errorf("build compiled system %s/%s: %w", source, name, err)
	}
	if len(compiled.Pcs.BatchManifests) == 0 || compiled.Pcs.BatchManifests[0] == nil {
		return fixtureCase{}, zigcodegen.CompiledSystem{}, fmt.Errorf("%s/%s: missing batch-0 manifest", source, name)
	}

	aVals := make([]field.Element, n)
	zVals := make([]field.Element, n)
	outVals := make([]field.Element, n)
	for i := range n {
		v := uint64(i + 1)
		aVals[i].SetUint64(v)
		outVals[i].SetUint64(v * v)
	}
	honestAssign := func(rt *wiop.Runtime) {
		rt.AssignColumn(colA, concreteBase(aVals))
		rt.AssignColumn(colZ, concreteBase(zVals))
		rt.AssignColumn(colDup, concreteBase(aVals))
		rt.AssignColumn(colOut, concreteBase(outVals))
	}

	proof, pub := sys.Prove(honestAssign)
	if err := sys.Verify(proof, pub); err != nil {
		return fixtureCase{}, zigcodegen.CompiledSystem{}, fmt.Errorf("verify %s/%s: %w", source, name, err)
	}

	// Pin that prover-ray actually emitted the expected Present/Zero/Alias/Present
	// manifest codes for round 0; without this guard, a regression that stopped
	// eliding columns would leave the fixture silently testing an unelided proof.
	bm := compiled.Pcs.BatchManifests[0]
	wantCodes := []uint32{
		pcscompiler.ManifestPresent,
		pcscompiler.ManifestZero,
		pcscompiler.ManifestAlias(0),
		pcscompiler.ManifestPresent,
	}
	for k, want := range wantCodes {
		cell := sys.Rounds[bm.Round].Cells[bm.CellStart+k]
		got := proof.Cells[cell.Context.ID].AsBase().Uint64()
		if got != uint64(want) {
			return fixtureCase{}, zigcodegen.CompiledSystem{}, fmt.Errorf(
				"%s/%s: batch-0 manifest[%d] = %d, want %d", source, name, k, got, want,
			)
		}
	}

	honest, err := proofFixtureFromProof(sys, proof, pub, source, name, "honest")
	if err != nil {
		return fixtureCase{}, zigcodegen.CompiledSystem{}, err
	}

	badOut := append([]field.Element(nil), outVals...)
	badOut[0].SetUint64(2)
	invalidAssign := func(rt *wiop.Runtime) {
		rt.AssignColumn(colA, concreteBase(aVals))
		rt.AssignColumn(colZ, concreteBase(zVals))
		rt.AssignColumn(colDup, concreteBase(aVals))
		rt.AssignColumn(colOut, concreteBase(badOut))
	}
	invalid, err := buildProofFixture(sys, invalidAssign, source, name, "invalid")
	if err != nil {
		return fixtureCase{}, zigcodegen.CompiledSystem{}, err
	}

	tc := fixtureCase{
		name:    name,
		pcs:     compiled.Pcs,
		honest:  honest,
		invalid: &invalid,
	}
	return tc, compiled, nil
}
