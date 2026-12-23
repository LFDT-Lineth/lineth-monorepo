package ecarith

import (
	"fmt"
	"math/big"
	"testing"

	"github.com/consensys/gnark-crypto/ecc/bn254"
	"github.com/consensys/gnark-crypto/ecc/bn254/fp"
	multisethashing "github.com/consensys/linea-monorepo/prover/crypto/multisethashing_koalabear"
	"github.com/consensys/linea-monorepo/prover/maths/common/smartvectors"
	"github.com/consensys/linea-monorepo/prover/maths/field"
	"github.com/consensys/linea-monorepo/prover/maths/field/fext"
	"github.com/consensys/linea-monorepo/prover/protocol/accessors"
	"github.com/consensys/linea-monorepo/prover/protocol/compiler/dummy"
	"github.com/consensys/linea-monorepo/prover/protocol/dedicated/plonk"
	"github.com/consensys/linea-monorepo/prover/protocol/distributed"
	"github.com/consensys/linea-monorepo/prover/protocol/distributed/pragmas"
	"github.com/consensys/linea-monorepo/prover/protocol/ifaces"
	"github.com/consensys/linea-monorepo/prover/protocol/limbs"
	"github.com/consensys/linea-monorepo/prover/protocol/query"
	"github.com/consensys/linea-monorepo/prover/protocol/wizard"
	"github.com/consensys/linea-monorepo/prover/utils/csvtraces"
	"github.com/consensys/linea-monorepo/prover/zkevm/prover/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// srcSize is the size of the ecdata source columns.
const srcSize = 4096

func plonkOptions() []query.PlonkOption {
	return []query.PlonkOption{query.PlonkRangeCheckOption(16, 1, true)}
}

type ecAddCase struct {
	name     string
	nbCalls  int
	doubling bool // P + P with P = G1, else P + Q with P != Q
	corrupt  bool // add 1 to the last result (checks that the constraints bite)
}

// TestEcAdd_Regression_FlattenMaskPadding segments the ECADD module so that
// BN-EC-OPS needs more than one segment once there are more than 28 calls. The
// last ecdata row is then an ECADD row and, without a zero-padding pragma on
// the flatten mask, the extra segments repeat its last value (1).
func TestEcAdd_Regression_FlattenMaskPadding(t *testing.T) {
	for _, tc := range []ecAddCase{
		{name: "28_doubling", nbCalls: 28, doubling: true},
		{name: "29_doubling", nbCalls: 29, doubling: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wiop, assign, ecAdd := buildEcAddWizard(tc)
			runDistributed(t, wiop, assign, ecAdd.FlattenLimbs,
				ecAdd.AlignedGnarkData, ecAdd.EcDataAddSource.CsEcAdd)
		})
	}
}

// TestEcAdd_CorruptedResult checks, without segmentation, that the ECADD
// constraints reject a wrong result.
func TestEcAdd_CorruptedResult(t *testing.T) {
	tc := ecAddCase{name: "29_distinct_corrupt", nbCalls: 29, corrupt: true}
	wiop, assign, _ := buildEcAddWizard(tc)
	dummy.Compile(wiop)
	err := wizard.Verify(wiop, wizard.Prove(wiop, assign))
	require.Error(t, err, "a corrupted ECADD result must be rejected")
	t.Logf("rejected with: %v", err)
}

// TestEcMul_Regression_FlattenMaskPadding repeats the ecmul_test.csv row so
// that BN-EC-OPS needs more than one segment once there are more than 48
// calls, with the last ecdata row an ECMUL row.
func TestEcMul_Regression_FlattenMaskPadding(t *testing.T) {
	ct := csvtraces.MustOpenCsvFile("testdata/ecmul_test.csv")
	for _, n := range []int{48, 49} {
		t.Run(fmt.Sprintf("%v_calls", n), func(t *testing.T) {
			var cs, limb, index, isData, isRes []*big.Int
			for i := 0; i < n; i++ {
				cs = append(cs, ct.GetBigInt("CS_MUL")...)
				limb = append(limb, ct.GetBigInt("LIMB")...)
				index = append(index, ct.GetBigInt("INDEX")...)
				isData = append(isData, ct.GetBigInt("IS_DATA")...)
				isRes = append(isRes, ct.GetBigInt("IS_RES")...)
			}
			var (
				src   *EcDataMulSource
				ecMul *EcMul
			)
			wiop := wizard.Compile(func(b *wizard.Builder) {
				src = &EcDataMulSource{
					CsEcMul: b.RegisterCommit("ecdata.CIRCUIT_SELECTOR_ECMUL", srcSize),
					Index:   b.RegisterCommit("ecdata.INDEX", srcSize),
					IsData:  b.RegisterCommit("ecdata.IS_ECMUL_DATA", srcSize),
					IsRes:   b.RegisterCommit("ecdata.IS_ECMUL_RESULT", srcSize),
					Limbs:   limbs.NewUint128Le(b.CompiledIOP, "ecdata.LIMB", srcSize),
				}
				markLeftPadded(src.Limbs, src.CsEcMul, src.Index, src.IsData, src.IsRes)
				limits := &Limits{NbInputInstances: 6, NbCircuitInstances: 16}
				ecMul = newEcMul(b.CompiledIOP, limits, src, plonkOptions())
			})
			assign := func(run *wizard.ProverRuntime) {
				assignCol(run, src.CsEcMul, leftPad(cs))
				assignCol(run, src.Index, leftPad(index))
				assignCol(run, src.IsData, leftPad(isData))
				assignCol(run, src.IsRes, leftPad(isRes))
				src.Limbs.ToBigEndianLimbs().AssignAndZeroPadsBigInts(run, leftPad(limb))
				ecMul.Assign(run)
			}
			runDistributed(t, wiop, assign, ecMul.FlattenLimbs, ecMul.AlignedGnarkData, src.CsEcMul)
		})
	}
}

func g1Mul(k int64) bn254.G1Affine {
	_, _, g1, _ := bn254.Generators()
	var r bn254.G1Affine
	r.ScalarMultiplication(&g1, big.NewInt(k))
	return r
}

func splitHiLo(x fp.Element) (hi, lo *big.Int) {
	b := x.BigInt(new(big.Int))
	mask := new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 128), big.NewInt(1))
	return new(big.Int).Rsh(b, 128), new(big.Int).And(b, mask)
}

// buildRows returns ecdata-like rows (CS, LIMB, INDEX, IS_DATA, IS_RES), 12
// per ECADD call.
func buildRows(tc ecAddCase) (cs, limb, index, isData, isRes []*big.Int) {
	for i := 0; i < tc.nbCalls; i++ {
		var p, q bn254.G1Affine
		if tc.doubling {
			p, q = g1Mul(1), g1Mul(1)
		} else {
			p, q = g1Mul(int64(2*i+1)), g1Mul(int64(2*i+2))
		}
		var r bn254.G1Affine
		r.Add(&p, &q)
		if tc.corrupt && i == tc.nbCalls-1 {
			var one fp.Element
			one.SetOne()
			r.Y.Add(&r.Y, &one)
		}
		for k, v := range []fp.Element{p.X, p.Y, q.X, q.Y, r.X, r.Y} {
			hi, lo := splitHiLo(v)
			for j, l := range []*big.Int{hi, lo} {
				pos := 2*k + j
				cs = append(cs, big.NewInt(1))
				limb = append(limb, l)
				if pos < 8 {
					index = append(index, big.NewInt(int64(pos)))
					isData = append(isData, big.NewInt(1))
					isRes = append(isRes, big.NewInt(0))
				} else {
					index = append(index, big.NewInt(int64(pos-8)))
					isData = append(isData, big.NewInt(0))
					isRes = append(isRes, big.NewInt(1))
				}
			}
		}
	}
	return
}

// leftPad left-pads v with zeros to srcSize, as the arithmetization does.
func leftPad(v []*big.Int) []*big.Int {
	res := make([]*big.Int, 0, srcSize)
	for i := 0; i < srcSize-len(v); i++ {
		res = append(res, big.NewInt(0))
	}
	return append(res, v...)
}

// markLeftPadded marks the source columns left-padded, as the arithmetization
// does.
func markLeftPadded(l limbs.Uint128Le, cols ...ifaces.Column) {
	for _, c := range append(cols, l.GetLimbs()...) {
		pragmas.MarkLeftPadded(c)
	}
}

func assignCol(run *wizard.ProverRuntime, col ifaces.Column, v []*big.Int) {
	fv := make([]field.Element, len(v))
	for i := range v {
		fv[i].SetBigInt(v[i])
	}
	run.AssignColumn(col.GetColID(), smartvectors.RightZeroPadded(fv, col.Size()))
}

func buildEcAddWizard(tc ecAddCase) (*wizard.CompiledIOP, func(run *wizard.ProverRuntime), *EcAdd) {
	limits := &Limits{NbInputInstances: 28, NbCircuitInstances: 16}
	var (
		src   *EcDataAddSource
		ecAdd *EcAdd
	)
	cs, limb, index, isData, isRes := buildRows(tc)
	wiop := wizard.Compile(func(b *wizard.Builder) {
		src = &EcDataAddSource{
			CsEcAdd: b.RegisterCommit("ecdata.CIRCUIT_SELECTOR_ECADD", srcSize),
			Index:   b.RegisterCommit("ecdata.INDEX", srcSize),
			IsData:  b.RegisterCommit("ecdata.IS_ECADD_DATA", srcSize),
			IsRes:   b.RegisterCommit("ecdata.IS_ECADD_RESULT", srcSize),
			Limbs:   limbs.NewUint128Le(b.CompiledIOP, "ecdata.LIMB", srcSize),
		}
		markLeftPadded(src.Limbs, src.CsEcAdd, src.Index, src.IsData, src.IsRes)
		ecAdd = newEcAdd(b.CompiledIOP, limits, src, plonkOptions())
	})
	assign := func(run *wizard.ProverRuntime) {
		assignCol(run, src.CsEcAdd, leftPad(cs))
		assignCol(run, src.Index, leftPad(index))
		assignCol(run, src.IsData, leftPad(isData))
		assignCol(run, src.IsRes, leftPad(isRes))
		src.Limbs.ToBigEndianLimbs().AssignAndZeroPadsBigInts(run, leftPad(limb))
		ecAdd.Assign(run)
	}
	return wiop, assign, ecAdd
}

// runDistributed segments the wizard with the BN-EC-OPS advices of
// zkevm/limitless.go, runs every GL and LPP segment and checks that the
// cross-segment accumulators cancel.
func runDistributed(
	t *testing.T,
	wiop *wizard.CompiledIOP,
	assign func(run *wizard.ProverRuntime),
	flatten *common.FlattenColumn,
	aligned *plonk.Alignment,
	srcMask ifaces.Column,
) {
	disc := &distributed.StandardModuleDiscoverer{
		TargetWeight: 1 << 28,
		Advices: []*distributed.ModuleDiscoveryAdvice{
			{BaseSize: flatten.Size, Cluster: "BN-EC-OPS", Regexp: `^ecdata\..*FLATTEN`},
			{BaseSize: 4096, Cluster: "BN-EC-OPS", Regexp: `^ecdata\.`},
			{BaseSize: 4096, Cluster: "BN-EC-OPS", Column: aligned.IsActive},
			distributed.SameSizeAdvice("STATIC", aligned.ActualCircuitInputMask.PatternPrecomp),
			{BaseSize: 4096, Cluster: "BN-EC-OPS", Regexp: `^(?!.*(_PATTERN$|_PATTERNPOS|TABLE_REPEATED)).*`},
		},
	}
	dw := distributed.DistributeWizard(wiop, disc)
	dummy.Compile(dw.Bootstrapper)
	for i := range dw.GLs {
		dummy.CompileAtProverLvl()(dw.GLs[i].Wiop)
		addDummyLPPMerkleRoots(dw.GLs[i].Wiop)
	}
	for i := range dw.LPPs {
		dummy.CompileAtProverLvl()(dw.LPPs[i].Wiop)
		addDummyLPPMerkleRoots(dw.LPPs[i].Wiop)
	}
	runBoot := wizard.RunProver(dw.Bootstrapper, assign, false)
	require.NoError(t, wizard.Verify(dw.Bootstrapper, runBoot.ExtractProof()),
		"the bootstrapper should verify")

	logSelectedRowsPerSegment(t, runBoot, dw.Disc,
		flatten.Mask, srcMask, aligned.ActualCircuitInputMask.Natural)

	witnessGLs, witnessLPPs := distributed.SegmentRuntime(runBoot, dw.Disc,
		dw.BlueprintGLs, dw.BlueprintLPPs, field.Octuplet{})
	var (
		allGrandProduct     = fext.One()
		allLogDerivativeSum = fext.Element{}
		allHornerSum        = fext.Element{}
		generalMSet         = multisethashing.MSetHash{}
	)
	for i, w := range witnessGLs {
		var moduleGL *distributed.ModuleGL
		for k := range dw.ModuleNames {
			if dw.ModuleNames[k] == w.ModuleName {
				moduleGL = dw.GLs[k]
			}
		}
		require.NotNil(t, moduleGL, "GL segment %v should have a module (%v)", i, w.ModuleName)
		run := wizard.RunProver(moduleGL.Wiop, moduleGL.GetMainProverStep(w), false)
		verRun, err := wizard.VerifyWithRuntime(moduleGL.Wiop, run.ExtractProof(), false)
		if !assert.NoError(t, err, "GL segment %v (module=%v) should verify", i, w.ModuleName) {
			continue
		}
		generalMSet.Add(multisethashing.MSetHash(distributed.GetPublicInputList(verRun,
			distributed.GeneralMultiSetPublicInputBase, multisethashing.MSetHashSize)))
	}
	for i, w := range witnessLPPs {
		moduleLPP := dw.LPPs[w.ModuleIndex]
		w.InitialFiatShamirState = field.NewOctupletFromStrings([8]string{"1", "2", "3", "4", "5", "6", "7", "8"})
		run := wizard.RunProver(moduleLPP.Wiop, moduleLPP.GetMainProverStep(w), false)
		verRun, err := wizard.VerifyWithRuntime(moduleLPP.Wiop, run.ExtractProof(), false)
		if !assert.NoError(t, err, "LPP segment %v (module=%v) should verify", i, w.ModuleName) {
			continue
		}
		generalMSet.Add(multisethashing.MSetHash(distributed.GetPublicInputList(verRun,
			distributed.GeneralMultiSetPublicInputBase, multisethashing.MSetHashSize)))
		logDerivativeSum := verRun.GetPublicInput(distributed.LogDerivativeSumPublicInput).Ext
		grandProduct := verRun.GetPublicInput(distributed.GrandProductPublicInput).Ext
		hornerSum := verRun.GetPublicInput(distributed.HornerPublicInput).Ext
		allGrandProduct.Mul(&allGrandProduct, &grandProduct)
		allLogDerivativeSum.Add(&allLogDerivativeSum, &logDerivativeSum)
		allHornerSum.Add(&allHornerSum, &hornerSum)
	}
	assert.True(t, allHornerSum.IsZero(),
		"horner sum does not cancel: %v", allHornerSum.String())
	assert.True(t, allLogDerivativeSum.IsZero(),
		"log-derivative sum does not cancel: %v", allLogDerivativeSum.String())
	assert.True(t, allGrandProduct.IsOne(),
		"grand product does not cancel: %v", allGrandProduct.String())
	assert.True(t, generalMSet.IsEmpty(), "general multiset does not cancel")
}

// logSelectedRowsPerSegment logs the number of non-zero rows of each column in
// each BN-EC-OPS segment.
func logSelectedRowsPerSegment(
	t *testing.T,
	runBoot *wizard.ProverRuntime,
	disc *distributed.StandardModuleDiscoverer,
	cols ...ifaces.Column,
) {
	nbSeg := distributed.NbSegmentOfModule(runBoot, disc, "BN-EC-OPS")
	for _, col := range cols {
		line := fmt.Sprintf("%v selected rows per segment:", col.GetColID())
		for seg := 0; seg < nbSeg; seg++ {
			sv, n := distributed.SegmentOfColumn(runBoot, disc, col, seg, nbSeg), 0
			for k := 0; k < sv.Len(); k++ {
				if v := sv.Get(k); !v.IsZero() {
					n++
				}
			}
			line += fmt.Sprintf(" [%v]=%v", seg, n)
		}
		t.Log(line)
	}
}

func addDummyLPPMerkleRoots(comp *wizard.CompiledIOP) {
	for j := range 8 {
		comp.InsertPublicInput(fmt.Sprintf("LPP_COLUMNS_MERKLE_ROOTS_0_%d", j), accessors.NewConstant(field.Zero()))
	}
}
