package poseidon2

import (
	"math/big"
	"testing"

	kbcircuit "github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/circuit"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/consensys/gnark-crypto/ecc"
	"github.com/consensys/gnark-crypto/ecc/bn254/fr"
	"github.com/consensys/gnark/constraint/solver"
	"github.com/consensys/gnark/frontend"
	"github.com/consensys/gnark/test"
	"github.com/stretchr/testify/require"
)

// This file checks the packed-node helpers of poseidon2_bnpacked_native.go
// directly against their native definitions, rather than only through the fri
// Merkle paths that use them.

func frBig(e fr.Element) *big.Int { return e.BigInt(new(big.Int)) }

// packedDigest is the native value BNDigestToPackedGnark must return for d.
func packedDigest(d fr.Element) *big.Int {
	return frBig(BNPackOctuplet(BNDigestToOctuplet(d)))
}

type bnDigestToPackedCircuit struct {
	D, Packed frontend.Variable
}

func (c *bnDigestToPackedCircuit) Define(api frontend.API) error {
	api.AssertIsEqual(BNDigestToPackedGnark(api, c.D), c.Packed)
	return nil
}

// TestBNDigestToPackedGnark checks the circuit against
// BNPackOctuplet(BNDigestToOctuplet(d)), for random digests and for the edges
// of the field, and that a wrong packed value is rejected.
func TestBNDigestToPackedGnark(t *testing.T) {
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
		w := &bnDigestToPackedCircuit{D: frBig(d), Packed: packedDigest(d)}
		require.NoError(t, test.IsSolved(&bnDigestToPackedCircuit{}, w, ecc.BN254.ScalarField()),
			"circuit must match the native packed digest of %s", d.String())
	}

	var d fr.Element
	_, _ = d.SetRandom()
	w := &bnDigestToPackedCircuit{D: frBig(d), Packed: new(big.Int).Add(packedDigest(d), big.NewInt(1))}
	require.ErrorContains(t, test.IsSolved(&bnDigestToPackedCircuit{}, w, ecc.BN254.ScalarField()),
		"bnDigestToPackedCircuit).Define", "circuit must reject a wrong packed digest")
}

// TestBNDigestToPackedGnarkRejectsNonCanonical checks that the circuit
// rejects the split of d + r, which fits in 254 bits for small d and would
// pack to another value than the native encoding of d.
func TestBNDigestToPackedGnarkRejectsNonCanonical(t *testing.T) {
	d := fr.NewElement(5)
	w := &bnDigestToPackedCircuit{D: frBig(d), Packed: packedDigest(d)}
	require.NoError(t, test.IsSolved(&bnDigestToPackedCircuit{}, w, ecc.BN254.ScalarField()),
		"honest split must satisfy the circuit")

	plusR := func(m *big.Int, in, out []*big.Int) error {
		return bnDigestSplitHint(m, []*big.Int{new(big.Int).Add(in[0], fr.Modulus())}, out)
	}
	// The packed value of the d + r split, so only the below-modulus check can
	// reject it.
	var bi big.Int
	limbs := make([]*big.Int, bnDigestNbLimbs+1)
	for i := range limbs {
		limbs[i] = new(big.Int)
	}
	bi.Add(frBig(d), fr.Modulus())
	require.NoError(t, bnDigestSplitHint(nil, []*big.Int{&bi}, limbs), "split d + r")
	forged := new(big.Int)
	for i := range bnDigestNbLimbs {
		forged.Lsh(forged, BNPackedBitsPerKoala).Add(forged, limbs[i])
	}
	w.Packed = forged
	err := test.IsSolved(&bnDigestToPackedCircuit{}, w, ecc.BN254.ScalarField(),
		test.WithReplacementHint(solver.GetHintID(bnDigestSplitHint), plusR))
	require.ErrorContains(t, err, "rangecheck", "circuit must reject the split of d + r")
}

type bnCompressToPackedCircuit struct {
	Left, Right, Packed frontend.Variable
}

func (c *bnCompressToPackedCircuit) Define(api frontend.API) error {
	api.AssertIsEqual(BNCompressToPackedGnark(api, c.Left, c.Right), c.Packed)
	return nil
}

// TestBNCompressToPackedGnark checks the circuit against the native node
// compression of two packed digests, and that the children's order matters.
func TestBNCompressToPackedGnark(t *testing.T) {
	l, r := BNPackOctuplet(randDigestOctuplet()), BNPackOctuplet(randDigestOctuplet())
	w := &bnCompressToPackedCircuit{Left: frBig(l), Right: frBig(r), Packed: packedDigest(BNNodeCompress(l, r))}
	require.NoError(t, test.IsSolved(&bnCompressToPackedCircuit{}, w, ecc.BN254.ScalarField()),
		"circuit must match the native compression")

	w.Left, w.Right = w.Right, w.Left
	require.ErrorContains(t, test.IsSolved(&bnCompressToPackedCircuit{}, w, ecc.BN254.ScalarField()),
		"bnCompressToPackedCircuit).Define", "circuit must reject swapped children")
}

type bnPackSiblingCircuit struct {
	Sibling kbcircuit.Octuplet
	Packed  frontend.Variable
}

func (c *bnPackSiblingCircuit) Define(api frontend.API) error {
	api.AssertIsEqual(BNPackSiblingGnark(api, c.Sibling), c.Packed)
	return nil
}

// TestBNPackSiblingGnark checks that an honest (canonical) sibling packs as
// natively. A sibling is a free input, bound only through the Merkle root, so
// there is no soundness direction to test here.
func TestBNPackSiblingGnark(t *testing.T) {
	for _, o := range []field.Octuplet{randDigestOctuplet(), field.RandomOctuplet()} {
		w := &bnPackSiblingCircuit{Sibling: octupletWitness(o), Packed: frBig(BNPackOctuplet(o))}
		require.NoError(t, test.IsSolved(&bnPackSiblingCircuit{}, w, ecc.BN254.ScalarField()),
			"honest sibling must pack as natively")
	}
}

type bnSumPackedCircuit struct {
	Inputs []kbcircuit.Element
	Packed frontend.Variable
}

func (c *bnSumPackedCircuit) Define(api frontend.API) error {
	h := NewBNPackedGnarkHasher(api)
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
		h := NewBNPackedHasher()
		h.Write(inputs...)
		want := packedDigest(h.Sum())

		w := &bnSumPackedCircuit{Inputs: make([]kbcircuit.Element, n), Packed: want}
		for i := range inputs {
			w.Inputs[i] = kbcircuit.NewElementFromKoala(inputs[i])
		}
		template := &bnSumPackedCircuit{Inputs: make([]kbcircuit.Element, n)}
		require.NoError(t, test.IsSolved(template, w, ecc.BN254.ScalarField()),
			"circuit must match the native packed digest of %d inputs", n)

		var one field.Element
		one.SetOne()
		changed := inputs[0]
		changed.Add(&changed, &one)
		w.Inputs[0] = kbcircuit.NewElementFromKoala(changed)
		require.ErrorContains(t, test.IsSolved(template, w, ecc.BN254.ScalarField()),
			"bnSumPackedCircuit).Define", "circuit must reject a changed input (%d inputs)", n)
	}
}
