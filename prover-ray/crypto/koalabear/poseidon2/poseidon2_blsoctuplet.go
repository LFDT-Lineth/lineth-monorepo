package poseidon2

import (
	"math/big"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/circuit"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/consensys/gnark-crypto/ecc/bls12-381/fr"
	"github.com/consensys/gnark/frontend"
	"github.com/consensys/gnark/std/rangecheck"
)

// BLS-packed Merkle digests carried as KoalaBear octuplets.
//
// The FRI/PCS code stores every Merkle digest as a field.Octuplet. To hash
// with BLS12-381 Poseidon2 without changing those types, a BLS12-381 digest d is
// encoded as an octuplet of 8 limbs of 30 bits taken from the low 240 bits of
// d, o[0] holding the highest:
//
//	o[i] = (d >> 30*(7-i)) mod 2^30
//
// Every limb is below 2^30 < p, so the octuplet is always canonical, and the
// digest keeps 240 bits (about 2^120 collision resistance, against about
// 2^124 for a native KoalaBear octuplet).
//
// To hash an octuplet again (a Merkle node), it is packed back into one BLS12-381
// element with [blsPackChunk]'s 31-bit slots, o[0] highest. The 31-bit slots
// keep the packing injective for any canonical octuplet, not only for digest
// encodings, since some trees use non-digest octuplets as leaves (e.g. the
// FRI layers' extension values).

const (
	blsDigestLimbBits = 30
	blsDigestNbLimbs  = 8
	blsDigestHighBits = fr.Bits - blsDigestLimbBits*blsDigestNbLimbs // 15
)

// BLSDigestToOctuplet encodes a BLS12-381 digest as an octuplet: the low 240 bits
// in 8 limbs of 30 bits, highest first.
func BLSDigestToOctuplet(d fr.Element) field.Octuplet {
	w := d.Bits() // regular form, little-endian words
	var o field.Octuplet
	for i := range blsDigestNbLimbs {
		off := blsDigestLimbBits * (blsDigestNbLimbs - 1 - i)
		word, shift := off/64, uint(off%64)
		v := w[word] >> shift
		if shift+blsDigestLimbBits > 64 {
			v |= w[word+1] << (64 - shift)
		}
		o[i].SetUint64(v & (1<<blsDigestLimbBits - 1))
	}
	return o
}

// BLSPackOctuplet packs an octuplet into one BLS12-381 element, 31 bits per slot,
// o[0] highest. It is injective on canonical octuplets.
func BLSPackOctuplet(o field.Octuplet) fr.Element {
	return blsPackChunk(o[:])
}

// BLSCompressOctuplet is the Merkle node hash of BLS-packed trees on octuplet
// digests: both children are packed, compressed with [BLSNodeCompress] and the
// result encoded back with [BLSDigestToOctuplet].
func BLSCompressOctuplet(left, right field.Octuplet) field.Octuplet {
	return BLSDigestToOctuplet(BLSNodeCompress(BLSPackOctuplet(left), BLSPackOctuplet(right)))
}

// BLSOctupletMDHasher is a leaf hasher with the same interface shape as
// [MDHasher]: it hashes KoalaBear elements with the BLS-packed Merkle-Damgard
// hasher (length as a suffix, so it accepts any input) and returns the digest
// encoded as an octuplet.
type BLSOctupletMDHasher struct {
	h *BLSPackedHasher
}

// NewBLSOctupletMDHasher returns an empty BLS-packed leaf hasher.
func NewBLSOctupletMDHasher() *BLSOctupletMDHasher {
	return &BLSOctupletMDHasher{h: NewBLSPackedHasher()}
}

// Reset clears the buffer.
func (h *BLSOctupletMDHasher) Reset() { h.h.Reset() }

// WriteElements appends KoalaBear elements.
func (h *BLSOctupletMDHasher) WriteElements(data ...field.Element) { h.h.Write(data...) }

// SumDigest returns the octuplet encoding of the BLS-packed digest.
func (h *BLSOctupletMDHasher) SumDigest() field.Octuplet {
	return BLSDigestToOctuplet(h.h.Sum())
}

// ---------------------------------------------------------------------------
// Circuit
// ---------------------------------------------------------------------------

// blsDigestSplitHint splits d into its 8 limbs of 30 bits, highest first, and
// the remaining high part d >> 240.
func blsDigestSplitHint(_ *big.Int, in, out []*big.Int) error {
	d := new(big.Int).Set(in[0])
	mask := new(big.Int).Lsh(big.NewInt(1), blsDigestLimbBits)
	mask.Sub(mask, big.NewInt(1))
	for i := blsDigestNbLimbs - 1; i >= 0; i-- {
		out[i].And(d, mask)
		d.Rsh(d, blsDigestLimbBits)
	}
	out[blsDigestNbLimbs].Set(d)
	return nil
}

// splitBLSDigestGnark returns the 8 limbs of the digest encoding of d, highest
// first, as [BLSDigestToOctuplet] computes them. The limbs are range-checked to
// 30 bits and the high part to 15 bits, and d is recomposed from them. The
// integer recomposition can reach 2^255, which exceeds the BLS12-381 modulus r, so
// both d and d + r would decompose when d + r < 2^255. The decomposition is
// therefore also checked to be below r, which makes it the unique one and
// keeps the circuit in agreement with the native encoding.
func splitBLSDigestGnark(api frontend.API, d frontend.Variable) [blsDigestNbLimbs]frontend.Variable {
	out, err := api.Compiler().NewHint(blsDigestSplitHint, blsDigestNbLimbs+1, d)
	if err != nil {
		panic(err)
	}
	rc := rangecheck.New(api)
	var (
		high                   = out[blsDigestNbLimbs]
		low  frontend.Variable = 0
		res  [blsDigestNbLimbs]frontend.Variable
	)
	rc.Check(high, blsDigestHighBits)
	for i := range blsDigestNbLimbs {
		rc.Check(out[i], blsDigestLimbBits)
		low = api.Add(api.Mul(low, 1<<blsDigestLimbBits), out[i])
		res[i] = out[i]
	}
	// high*2^240 + low = d (mod r).
	api.AssertIsEqual(api.Add(api.Mul(high, blsTwoPowOctupletCapacity), low), d)
	// high*2^240 + low < r as integers, so the split is the one of d, not of
	// d + r.
	assertBelowModulus(api, rc, high, low)
	return res
}

// BLSDigestToOctupletGnark mirrors [BLSDigestToOctuplet], with the limbs from
// [splitBLSDigestGnark].
func BLSDigestToOctupletGnark(api frontend.API, d frontend.Variable) circuit.Octuplet {
	var o circuit.Octuplet
	for i, limb := range splitBLSDigestGnark(api, d) {
		o[i] = circuit.WrapFrontendVariable(limb)
	}
	return o
}

// blsTwoPowOctupletCapacity is 2^240, the number of values an octuplet digest
// encoding can hold (8 limbs of 30 bits).
var blsTwoPowOctupletCapacity = new(big.Int).Lsh(big.NewInt(1), blsDigestLimbBits*blsDigestNbLimbs)

// assertBelowModulus asserts high*2^240 + low < r, where high < 2^15 and
// low < 2^240 are already range-checked. With r = rHigh*2^240 + rLow, this
// holds iff high < rHigh, or high = rHigh and low < rLow.
func assertBelowModulus(api frontend.API, rc frontend.Rangechecker, high, low frontend.Variable) {
	r := fr.Modulus()
	// rHigh = r >> 240, the top 15 bits of r, split as high is.
	rHigh := new(big.Int).Rsh(r, blsDigestLimbBits*blsDigestNbLimbs)
	// rLow = r - rHigh*2^240 = r mod 2^240, the low 240 bits of r, split as
	// low is.
	rLow := new(big.Int).Sub(r, new(big.Int).Mul(rHigh, blsTwoPowOctupletCapacity))

	// high <= rHigh: rHigh - high wraps around r when high > rHigh.
	diffHigh := api.Sub(rHigh, high)
	rc.Check(diffHigh, blsDigestHighBits)

	// diffLow = rLow - 1 - low (mod r) is < 2^240 iff low < rLow: for
	// low >= rLow it wraps around r to a value >= r - 2^240 > 2^240.
	diffLow := api.Sub(new(big.Int).Sub(rLow, big.NewInt(1)), low)
	// low < rLow is only needed when high = rHigh; when high < rHigh any low
	// is fine. The range check therefore runs on diffLow if high = rHigh, and
	// on the constant 0 otherwise, which always passes.
	rc.Check(api.Select(api.IsZero(diffHigh), diffLow, 0), blsDigestLimbBits*blsDigestNbLimbs)
}

// BLSPackOctupletGnark mirrors [BLSPackOctuplet] for any octuplet. Each limb is
// brought to its canonical value first, as in the BLS-packed hasher.
func BLSPackOctupletGnark(api frontend.API, o circuit.Octuplet) frontend.Variable {
	return packKoalaCanonical(api, circuit.NewAPI(api), o[:])[0]
}

// BLSPackDigestGnark mirrors [BLSPackOctuplet] for an octuplet that encodes a
// BLS digest ([BLSDigestToOctuplet]), and is cheaper than [BLSPackOctupletGnark]:
// after the weak reduction each limb is range-checked to 30 bits, which makes
// it its canonical value (< 2^30 < p) without the canonical check. An
// octuplet with a limb >= 2^30 is never a digest encoding and is rejected.
func BLSPackDigestGnark(api frontend.API, o circuit.Octuplet) frontend.Variable {
	koalaAPI := circuit.NewAPI(api)
	rc := rangecheck.New(api)
	var acc frontend.Variable = 0
	for i := range o {
		// gnark's weak reduction bounds v to 31 bits, not below p, so a
		// prover may supply limb + p instead of limb. The 30-bit check
		// rejects it (limb + p >= p > 2^30), and any v that passes is
		// below 2^30 < p, hence already canonical.
		v := reducedLimb(koalaAPI, o[i])
		rc.Check(v, blsDigestLimbBits)
		// 30-bit limb in a 31-bit slot: digests pack like any KoalaBear octuplet.
		acc = api.Add(api.Mul(acc, 1<<BLSPackedBitsPerKoala), v)
	}
	return acc
}

// BLSCompressOctupletGnark mirrors [BLSCompressOctuplet] when both children are
// digest encodings, which holds for every Merkle node above the leaves. Use
// [BLSCompressPackedGnark] with [BLSPackOctupletGnark] for a child that is a raw
// octuplet (e.g. an FRI layer's extension value used as a leaf). Like every
// BLS-packed hash in circuit, it is proven with GKR, which only pays off with
// many hashes per circuit (see [blsCompressorGnark]).
func BLSCompressOctupletGnark(api frontend.API, left, right circuit.Octuplet) circuit.Octuplet {
	return BLSCompressPackedGnark(api, BLSPackDigestGnark(api, left), BLSPackDigestGnark(api, right))
}

// BLSCompressPackedGnark compresses two already packed children and encodes
// the result as an octuplet. It is proven with GKR (see [blsCompressorGnark]).
func BLSCompressPackedGnark(api frontend.API, left, right frontend.Variable) circuit.Octuplet {
	return BLSDigestToOctupletGnark(api, BLSNodeCompressGnark(api, left, right))
}

// BLSOctupletGnarkMDHasher mirrors [BLSOctupletMDHasher].
type BLSOctupletGnarkMDHasher struct {
	api frontend.API
	h   *BLSPackedGnarkHasher
}

// NewBLSOctupletGnarkMDHasher returns an empty in-circuit BLS-packed leaf
// hasher. It is proven with GKR, which only pays off with many hashes per
// circuit (see [blsCompressorGnark]).
func NewBLSOctupletGnarkMDHasher(api frontend.API) *BLSOctupletGnarkMDHasher {
	return &BLSOctupletGnarkMDHasher{api: api, h: NewBLSPackedGnarkHasher(api)}
}

// Reset clears the buffer.
func (h *BLSOctupletGnarkMDHasher) Reset() { h.h.Reset() }

// Write appends KoalaBear elements.
func (h *BLSOctupletGnarkMDHasher) Write(data ...circuit.Element) { h.h.Write(data...) }

// WriteOctuplet appends octuplets.
func (h *BLSOctupletGnarkMDHasher) WriteOctuplet(data ...circuit.Octuplet) {
	h.h.WriteOctuplet(data...)
}

// Sum returns the octuplet encoding of the BLS-packed digest.
func (h *BLSOctupletGnarkMDHasher) Sum() circuit.Octuplet {
	return BLSDigestToOctupletGnark(h.api, h.h.Sum())
}
