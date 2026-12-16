package poseidon2

import (
	"math/big"
	"testing"

	kbcircuit "github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/circuit"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/consensys/gnark-crypto/ecc"
	"github.com/consensys/gnark-crypto/ecc/bls12-381/fr"
	blsposeidon2 "github.com/consensys/gnark-crypto/ecc/bls12-381/fr/poseidon2"
	"github.com/consensys/gnark/constraint/solver"
	"github.com/consensys/gnark/frontend"
	"github.com/consensys/gnark/frontend/cs/scs"
	"github.com/consensys/gnark/std/math/emulated"
	"github.com/consensys/gnark/test"
	"github.com/stretchr/testify/require"
)

// This file checks the packed-node helpers of poseidon2_bnpacked_native.go
// directly against their native definitions, rather than only through the fri
// Merkle paths that use them.

func frBig(e fr.Element) *big.Int { return e.BigInt(new(big.Int)) }

// packedDigest is the native value BLSDigestToPackedGnark must return for d.
func packedDigest(d fr.Element) *big.Int {
	return frBig(BLSPackOctuplet(BLSDigestToOctuplet(d)))
}

type blsDigestToPackedCircuit struct {
	D, Packed frontend.Variable
}

func (c *blsDigestToPackedCircuit) Define(api frontend.API) error {
	api.AssertIsEqual(BLSDigestToPackedGnark(api, c.D), c.Packed)
	return nil
}

// TestBLSDigestToPackedGnark checks the circuit against
// BLSPackOctuplet(BLSDigestToOctuplet(d)), for random digests and for the edges
// of the field, and that a wrong packed value is rejected.
func TestBLSDigestToPackedGnark(t *testing.T) {
	var minusOne fr.Element
	minusOne.SetInt64(-1)
	const numRandom = 10
	ds := make([]fr.Element, 0, 3+numRandom)
	ds = append(ds, fr.NewElement(0), fr.NewElement(5), minusOne)
	for range numRandom {
		var d fr.Element
		_, _ = d.SetRandom()
		ds = append(ds, d)
	}
	for _, d := range ds {
		w := &blsDigestToPackedCircuit{D: frBig(d), Packed: packedDigest(d)}
		require.NoError(t, test.IsSolved(&blsDigestToPackedCircuit{}, w, ecc.BLS12_381.ScalarField()),
			"circuit must match the native packed digest of %s", d.String())
	}

	var d fr.Element
	_, _ = d.SetRandom()
	w := &blsDigestToPackedCircuit{D: frBig(d), Packed: new(big.Int).Add(packedDigest(d), big.NewInt(1))}
	require.ErrorContains(t, test.IsSolved(&blsDigestToPackedCircuit{}, w, ecc.BLS12_381.ScalarField()),
		"blsDigestToPackedCircuit).Define", "circuit must reject a wrong packed digest")
}

// TestBLSDigestToPackedGnarkRejectsNonCanonical checks that the circuit
// rejects the split of d + r, which fits in 254 bits for small d and would
// pack to another value than the native encoding of d.
func TestBLSDigestToPackedGnarkRejectsNonCanonical(t *testing.T) {
	d := fr.NewElement(5)
	w := &blsDigestToPackedCircuit{D: frBig(d), Packed: packedDigest(d)}
	require.NoError(t, test.IsSolved(&blsDigestToPackedCircuit{}, w, ecc.BLS12_381.ScalarField()),
		"honest split must satisfy the circuit")

	plusR := func(m *big.Int, in, out []*big.Int) error {
		return blsDigestSplitHint(m, []*big.Int{new(big.Int).Add(in[0], fr.Modulus())}, out)
	}
	// The packed value of the d + r split, so only the below-modulus check can
	// reject it.
	w.Packed = packedSplitPlusR(t, d)
	err := test.IsSolved(&blsDigestToPackedCircuit{}, w, ecc.BLS12_381.ScalarField(),
		test.WithReplacementHint(solver.GetHintID(blsDigestSplitHint), plusR))
	require.ErrorContains(t, err, "rangecheck", "circuit must reject the split of d + r")
}

type blsCompressToPackedCircuit struct {
	Left, Right, Packed frontend.Variable
}

func (c *blsCompressToPackedCircuit) Define(api frontend.API) error {
	api.AssertIsEqual(BLSCompressToPackedGnark(api, c.Left, c.Right), c.Packed)
	return nil
}

// TestBLSCompressToPackedGnark checks the circuit against the native node
// compression of two packed digests, and that the children's order matters.
func TestBLSCompressToPackedGnark(t *testing.T) {
	l, r := BLSPackOctuplet(randDigestOctuplet()), BLSPackOctuplet(randDigestOctuplet())
	w := &blsCompressToPackedCircuit{Left: frBig(l), Right: frBig(r), Packed: packedDigest(BLSNodeCompress(l, r))}
	require.NoError(t, test.IsSolved(&blsCompressToPackedCircuit{}, w, ecc.BLS12_381.ScalarField()),
		"circuit must match the native compression")

	w.Left, w.Right = w.Right, w.Left
	require.ErrorContains(t, test.IsSolved(&blsCompressToPackedCircuit{}, w, ecc.BLS12_381.ScalarField()),
		"blsCompressToPackedCircuit).Define", "circuit must reject swapped children")
}

type blsPackSiblingCircuit struct {
	Sibling kbcircuit.Octuplet
	Packed  frontend.Variable
}

func (c *blsPackSiblingCircuit) Define(api frontend.API) error {
	api.AssertIsEqual(BLSPackSiblingGnark(api, c.Sibling), c.Packed)
	return nil
}

// TestBLSPackSiblingGnark checks that an honest (canonical) sibling packs as
// natively. A sibling is a free input, bound only through the Merkle root, so
// there is no soundness direction to test here.
func TestBLSPackSiblingGnark(t *testing.T) {
	for _, o := range []field.Octuplet{randDigestOctuplet(), field.RandomOctuplet()} {
		w := &blsPackSiblingCircuit{Sibling: octupletWitness(o), Packed: frBig(BLSPackOctuplet(o))}
		require.NoError(t, test.IsSolved(&blsPackSiblingCircuit{}, w, ecc.BLS12_381.ScalarField()),
			"honest sibling must pack as natively")
	}
}

type blsSumPackedCircuit struct {
	Inputs []kbcircuit.Element
	Packed frontend.Variable
}

func (c *blsSumPackedCircuit) Define(api frontend.API) error {
	h := NewBLSPackedGnarkHasher(api)
	h.Write(c.Inputs...)
	api.AssertIsEqual(h.SumPackedGnark(), c.Packed)
	return nil
}

// TestSumPackedGnark checks the circuit against the packed native digest of
// the same inputs, for lengths around the 8-element packing boundary, and that
// a changed input is rejected.
func TestSumPackedGnark(t *testing.T) {
	for _, n := range []int{1, 7, 8, 9, 17} {
		inputs := make([]field.Element, n)
		for i := range inputs {
			_, _ = inputs[i].SetRandom()
		}
		h := NewBLSPackedHasher()
		h.Write(inputs...)
		want := packedDigest(h.Sum())

		w := &blsSumPackedCircuit{Inputs: make([]kbcircuit.Element, n), Packed: want}
		for i := range inputs {
			w.Inputs[i] = kbcircuit.NewElementFromKoala(inputs[i])
		}
		template := &blsSumPackedCircuit{Inputs: make([]kbcircuit.Element, n)}
		require.NoError(t, test.IsSolved(template, w, ecc.BLS12_381.ScalarField()),
			"circuit must match the native packed digest of %d inputs", n)

		var one field.Element
		one.SetOne()
		changed := inputs[0]
		changed.Add(&changed, &one)
		w.Inputs[0] = kbcircuit.NewElementFromKoala(changed)
		require.ErrorContains(t, test.IsSolved(template, w, ecc.BLS12_381.ScalarField()),
			"blsSumPackedCircuit).Define", "circuit must reject a changed input (%d inputs)", n)
	}
}

// TestBLSCompressToPackedGnarkRejectsNonCanonical checks that the node-level
// helper rejects the split of d + r of its compressed digest d: the packed
// value of that split is supplied, so only the below-modulus check can catch
// it. The children are drawn until d + r fits in 254 bits, the case where the
// range checks alone would accept the split.
func TestBLSCompressToPackedGnarkRejectsNonCanonical(t *testing.T) {
	limit := new(big.Int).Lsh(big.NewInt(1), fr.Bits)
	var l, r, d fr.Element
	for {
		l, r = BLSPackOctuplet(randDigestOctuplet()), BLSPackOctuplet(randDigestOctuplet())
		d = BLSNodeCompress(l, r)
		if new(big.Int).Add(frBig(d), fr.Modulus()).Cmp(limit) < 0 {
			break
		}
	}
	w := &blsCompressToPackedCircuit{Left: frBig(l), Right: frBig(r), Packed: packedDigest(d)}
	require.NoError(t, test.IsSolved(&blsCompressToPackedCircuit{}, w, ecc.BLS12_381.ScalarField()),
		"honest compression must satisfy the circuit")

	w.Packed = packedSplitPlusR(t, d)
	plusR := func(m *big.Int, in, out []*big.Int) error {
		return blsDigestSplitHint(m, []*big.Int{new(big.Int).Add(in[0], fr.Modulus())}, out)
	}
	err := test.IsSolved(&blsCompressToPackedCircuit{}, w, ecc.BLS12_381.ScalarField(),
		test.WithReplacementHint(solver.GetHintID(blsDigestSplitHint), plusR))
	require.ErrorContains(t, err, "rangecheck", "circuit must reject the split of d + r")
}

// packedSplitPlusR packs the limbs of the split of d + r, the value a prover
// would claim with a hint that splits d + r instead of d.
func packedSplitPlusR(t *testing.T, d fr.Element) *big.Int {
	t.Helper()
	limbs := make([]*big.Int, blsDigestNbLimbs+1)
	for i := range limbs {
		limbs[i] = new(big.Int)
	}
	plusR := new(big.Int).Add(frBig(d), fr.Modulus())
	require.NoError(t, blsDigestSplitHint(nil, []*big.Int{plusR}, limbs), "split d + r")
	packed := new(big.Int)
	for i := range blsDigestNbLimbs {
		packed.Lsh(packed, BLSPackedBitsPerKoala).Add(packed, limbs[i])
	}
	return packed
}

// TestSumPackedGnarkRejectsNonCanonicalInput feeds one input as the raw,
// non-canonical limb x + p (same field element as x). The honest canonical
// split hashes it as x, matching the native digest; a hint that keeps x + p
// as the "canonical" value would hash another element and must be rejected.
func TestSumPackedGnarkRejectsNonCanonicalInput(t *testing.T) {
	const n = 9
	inputs := make([]field.Element, n)
	for i := range inputs {
		_, _ = inputs[i].SetRandom()
	}
	inputs[0].SetUint64(5) // x + p = p + 5 < 2^31, a valid 31-bit limb
	h := NewBLSPackedHasher()
	h.Write(inputs...)

	template := &blsSumPackedCircuit{Inputs: make([]kbcircuit.Element, n)}
	ccs, err := frontend.Compile(ecc.BLS12_381.ScalarField(), scs.NewBuilder, template)
	require.NoError(t, err, "circuit must compile")

	w := &blsSumPackedCircuit{Inputs: make([]kbcircuit.Element, n), Packed: packedDigest(h.Sum())}
	for i := range inputs {
		w.Inputs[i] = kbcircuit.NewElementFromKoala(inputs[i])
	}
	nonCanonical := new(big.Int).Add(big.NewInt(5), big.NewInt(2130706433))
	w.Inputs[0] = kbcircuit.Element{EV: emulated.Element[emulated.KoalaBear]{Limbs: []frontend.Variable{nonCanonical}}}
	full, err := frontend.NewWitness(w, ecc.BLS12_381.ScalarField())
	require.NoError(t, err, "witness must build")
	require.NoError(t, ccs.IsSolved(full), "a non-canonical input must hash as its canonical value")

	// Claim q = 0 and x = v: the split keeps x + p, which is >= p. The claimed
	// output is the digest of that split, so the final equality holds and only
	// the canonical check can reject it.
	keep := func(_ *big.Int, in, out []*big.Int) error {
		out[0].SetInt64(0)
		out[1].Rsh(in[0], 24)
		out[2].And(in[0], big.NewInt(1<<24-1))
		return nil
	}
	slots := make([]*big.Int, n)
	for i := range inputs {
		slots[i] = new(big.Int).SetUint64(inputs[i].Uint64())
	}
	slots[0] = nonCanonical
	w.Packed = packedDigest(blsPackedSumRawSlots(slots))
	forged, err := frontend.NewWitness(w, ecc.BLS12_381.ScalarField())
	require.NoError(t, err, "witness must build")
	err = ccs.IsSolved(forged, solver.OverrideHint(solver.GetHintID(koalaCanonicalSplitHint), keep))
	require.ErrorContains(t, err, "is not satisfied", "circuit must reject a non-canonical split of an input")
}

// blsPackedSumRawSlots is the native BLS-packed digest of raw 31-bit slot
// values, which may be non-canonical (>= p): what the circuit would hash if
// the canonical check let a value through unreduced. It mirrors
// [blsPackedSumBytesReference] on integers.
func blsPackedSumRawSlots(slots []*big.Int) fr.Element {
	md := blsposeidon2.NewMerkleDamgardHasher()
	for start := 0; start < len(slots); start += BLSPackedNbKoalaPerLimb {
		end := min(start+BLSPackedNbKoalaPerLimb, len(slots))
		acc := new(big.Int)
		for _, s := range slots[start:end] {
			acc.Lsh(acc, BLSPackedBitsPerKoala).Add(acc, s)
		}
		var e fr.Element
		e.SetBigInt(acc)
		b := e.Bytes()
		_, _ = md.Write(b[:])
	}
	var length fr.Element
	length.SetUint64(uint64(len(slots)))
	lb := length.Bytes()
	_, _ = md.Write(lb[:])
	var res fr.Element
	res.SetBytes(md.Sum(nil))
	return res
}

type blsPackSiblingConstCircuit struct {
	Sibling [6]kbcircuit.Element
	Packed  frontend.Variable
}

func (c *blsPackSiblingConstCircuit) Define(api frontend.API) error {
	kb := kbcircuit.NewAPI(api)
	var o kbcircuit.Octuplet
	copy(o[:], c.Sibling[:])
	o[6], o[7] = kb.Const(7), kb.Zero() // constants: one limb, and no limb at all
	api.AssertIsEqual(BLSPackSiblingGnark(api, o), c.Packed)
	return nil
}

// TestBLSPackSiblingGnarkConstants checks the coordinates that are circuit
// constants, as the zero padding of an extension value can be: a constant
// zero has no limb and takes the reduced branch, which must pack it as 0.
func TestBLSPackSiblingGnarkConstants(t *testing.T) {
	o := field.RandomOctuplet()
	o[6].SetUint64(7)
	o[7].SetZero()
	w := &blsPackSiblingConstCircuit{Packed: frBig(BLSPackOctuplet(o))}
	for i := range w.Sibling {
		w.Sibling[i] = kbcircuit.NewElementFromKoala(o[i])
	}
	require.NoError(t, test.IsSolved(&blsPackSiblingConstCircuit{}, w, ecc.BLS12_381.ScalarField()),
		"constant coordinates must pack as natively")
}
