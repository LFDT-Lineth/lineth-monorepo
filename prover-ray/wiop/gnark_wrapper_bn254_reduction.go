package wiop

// TEMPORARY: reduction of the wrapper public inputs mod the BN254 scalar field
// order, inside the BLS12-381 wrapper circuit.
//
// The L1 contract turns a keccak hash into a public input with
// mod(keccak256(...), MODULO_R), where MODULO_R is the BN254 order r_bn. The
// wrapper used to be a BN254 circuit, where that reduction was the circuit's
// native arithmetic. It is now a BLS12-381 circuit, whose native modulus is
// different, so the reduction mod r_bn has to be constrained explicitly.
//
// Everything in this file goes away once the contract reduces mod the
// BLS12-381 order instead: [PackBigEndian] then reduces mod the circuit's
// field, and [PackBigEndianCircuit] goes back to packing the cells natively.

import (
	"math/big"

	"github.com/consensys/gnark-crypto/ecc"
	"github.com/consensys/gnark/constraint/solver"
	"github.com/consensys/gnark/frontend"
	"github.com/consensys/gnark/std/rangecheck"
)

func init() {
	solver.RegisterHint(GetHints()...)
}

// GetHints returns the hints of the wrapper circuit defined in this package,
// for a process that loads the compiled circuit from disk.
//
// TEMPORARY: see the top of this file.
func GetHints() []solver.Hint {
	return []solver.Hint{bn254ReduceHint}
}

const (
	// bn254HalfBits is the width of each half of a 256-bit packed group.
	bn254HalfBits = packedBits / 2
	// bn254QuotientBits bounds the quotient and the carry of the reduction:
	// a 256-bit value is below 6*r_bn (2^256 / r_bn ≈ 5.3), so both fit in 3
	// bits.
	bn254QuotientBits = 3
)

var (
	// publicInputModulus is r_bn, the modulus the contract reduces the
	// public inputs by.
	publicInputModulus = ecc.BN254.ScalarField()
	// bn254TwoPowHalf is 2^128.
	bn254TwoPowHalf = new(big.Int).Lsh(big.NewInt(1), bn254HalfBits)
	// bn254RHigh and bn254RLow split r_bn = bn254RHigh*2^128 + bn254RLow.
	bn254RHigh = new(big.Int).Rsh(publicInputModulus, bn254HalfBits)
	bn254RLow  = new(big.Int).Sub(publicInputModulus, new(big.Int).Mul(bn254RHigh, bn254TwoPowHalf))
	// bn254RHighBits is the width of bn254RHigh (r_bn < 2^254, so 126).
	bn254RHighBits = bn254RHigh.BitLen()
)

// reduceModBN254 returns v mod r_bn, as the contract reduces the public
// inputs.
//
// TEMPORARY: see the top of this file.
func reduceModBN254(v *big.Int) *big.Int {
	return new(big.Int).Mod(v, publicInputModulus)
}

// packBigEndianModBN254Circuit packs cells as [PackBigEndianCircuit] does and
// returns the packed 256-bit value reduced mod r_bn, as a native variable.
//
// A 256-bit value does not fit in the BLS12-381 field, so the cells are
// packed in two 128-bit halves, which are then reduced by
// [reduceHalvesModBN254Circuit]. The caller must pass canonical cells of at
// most bits bits each, so each half is below 2^128.
//
// TEMPORARY: see the top of this file.
func packBigEndianModBN254Circuit(api frontend.API, cells []frontend.Variable, bits uint) frontend.Variable {
	perHalf := bn254HalfBits / int(bits)
	if len(cells) != 2*perHalf {
		panic("wiop: packBigEndianModBN254Circuit: the cells must span exactly 256 bits")
	}
	shift := new(big.Int).Lsh(big.NewInt(1), bits)
	pack := func(cs []frontend.Variable) frontend.Variable {
		var acc frontend.Variable = 0
		for _, c := range cs {
			acc = api.Add(api.Mul(acc, shift), c)
		}
		return acc
	}
	return reduceHalvesModBN254Circuit(api, pack(cells[:perHalf]), pack(cells[perHalf:]))
}

// bn254ReduceHint takes the halves (hi, lo) of v = hi*2^128 + lo and returns
// (q, c, resHi, resLo) with v = q*r_bn + res, res = resHi*2^128 + resLo < r_bn,
// and c the carry out of the low half: q*rLow + resLo = lo + c*2^128.
func bn254ReduceHint(_ *big.Int, in, out []*big.Int) error {
	v := new(big.Int).Lsh(in[0], bn254HalfBits)
	v.Add(v, in[1])
	q, res := new(big.Int).DivMod(v, publicInputModulus, new(big.Int))
	resHi, resLo := new(big.Int).DivMod(res, bn254TwoPowHalf, new(big.Int))
	low := new(big.Int).Mul(q, bn254RLow)
	low.Add(low, resLo)
	low.Sub(low, in[1])
	c := low.Rsh(low, bn254HalfBits) // exact: low is a multiple of 2^128
	out[0].Set(q)
	out[1].Set(c)
	out[2].Set(resHi)
	out[3].Set(resLo)
	return nil
}

// reduceHalvesModBN254Circuit returns (hi*2^128 + lo) mod r_bn as a native
// variable, for hi, lo < 2^128 (the caller's responsibility).
//
// With r_bn = rHigh*2^128 + rLow, it checks as integers, without wrap-around
// in the BLS12-381 field (every term is below 2^132):
//
//	q*rLow  + resLo = lo + c*2^128      (low half, carry c)
//	q*rHigh + resHi + c = hi            (high half)
//
// so hi*2^128 + lo = q*r_bn + res, with q, c < 2^3, resLo < 2^128,
// resHi < 2^126, and res < r_bn, which makes res the reduction of v.
//
// TEMPORARY: see the top of this file.
func reduceHalvesModBN254Circuit(api frontend.API, hi, lo frontend.Variable) frontend.Variable {
	out, err := api.Compiler().NewHint(bn254ReduceHint, 4, hi, lo)
	if err != nil {
		panic(err)
	}
	q, c, resHi, resLo := out[0], out[1], out[2], out[3]

	rc := rangecheck.New(api)
	rc.Check(q, bn254QuotientBits)
	rc.Check(c, bn254QuotientBits)
	rc.Check(resLo, bn254HalfBits)
	rc.Check(resHi, bn254RHighBits)

	// Low half: q*rLow + resLo = lo + c*2^128.
	api.AssertIsEqual(
		api.Add(api.Mul(q, bn254RLow), resLo),
		api.Add(lo, api.Mul(c, bn254TwoPowHalf)),
	)
	// High half: q*rHigh + resHi + c = hi.
	api.AssertIsEqual(api.Add(api.Mul(q, bn254RHigh), resHi, c), hi)

	assertBelowBN254Modulus(api, rc, resHi, resLo)

	return api.Add(api.Mul(resHi, bn254TwoPowHalf), resLo)
}

// assertBelowBN254Modulus asserts resHi*2^128 + resLo < r_bn, for resHi <
// 2^126 and resLo < 2^128 already range-checked: resHi < rHigh, or resHi =
// rHigh and resLo < rLow.
//
// TEMPORARY: see the top of this file.
func assertBelowBN254Modulus(api frontend.API, rc frontend.Rangechecker, resHi, resLo frontend.Variable) {
	// resHi <= rHigh: rHigh - resHi wraps around the field when resHi > rHigh.
	diffHigh := api.Sub(bn254RHigh, resHi)
	rc.Check(diffHigh, bn254RHighBits)
	// resLo < rLow, only needed when resHi = rHigh: rLow - 1 - resLo wraps
	// around the field when resLo >= rLow. Otherwise the constant 0 is
	// checked, which always passes.
	diffLow := api.Sub(new(big.Int).Sub(bn254RLow, big.NewInt(1)), resLo)
	rc.Check(api.Select(api.IsZero(diffHigh), diffLow, 0), bn254HalfBits)
}
