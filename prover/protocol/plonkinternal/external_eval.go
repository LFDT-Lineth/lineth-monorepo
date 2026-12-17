package plonkinternal

import (
	"fmt"
	"math/big"
	"reflect"

	"github.com/consensys/gnark-crypto/field/koalabear"
	"github.com/consensys/gnark-crypto/field/koalabear/extensions"
	"github.com/consensys/gnark/constraint/solver"
	"github.com/consensys/gnark/frontend"
	"github.com/consensys/gnark/std/math/emulated"
	"github.com/consensys/linea-monorepo/prover/maths/common/smartvectors"
	"github.com/consensys/linea-monorepo/prover/maths/field"
	"github.com/consensys/linea-monorepo/prover/maths/field/fext"
	"github.com/consensys/linea-monorepo/prover/protocol/coin"
	"github.com/consensys/linea-monorepo/prover/protocol/column"
	"github.com/consensys/linea-monorepo/prover/protocol/ifaces"
	"github.com/consensys/linea-monorepo/prover/protocol/wizard"
	sym "github.com/consensys/linea-monorepo/prover/symbolic"
	"github.com/consensys/linea-monorepo/prover/utils/parallel"
)

// This file implements the delegation to the wizard of the evaluation of
// emulated limb polynomials at the random challenge, which gnark's emulated
// arithmetic performs to check its multiplications (see
// [emulated.ChallengeEvaluator]). Computing these evaluations in the PLONK
// circuit costs 8 constraints per limb when the challenge lies in the degree-4
// extension of KoalaBear; it accounts for about 70% of the constraints of the
// precompile circuits.
//
// How it works:
//
//   - gnark calls [externalRangeChecker.EvalAtChallenge] with the limbs and
//     the challenge, which is the circuit's commitment (the wizard coin HCP).
//     The builder returns the claimed evaluation as the output of a hint.
//   - When compiling, the builder appends one row per output coordinate and
//     per limb at the end of the PLONK trace, with all selectors set to zero.
//     These rows place the wires in the L column, in order; copy constraints
//     bind them to their other occurrences.
//   - The wizard draws a coin gamma after L, R and O are committed and checks,
//     for every instance, sum_e gamma^e * r^(s_e) * (P_e(r) - out_e) = 0,
//     where P_e is the limb polynomial of evaluation e, out_e its claimed
//     value and r the HCP coin. This is done with a weight column W and a
//     running-sum column ACC.
//
// Soundness: the limbs are committed (they are inputs of the commitment) before
// r is drawn; the claimed evaluations are committed in L before gamma is drawn.
// If any claimed evaluation is wrong, the sum is a non-zero polynomial in gamma
// of degree at most the number of evaluations.

// Compile-time check that the builder delegates the evaluation of emulated
// limb polynomials at the challenge.
var _ emulated.ChallengeEvaluator = &externalRangeChecker{}

func init() {
	solver.RegisterHint(evalAtChallengeHint)
}

// ExternalChecks lists what a circuit delegates to the wizard; it is returned
// by the getter of [NewExternalRangeCheckerBuilder] after compilation.
type ExternalChecks struct {
	RangeChecks []RangeCheckedWire
	EvalRows    []EvalRow
}

// EvalRow describes a row appended to the PLONK trace for the delegated
// evaluations. The wire of the row is in the L column.
type EvalRow struct {
	Row int
	// Start is set on the first row of an evaluation (its first output).
	Start bool
	// Out is the output coordinate (0..3) held by the row, or -1 for a limb.
	Out int
	// LimbIndex is the index of the limb held by the row (for limbs only).
	LimbIndex int
	// Coeff is c such that the limb equals c times the wire (limbs only).
	Coeff field.Element
	// Power is m such that the evaluation point is the m-th power of the
	// commitment coin (limbs only).
	Power int
}

// externalEval records a call to [externalRangeChecker.EvalAtChallenge]: Out
// is claimed to be the evaluation of the polynomial with coefficients Limbs
// at the extension field point Challenge.
type externalEval struct {
	Limbs []frontend.Variable
	Out   []frontend.Variable
	// Power is m such that the challenge is the m-th power of the
	// commitment.
	Power int
}

// EvalAtChallenge implements [emulated.ChallengeEvaluator]. It returns the
// evaluation as the output of a hint; the evaluation is recorded so that its
// correctness can be enforced by the wizard.
func (builder *externalRangeChecker) EvalAtChallenge(limbs []frontend.Variable, challenge []frontend.Variable) ([]frontend.Variable, bool) {
	if len(challenge) != fext.ExtensionDegree {
		panic(fmt.Sprintf("expected a degree-4 extension challenge, got %d coordinates", len(challenge)))
	}
	// Constant limbs (e.g. the limbs of the emulated modulus) have no wire
	// that the wizard could read: let gnark evaluate them with constraints.
	for _, l := range limbs {
		if _, isConst := builder.Builder.Compiler().ConstantValue(l); isConst {
			return nil, false
		}
	}
	// The wizard enforces the evaluation at power m of the commitment coin
	// of the circuit, where m is given by the multicommitter. Calls with the
	// same power must use the same challenge.
	m := builder.challengePower
	if m < 1 {
		panic("delegated evaluation outside of a wide commitment callback")
	}
	if builder.challenges == nil {
		builder.challenges = map[int][]frontend.Variable{}
	}
	if prev, ok := builder.challenges[m]; !ok {
		builder.challenges[m] = challenge
	} else if !reflect.DeepEqual(prev, challenge) {
		panic("delegated evaluations with the same challenge power use different challenges")
	}

	inputs := make([]frontend.Variable, 0, len(challenge)+len(limbs))
	inputs = append(inputs, challenge...)
	inputs = append(inputs, limbs...)
	out, err := builder.Builder.Compiler().NewHint(evalAtChallengeHint, fext.ExtensionDegree, inputs...)
	if err != nil {
		panic(err)
	}
	builder.evals = append(builder.evals, externalEval{Limbs: limbs, Out: out, Power: m})
	return out, true
}

// SetWideChallengePower implements [multicommit.WideChallengeIndexer]: the
// challenge of the next wide commitment callback is the m-th power of the
// commitment.
func (builder *externalRangeChecker) SetWideChallengePower(m int) {
	builder.challengePower = m
}

// appendEvalRows appends the rows holding the outputs and the limbs of the
// delegated evaluations to the PLONK trace and returns their layout.
func (builder *externalRangeChecker) appendEvalRows() ([]EvalRow, error) {
	var (
		vars   []frontend.Variable
		layout []EvalRow
	)
	for _, e := range builder.evals {
		for k := range e.Out {
			layout = append(layout, EvalRow{Start: k == 0, Out: k})
			vars = append(vars, e.Out[k])
		}
		for j := range e.Limbs {
			layout = append(layout, EvalRow{Out: -1, LimbIndex: j, Power: e.Power})
			vars = append(vars, e.Limbs[j])
		}
	}
	if len(vars) == 0 {
		return nil, nil
	}
	rows, coeffs, err := builder.Builder.AppendWireRows(vars)
	if err != nil {
		return nil, err
	}
	for i := range layout {
		layout[i].Row = rows[i]
		layout[i].Coeff.SetBigInt(coeffs[i])
		if i > 0 && rows[i] != rows[i-1]+1 {
			return nil, fmt.Errorf("evaluation rows are not contiguous")
		}
		if layout[i].Out >= 0 && !layout[i].Coeff.IsOne() {
			return nil, fmt.Errorf("evaluation output with a coefficient")
		}
	}
	return layout, nil
}

// evalAtChallengeHint computes sum_i limbs[i] * x^i in the degree-4 extension
// of KoalaBear. The inputs are the 4 coordinates of x followed by the limbs.
func evalAtChallengeHint(_ *big.Int, inputs []*big.Int, outputs []*big.Int) error {
	var x, acc extensions.E4
	x.B0.A0.SetBigInt(inputs[0])
	x.B0.A1.SetBigInt(inputs[1])
	x.B1.A0.SetBigInt(inputs[2])
	x.B1.A1.SetBigInt(inputs[3])
	limbs := inputs[4:]
	for i := len(limbs) - 1; i >= 0; i-- {
		var l koalabear.Element
		l.SetBigInt(limbs[i])
		acc.Mul(&acc, &x)
		acc.B0.A0.Add(&acc.B0.A0, &l)
	}
	acc.B0.A0.BigInt(outputs[0])
	acc.B0.A1.BigInt(outputs[1])
	acc.B1.A0.BigInt(outputs[2])
	acc.B1.A1.BigInt(outputs[3])
	if evalAtChallengeHintFault != nil {
		evalAtChallengeHintFault(outputs)
	}
	return nil
}

// evalAtChallengeHintFault is a test hook simulating a dishonest prover: when
// set, it may alter the claimed evaluations.
var evalAtChallengeHintFault func(outputs []*big.Int)

// extBasis returns the k-th element of the basis of the degree-4 extension,
// in the order used by gnark to flatten extension elements.
func extBasis(k int) fext.Element {
	c := [4]uint64{}
	c[k] = 1
	return fext.NewFromUint(c[0], c[1], c[2], c[3])
}

// ExternalEvalProverAction assigns the weight and running-sum columns that
// enforce the delegated evaluations.
type ExternalEvalProverAction struct {
	L        []ifaces.Column
	W, Acc   []ifaces.Column
	R, Gamma coin.Info
	Start    ifaces.Column
	// Step[m-1] marks the limbs (but the first) of the evaluations at the
	// m-th power of R.
	Step       []ifaces.Column
	LimbCoeff  ifaces.Column
	OutSel     [fext.ExtensionDegree]ifaces.Column
	Activators []ifaces.Column
}

// addExternalEvalConstraint registers the wizard constraints enforcing the
// delegated evaluations. It must be called after the gate columns (L, R, O)
// and the commitment coin are declared.
func (ctx *CompilationCtx) addExternalEvalConstraint() {

	if len(ctx.externalEvalRows) == 0 {
		return
	}
	if !ctx.HasCommitment() {
		panic("delegated evaluations require the circuit to have a commitment")
	}

	var (
		nbRow     = ctx.DomainSize()
		start     = make([]field.Element, nbRow)
		step      [][]field.Element
		limbCoeff = make([]field.Element, nbRow)
		outSel    [fext.ExtensionDegree][]field.Element
		// The coefficients are assigned at Round+1 (after HCP); gamma must be
		// drawn after they are committed.
		round = ctx.Round + 2
	)
	for k := range outSel {
		outSel[k] = make([]field.Element, nbRow)
	}
	for _, er := range ctx.externalEvalRows {
		if er.Row == 0 {
			panic("delegated evaluation rows cannot start at row 0")
		}
		switch {
		case er.Start:
			start[er.Row].SetOne()
		case er.Out < 0 && er.LimbIndex > 0:
			for len(step) < er.Power {
				step = append(step, make([]field.Element, nbRow))
			}
			step[er.Power-1][er.Row].SetOne()
		}
		if er.Out >= 0 {
			outSel[er.Out][er.Row].SetOne()
		} else {
			limbCoeff[er.Row] = er.Coeff
		}
	}

	pa := &ExternalEvalProverAction{
		L:          ctx.Columns.L,
		R:          ctx.Columns.Hcp,
		Gamma:      ctx.comp.InsertCoin(round, coin.Name(ctx.Sprintf("EXT_EVAL_GAMMA")), coin.FieldExt),
		Start:      ctx.comp.InsertPrecomputed(ctx.colIDf("EXT_EVAL_START"), smartvectors.NewRegular(start)),
		LimbCoeff:  ctx.comp.InsertPrecomputed(ctx.colIDf("EXT_EVAL_LIMB_COEFF"), smartvectors.NewRegular(limbCoeff)),
		Activators: ctx.Columns.Activators,
		W:          make([]ifaces.Column, len(ctx.Columns.L)),
		Acc:        make([]ifaces.Column, len(ctx.Columns.L)),
	}
	for k := range outSel {
		pa.OutSel[k] = ctx.comp.InsertPrecomputed(ctx.colIDf("EXT_EVAL_OUT_%v", k), smartvectors.NewRegular(outSel[k]))
	}
	pa.Step = make([]ifaces.Column, len(step))
	for m := range step {
		pa.Step[m] = ctx.comp.InsertPrecomputed(ctx.colIDf("EXT_EVAL_STEP_%v", m+1), smartvectors.NewRegular(step[m]))
	}

	// weight of the value in L at each row: the limb coefficient for limbs,
	// minus the basis element for the outputs.
	rowWeight := sym.NewVariable(pa.LimbCoeff)
	for k := range pa.OutSel {
		rowWeight = sym.Sub(rowWeight, sym.Mul(pa.OutSel[k], extBasis(k)))
	}
	// multiplier from the previous row of W: gamma at the start of an
	// evaluation, r^m between two consecutive limbs of an evaluation at r^m
	// and 1 otherwise.
	var (
		mult    = sym.Mul(pa.Start, pa.Gamma)
		notStep = sym.Sub(1, pa.Start)
		rPow    = sym.NewVariable(pa.R)
	)
	for m := range pa.Step {
		if m > 0 {
			rPow = sym.Mul(rPow, pa.R)
		}
		mult = sym.Add(mult, sym.Mul(pa.Step[m], rPow))
		notStep = sym.Sub(notStep, pa.Step[m])
	}
	mult = sym.Add(mult, notStep)

	for i := range ctx.Columns.L {
		pa.W[i] = ctx.comp.InsertCommit(round, ctx.colIDf("EXT_EVAL_W_%v", i), nbRow, false)
		pa.Acc[i] = ctx.comp.InsertCommit(round, ctx.colIDf("EXT_EVAL_ACC_%v", i), nbRow, false)

		var (
			w, acc, l = pa.W[i], pa.Acc[i], ctx.Columns.L[i]
			term      = sym.Mul(l, w, rowWeight)
		)

		ctx.comp.InsertLocal(round, ctx.queryIDf("EXT_EVAL_W_INIT_%v", i), sym.Sub(w, 1))
		ctx.comp.InsertGlobal(round, ctx.queryIDf("EXT_EVAL_W_%v", i),
			sym.Sub(w, sym.Mul(column.Shift(w, -1), mult)))

		ctx.comp.InsertLocal(round, ctx.queryIDf("EXT_EVAL_ACC_INIT_%v", i), sym.Sub(acc, term))
		ctx.comp.InsertGlobal(round, ctx.queryIDf("EXT_EVAL_ACC_%v", i),
			sym.Sub(acc, column.Shift(acc, -1), term))
		ctx.comp.InsertLocal(round, ctx.queryIDf("EXT_EVAL_ACC_FINAL_%v", i), sym.NewVariable(column.Shift(acc, -1)))
	}

	ctx.comp.RegisterProverAction(round, pa)
}

// Run implements [wizard.ProverAction].
func (pa *ExternalEvalProverAction) Run(run *wizard.ProverRuntime) {

	var (
		r      = run.GetRandomCoinFieldExt(pa.R.Name)
		gamma  = run.GetRandomCoinFieldExt(pa.Gamma.Name)
		start  = pa.Start.GetColAssignment(run).IntoRegVecSaveAlloc()
		step   = make([][]field.Element, len(pa.Step))
		rPow   = make([]fext.Element, len(pa.Step))
		lcoeff = pa.LimbCoeff.GetColAssignment(run).IntoRegVecSaveAlloc()
		outSel [fext.ExtensionDegree][]field.Element
		basis  [fext.ExtensionDegree]fext.Element
		nbRow  = len(start)
	)
	for k := range outSel {
		outSel[k] = pa.OutSel[k].GetColAssignment(run).IntoRegVecSaveAlloc()
		basis[k] = extBasis(k)
	}
	for m := range pa.Step {
		step[m] = pa.Step[m].GetColAssignment(run).IntoRegVecSaveAlloc()
		if m == 0 {
			rPow[m] = r
		} else {
			rPow[m].Mul(&rPow[m-1], &r)
		}
	}

	// The weights do not depend on the instance.
	w := make([]fext.Element, nbRow)
	weight := make([]fext.Element, nbRow)
	for row := 0; row < nbRow; row++ {
		switch {
		case row == 0:
			w[row].SetOne()
		case start[row].IsOne():
			w[row].Mul(&w[row-1], &gamma)
		default:
			w[row] = w[row-1]
			for m := range step {
				if step[m][row].IsOne() {
					w[row].Mul(&w[row-1], &rPow[m])
				}
			}
		}
		weight[row] = fext.Lift(lcoeff[row])
		for k := range outSel {
			if outSel[k][row].IsOne() {
				weight[row].Sub(&weight[row], &basis[k])
			}
		}
		weight[row].Mul(&weight[row], &w[row])
	}

	parallel.Execute(len(pa.L), func(startI, stopI int) {
		for i := startI; i < stopI; i++ {
			l := pa.L[i].GetColAssignment(run).IntoRegVecSaveAlloc()
			acc := make([]fext.Element, nbRow)
			for row := 0; row < nbRow; row++ {
				var t fext.Element
				t.MulByElement(&weight[row], &l[row])
				if row > 0 {
					acc[row].Add(&acc[row-1], &t)
				} else {
					acc[row] = t
				}
			}
			run.AssignColumn(pa.W[i].GetColID(), smartvectors.NewRegularExt(w))
			run.AssignColumn(pa.Acc[i].GetColID(), smartvectors.NewRegularExt(acc))
		}
	})
}
