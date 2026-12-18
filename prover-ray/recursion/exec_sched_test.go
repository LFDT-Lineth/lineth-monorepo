package recursion

import (
	"runtime"
	"testing"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"

	"github.com/stretchr/testify/require"
)

// parallelSchedule makes p's schedule cut every level of several instructions
// into several chunks, on at least two workers, so that execLevels executes
// on its concurrent path. It restores the schedule and GOMAXPROCS after t.
func parallelSchedule(t *testing.T, p *Program) {
	t.Helper()
	procs, cost, sched := runtime.GOMAXPROCS(max(2, runtime.GOMAXPROCS(0))), minParallelCost, p.sched
	t.Cleanup(func() { runtime.GOMAXPROCS(procs); minParallelCost, p.sched = cost, sched })
	minParallelCost = 1
	p.sched = p.m.schedule()
	require.GreaterOrEqual(t, p.sched.maxChunks, 2, "a level executes in chunks")
}

// TestExecLevels: the levels executed concurrently, every level of several
// instructions in several chunks, give the run of a sequential execution, on
// the outer program of the size-oblivious verifier (every chip has rows).
func TestExecLevels(t *testing.T) {
	s := newObliviousSystem(t)
	o := s.outer(t)
	c := s.prove(t, 8, 4, "")
	in, err := o.v.Inputs(c.proof, c.pub)
	require.NoError(t, err)

	parallelSchedule(t, o.p)
	for l, lv := range o.p.sched.levels {
		if len(lv.instrs) > 1 {
			require.Greater(t, len(lv.cuts), 2, "level %d executes in chunks", l)
		}
	}
	require.Less(t, len(o.p.sched.levels), len(o.p.m.instrs)/4, "the levels group instructions")

	got := o.p.newRun(in)
	require.NoError(t, o.p.execLevels(got))
	o.p.collectP2(got)

	want := o.p.newRun(in)
	require.NoError(t, o.p.execSequential(want))
	o.p.collectP2(want)

	require.Equal(t, want.values, got.values, "values")
	require.Equal(t, want.comps, got.comps, "compressions")
	require.Equal(t, want.p2, got.p2, "permutations")
	require.Equal(t, want.dpathRows, got.dpathRows, "dynamic paths' rows")
	require.Equal(t, want.tableReads, got.tableReads, "dynamic paths' table reads")
	require.Greater(t, len(got.p2), o.p.sched.nComps, "the dynamic paths' permutations follow")
	require.LessOrEqual(t, len(got.p2), o.p.m.numPerms(), "at most the P2 core's rows")
}

// TestExecLevelsError: a failing execution returns the error of a sequential
// one, the first in program order, though a later instruction of a lower
// level fails too: inline (one chunk), and on the concurrent path, whose
// workers stop at the failing level.
func TestExecLevelsError(t *testing.T) {
	m := &Machine{}
	a := m.InputScalar()
	b := m.InputScalar()
	// a's lookup (level 2, after a Bits) comes first in program order, b's
	// (level 1) second: both fail
	tab := m.Table([]int{m.Const(cell(1)), m.Const(cell(2))})
	bits := m.Bits(a, 2)
	m.Lookup(tab, bits.Shr[0])
	m.Lookup(tab, b)
	p, err := m.Compile(testPCSOpts...)
	require.NoError(t, err)
	in := []Cell{ScalarCell(field.NewElement(7)), ScalarCell(field.NewElement(9))}
	_, err = p.Execute(in)
	require.ErrorContains(t, err, "index 3 out of a table of 2 entries", "inline")

	parallelSchedule(t, p)
	require.ErrorIs(t, p.execLevels(p.newRun(in)), errLevel, "concurrent")
	_, err = p.Execute(in)
	require.ErrorContains(t, err, "index 3 out of a table of 2 entries", "concurrent")
}
