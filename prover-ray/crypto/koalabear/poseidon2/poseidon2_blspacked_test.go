package poseidon2

import (
	"fmt"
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
	"github.com/consensys/gnark/std/rangecheck"
	"github.com/consensys/gnark/test"
	"github.com/stretchr/testify/require"
)

type blsPackedCircuit struct {
	Inputs []kbcircuit.Element
	Output frontend.Variable
}

func (c *blsPackedCircuit) Define(api frontend.API) error {
	h := NewBLSPackedGnarkHasher(api)
	h.Write(c.Inputs...)
	api.AssertIsEqual(h.Sum(), c.Output)
	return nil
}

func randKoala(n int) []field.Element {
	vals := make([]field.Element, n)
	for i := range vals {
		if _, err := vals[i].SetRandom(); err != nil {
			panic(err)
		}
	}
	return vals
}

func TestBLSPackedHasherCircuit(t *testing.T) {
	for _, n := range []int{0, 1, 7, 8, 9, 16, 23} {
		t.Run(fmt.Sprintf("n=%d", n), func(t *testing.T) {
			vals := randKoala(n)
			nh := NewBLSPackedHasher()
			nh.Write(vals...)
			digest := nh.Sum()

			circuit := &blsPackedCircuit{Inputs: make([]kbcircuit.Element, n)}
			witness := &blsPackedCircuit{Inputs: make([]kbcircuit.Element, n), Output: digest}
			for i := range vals {
				witness.Inputs[i] = kbcircuit.NewElementFromKoala(vals[i])
			}
			require.NoError(t, test.IsSolved(circuit, witness, ecc.BLS12_381.ScalarField()))

			// wrong digest must fail
			var bad = digest
			bad.SetUint64(42)
			witness.Output = bad
			require.ErrorContains(t, test.IsSolved(circuit, witness, ecc.BLS12_381.ScalarField()), "blsPackedCircuit).Define")
		})
	}
}

// TestBLSPackedLengthSeparation checks that inputs of different lengths that
// zero padding would otherwise confuse get different digests.
func TestBLSPackedLengthSeparation(t *testing.T) {
	var x, zero field.Element
	x.SetUint64(5)
	chunk := randKoala(8)
	cases := map[string][]field.Element{
		"[]":          {},
		"[x]":         {x},
		"[0, x]":      {zero, x},
		"[x, 0]":      {x, zero},
		"chunk":       chunk,
		"chunk + [0]": append(append([]field.Element{}, chunk...), zero),
	}
	seen := map[fr.Element]string{}
	for name, in := range cases {
		h := NewBLSPackedHasher()
		h.Write(in...)
		d := h.Sum()
		if other, ok := seen[d]; ok {
			t.Fatalf("collision between %s and %s", name, other)
		}
		seen[d] = name
	}
}

func TestBLSPackedHasherInjective(t *testing.T) {
	var x field.Element
	x.SetUint64(5)
	var zero field.Element

	h1 := NewBLSPackedHasher()
	h1.Write(x)
	h2 := NewBLSPackedHasher()
	h2.Write(zero, x)
	a, b := h1.Sum(), h2.Sum()
	require.False(t, a.Equal(&b))
}

// TestBLSPackedVsEmulatedConstraints logs the PLONK constraints of a circuit
// hashing n KoalaBear elements: emulated KoalaBear Poseidon2 vs the BLS-packed
// hasher. The counts are whole-circuit totals. The BLS-packed compressions
// are proven by one GKR sub-protocol, whose verifier grows with log2 of their
// number (see blsCompressorGnark), so BLS-packed costs more for short inputs
// and less for long ones. The test checks that BLS-packed is cheaper at the
// largest n. It is skipped in short mode, which CI uses:
// TestBLSPackedHasherBeatsEmulated runs the same check there, faster.
func TestBLSPackedVsEmulatedConstraints(t *testing.T) {
	if testing.Short() {
		t.Skip("compiles large circuits; TestBLSPackedHasherBeatsEmulated checks the crossover in short mode")
	}
	var emu, packed int
	for _, n := range []int{8, 64, 512, 2048} {
		csEmu, err := frontend.Compile(ecc.BLS12_381.ScalarField(), scs.NewBuilder,
			&KoalagnarkMDHasherCircuit{Inputs: make([]kbcircuit.Element, n)})
		require.NoError(t, err)
		csPacked, err := frontend.Compile(ecc.BLS12_381.ScalarField(), scs.NewBuilder,
			&blsPackedCircuit{Inputs: make([]kbcircuit.Element, n)})
		require.NoError(t, err)
		emu, packed = csEmu.GetNbConstraints(), csPacked.GetNbConstraints()
		t.Logf("n=%4d  emulated=%9d  bls-packed=%9d  (emulated/bls-packed = %.2fx)",
			n, emu, packed, float64(emu)/float64(packed))
	}
	require.Less(t, packed, emu, "with many inputs, the BLS-packed hasher should be cheaper than the emulated one")
}

// TestBLSPackedHasherBeatsEmulated is the fast version of the check in
// TestBLSPackedVsEmulatedConstraints, and must not be skipped: it guards that
// the BLS-packed hasher, proven with GKR, stays cheaper than the emulated one
// for long inputs. It compares 2048 inputs to the BLS-packed hasher with only
// 1024 to the emulated one, which avoids compiling the large emulated
// circuit: the emulated cost grows with the input length, so beating 1024
// emulated inputs implies beating 2048. 2048 is the smallest power of two for
// which this holds.
func TestBLSPackedHasherBeatsEmulated(t *testing.T) {
	count := func(c frontend.Circuit) int {
		cs, err := frontend.Compile(ecc.BLS12_381.ScalarField(), scs.NewBuilder, c)
		require.NoError(t, err)
		return cs.GetNbConstraints()
	}
	packed := count(&blsPackedCircuit{Inputs: make([]kbcircuit.Element, 2048)})
	emu := count(&KoalagnarkMDHasherCircuit{Inputs: make([]kbcircuit.Element, 1024)})
	require.Less(t, packed, emu, "hashing 2048 inputs BLS-packed should cost less than 1024 emulated")
}

// TestBLSPackedCanonicalSoundness replaces the canonical-split hint with
// malicious ones and checks that the circuit rejects them.
func TestBLSPackedCanonicalSoundness(t *testing.T) {
	p := big.NewInt(2130706433)
	split := func(x *big.Int, q int64, out []*big.Int) {
		out[0].SetInt64(q)
		out[1].Rsh(x, 24)
		out[2].And(x, big.NewInt(1<<24-1))
	}
	cases := []struct {
		name    string
		v       uint64
		wantErr string
		hint    solver.Hint
	}{
		{
			// v < p, prover claims q = 1 and x = v - p (wraps mod r)
			"q=1 on canonical input", 5,
			"query element not in table",
			func(_ *big.Int, in, out []*big.Int) error {
				x := new(big.Int).Sub(in[0], p)
				x.Mod(x, ecc.BLS12_381.ScalarField())
				split(x, 1, out)
				return nil
			},
		},
		{
			// v in [p, 2^31), prover keeps x = v (non-canonical) with q = 0
			"non-canonical x = v", 2130706433 + 5,
			"is not satisfied",
			func(_ *big.Int, in, out []*big.Int) error {
				split(new(big.Int).Set(in[0]), 0, out)
				return nil
			},
		},
		{
			// h = 127 with l != 0, i.e. x >= p
			"x = p exactly", 2130706433,
			"is not satisfied",
			func(_ *big.Int, in, out []*big.Int) error {
				split(new(big.Int).Set(in[0]), 0, out)
				return nil
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			circuit := &blsPackedCanonicalCircuit{}
			ccs, err := frontend.Compile(ecc.BLS12_381.ScalarField(), scs.NewBuilder, circuit)
			require.NoError(t, err)

			w, err := frontend.NewWitness(&blsPackedCanonicalCircuit{
				In: tc.v,
			}, ecc.BLS12_381.ScalarField())
			require.NoError(t, err)

			// honest hint must succeed
			require.NoError(t, ccs.IsSolved(w))
			// malicious hint must fail
			err = ccs.IsSolved(w, solver.OverrideHint(solver.GetHintID(koalaCanonicalSplitHint), tc.hint))
			require.ErrorContains(t, err, tc.wantErr)
		})
	}
}

// blsPackedCanonicalCircuit takes the raw limb as a native variable so that
// the test can feed non-canonical values in [p, 2^31): emulated.ValueOf would
// reduce them mod p at assignment time.
type blsPackedCanonicalCircuit struct {
	In frontend.Variable
}

func (c *blsPackedCanonicalCircuit) Define(api frontend.API) error {
	kb := kbcircuit.NewAPI(api)
	x := canonicalKoala(api, kb, rangecheck.New(api), kbcircuit.WrapFrontendVariable(c.In))
	api.AssertIsDifferent(x, -1)
	return nil
}

// blsPackedSumBytesReference is the original byte-based implementation, kept
// to pin that the element-based Sum produces the same digest.
func blsPackedSumBytesReference(xs []field.Element) fr.Element {
	md := blsposeidon2.NewMerkleDamgardHasher()
	for start := 0; start < len(xs); start += BLSPackedNbKoalaPerLimb {
		end := min(start+BLSPackedNbKoalaPerLimb, len(xs))
		acc, tmp := new(big.Int), new(big.Int)
		for _, x := range xs[start:end] {
			acc.Lsh(acc, BLSPackedBitsPerKoala)
			acc.Add(acc, tmp.SetUint64(x.Uint64()))
		}
		var e fr.Element
		e.SetBigInt(acc)
		b := e.Bytes()
		_, _ = md.Write(b[:])
	}
	var length fr.Element
	length.SetUint64(uint64(len(xs)))
	lb := length.Bytes()
	_, _ = md.Write(lb[:])
	var res fr.Element
	res.SetBytes(md.Sum(nil))
	return res
}

func TestBLSPackedNativeMatchesByteReference(t *testing.T) {
	for _, n := range []int{0, 1, 2, 7, 8, 9, 15, 16, 17, 64, 100} {
		vals := randKoala(n)
		// include the extreme value p-1 to exercise slot straddling
		if n > 0 {
			vals[0].SetUint64(2130706432)
		}
		h := NewBLSPackedHasher()
		h.Write(vals...)
		got, want := h.Sum(), blsPackedSumBytesReference(vals)
		require.True(t, got.Equal(&want), "n=%d", n)
	}
}

func BenchmarkBLSPackedNative(b *testing.B) {
	vals := randKoala(512)
	b.Run("elements", func(b *testing.B) {
		h := NewBLSPackedHasher()
		h.Write(vals...)
		b.ReportAllocs()
		for b.Loop() {
			_ = h.Sum()
		}
	})
	b.Run("bytes-reference", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_ = blsPackedSumBytesReference(vals)
		}
	})
}

type blsNodeCircuit struct {
	Left, Right, Output frontend.Variable
}

func (c *blsNodeCircuit) Define(api frontend.API) error {
	api.AssertIsEqual(BLSNodeCompressGnark(api, c.Left, c.Right), c.Output)
	return nil
}

func TestBLSNodeCompressCircuitMatchesNative(t *testing.T) {
	var l, r fr.Element
	_, _ = l.SetRandom()
	_, _ = r.SetRandom()
	out := BLSNodeCompress(l, r)
	require.NoError(t, test.IsSolved(&blsNodeCircuit{},
		&blsNodeCircuit{Left: l, Right: r, Output: out}, ecc.BLS12_381.ScalarField()))
	require.ErrorContains(t, test.IsSolved(&blsNodeCircuit{},
		&blsNodeCircuit{Left: r, Right: l, Output: out}, ecc.BLS12_381.ScalarField()), "blsNodeCircuit).Define")
}
