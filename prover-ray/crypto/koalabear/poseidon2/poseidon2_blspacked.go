package poseidon2

import (
	"encoding/binary"
	"math/big"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/circuit"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/consensys/gnark-crypto/ecc/bls12-381/fr"
	blsposeidon2 "github.com/consensys/gnark-crypto/ecc/bls12-381/fr/poseidon2"
	"github.com/consensys/gnark/frontend"
	gnarkhash "github.com/consensys/gnark/std/hash"
	gkrposeidon2 "github.com/consensys/gnark/std/permutation/poseidon2/gkr-poseidon2"
	"github.com/consensys/gnark/std/rangecheck"
)

// BLS-packed Poseidon2 hashing of KoalaBear elements.
//
// Instead of emulating the KoalaBear Poseidon2 permutation inside a BLS12-381
// circuit (see [KoalagnarkMDHasher]), this hasher packs as many KoalaBear
// elements as possible into a single BLS12-381 scalar-field element and hashes the
// packed elements with the *native* BLS12-381 Poseidon2 Merkle-Damgard hasher.
//
// Packing layout: a KoalaBear element is canonically < 2^31, and the BLS12-381
// scalar field has ~255 bits, so [BLSPackedNbKoalaPerLimb] = 8 elements fit in
// one BLS12-381 element (8*31 = 248 bits < 254) without any wrap-around. A chunk
// (x_0, ..., x_{k-1}), k <= 8, is packed big-endian as
//
//	sum_i x_i * 2^(31*(k-1-i))
//
// The length n (number of KoalaBear elements) is absorbed as a final block,
// as otherwise e.g. [x] and [0, x] would collide.
//
// The digest is a single BLS12-381 element; it is NOT compatible with
// [MDHasher]/[KoalagnarkMDHasher] digests. Merkle nodes are hashed with
// [BLSNodeCompress] / [BLSNodeCompressGnark].

const (
	// BLSPackedBitsPerKoala is the number of bits reserved for each KoalaBear
	// element when packing.
	BLSPackedBitsPerKoala = 31
	// BLSPackedNbKoalaPerLimb is the number of KoalaBear elements packed in a
	// single BLS12-381 scalar-field element.
	BLSPackedNbKoalaPerLimb = 8
)

// ---------------------------------------------------------------------------
// Native
// ---------------------------------------------------------------------------

// BLSPackedHasher is the native counterpart of [BLSPackedGnarkHasher].
type BLSPackedHasher struct {
	buffer []field.Element
}

// NewBLSPackedHasher returns a new native BLS-packed hasher. The input length n
// is absorbed as a final block.
func NewBLSPackedHasher() *BLSPackedHasher { return &BLSPackedHasher{} }

// Reset clears the buffer.
func (h *BLSPackedHasher) Reset() { h.buffer = h.buffer[:0] }

// Write appends KoalaBear elements to the buffer.
func (h *BLSPackedHasher) Write(data ...field.Element) {
	h.buffer = append(h.buffer, data...)
}

// WriteOctuplet appends octuplets to the buffer.
func (h *BLSPackedHasher) WriteOctuplet(data ...field.Octuplet) {
	for i := range data {
		h.buffer = append(h.buffer, data[i][:]...)
	}
}

// blsPackedPerm is the BLS12-381 Poseidon2 permutation with gnark-crypto's default
// parameters (width 2), the same one used by gnark's std/hash/poseidon2.
var blsPackedPerm = blsposeidon2.NewDefaultPermutation()

// Sum returns the BLS12-381 digest of the buffered elements. It does not modify
// the buffer.
//
// The Merkle-Damgard chain works on fr.Element directly, with the same
// compression as gnark-crypto's (state, block) -> P(state, block)[1] + block,
// so there is no byte encoding/decoding per block. The digest is identical
// to blsposeidon2.NewMerkleDamgardHasher fed with the big-endian encodings.
func (h *BLSPackedHasher) Sum() fr.Element {
	n := len(h.buffer)
	var length, state fr.Element
	length.SetUint64(uint64(n))
	for start := 0; start < n; start += BLSPackedNbKoalaPerLimb {
		end := min(start+BLSPackedNbKoalaPerLimb, n)
		state = blsPackedCompress(state, blsPackChunk(h.buffer[start:end]))
	}
	state = blsPackedCompress(state, length) // n is absorbed as a final block
	return state
}

func blsPackedCompress(state, block fr.Element) fr.Element {
	x := [2]fr.Element{state, block}
	if err := blsPackedPerm.Permutation(x[:]); err != nil {
		panic(err)
	}
	x[1].Add(&x[1], &block)
	return x[1]
}

// BLSNodeCompress is the Merkle node hash for BLS-packed trees: gnark-crypto's
// width-2 BLS12-381 Poseidon2 compression, P2(left, right)[1] + right. It matches
// gnark std's Permutation.Compress, see [BLSNodeCompressGnark].
func BLSNodeCompress(left, right fr.Element) fr.Element {
	return blsPackedCompress(left, right)
}

// blsPackChunk packs up to 8 KoalaBear elements into one BLS12-381 element without
// big.Int: the 31-bit slots are written into four 64-bit words, which are then
// converted to Montgomery form once.
func blsPackChunk(xs []field.Element) fr.Element {
	var w [4]uint64 // little-endian words of the packed integer
	k := len(xs)
	for i, x := range xs {
		v := x.Uint64()
		off := BLSPackedBitsPerKoala * (k - 1 - i) // big-endian slot order
		word, shift := off/64, uint(off%64)
		w[word] |= v << shift
		if shift+BLSPackedBitsPerKoala > 64 {
			w[word+1] |= v >> (64 - shift)
		}
	}
	var b [fr.Bytes]byte
	binary.BigEndian.PutUint64(b[0:8], w[3])
	binary.BigEndian.PutUint64(b[8:16], w[2])
	binary.BigEndian.PutUint64(b[16:24], w[1])
	binary.BigEndian.PutUint64(b[24:32], w[0])
	e, err := fr.BigEndian.Element(&b) // < 2^248, always canonical
	if err != nil {
		panic(err)
	}
	return e
}

// ---------------------------------------------------------------------------
// Circuit
// ---------------------------------------------------------------------------

// BLSPackedGnarkHasher hashes emulated KoalaBear elements using BLS12-381-native
// Poseidon2 after packing them 8-per-BLS12-381-element. It must be compiled over
// BLS12-381.
type BLSPackedGnarkHasher struct {
	api      frontend.API
	koalaAPI *circuit.KoalaBearAPI
	buffer   []circuit.Element
}

// NewBLSPackedGnarkHasher creates a new in-circuit BLS-packed hasher. The input
// length n is absorbed as a final block. Its compressions are proven with GKR,
// which only pays off with many hashes per circuit (see [blsCompressorGnark]).
func NewBLSPackedGnarkHasher(api frontend.API) *BLSPackedGnarkHasher {
	return &BLSPackedGnarkHasher{api: api, koalaAPI: circuit.NewAPI(api)}
}

// Reset clears the buffer.
func (h *BLSPackedGnarkHasher) Reset() { h.buffer = h.buffer[:0] }

// Write appends KoalaBear elements to the buffer.
func (h *BLSPackedGnarkHasher) Write(data ...circuit.Element) {
	h.buffer = append(h.buffer, data...)
}

// WriteOctuplet appends octuplets to the buffer.
func (h *BLSPackedGnarkHasher) WriteOctuplet(data ...circuit.Octuplet) {
	for i := range data {
		h.buffer = append(h.buffer, data[i][:]...)
	}
}

// Sum returns the BLS12-381 digest of the buffered elements. It does not modify
// the buffer.
func (h *BLSPackedGnarkHasher) Sum() frontend.Variable {
	n := len(h.buffer)
	md := gnarkhash.NewMerkleDamgardHasher(h.api, blsCompressorGnark(h.api), 0)
	md.Write(h.pack()...)
	// n is absorbed as a final block, which costs one extra permutation
	md.Write(n)
	return md.Sum()
}

func (h *BLSPackedGnarkHasher) pack() []frontend.Variable {
	return packKoalaCanonical(h.api, h.koalaAPI, h.buffer)
}

// BLSNodeCompressGnark is the in-circuit Merkle node hash for BLS-packed trees,
// matching [BLSNodeCompress]: the width-2 BLS12-381 Poseidon2 compression. It is
// proven with GKR, which only pays off with many hashes per circuit (see
// [blsCompressorGnark]).
func BLSNodeCompressGnark(api frontend.API, left, right frontend.Variable) frontend.Variable {
	return blsCompressorGnark(api).Compress(left, right)
}

// blsCompressorGnark returns the in-circuit BLS12-381 Poseidon2 compression used by
// every BLS-packed hash: P(a, b)[1] + b, the function of gnark std's
// poseidon2.Permutation.Compress and of [blsPackedCompress] natively.
//
// It is gnark's GKR compressor: all the compressions of a circuit are proven
// together by one GKR sub-protocol instead of ~300 PLONK constraints each.
// The compressor is created once per circuit and cached by gnark, so every
// call site shares the same GKR instance.
//
// The GKR verifier's cost grows with log2 of the number of compressions in
// the circuit, padded to a power of two, not linearly: about 0.46M PLONK
// constraints for 2 compressions, plus about 0.28M each time their number
// doubles (2.4M for 130). A circuit with a single compression is solved
// without GKR. Emulated KoalaBear Poseidon2 costs about 37K constraints per
// compression, so GKR is cheaper only above about 100 compressions per
// circuit (about 1,000 KoalaBear inputs to [BLSPackedGnarkHasher]). It pays
// off in the wrapper, where the Merkle paths of every FRI query run here; a
// circuit with a few hashes pays hundreds of thousands of constraints. See
// TestBLSCompressOctupletConstraints and TestBLSPackedVsEmulatedConstraints.
// gnark std's plain poseidon2 compressor implements the same function behind
// the same [gnarkhash.Compressor] interface, for a circuit that needs one.
func blsCompressorGnark(api frontend.API) gnarkhash.Compressor {
	c, err := gkrposeidon2.NewCompressor(api)
	if err != nil {
		panic(err)
	}
	return c
}

// packKoalaCanonical packs KoalaBear elements into native BLS12-381 variables, 8
// per variable, with the layout of [blsPackChunk]. Each element is first
// brought to its canonical value in [0, p) by [canonicalKoala]: this keeps
// the encoding unique (x and x+p must not hash differently) and guarantees
// each slot fits in 31 bits.
func packKoalaCanonical(api frontend.API, koalaAPI *circuit.KoalaBearAPI, xs []circuit.Element) []frontend.Variable {
	rc := rangecheck.New(api)
	// shift = 2^31, the slot multiplier
	shift := new(big.Int).Lsh(big.NewInt(1), BLSPackedBitsPerKoala)
	// pack the KoalaBear elements into native BLS12-381 variables, 8 per variable
	res := make([]frontend.Variable, 0, (len(xs)+BLSPackedNbKoalaPerLimb-1)/BLSPackedNbKoalaPerLimb)
	for start := 0; start < len(xs); start += BLSPackedNbKoalaPerLimb {
		end := min(start+BLSPackedNbKoalaPerLimb, len(xs))
		var acc frontend.Variable = 0
		for i := start; i < end; i++ {
			// canonicalKoala returns a native variable in [0, p) for the KoalaBear element,
			// which is guaranteed to fit in 31 bits.
			// The packing is big-endian.
			// uniqueness is guaranteed by the canonicalization, so x and x+p cannot hash differently.
			x := canonicalKoala(api, koalaAPI, rc, xs[i])
			// acc = acc * 2^31 + x
			acc = api.Add(api.Mul(acc, shift), x)
		}
		res = append(res, acc)
	}
	return res
}

// KoalaBear modulus p = 2^31 - 2^24 + 1 = 127 * 2^24 + 1.
var (
	koalaModulus = big.NewInt(2130706433)
	koalaLowMask = big.NewInt(1<<24 - 1)
)

// koalaCanonicalSplitHint takes v in [0, 2^31) and computes (q, h, l) such that
// v = q*p + x with q in {0, 1}, x = v mod p, and x = h*2^24 + l with
// h < 2^7 and l < 2^24.
func koalaCanonicalSplitHint(_ *big.Int, in, out []*big.Int) error {
	q, x := new(big.Int), new(big.Int)
	// in[0] = q*p + x, 0 <= x < p
	q.DivMod(in[0], koalaModulus, x)
	out[0].Set(q)
	// take the high 7 bits of x as h
	out[1].Rsh(x, 24)
	// take the low 24 bits of x as l
	out[2].And(x, koalaLowMask)
	return nil
}

// reducedLimb returns the single limb of e after the weak reduction, as a
// native variable. A constant zero has no limb at all, and gives 0.
func reducedLimb(koalaAPI *circuit.KoalaBearAPI, e circuit.Element) frontend.Variable {
	// Weak reduction: the result v (one 31-bit limb) satisfies v ≡ e (mod p)
	// and v < 2^31, but NOT v < p, so v is x or x+p. Callers must make it
	// canonical ([canonicalKoala]) or bound it below p ([BLSPackDigestGnark]).
	reduced := koalaAPI.EmulatedField().Reduce(&e.EV)
	// A constant zero has no limbs.
	if len(reduced.Limbs) == 0 {
		return 0
	}
	return reduced.Limbs[0]
}

// canonicalKoala returns the canonical value x in [0, p) of a KoalaBear
// element as a native variable, following SP1's reduceWithMaxBits.
//
// After the weak Reduce, gnark constrains the single 31-bit limb, so
// v < 2^31 < 2p and the quotient q = floor(v/p) is 0 or 1 (B = 31). We then
// check:
//
//	q * (q - 1) = 0
//	v = q*p + h*2^24 + l
//	h < 2^7, l < 2^24            (so x < 2^31)
//	IsZero(h - 127) * l = 0      (so x < p = 127*2^24 + 1)
//
// If q were 1 while v < p, x = v - p would wrap mod r and could not be
// written as h*2^24 + l with those bounds, so the checks reject it.
func canonicalKoala(
	api frontend.API, koalaAPI *circuit.KoalaBearAPI, rc frontend.Rangechecker, e circuit.Element,
) frontend.Variable {
	// v is the single limb of e after the weak reduction, in [0, 2^31)
	v := reducedLimb(koalaAPI, e)

	out, err := api.Compiler().NewHint(koalaCanonicalSplitHint, 3, v)
	if err != nil {
		panic(err)
	}
	q, hi, lo := out[0], out[1], out[2]

	// q is boolean
	api.AssertIsBoolean(q)
	// hi < 2^7
	rc.Check(hi, 7)
	// lo < 2^24
	rc.Check(lo, 24)
	// x = hi*2^24 + lo
	x := api.Add(api.Mul(hi, 1<<24), lo)
	// v = q*p + x
	api.AssertIsEqual(v, api.Add(api.Mul(q, koalaModulus), x))
	// (h == 127) * l == 0
	api.AssertIsEqual(api.Mul(api.IsZero(api.Sub(hi, 127)), lo), 0)
	return x
}
