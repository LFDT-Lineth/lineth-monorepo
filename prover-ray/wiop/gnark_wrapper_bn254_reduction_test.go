package wiop

// TEMPORARY: tests of gnark_wrapper_bn254_reduction.go, removed with it.

import (
	"math/big"
	"testing"

	"github.com/consensys/gnark-crypto/ecc"
	"github.com/consensys/gnark/constraint/solver"
	"github.com/consensys/gnark/frontend"
	"github.com/consensys/gnark/test"
	"github.com/stretchr/testify/require"
)

// reduceHalvesCircuit checks reduceHalvesModBN254Circuit(Hi, Lo) = Out.
type reduceHalvesCircuit struct {
	Hi, Lo, Out frontend.Variable
}

func (c *reduceHalvesCircuit) Define(api frontend.API) error {
	api.AssertIsEqual(reduceHalvesModBN254Circuit(api, c.Hi, c.Lo), c.Out)
	return nil
}

func splitHalves(v *big.Int) (hi, lo *big.Int) {
	return new(big.Int).DivMod(v, bn254TwoPowHalf, new(big.Int))
}

func TestReduceHalvesModBN254(t *testing.T) {
	r := ecc.BN254.ScalarField()
	native := ecc.BLS12_381.ScalarField()
	one := big.NewInt(1)
	max256 := new(big.Int).Sub(new(big.Int).Lsh(one, 256), one)
	mulR := func(k int64) *big.Int { return new(big.Int).Mul(r, big.NewInt(k)) }

	values := []*big.Int{
		big.NewInt(0),
		big.NewInt(1),
		new(big.Int).Sub(r, one),
		new(big.Int).Set(r),
		new(big.Int).Add(r, one),
		mulR(5),
		new(big.Int).Sub(mulR(5), one),
		new(big.Int).Set(native),                    // the BLS12-381 order itself
		new(big.Int).Sub(bn254TwoPowHalf, one),      // lo = 2^128-1, hi = 0
		new(big.Int).Lsh(bn254RHigh, bn254HalfBits), // hi = rHigh, lo = 0
		max256,
	}
	for _, v := range values {
		hi, lo := splitHalves(v)
		want := new(big.Int).Mod(v, r)
		require.Equal(t, want, reduceModBN254(v), "native reduction of %s", v)
		require.NoError(t, test.IsSolved(&reduceHalvesCircuit{},
			&reduceHalvesCircuit{Hi: hi, Lo: lo, Out: want}, native), "v = %s", v)

		wrong := new(big.Int).Add(want, one)
		require.Error(t, test.IsSolved(&reduceHalvesCircuit{},
			&reduceHalvesCircuit{Hi: hi, Lo: lo, Out: wrong}, native), "v = %s, wrong output", v)
	}
}

// TestReduceHalvesModBN254_NonCanonical checks that a prover cannot output
// res + r instead of res: the hint is replaced by one returning q-1 and
// res + r, which satisfies both half equations but not res < r.
func TestReduceHalvesModBN254_NonCanonical(t *testing.T) {
	r := ecc.BN254.ScalarField()
	v := new(big.Int).Add(r, big.NewInt(7)) // q = 1, res = 7
	hi, lo := splitHalves(v)

	cheat := func(_ *big.Int, in, out []*big.Int) error {
		vv := new(big.Int).Lsh(in[0], bn254HalfBits)
		vv.Add(vv, in[1])
		res := new(big.Int).Mod(vv, r)
		res.Add(res, r) // non-canonical remainder, q one lower
		q := new(big.Int).Div(vv, r)
		q.Sub(q, big.NewInt(1))
		resHi, resLo := splitHalves(res)
		low := new(big.Int).Mul(q, bn254RLow)
		low.Add(low, resLo)
		low.Sub(low, in[1])
		out[0].Set(q)
		out[1].Rsh(low, bn254HalfBits)
		out[2].Set(resHi)
		out[3].Set(resLo)
		return nil
	}
	err := test.IsSolved(&reduceHalvesCircuit{},
		&reduceHalvesCircuit{Hi: hi, Lo: lo, Out: new(big.Int).Add(big.NewInt(7), r)},
		ecc.BLS12_381.ScalarField(),
		test.WithReplacementHint(solver.GetHintID(bn254ReduceHint), cheat))
	require.Error(t, err)
}
