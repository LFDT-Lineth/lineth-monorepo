package recursion

import (
	"math/rand/v2"
	"testing"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/stretchr/testify/require"
)

// TestKoalaQ: koalaQ is the field's modulus.
func TestKoalaQ(t *testing.T) {
	require.Equal(t, field.Modulus().Uint64(), uint64(koalaQ))
}

// TestMatInternal: matInternal is 1·1ᵀ + diag(p2Diag), computed with field
// multiplications, on random states and on the state of q − 1 everywhere
// (the largest raw limb, so the largest lazy sum).
func TestMatInternal(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	states := make([][P2Width]field.Element, 1000)
	for i := range states[0] {
		states[0][i] = field.Element{koalaQ - 1}
	}
	for n := range states[1:] {
		for i := range P2Width {
			states[1+n][i].SetUint64(rng.Uint64())
		}
	}
	for n, s := range states {
		var sum field.Element
		for i := range s {
			sum.Add(&sum, &s[i])
		}
		var want [P2Width]field.Element
		for i := range s {
			want[i].Mul(&p2Diag[i], &s[i]).Add(&want[i], &sum)
		}
		matInternal(s[:])
		require.Equal(t, want, s, "state %d", n)
	}
}

// TestRunDigest: Run.digest returns the execution's compression when it is
// asked for the same state and block, and computes it otherwise (another
// state, another block, or no such compression).
func TestRunDigest(t *testing.T) {
	state, block := cell(1), cell(2)
	r := &Run{comps: make([]compression, 1)}
	out := r.compressAt(0, state, block)
	require.Equal(t, compressCell(state, block), out, "compressAt computes the compression")
	require.Equal(t, compression{state, block, out}, r.comps[0], "compressAt records it")

	// plant a sentinel digest: digest reuses the record, which it cannot
	// tell from the true one
	r.comps[0].out = cell(7)
	require.Equal(t, cell(7), r.digest(0, state, block), "the recorded compression")
	other := cell(3)
	require.Equal(t, compressCell(other, block), r.digest(0, other, block), "another state")
	require.Equal(t, compressCell(state, other), r.digest(0, state, other), "another block")
	require.Equal(t, compressCell(state, block), r.digest(1, state, block), "no such compression")
	require.Equal(t, compressCell(state, block), r.digest(r.compIndex(-1, 0), state, block), "an instance not executed")
}
