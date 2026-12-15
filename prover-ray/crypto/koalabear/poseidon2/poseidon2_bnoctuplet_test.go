package poseidon2

import (
	"math/big"
	"testing"

	kbcircuit "github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/circuit"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/consensys/gnark-crypto/ecc"
	"github.com/consensys/gnark-crypto/ecc/bls12-381/fr"
	"github.com/consensys/gnark/constraint/solver"
	"github.com/consensys/gnark/frontend"
	"github.com/consensys/gnark/frontend/cs/scs"
	"github.com/consensys/gnark/test"
	"github.com/stretchr/testify/require"
)

func randDigestOctuplet() field.Octuplet {
	var d fr.Element
	_, _ = d.SetRandom()
	return BNDigestToOctuplet(d)
}

// TestBNCompressOctupletRejectsNonDigest checks that a child limb >= 2^30,
// which no digest encoding has, is rejected.
//
// The 30-bit range check makes each limb canonical (< 2^30 < p), so a prover
// cannot pass limb + p, which packs differently, in place of limb.
func TestBNCompressOctupletRejectsNonDigest(t *testing.T) {
	l, r := randDigestOctuplet(), randDigestOctuplet()
	// Override only the first limb of l with 2^30, one past the 30-bit digest
	// limb range. l[1..7] and all of r stay valid digest limbs, so the range
	// check on l[0] is the only thing that can fail.
	l[0].SetUint64(1 << 30)
	out := BNCompressOctuplet(l, r)
	w := &bnCompressOctCircuit{Left: octupletWitness(l), Right: octupletWitness(r), Output: octupletWitness(out)}
	require.ErrorContains(t, test.IsSolved(&bnCompressOctCircuit{}, w, ecc.BLS12_381.ScalarField()), "rangecheck")
}

// bnChainCircuit chains N node compressions, to measure the cost of N Merkle
// nodes in one circuit.
type bnChainCircuit struct {
	Start, Sib kbcircuit.Octuplet
	N          int  `gnark:"-"`
	Emulated   bool `gnark:"-"`
}

func (c *bnChainCircuit) Define(api frontend.API) error {
	kb := kbcircuit.NewAPI(api)
	cur := c.Start
	for range c.N {
		if c.Emulated {
			cur = KoalagnarkCompress(kb, cur, c.Sib)
		} else {
			cur = BNCompressOctupletGnark(api, cur, c.Sib)
		}
	}
	kb.AssertIsDifferent(cur[0], kb.Const(-1))
	return nil
}

func octupletWitness(o field.Octuplet) kbcircuit.Octuplet {
	var res kbcircuit.Octuplet
	for i := range o {
		res[i] = kbcircuit.NewElementFromKoala(o[i])
	}
	return res
}

func TestBNDigestToOctuplet(t *testing.T) {
	for range 20 {
		var d fr.Element
		_, _ = d.SetRandom()
		o := BNDigestToOctuplet(d)

		// reference: low 240 bits, 30 per limb, highest first
		var bi big.Int
		d.BigInt(&bi)
		for i := 7; i >= 0; i-- {
			want := new(big.Int).And(&bi, big.NewInt(1<<30-1)).Uint64()
			require.Equal(t, want, o[i].Uint64())
			bi.Rsh(&bi, 30)
		}
	}
}

type bnCompressOctCircuit struct {
	Left, Right, Output kbcircuit.Octuplet
}

func (c *bnCompressOctCircuit) Define(api frontend.API) error {
	kb := kbcircuit.NewAPI(api)
	res := BNCompressOctupletGnark(api, c.Left, c.Right)
	for i := range res {
		kb.AssertIsEqual(res[i], c.Output[i])
	}
	return nil
}

func TestBNCompressOctupletCircuit(t *testing.T) {
	l, r := randDigestOctuplet(), randDigestOctuplet()
	out := BNCompressOctuplet(l, r)
	w := &bnCompressOctCircuit{Left: octupletWitness(l), Right: octupletWitness(r), Output: octupletWitness(out)}
	require.NoError(t, test.IsSolved(&bnCompressOctCircuit{}, w, ecc.BLS12_381.ScalarField()))

	w.Left, w.Right = w.Right, w.Left
	require.ErrorContains(t, test.IsSolved(&bnCompressOctCircuit{}, w, ecc.BLS12_381.ScalarField()), "bnCompressOctCircuit).Define")
}

type bnOctLeafCircuit struct {
	Inputs []kbcircuit.Element
	Output kbcircuit.Octuplet
}

func (c *bnOctLeafCircuit) Define(api frontend.API) error {
	kb := kbcircuit.NewAPI(api)
	h := NewBNOctupletGnarkMDHasher(api)
	h.Write(c.Inputs...)
	res := h.Sum()
	for i := range res {
		kb.AssertIsEqual(res[i], c.Output[i])
	}
	return nil
}

func TestBNOctupletLeafCircuit(t *testing.T) {
	for _, n := range []int{1, 8, 11, 40} {
		vals := randKoala(n)
		h := NewBNOctupletMDHasher()
		h.WriteElements(vals...)
		out := h.SumDigest()

		w := &bnOctLeafCircuit{Inputs: make([]kbcircuit.Element, n), Output: octupletWitness(out)}
		for i := range vals {
			w.Inputs[i] = kbcircuit.NewElementFromKoala(vals[i])
		}
		require.NoError(t, test.IsSolved(&bnOctLeafCircuit{Inputs: make([]kbcircuit.Element, n)}, w, ecc.BLS12_381.ScalarField()))
	}
}

// TestBNCompressOctupletConstraints logs the PLONK constraints of a chain of
// N Merkle node compressions: emulated KoalaBear vs BN-packed on octuplet
// digests. The BN-packed compressions are proven by one GKR sub-protocol,
// whose verifier grows with log2 N (see bnCompressorGnark), so there is no
// constant cost per node: BN-packed costs more for a few nodes and less for
// many. N starts at 2 because gnark solves a single compression without GKR.
// The test checks that BN-packed is cheaper at the largest N. It is skipped
// in short mode, which CI uses: TestBNCompressOctupletBeatsEmulated runs the
// same check there, faster.
func TestBNCompressOctupletConstraints(t *testing.T) {
	if testing.Short() {
		t.Skip("compiles large circuits; TestBNCompressOctupletBeatsEmulated checks the crossover in short mode")
	}
	count := func(c frontend.Circuit) int {
		cs, err := frontend.Compile(ecc.BLS12_381.ScalarField(), scs.NewBuilder, c)
		require.NoError(t, err)
		return cs.GetNbConstraints()
	}
	var emu, bn int
	for _, n := range []int{2, 16, 128, 256} {
		emu, bn = count(&bnChainCircuit{N: n, Emulated: true}), count(&bnChainCircuit{N: n})
		t.Logf("N=%4d nodes: emulated=%9d  bn-octuplet=%9d  (emulated/bn-octuplet = %.2fx)",
			n, emu, bn, float64(emu)/float64(bn))
	}
	require.Less(t, bn, emu, "with many nodes, the BN-packed compression should be cheaper than the emulated one")
}

// TestBNCompressOctupletBeatsEmulated is the fast version of the check in
// TestBNCompressOctupletConstraints, and must not be skipped: it guards that
// the BN-packed compression, proven with GKR, stays cheaper than the emulated
// one for many Merkle nodes. It compares 256 BN-packed nodes with only 128
// emulated ones, which avoids compiling the large emulated circuit: the
// emulated cost grows with the number of nodes, so beating 128 emulated nodes
// implies beating 256. 256 is the smallest power of two for which this holds.
func TestBNCompressOctupletBeatsEmulated(t *testing.T) {
	count := func(c frontend.Circuit) int {
		cs, err := frontend.Compile(ecc.BLS12_381.ScalarField(), scs.NewBuilder, c)
		require.NoError(t, err)
		return cs.GetNbConstraints()
	}
	bn := count(&bnChainCircuit{N: 256})
	emu := count(&bnChainCircuit{N: 128, Emulated: true})
	require.Less(t, bn, emu, "256 BN-packed nodes should cost less than 128 emulated ones")
}

type bnDigestSplitCircuit struct {
	D frontend.Variable
}

func (c *bnDigestSplitCircuit) Define(api frontend.API) error {
	BNDigestToOctupletGnark(api, c.D)
	return nil
}

// TestBNDigestToOctupletRejectsNonCanonical checks that the circuit rejects
// the split of d + r, which also fits in 254 bits for small d and would give
// another octuplet than the native encoding of d.
func TestBNDigestToOctupletRejectsNonCanonical(t *testing.T) {
	w := &bnDigestSplitCircuit{D: 5}
	require.NoError(t, test.IsSolved(&bnDigestSplitCircuit{}, w, ecc.BLS12_381.ScalarField()))

	// Replace the hint with one that splits d + r instead of d.
	plusR := func(m *big.Int, in, out []*big.Int) error {
		return bnDigestSplitHint(m, []*big.Int{new(big.Int).Add(in[0], fr.Modulus())}, out)
	}
	err := test.IsSolved(&bnDigestSplitCircuit{}, w, ecc.BLS12_381.ScalarField(),
		test.WithReplacementHint(solver.GetHintID(bnDigestSplitHint), plusR))
	require.ErrorContains(t, err, "rangecheck")
}
