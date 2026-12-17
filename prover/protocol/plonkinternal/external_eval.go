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
//   - When compiling, the builder appends rows at the end of the PLONK trace
//     holding the output coordinates and the limbs, three per row (in L, R
//     and O), with all selectors set to zero. Copy constraints bind these
//     wires to their other occurrences.
//   - The wizard draws a coin gamma after L, R and O are committed and checks,
//     for every instance, sum_e gamma^e * r^(s_e) * (P_e(r) - out_e) = 0,
//     where P_e is the limb polynomial of evaluation e, out_e its claimed
//     value and r the HCP coin. This is done with weight columns W_L, W_R and
//     W_O shared by all instances, and a running-sum column ACC per instance.
//     The entries are read in the order L, R, O of each row, then the next
//     row.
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

// EvalRow describes an entry appended to the PLONK trace for the delegated
// evaluations: a wire at position Slot (0, 1, 2 for L, R, O) of row Row.
type EvalRow struct {
	Row  int
	Slot int
	// Start is set on the first entry of an evaluation (its first output).
	Start bool
	// Out is the output coordinate (0..3) held by the entry, or -1 for a limb.
	Out int
	// LimbIndex is the index of the limb held by the entry (for limbs only).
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
	rows, slots, coeffs, err := builder.Builder.AppendWireRows(vars)
	if err != nil {
		return nil, err
	}
	for i := range layout {
		layout[i].Row, layout[i].Slot = rows[i], slots[i]
		layout[i].Coeff.SetBigInt(coeffs[i])
		if i > 0 && 3*rows[i]+slots[i] != 3*rows[i-1]+slots[i-1]+1 {
			return nil, fmt.Errorf("evaluation entries are not contiguous")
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

// evalSlotCols are the precomputed columns describing the entries in one of
// the L, R and O positions of the appended rows.
type evalSlotCols struct {
	Start ifaces.Column
	// Step[m-1] marks the limbs (but the first) of the evaluations at the
	// m-th power of R.
	Step      []ifaces.Column
	LimbCoeff ifaces.Column
	OutSel    [fext.ExtensionDegree]ifaces.Column
}

// ExternalEvalProverAction assigns the weight and running-sum columns that
// enforce the delegated evaluations.
type ExternalEvalProverAction struct {
	// LRO[s][i] is the L, R or O column (s = 0, 1, 2) of instance i.
	LRO [3][]ifaces.Column
	// W[s] is the weight of the entries in position s. It is shared by the
	// instances.
	W        [3]ifaces.Column
	Acc      []ifaces.Column
	R, Gamma coin.Info
	Slots    [3]evalSlotCols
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

	type slotVecs struct {
		start, limbCoeff []field.Element
		step             [][]field.Element
		outSel           [fext.ExtensionDegree][]field.Element
	}

	var (
		nbRow    = ctx.DomainSize()
		vecs     [3]slotVecs
		maxPower = 0
		// L, R and O are assigned at Round+1 (after HCP); gamma must be drawn
		// after they are committed.
		round = ctx.Round + 2
	)
	for _, er := range ctx.externalEvalRows {
		maxPower = max(maxPower, er.Power)
	}
	for s := range vecs {
		vecs[s].start = make([]field.Element, nbRow)
		vecs[s].limbCoeff = make([]field.Element, nbRow)
		vecs[s].step = make([][]field.Element, maxPower)
		for m := range vecs[s].step {
			vecs[s].step[m] = make([]field.Element, nbRow)
		}
		for k := range vecs[s].outSel {
			vecs[s].outSel[k] = make([]field.Element, nbRow)
		}
	}
	for _, er := range ctx.externalEvalRows {
		if er.Row == 0 {
			panic("delegated evaluation rows cannot start at row 0")
		}
		v := &vecs[er.Slot]
		switch {
		case er.Start:
			v.start[er.Row].SetOne()
		case er.Out < 0 && er.LimbIndex > 0:
			v.step[er.Power-1][er.Row].SetOne()
		}
		if er.Out >= 0 {
			v.outSel[er.Out][er.Row].SetOne()
		} else {
			v.limbCoeff[er.Row] = er.Coeff
		}
	}

	pa := &ExternalEvalProverAction{
		LRO:   [3][]ifaces.Column{ctx.Columns.L, ctx.Columns.R, ctx.Columns.O},
		R:     ctx.Columns.Hcp,
		Gamma: ctx.comp.InsertCoin(round, coin.Name(ctx.Sprintf("EXT_EVAL_GAMMA")), coin.FieldExt),
		Acc:   make([]ifaces.Column, len(ctx.Columns.L)),
	}

	var (
		mult   [3]*sym.Expression
		weight [3]*sym.Expression
	)
	for s := range pa.Slots {
		sc := &pa.Slots[s]
		sc.Start = ctx.comp.InsertPrecomputed(ctx.colIDf("EXT_EVAL_START_%v", s), smartvectors.NewRegular(vecs[s].start))
		sc.LimbCoeff = ctx.comp.InsertPrecomputed(ctx.colIDf("EXT_EVAL_LIMB_COEFF_%v", s), smartvectors.NewRegular(vecs[s].limbCoeff))
		for k := range sc.OutSel {
			sc.OutSel[k] = ctx.comp.InsertPrecomputed(ctx.colIDf("EXT_EVAL_OUT_%v_%v", s, k), smartvectors.NewRegular(vecs[s].outSel[k]))
		}
		sc.Step = make([]ifaces.Column, maxPower)
		for m := range sc.Step {
			sc.Step[m] = ctx.comp.InsertPrecomputed(ctx.colIDf("EXT_EVAL_STEP_%v_%v", s, m+1), smartvectors.NewRegular(vecs[s].step[m]))
		}

		// weight of the entry: the limb coefficient for limbs, minus the
		// basis element for the outputs.
		weight[s] = sym.NewVariable(sc.LimbCoeff)
		for k := range sc.OutSel {
			weight[s] = sym.Sub(weight[s], sym.Mul(sc.OutSel[k], extBasis(k)))
		}

		// multiplier from the weight of the previous entry: gamma at the
		// start of an evaluation, r^m between two consecutive limbs of an
		// evaluation at r^m and 1 otherwise.
		var (
			notStep = sym.Sub(1, sc.Start)
			rPow    = sym.NewVariable(pa.R)
		)
		mult[s] = sym.Mul(sc.Start, pa.Gamma)
		for m := range sc.Step {
			if m > 0 {
				rPow = sym.Mul(rPow, pa.R)
			}
			mult[s] = sym.Add(mult[s], sym.Mul(sc.Step[m], rPow))
			notStep = sym.Sub(notStep, sc.Step[m])
		}
		mult[s] = sym.Add(mult[s], notStep)

		pa.W[s] = ctx.comp.InsertCommit(round, ctx.colIDf("EXT_EVAL_W_%v", s), nbRow, false)
	}

	// W_L follows W_O of the previous row; W_R and W_O follow the previous
	// position of the same row. Row 0 holds no entry, so its weights are 1.
	ctx.comp.InsertLocal(round, ctx.queryIDf("EXT_EVAL_W_INIT"), sym.Sub(pa.W[0], 1))
	ctx.comp.InsertGlobal(round, ctx.queryIDf("EXT_EVAL_W_0"),
		sym.Sub(pa.W[0], sym.Mul(column.Shift(pa.W[2], -1), mult[0])))
	for s := 1; s < 3; s++ {
		ctx.comp.InsertGlobal(round, ctx.queryIDf("EXT_EVAL_W_%v", s),
			sym.Sub(pa.W[s], sym.Mul(pa.W[s-1], mult[s])))
	}

	for i := range ctx.Columns.L {
		pa.Acc[i] = ctx.comp.InsertCommit(round, ctx.colIDf("EXT_EVAL_ACC_%v", i), nbRow, false)

		var (
			acc  = pa.Acc[i]
			term = sym.NewConstant(0)
		)
		for s := range pa.LRO {
			term = sym.Add(term, sym.Mul(pa.LRO[s][i], pa.W[s], weight[s]))
		}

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
		r     = run.GetRandomCoinFieldExt(pa.R.Name)
		gamma = run.GetRandomCoinFieldExt(pa.Gamma.Name)
		rPow  = make([]fext.Element, len(pa.Slots[0].Step))
		nbRow = pa.W[0].Size()
		basis [fext.ExtensionDegree]fext.Element
		// w[s] is the weight of position s; weight[s] also includes the limb
		// coefficient or the basis element.
		w, weight [3][]fext.Element
	)
	for k := range basis {
		basis[k] = extBasis(k)
	}
	for m := range rPow {
		if m == 0 {
			rPow[m] = r
		} else {
			rPow[m].Mul(&rPow[m-1], &r)
		}
	}

	type slotVals struct {
		start, limbCoeff []field.Element
		step             [][]field.Element
		outSel           [fext.ExtensionDegree][]field.Element
	}
	var vals [3]slotVals
	for s := range pa.Slots {
		sc := &pa.Slots[s]
		vals[s].start = sc.Start.GetColAssignment(run).IntoRegVecSaveAlloc()
		vals[s].limbCoeff = sc.LimbCoeff.GetColAssignment(run).IntoRegVecSaveAlloc()
		vals[s].step = make([][]field.Element, len(sc.Step))
		for m := range sc.Step {
			vals[s].step[m] = sc.Step[m].GetColAssignment(run).IntoRegVecSaveAlloc()
		}
		for k := range sc.OutSel {
			vals[s].outSel[k] = sc.OutSel[k].GetColAssignment(run).IntoRegVecSaveAlloc()
		}
		w[s] = make([]fext.Element, nbRow)
		weight[s] = make([]fext.Element, nbRow)
	}

	// The weights do not depend on the instance.
	var prev fext.Element
	prev.SetOne()
	for row := 0; row < nbRow; row++ {
		for s := 0; s < 3; s++ {
			v := &vals[s]
			cur := prev
			switch {
			case v.start[row].IsOne():
				cur.Mul(&prev, &gamma)
			default:
				for m := range v.step {
					if v.step[m][row].IsOne() {
						cur.Mul(&prev, &rPow[m])
					}
				}
			}
			w[s][row] = cur
			prev = cur

			weight[s][row] = fext.Lift(v.limbCoeff[row])
			for k := range v.outSel {
				if v.outSel[k][row].IsOne() {
					weight[s][row].Sub(&weight[s][row], &basis[k])
				}
			}
			weight[s][row].Mul(&weight[s][row], &cur)
		}
	}
	for s := range pa.W {
		run.AssignColumn(pa.W[s].GetColID(), smartvectors.NewRegularExt(w[s]))
	}

	parallel.Execute(len(pa.Acc), func(startI, stopI int) {
		for i := startI; i < stopI; i++ {
			var lro [3][]field.Element
			for s := range lro {
				lro[s] = pa.LRO[s][i].GetColAssignment(run).IntoRegVecSaveAlloc()
			}
			acc := make([]fext.Element, nbRow)
			for row := 0; row < nbRow; row++ {
				if row > 0 {
					acc[row] = acc[row-1]
				}
				for s := range lro {
					var t fext.Element
					t.MulByElement(&weight[s][row], &lro[s][row])
					acc[row].Add(&acc[row], &t)
				}
			}
			run.AssignColumn(pa.Acc[i].GetColID(), smartvectors.NewRegularExt(acc))
		}
	})
}
