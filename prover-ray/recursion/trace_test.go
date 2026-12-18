package recursion

import (
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestTraceParallel: the chips' rows traced in parallel, every chip split in
// several ranges however small (whatever GOMAXPROCS), give the witness of a
// sequential trace, on the outer program of the size-oblivious verifier (every
// chip has rows).
func TestTraceParallel(t *testing.T) {
	s := newObliviousSystem(t)
	o := s.outer(t)
	c := s.prove(t, 8, 4, "")
	in, err := o.v.Inputs(c.proof, c.pub)
	require.NoError(t, err)

	defer func(n int) { forceTraceTasks = n }(forceTraceTasks)
	forceTraceTasks = 1
	r, err := o.p.Execute(in)
	require.NoError(t, err)
	want := r.witness

	forceTraceTasks = 7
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

// TestForEachStarts: the row-balanced split covers every instance exactly
// once, in order, including instances without rows (first, last or between).
func TestForEachStarts(t *testing.T) {
	defer func(n int) { forceTraceTasks = n }(forceTraceTasks)
	for _, sizes := range [][]int{
		{}, {0}, {5}, {0, 0, 3, 0, 1, 0}, {1, 1, 1, 1, 1, 1, 1, 1, 1}, {40, 1, 1, 1, 0, 2, 0},
	} {
		starts := rowStarts(len(sizes), func(i int) int { return sizes[i] })
		for tasks := 1; tasks <= 10; tasks++ {
			forceTraceTasks = tasks
			seen := make([]int, len(sizes))
			var mu sync.Mutex
			newCols(1).forEachStarts(starts, func(start, stop int) {
				mu.Lock()
				defer mu.Unlock()
				for i := start; i < stop; i++ {
					seen[i]++
				}
			})
			for i, c := range seen {
				require.Equal(t, 1, c, "sizes %v, %d tasks: instance %d", sizes, tasks, i)
			}
		}
	}
}
