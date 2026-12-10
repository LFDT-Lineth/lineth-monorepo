package poseidon2

import (
	"math/big"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/circuit"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/consensys/gnark-crypto/ecc/bn254/fr"
	"github.com/consensys/gnark/constraint/solver"
	"github.com/consensys/gnark/frontend"
	"github.com/consensys/gnark/std/rangecheck"
)

// BN-packed Merkle digests carried as KoalaBear octuplets.
//
// The FRI/PCS code stores every Merkle digest as a field.Octuplet. To hash
// with BN254 Poseidon2 without changing those types, a BN254 digest d is
// encoded as an octuplet of 8 limbs of 30 bits taken from the low 240 bits of
// d, o[0] holding the highest:
//
//	o[i] = (d >> 30*(7-i)) mod 2^30
//
// Every limb is below 2^30 < p, so the octuplet is always canonical, and the
// digest keeps 240 bits (about 2^120 collision resistance, against about
// 2^124 for a native KoalaBear octuplet).
//
// To hash an octuplet again (a Merkle node), it is packed back into one BN254
// element with [bnPackChunk]'s 31-bit slots, o[0] highest. The 31-bit slots
// keep the packing injective for any canonical octuplet, not only for digest
// encodings, since some trees use non-digest octuplets as leaves (e.g. the
// FRI layers' extension values).

const (
	bnDigestLimbBits = 30
	bnDigestNbLimbs  = 8
	bnDigestHighBits = fr.Bits - bnDigestLimbBits*bnDigestNbLimbs // 14
)

// BNDigestToOctuplet encodes a BN254 digest as an octuplet: the low 240 bits
// in 8 limbs of 30 bits, highest first.
func BNDigestToOctuplet(d fr.Element) field.Octuplet {
	w := d.Bits() // regular form, little-endian words
	var o field.Octuplet
	for i := range bnDigestNbLimbs {
		off := bnDigestLimbBits * (bnDigestNbLimbs - 1 - i)
		word, shift := off/64, uint(off%64)
		v := w[word] >> shift
		if shift+bnDigestLimbBits > 64 {
			v |= w[word+1] << (64 - shift)
		}
		o[i].SetUint64(v & (1<<bnDigestLimbBits - 1))
	}
	return o
}

// BNPackOctuplet packs an octuplet into one BN254 element, 31 bits per slot,
// o[0] highest. It is injective on canonical octuplets.
func BNPackOctuplet(o field.Octuplet) fr.Element {
	return bnPackChunk(o[:])
}

// BNCompressOctuplet is the Merkle node hash of BN-packed trees on octuplet
// digests: both children are packed, compressed with [BNNodeCompress] and the
// result encoded back with [BNDigestToOctuplet].
func BNCompressOctuplet(left, right field.Octuplet) field.Octuplet {
	return BNDigestToOctuplet(BNNodeCompress(BNPackOctuplet(left), BNPackOctuplet(right)))
}

// BNOctupletMDHasher is a leaf hasher with the same interface shape as
// [MDHasher]: it hashes KoalaBear elements with the BN-packed Merkle-Damgard
// hasher (length as a suffix, so it accepts any input) and returns the digest
// encoded as an octuplet.
type BNOctupletMDHasher struct {
	h *BNPackedHasher
}

// NewBNOctupletMDHasher returns an empty BN-packed leaf hasher.
func NewBNOctupletMDHasher() *BNOctupletMDHasher {
	return &BNOctupletMDHasher{h: NewBNPackedHasher()}
}

// Reset clears the buffer.
func (h *BNOctupletMDHasher) Reset() { h.h.Reset() }

// WriteElements appends KoalaBear elements.
func (h *BNOctupletMDHasher) WriteElements(data ...field.Element) { h.h.Write(data...) }

// SumDigest returns the octuplet encoding of the BN-packed digest.
func (h *BNOctupletMDHasher) SumDigest() field.Octuplet {
	return BNDigestToOctuplet(h.h.Sum())
}

// ---------------------------------------------------------------------------
// Circuit
// ---------------------------------------------------------------------------

func init() {
	solver.RegisterHint(bnDigestSplitHint)
}

// bnDigestSplitHint splits d into its 8 limbs of 30 bits, highest first, and
// the remaining high part d >> 240.
func bnDigestSplitHint(_ *big.Int, in, out []*big.Int) error {
	d := new(big.Int).Set(in[0])
	mask := new(big.Int).Lsh(big.NewInt(1), bnDigestLimbBits)
	mask.Sub(mask, big.NewInt(1))
	for i := bnDigestNbLimbs - 1; i >= 0; i-- {
		out[i].And(d, mask)
		d.Rsh(d, bnDigestLimbBits)
	}
	out[bnDigestNbLimbs].Set(d)
	return nil
}

// splitBNDigestGnark returns the 8 limbs of the digest encoding of d, highest
// first, as [BNDigestToOctuplet] computes them. The limbs are range-checked to
// 30 bits and the high part to 14 bits, and d is recomposed from them. The
// integer recomposition can reach 2^254, which exceeds the BN254 modulus r, so
// both d and d + r would decompose when d + r < 2^254. The decomposition is
// therefore also checked to be below r, which makes it the unique one and
// keeps the circuit in agreement with the native encoding.
func splitBNDigestGnark(api frontend.API, d frontend.Variable) [bnDigestNbLimbs]frontend.Variable {
	out, err := api.Compiler().NewHint(bnDigestSplitHint, bnDigestNbLimbs+1, d)
	if err != nil {
		panic(err)
	}
	rc := rangecheck.New(api)
	var (
		high                   = out[bnDigestNbLimbs]
		low  frontend.Variable = 0
		res  [bnDigestNbLimbs]frontend.Variable
	)
	rc.Check(high, bnDigestHighBits)
	for i := range bnDigestNbLimbs {
		rc.Check(out[i], bnDigestLimbBits)
		low = api.Add(api.Mul(low, 1<<bnDigestLimbBits), out[i])
		res[i] = out[i]
	}
	// high*2^240 + low = d (mod r).
	api.AssertIsEqual(api.Add(api.Mul(high, bnTwoPowOctupletCapacity), low), d)
	// high*2^240 + low < r as integers, so the split is the one of d, not of
	// d + r.
	assertBelowModulus(api, rc, high, low)
	return res
}

// BNDigestToOctupletGnark mirrors [BNDigestToOctuplet], with the limbs from
// [splitBNDigestGnark].
func BNDigestToOctupletGnark(api frontend.API, d frontend.Variable) circuit.Octuplet {
	var o circuit.Octuplet
	for i, limb := range splitBNDigestGnark(api, d) {
		o[i] = circuit.WrapFrontendVariable(limb)
	}
	return o
}

// bnTwoPowOctupletCapacity is 2^240, the number of values an octuplet digest
// encoding can hold (8 limbs of 30 bits).
var bnTwoPowOctupletCapacity = new(big.Int).Lsh(big.NewInt(1), bnDigestLimbBits*bnDigestNbLimbs)

// assertBelowModulus asserts high*2^240 + low < r, where high < 2^14 and
// low < 2^240 are already range-checked. With r = rHigh*2^240 + rLow, this
// holds iff high < rHigh, or high = rHigh and low < rLow.
func assertBelowModulus(api frontend.API, rc frontend.Rangechecker, high, low frontend.Variable) {
	r := fr.Modulus()
	// rHigh = r >> 240, the top 14 bits of r, split as high is.
	rHigh := new(big.Int).Rsh(r, bnDigestLimbBits*bnDigestNbLimbs)
	// rLow = r - rHigh*2^240 = r mod 2^240, the low 240 bits of r, split as
	// low is.
	rLow := new(big.Int).Sub(r, new(big.Int).Mul(rHigh, bnTwoPowOctupletCapacity))

	// high <= rHigh: rHigh - high wraps around r when high > rHigh.
	diffHigh := api.Sub(rHigh, high)
	rc.Check(diffHigh, bnDigestHighBits)

	// diffLow = rLow - 1 - low (mod r) is < 2^240 iff low < rLow: for
	// low >= rLow it wraps around r to a value >= r - 2^240 > 2^240.
	diffLow := api.Sub(new(big.Int).Sub(rLow, big.NewInt(1)), low)
	// low < rLow is only needed when high = rHigh; when high < rHigh any low
	// is fine. The range check therefore runs on diffLow if high = rHigh, and
	// on the constant 0 otherwise, which always passes.
	rc.Check(api.Select(api.IsZero(diffHigh), diffLow, 0), bnDigestLimbBits*bnDigestNbLimbs)
}

// BNPackOctupletGnark mirrors [BNPackOctuplet] for any octuplet. Each limb is
// brought to its canonical value first, as in the BN-packed hasher.
func BNPackOctupletGnark(api frontend.API, o circuit.Octuplet) frontend.Variable {
	return packKoalaCanonical(api, circuit.NewAPI(api), o[:])[0]
}

// BNPackDigestGnark mirrors [BNPackOctuplet] for an octuplet that encodes a
// BN digest ([BNDigestToOctuplet]), and is cheaper than [BNPackOctupletGnark]:
// after the weak reduction each limb is range-checked to 30 bits, which makes
// it its canonical value (< 2^30 < p) without the canonical check. An
// octuplet with a limb >= 2^30 is never a digest encoding and is rejected.
func BNPackDigestGnark(api frontend.API, o circuit.Octuplet) frontend.Variable {
	koalaAPI := circuit.NewAPI(api)
	rc := rangecheck.New(api)
	var acc frontend.Variable = 0
	for i := range o {
		// gnark's weak reduction bounds v to 31 bits, not below p, so a
		// prover may supply limb + p instead of limb. The 30-bit check
		// rejects it (limb + p >= p > 2^30), and any v that passes is
		// below 2^30 < p, hence already canonical.
		v := reducedLimb(koalaAPI, o[i])
		rc.Check(v, bnDigestLimbBits)
		// 30-bit limb in a 31-bit slot: digests pack like any KoalaBear octuplet.
		acc = api.Add(api.Mul(acc, 1<<BNPackedBitsPerKoala), v)

	}
	return acc
}

// BNCompressOctupletGnark mirrors [BNCompressOctuplet] when both children are
// digest encodings, which holds for every Merkle node above the leaves. Use
// [BNCompressPackedGnark] with [BNPackOctupletGnark] for a child that is a raw
// octuplet (e.g. an FRI layer's extension value used as a leaf). Like every
// BN-packed hash in circuit, it is proven with GKR, which only pays off with
// many hashes per circuit (see [bnCompressorGnark]).
func BNCompressOctupletGnark(api frontend.API, left, right circuit.Octuplet) circuit.Octuplet {
	return BNCompressPackedGnark(api, BNPackDigestGnark(api, left), BNPackDigestGnark(api, right))
}

// BNCompressPackedGnark compresses two already packed children and encodes
// the result as an octuplet. It is proven with GKR (see [bnCompressorGnark]).
func BNCompressPackedGnark(api frontend.API, left, right frontend.Variable) circuit.Octuplet {
	return BNDigestToOctupletGnark(api, BNNodeCompressGnark(api, left, right))
}

// BNOctupletGnarkMDHasher mirrors [BNOctupletMDHasher].
type BNOctupletGnarkMDHasher struct {
	api frontend.API
	h   *BNPackedGnarkHasher
}

// NewBNOctupletGnarkMDHasher returns an empty in-circuit BN-packed leaf
// hasher. It is proven with GKR, which only pays off with many hashes per
// circuit (see [bnCompressorGnark]).
func NewBNOctupletGnarkMDHasher(api frontend.API) *BNOctupletGnarkMDHasher {
	return &BNOctupletGnarkMDHasher{api: api, h: NewBNPackedGnarkHasher(api)}
}

// Reset clears the buffer.
func (h *BNOctupletGnarkMDHasher) Reset() { h.h.Reset() }

// Write appends KoalaBear elements.
func (h *BNOctupletGnarkMDHasher) Write(data ...circuit.Element) { h.h.Write(data...) }

// WriteOctuplet appends octuplets.
func (h *BNOctupletGnarkMDHasher) WriteOctuplet(data ...circuit.Octuplet) { h.h.WriteOctuplet(data...) }

// Sum returns the octuplet encoding of the BN-packed digest.
func (h *BNOctupletGnarkMDHasher) Sum() circuit.Octuplet {
	return BNDigestToOctupletGnark(h.api, h.h.Sum())
}
