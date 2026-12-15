package circuit

import (
	"testing"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/consensys/gnark-crypto/ecc"
	"github.com/consensys/gnark/frontend"
	"github.com/consensys/gnark/frontend/cs/scs"
	"github.com/stretchr/testify/require"
)

const innerProductTestLen = 17

// TestInnerProductBaseExtCircuit checks [KoalaBearAPI.InnerProductBaseExt]
// against a natively computed inner product, with reduced coefficients and
// with lazily-reduced ones (outputs of MulExt), and against the naive
// MulByFpExt/AddExt sum it replaces.
type TestInnerProductBaseExtCircuit struct {
	Coefs  [innerProductTestLen]Ext
	Xs     [innerProductTestLen]Element
	Scale  Ext
	Result Ext // Σ coefs[i]·xs[i]
	Scaled Ext // Σ (scale·coefs[i])·xs[i]
}

func (c *TestInnerProductBaseExtCircuit) Define(api frontend.API) error {
	f := NewAPI(api)

	got := f.InnerProductBaseExt(c.Coefs[:], c.Xs[:])
	f.AssertIsEqualExt(got, c.Result)

	naive := f.ZeroExt()
	for i := range c.Coefs {
		naive = f.AddExt(naive, f.MulByFpExt(c.Coefs[i], c.Xs[i]))
	}
	f.AssertIsEqualExt(got, naive)

	// Lazily-reduced coefficients, used both as-is and after ModReduceExt.
	scaled := make([]Ext, len(c.Coefs))
	reduced := make([]Ext, len(c.Coefs))
	for i := range c.Coefs {
		scaled[i] = f.MulExt(c.Scale, c.Coefs[i])
		reduced[i] = f.ModReduceExt(scaled[i])
	}
	f.AssertIsEqualExt(f.InnerProductBaseExt(scaled, c.Xs[:]), c.Scaled)
	f.AssertIsEqualExt(f.InnerProductBaseExt(reduced, c.Xs[:]), c.Scaled)

	// Degenerate cases.
	f.AssertIsEqualExt(f.InnerProductBaseExt(nil, nil), f.ZeroExt())
	f.AssertIsEqualExt(f.InnerProductBaseExt(c.Coefs[:1], c.Xs[:1]), f.MulByFpExt(c.Coefs[0], c.Xs[0]))
	return nil
}

func getInnerProductWitness(t *testing.T) *TestInnerProductBaseExtCircuit {
	t.Helper()
	var scale, result, scaled field.Ext
	_, err := scale.SetRandom()
	require.NoError(t, err, "random scale")
	circ := &TestInnerProductBaseExtCircuit{Scale: NewExt(scale)}
	for i := range circ.Coefs {
		var coef field.Ext
		var x field.Element
		_, err = coef.SetRandom()
		require.NoError(t, err, "random coef %d", i)
		_, err = x.SetRandom()
		require.NoError(t, err, "random x %d", i)
		circ.Coefs[i] = NewExt(coef)
		circ.Xs[i] = NewElementFromKoala(x)

		lifted := field.Lift(x)
		var term field.Ext
		term.Mul(&coef, &lifted)
		result.Add(&result, &term)
		term.Mul(&term, &scale)
		scaled.Add(&scaled, &term)
	}
	circ.Result = NewExt(result)
	circ.Scaled = NewExt(scaled)
	return circ
}

func solveInnerProduct(t *testing.T, w *TestInnerProductBaseExtCircuit) error {
	t.Helper()
	var circuit TestInnerProductBaseExtCircuit
	ccs, err := frontend.Compile(ecc.BLS12_381.ScalarField(), scs.NewBuilder, &circuit)
	require.NoError(t, err, "compile inner-product circuit")
	full, err := frontend.NewWitness(w, ecc.BLS12_381.ScalarField())
	require.NoError(t, err, "build witness")
	_, err = ccs.Solve(full)
	return err
}

func TestInnerProductBaseExt(t *testing.T) {
	require.NoError(t, solveInnerProduct(t, getInnerProductWitness(t)),
		"honest witness must satisfy the inner-product circuit")
}

func TestInnerProductBaseExtRejectsWrongResult(t *testing.T) {
	w := getInnerProductWitness(t)
	var bad field.Ext
	_, err := bad.SetRandom()
	require.NoError(t, err, "random wrong result")
	w.Result = NewExt(bad)
	require.ErrorContains(t, solveInnerProduct(t, w), "is not satisfied",
		"circuit must reject a wrong inner-product result")
}
