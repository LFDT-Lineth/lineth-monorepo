package gkrverifier

import (
	"testing"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/consensys/gnark/frontend"
	"github.com/consensys/gnark/gkr"
	"github.com/consensys/gnark/gkr/gkrapi"
	"github.com/stretchr/testify/require"
)

// evaluateBytecode is a reference evaluation of a gate in E₆, as gnark's evaluators run it: an
// instruction reads its first two operands, writes its result to its destination register, and reads
// the later operands of a sum or product after that write.
func evaluateBytecode(gate gkr.GateBytecode, inputs []field.Ext) field.Ext {
	registers := make([]field.Ext, gate.NbRegisters())
	copy(registers, inputs)
	read := func(index uint16) (e field.Ext) {
		if int(index) < len(registers) {
			return registers[index]
		}
		e.B0.A0.SetBigInt(gate.Constants[int(index)-len(registers)])
		return e
	}
	for _, inst := range gate.Instructions {
		a, b := read(inst.Inputs[0]), field.Ext{}
		if len(inst.Inputs) > 1 {
			b = read(inst.Inputs[1])
		}
		r := &registers[inst.Dst]
		switch inst.Op {
		case gkr.OpAdd, gkr.OpSub, gkr.OpMul:
			op := map[gkr.GateOp]func(z, x, y *field.Ext) *field.Ext{
				gkr.OpAdd: (*field.Ext).Add, gkr.OpSub: (*field.Ext).Sub, gkr.OpMul: (*field.Ext).Mul,
			}[inst.Op]
			op(r, &a, &b)
			for _, index := range inst.Inputs[2:] {
				x := read(index)
				op(r, r, &x)
			}
		case gkr.OpNeg:
			r.Neg(&a)
		case gkr.OpMulAcc:
			c := read(inst.Inputs[2])
			r.Mul(&a, &b)
			r.Add(r, &c)
		case gkr.OpSumExp17:
			var sum, power field.Ext
			c := read(inst.Inputs[2])
			sum.Add(&a, &b)
			sum.Add(&sum, &c)
			power.Mul(&sum, &sum)
			for range 3 {
				power.Mul(&power, &power)
			}
			r.Mul(&power, &sum)
		}
	}
	return registers[gate.ResultRegister()]
}

// compileGate returns the bytecode that gnark compiles the gate function to, on three inputs.
func compileGate(t *testing.T, f gkr.GateFunction) gkr.GateBytecode {
	t.Helper()
	api := gkrapi.New()
	x, y, z := api.NewInput(), api.NewInput(), api.NewInput()
	w := api.Gate(f, x, y, z)
	circuit, _, err := api.Compile(gkr.KoalaBearE6(), gkrapi.ConsolidateAll)
	require.NoError(t, err)
	require.Equal(t, []int{int(x), int(y), int(z)}, circuit[w].Inputs)
	return circuit[w].Gate.Evaluate
}

// TestLowerGate checks that the rows that a gate is lowered to compute its evaluation, for gates that
// gnark compiles, which use every operation, constants as any operand, operands that repeat, values
// scaled by a constant before they are summed, multiplied, or returned, and registers that later
// instructions reuse.
func TestLowerGate(t *testing.T) {
	type v = frontend.Variable
	gates := map[string]gkr.GateFunction{
		"add":             func(a gkr.GateAPI, in ...v) v { return a.Add(in[0], in[1], in[2], 7) },
		"add five":        func(a gkr.GateAPI, in ...v) v { return a.Add(in[0], in[1], in[2], in[0], in[1]) },
		"add six":         func(a gkr.GateAPI, in ...v) v { return a.Add(in[0], in[1], in[2], in[0], in[1], in[2]) },
		"sub":             func(a gkr.GateAPI, in ...v) v { return a.Sub(7, in[0], in[1], -3, in[2]) },
		"neg":             func(a gkr.GateAPI, in ...v) v { return a.Neg(in[0]) },
		"mul":             func(a gkr.GateAPI, in ...v) v { return a.Mul(in[0], 7, in[1], in[0], -3) },
		"mul one":         func(a gkr.GateAPI, in ...v) v { return a.Mul(-3, in[0]) },
		"mulacc":          func(a gkr.GateAPI, in ...v) v { return a.MulAcc(in[2], in[0], in[1]) },
		"mulacc constant": func(a gkr.GateAPI, in ...v) v { return a.MulAcc(-3, 7, in[1]) },
		"sumexp17":        func(a gkr.GateAPI, in ...v) v { return a.SumExp17(in[0], in[1], in[2]) },
		"sumexp17 constant": func(a gkr.GateAPI, in ...v) v {
			return a.SumExp17(7, in[1], -3)
		},
		"chain": func(a gkr.GateAPI, in ...v) v { return a.Add(a.Mul(in[0], in[1]), a.Mul(in[2], in[2])) },
		"scaled sum": func(a gkr.GateAPI, in ...v) v {
			return a.Add(a.Mul(7, in[0]), a.Mul(-3, in[1]), in[2], 7)
		},
		"scaled sub": func(a gkr.GateAPI, in ...v) v {
			s := a.Mul(7, in[0])
			return a.Sub(s, in[1], s)
		},
		"scaled neg":     func(a gkr.GateAPI, in ...v) v { return a.Neg(a.Mul(7, in[0])) },
		"scaled product": func(a gkr.GateAPI, in ...v) v { return a.Mul(a.Mul(7, in[0]), a.Mul(-3, in[1])) },
		"scaled chain":   func(a gkr.GateAPI, in ...v) v { return a.Mul(in[1], a.Mul(7, in[0]), in[2]) },
		"scaled square": func(a gkr.GateAPI, in ...v) v {
			s := a.Mul(7, in[0])
			return a.Mul(s, s)
		},
		"scaled mulacc":   func(a gkr.GateAPI, in ...v) v { return a.MulAcc(in[2], a.Mul(7, in[0]), in[1]) },
		"scaled sumexp17": func(a gkr.GateAPI, in ...v) v { return a.SumExp17(a.Mul(7, in[0]), in[1], in[2]) },
		"scaled result":   func(a gkr.GateAPI, in ...v) v { return a.Mul(7, in[0]) },
		"scaled result of a sum": func(a gkr.GateAPI, in ...v) v {
			return a.Mul(-3, a.Add(in[0], in[1]))
		},
		"reused registers": func(a gkr.GateAPI, in ...v) v {
			p := a.Mul(in[0], in[1])
			q := a.Mul(a.Add(p, in[2]), a.Add(p, in[0]))
			r := a.Mul(q, a.Sub(q, in[1]), in[2])
			return a.Add(r, a.Mul(r, r), p)
		},
	}

	inputs := make([]field.Ext, 3)
	for i := range inputs {
		inputs[i].MustSetRandom()
	}
	for name, f := range gates {
		t.Run(name, func(t *testing.T) {
			gate := compileGate(t, f)
			const firstID = 100
			// run returns the value of an id, with the rows' results computed
			run := func(g *gateBuilder) func(id int) field.Ext {
				o := make([]field.Ext, len(g.rows))
				at := func(id int) field.Ext {
					if id < len(inputs) {
						return inputs[id]
					}
					return o[id-firstID]
				}
				for i, row := range g.rows {
					var a, b, previous field.Ext
					if row.a >= 0 {
						a = at(row.a)
					}
					if row.b >= 0 {
						b = at(row.b)
					}
					if i > 0 {
						previous = o[i-1]
					}
					o[i] = row.evaluate(a, b, previous)
				}
				return at
			}
			want := evaluateBytecode(gate, inputs)

			g := &gateBuilder{firstID: firstID}
			id := g.evaluate(gate, []int{0, 1, 2})
			require.Equal(t, want, run(g)(id))

			const claimed = 7
			g = &gateBuilder{firstID: firstID}
			g.evaluateChecked(gate, []int{0, 1, 2}, claimed)
			last := g.rows[len(g.rows)-1]
			require.Equal(t, claimed, last.check)
			require.Equal(t, want, run(g)(firstID+len(g.rows)-1))
		})
	}
}

// skipChecks returns the claimed positions of the gate rows that check one, by row.
func (l *layout) skipChecks() []int {
	var checks []int
	for _, row := range l.gateRows {
		if row.check >= 0 {
			checks = append(checks, row.check)
		}
	}
	return checks
}

// TestGates checks the gate rows on gnark's proof of the Poseidon2 compression circuit: every claim of a
// skip level is checked, and changing a final evaluation of a skip level, or the claimed value that a skip
// level checks, is rejected. The compressions of the changed proof are put in the table, so that the
// compressions are not what rejects it.
func TestGates(t *testing.T) {
	p := newGnarkProof(t, 2)
	l, err := newLayout(p.circuit, p.schedule, 2)
	require.NoError(t, err)

	nbSkipClaims, skipFinals := 0, -1
	for levelI, lv := range l.levels {
		if lv.skip {
			nbSkipClaims += p.schedule[levelI].NbClaims()
			if skipFinals < 0 {
				skipFinals = lv.finals
			}
		}
	}
	checks := l.skipChecks()
	require.Len(t, checks, nbSkipClaims)
	require.NotEmpty(t, checks)

	for name, position := range map[string]int{
		"changed final evaluation of a skip level": skipFinals,
		"changed claimed value":                    checks[0],
	} {
		t.Run(name, func(t *testing.T) {
			s := newTranscriptSystem(t, p)
			s.changeProofElement(t, position)
			err := s.prove(t)
			require.Error(t, err)
			require.False(t, missesCompression(err))
		})
	}
}
