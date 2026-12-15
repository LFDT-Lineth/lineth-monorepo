package backend

import (
	"cmp"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/zkcdriver"
	minimal_elf "github.com/LFDT-Lineth/lineth-monorepo/prover-ray/zkcdriver/minimal-elf"
	"github.com/stretchr/testify/require"
)

func zzCPUTime() time.Duration {
	var ru syscall.Rusage
	_ = syscall.Getrusage(syscall.RUSAGE_SELF, &ru)
	return time.Duration(ru.Utime.Nano() + ru.Stime.Nano())
}

// TestZZTraceTime times the CPU-side tracing of one shard of the mixed guest,
// stage by stage: executing the guest (TryTraceZkcInputs), expanding the shard
// (lazyTrace.Get) and assigning its columns (AssignTraceShard, the prove's
// first step):
//
//	[MIXED_N=40000] [PROF_SHARD=0] [PROF_REPS=3] go test ./backend -run TestZZTraceTime -v -timeout 0
func TestZZTraceTime(t *testing.T) {
	n, _ := strconv.Atoi(cmp.Or(os.Getenv("MIXED_N"), "40000"))
	idx, _ := strconv.Atoi(cmp.Or(os.Getenv("PROF_SHARD"), "0"))
	reps, _ := strconv.Atoi(cmp.Or(os.Getenv("PROF_REPS"), "3"))
	const shardSize = 500000

	dir := t.TempDir()
	id := writeGuest(t, dir, minimal_elf.ZZMixedELF(n))
	core, err := New(Config{Mode: ProverModeDevPartial, GuestsDir: dir, ShardSize: shardSize})
	require.NoError(t, err)
	sys, driver := zzCompileShardSystem(t, shardSize)
	core.sys, core.driver = sys, driver
	g, err := core.loadGuest(id)
	require.NoError(t, err)
	inputs, err := core.encodeGuestInputs(devPartialJob(id), g)
	require.NoError(t, err)

	t.Logf("GOMAXPROCS %d, mixed guest n=%d (%d instructions), shard %d", runtime.GOMAXPROCS(0), n, 13*n, idx)
	stage := func(name string, f func()) {
		s, c := time.Now(), zzCPUTime()
		f()
		d, cpu := time.Since(s), zzCPUTime()-c
		t.Logf("  %-28s wall %-9s cpu %-9s cores %.1f", name, d.Round(time.Millisecond), cpu.Round(time.Millisecond), cpu.Seconds()/d.Seconds())
	}
	for rep := range reps {
		t.Logf("rep %d", rep)
		var lazy zkcdriver.LazyTrace
		var shard zkcdriver.Shard
		stage("execute guest (all shards)", func() {
			lazy, err = driver.TryTraceZkcInputs(&zkcdriver.PreReadInputs{Inputs: inputs})
			require.NoError(t, err)
		})
		stage("expand shard", func() {
			shard, err = traceShard(lazy, uint(idx))
			require.NoError(t, err)
		})
		stage("assign shard columns", func() {
			driver.AssignTraceShard(wiop.NewRuntime(sys), shard, field.Octuplet{})
		})
	}
}

// TestZZTraceParallelShards measures tracing throughput on this machine: for each
// worker count W, W goroutines expand W different shards of the mixed guest at
// once, and the test reports the wall time and shards per second:
//
//	[TRACE_WORKERS=1,2,4,6] [MIXED_N=240000] go test ./backend -run TestZZTraceParallelShards -v -timeout 0
func TestZZTraceParallelShards(t *testing.T) {
	n, _ := strconv.Atoi(cmp.Or(os.Getenv("MIXED_N"), "240000"))
	const shardSize = 500000
	var workers []int
	for _, w := range strings.Split(cmp.Or(os.Getenv("TRACE_WORKERS"), "1,2,4,6"), ",") {
		v, err := strconv.Atoi(w)
		require.NoError(t, err)
		workers = append(workers, v)
	}
	require.LessOrEqual(t, slices.Max(workers), 13*n/shardSize, "MIXED_N too small for that many full shards")

	dir := t.TempDir()
	id := writeGuest(t, dir, minimal_elf.ZZMixedELF(n))
	core, err := New(Config{Mode: ProverModeDevPartial, GuestsDir: dir, ShardSize: shardSize})
	require.NoError(t, err)
	sys, driver := zzCompileShardSystem(t, shardSize)
	core.sys, core.driver = sys, driver
	g, err := core.loadGuest(id)
	require.NoError(t, err)
	inputs, err := core.encodeGuestInputs(devPartialJob(id), g)
	require.NoError(t, err)
	s := time.Now()
	lazy, err := driver.TryTraceZkcInputs(&zkcdriver.PreReadInputs{Inputs: inputs})
	require.NoError(t, err)
	t.Logf("GOMAXPROCS %d, NumCPU %d, mixed guest n=%d (%d instructions), executed in %s",
		runtime.GOMAXPROCS(0), runtime.NumCPU(), n, 13*n, time.Since(s).Round(time.Millisecond))

	for _, w := range workers {
		runtime.GC()
		var wg sync.WaitGroup
		durs := make([]time.Duration, w)
		s, c := time.Now(), zzCPUTime()
		for i := range w {
			wg.Add(1)
			go func() {
				defer wg.Done()
				s := time.Now()
				_, err := traceShard(lazy, uint(i))
				durs[i] = time.Since(s)
				require.NoError(t, err)
			}()
		}
		wg.Wait()
		wall, cpu := time.Since(s), zzCPUTime()-c
		var sum time.Duration
		for _, d := range durs {
			sum += d
		}
		t.Logf("workers %d: wall %-8s per shard %-8s throughput %.3f shards/s (%.2f s/shard)  cpu %.1f cores",
			w, wall.Round(time.Millisecond), (sum / time.Duration(w)).Round(time.Millisecond),
			float64(w)/wall.Seconds(), wall.Seconds()/float64(w), cpu.Seconds()/wall.Seconds())
	}
}
