package polynomials

import (
	"math/big"
	"testing"

	"github.com/consensys/gnark-crypto/ecc"
	"github.com/consensys/gnark-crypto/field/koalabear"
	"github.com/consensys/gnark/frontend"
	"github.com/consensys/gnark/frontend/cs/scs"
	"github.com/consensys/linea-monorepo/prover/maths/field/fext"
	"github.com/consensys/linea-monorepo/prover/maths/field/koalagnark"
	"github.com/stretchr/testify/require"
)

type evalCanonicalBatchCircuit struct {
	Polys [][]koalagnark.Element
	X     koalagnark.Ext
	Ys    []koalagnark.Ext
}

func (c *evalCanonicalBatchCircuit) Define(api frontend.API) error {
	ys := GnarkEvalCanonicalBatch(api, c.Polys, c.X)
	f := koalagnark.NewAPI(api)
	for j := range ys {
		f.AssertIsEqual(c.Ys[j].B0.A0, ys[j].B0.A0)
		f.AssertIsEqual(c.Ys[j].B0.A1, ys[j].B0.A1)
		f.AssertIsEqual(c.Ys[j].B1.A0, ys[j].B1.A0)
		f.AssertIsEqual(c.Ys[j].B1.A1, ys[j].B1.A1)
	}
	return nil
}

// TestGnarkEvalCanonicalBatch checks the batch evaluation (and in particular
// the fused dot products of the emulated path) against the native evaluation,
// for random and maximal (p-1) coefficients, polynomials of mixed lengths
// including empty, constant and long ones, in the native KoalaBear circuit and
// in the emulated BLS12-377 one. It also checks that a wrong claimed
// evaluation is rejected.
func TestGnarkEvalCanonicalBatch(t *testing.T) {
	lengths := []int{0, 1, 2, 7, 64, 1024}

	for _, maxCoeffs := range []bool{false, true} {
		polys := make([][]fext.Element, len(lengths))
		for j, n := range lengths {
			polys[j] = make([]fext.Element, n)
			for i := range polys[j] {
				if maxCoeffs {
					polys[j][i].B0.A0.SetOne()
					polys[j][i].B0.A0.Neg(&polys[j][i].B0.A0)
				} else {
					polys[j][i].B0.A0.SetRandom()
				}
			}
		}
		var x fext.Element
		x.SetRandom()

		ys := make([]fext.Element, len(polys))
		for j := range polys {
			ys[j] = eval(polys[j], x)
		}

		build := func(wrong bool) (ckt, wit evalCanonicalBatchCircuit) {
			ckt.Polys = make([][]koalagnark.Element, len(polys))
			wit.Polys = make([][]koalagnark.Element, len(polys))
			ckt.Ys = make([]koalagnark.Ext, len(polys))
			wit.Ys = make([]koalagnark.Ext, len(polys))
			for j := range polys {
				ckt.Polys[j] = make([]koalagnark.Element, len(polys[j]))
				wit.Polys[j] = make([]koalagnark.Element, len(polys[j]))
				for i := range polys[j] {
					wit.Polys[j][i] = koalagnark.NewElementFromKoala(polys[j][i].B0.A0)
				}
				y := ys[j]
				if wrong && j == len(polys)-1 {
					var one fext.Element
					one.SetOne()
					y.Add(&y, &one)
				}
				wit.Ys[j] = koalagnark.NewExt(y)
			}
			wit.X = koalagnark.NewExt(x)
			return ckt, wit
		}

		for _, field := range []*big.Int{koalabear.Modulus(), ecc.BLS12_377.ScalarField()} {
			for _, wrong := range []bool{false, true} {
				ckt, wit := build(wrong)
				var err error
				if field.Cmp(koalabear.Modulus()) == 0 {
					ccs, cerr := frontend.CompileU32(field, scs.NewBuilder, &ckt)
					require.NoError(t, cerr)
					w, werr := frontend.NewWitness(&wit, field)
					require.NoError(t, werr)
					err = ccs.IsSolved(w)
				} else {
					ccs, cerr := frontend.Compile(field, scs.NewBuilder, &ckt)
					require.NoError(t, cerr)
					w, werr := frontend.NewWitness(&wit, field)
					require.NoError(t, werr)
					err = ccs.IsSolved(w)
				}
				if wrong {
					require.Error(t, err, "wrong evaluation accepted (maxCoeffs=%v, field=%s)", maxCoeffs, field)
				} else {
					require.NoError(t, err, "maxCoeffs=%v, field=%s", maxCoeffs, field)
				}
			}
		}
	}
}
