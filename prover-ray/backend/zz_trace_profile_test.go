package backend

import (
	"cmp"
	"os"
	"runtime/pprof"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/zkcdriver"
	minimal_elf "github.com/LFDT-Lineth/lineth-monorepo/prover-ray/zkcdriver/minimal-elf"
	"github.com/stretchr/testify/require"
)

// TestZZTraceProfile times the tracing of the mixed-loop guest, by phase, with
// the mean of each shard's trace and an optional CPU profile: the
// fast pass over the whole guest, the tracing of each shard from its
// checkpoint, and the trace-round column assignment inside a timed prove of
// shard 0. It needs no guest folder.
//
//	TRACE_PROFILE=1 [MIXED_N=40000] [PROF_REPS=3] [TRACE_PROF=<file>] \
//	  go test ./backend -run 'TestZZTraceProfile$' -v -timeout 0
//
// TRACE_PROF writes a CPU profile of the shard-0 traces.
func TestZZTraceProfile(t *testing.T) {
	if os.Getenv("TRACE_PROFILE") == "" {
		t.Skip("set TRACE_PROFILE=1 to time and profile the tracing")
	}
	n, err := strconv.Atoi(cmp.Or(os.Getenv("MIXED_N"), "40000"))
	require.NoError(t, err)
	reps, err := strconv.Atoi(cmp.Or(os.Getenv("PROF_REPS"), "3"))
	require.NoError(t, err)

	dir := t.TempDir()
	id := writeGuest(t, dir, minimal_elf.ZZMixedELF(n))
	core, err := New(Config{Mode: ProverModeDevPartial, GuestsDir: dir, ShardSize: 500000})
	require.NoError(t, err)
	sys, driver := zzCompileShardSystem(t, core.cfg.ShardSize)
	core.sys, core.driver = sys, driver
	g, err := core.loadGuest(id)
	require.NoError(t, err)
	inputs, err := core.encodeGuestInputs(devPartialJob(id), g)
	require.NoError(t, err)

	var lazy zkcdriver.LazyTrace
	var fast time.Duration
	for rep := range reps {
		s := time.Now()
		lazy, err = driver.TryTraceZkcInputs(&zkcdriver.PreReadInputs{Inputs: inputs})
		require.NoError(t, err)
		d := time.Since(s)
		fast += d
		t.Logf("FASTPASS rep %d: %v for %d shards", rep, d.Round(time.Millisecond), lazy.Len())
	}
	t.Logf("FASTPASS mean %v", (fast / time.Duration(reps)).Round(time.Millisecond))

	var pf *os.File
	if path := os.Getenv("TRACE_PROF"); path != "" {
		pf, err = os.Create(path)
		require.NoError(t, err)
	}
	for i := range lazy.Len() {
		var sum time.Duration
		for rep := range reps {
			if i == 0 && rep == 0 && pf != nil {
				require.NoError(t, pprof.StartCPUProfile(pf))
			}
			s := time.Now()
			_, err = traceShard(lazy, uint(i))
			require.NoError(t, err)
			d := time.Since(s)
			sum += d
			t.Logf("SHARD %d rep %d: trace %v", i, rep, d.Round(time.Millisecond))
		}
		if i == 0 && pf != nil {
			pprof.StopCPUProfile()
			require.NoError(t, pf.Close())
		}
		t.Logf("SHARD %d mean trace %v", i, (sum / time.Duration(reps)).Round(time.Millisecond))
	}

	shard, err := traceShard(lazy, 0)
	require.NoError(t, err)
	assign := func(rt *wiop.Runtime) { driver.AssignTraceShard(rt, shard, field.Octuplet{}) }
	sys.Prove(assign) // warm-up
	zzProfileProve(t, sys, assign, reps, "")
}

// TestZZTraceParallel traces shard 0 of the mixed-loop guest on
// TRACE_WORKERS goroutines at once, each from its own fast pass, PROF_REPS
// times each, and reports the shards traced per second. It measures how the
// single-threaded shard trace scales across cores.
//
//	TRACE_WORKERS=4 [MIXED_N=40000] [PROF_REPS=3] \
//	  go test ./backend -run 'TestZZTraceParallel$' -v -timeout 0
func TestZZTraceParallel(t *testing.T) {
	workers, _ := strconv.Atoi(os.Getenv("TRACE_WORKERS"))
	if workers <= 0 {
		t.Skip("set TRACE_WORKERS to the number of shards traced at once")
	}
	n, err := strconv.Atoi(cmp.Or(os.Getenv("MIXED_N"), "40000"))
	require.NoError(t, err)
	reps, err := strconv.Atoi(cmp.Or(os.Getenv("PROF_REPS"), "3"))
	require.NoError(t, err)

	dir := t.TempDir()
	id := writeGuest(t, dir, minimal_elf.ZZMixedELF(n))
	core, err := New(Config{Mode: ProverModeDevPartial, GuestsDir: dir, ShardSize: 500000})
	require.NoError(t, err)
	sys, driver := zzCompileShardSystem(t, core.cfg.ShardSize)
	core.sys, core.driver = sys, driver
	g, err := core.loadGuest(id)
	require.NoError(t, err)
	inputs, err := core.encodeGuestInputs(devPartialJob(id), g)
	require.NoError(t, err)

	lazies := make([]zkcdriver.LazyTrace, workers)
	for w := range lazies {
		lazies[w], err = driver.TryTraceZkcInputs(&zkcdriver.PreReadInputs{Inputs: inputs})
		require.NoError(t, err)
	}
	_, err = traceShard(lazies[0], 0) // warm-up
	require.NoError(t, err)

	per := make([][]time.Duration, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	start := time.Now()
	for w := range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range reps {
				s := time.Now()
				if _, err := traceShard(lazies[w], 0); err != nil {
					errs[w] = err
					return
				}
				per[w] = append(per[w], time.Since(s))
			}
		}()
	}
	wg.Wait()
	wall := time.Since(start)
	for _, err := range errs {
		require.NoError(t, err)
	}
	var sum time.Duration
	for _, ds := range per {
		for _, d := range ds {
			sum += d
		}
	}
	total := workers * reps
	t.Logf("WORKERS %d: %d shard traces in %v, mean per trace %v, %.3f shards/s",
		workers, total, wall.Round(time.Millisecond), (sum / time.Duration(total)).Round(time.Millisecond),
		float64(total)/wall.Seconds())
}
