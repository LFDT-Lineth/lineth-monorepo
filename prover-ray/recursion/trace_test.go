package recursion

import (
	"math"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestTraceParallel: the chips' rows traced in parallel, every chip split
// however small, give the witness of a sequential trace, on the outer program
// of the size-oblivious verifier (every chip has rows).
func TestTraceParallel(t *testing.T) {
	s := newObliviousSystem(t)
	o := s.outer(t)
	c := s.prove(t, 8, 4, "")
	in, err := o.v.Inputs(c.proof, c.pub)
	require.NoError(t, err)

	defer func(n int) { minParallelRows = n }(minParallelRows)
	minParallelRows = math.MaxInt
	r, err := o.p.Execute(in)
	require.NoError(t, err)
	want := r.witness

	minParallelRows = 1
	require.NoError(t, o.p.trace(r))
	require.Len(t, r.witness, len(want))
	for i, w := range want {
		mod := o.p.modules[i].name
		require.NotZero(t, o.p.chips[i].rows(), "chip %s has rows", mod)
		require.ElementsMatch(t, w.names, r.witness[i].names, "the columns of %s", mod)
		for _, name := range w.names {
			require.Equal(t, w.vals[name], r.witness[i].vals[name], "column %s.%s", mod, name)
		}
	}
}
