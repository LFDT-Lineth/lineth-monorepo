package backend

import (
	"cmp"
	"fmt"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/zkcdriver"
	minimal_elf "github.com/LFDT-Lineth/lineth-monorepo/prover-ray/zkcdriver/minimal-elf"
	"github.com/LFDT-Lineth/zkc/pkg/util/collection/bit"
	"github.com/stretchr/testify/require"
)

// TestZZFullProve measures the full cost of proving the full shards of the
// mixed guest on this machine, tracing included: the fast pass, then
// TRACE_WORKERS goroutines expanding shards into a bounded queue, and one
// prover proving and verifying them in order (on the GPU with -tags gpu and
// PROVER_ACCEL=gpu). It reports each stage per shard, the wall time and the
// throughput, and the cost per shard at PRICE_PER_HOUR:
//
//	PROVER_ACCEL=gpu [MIXED_N=400000] [SHARDS=10] [TRACE_WORKERS=6] [PRICE_PER_HOUR=2.242] \
//	  go test -tags gpu ./backend -run TestZZFullProve -v -timeout 0
//
// With REAL_GUEST_TESTS=1 GUEST_ELF=… DEV_PARTIAL_BLOCKS=<block>.ssz it proves
// every shard of that block with the real l2-execution guest instead.
func TestZZFullProve(t *testing.T) {
	n, _ := strconv.Atoi(cmp.Or(os.Getenv("MIXED_N"), "400000"))
	workers, _ := strconv.Atoi(cmp.Or(os.Getenv("TRACE_WORKERS"), "6"))
	price, _ := strconv.ParseFloat(cmp.Or(os.Getenv("PRICE_PER_HOUR"), "2.242"), 64)
	const shardSize = 500000
	sys, driver := zzCompileShardSystem(t, shardSize)
	guestInputs := func(core *Core, id [32]byte, payload []byte) map[string]bit.Array {
		core.sys, core.driver = sys, driver
		g, err := core.loadGuest(id)
		require.NoError(t, err)
		job := devPartialJob(id)
		job.Payload = payload
		inputs, err := core.encodeGuestInputs(job, g)
		require.NoError(t, err)
		return inputs
	}
	mixedInputs := func(n int) map[string]bit.Array {
		dir := t.TempDir()
		id := writeGuest(t, dir, minimal_elf.ZZMixedELF(n))
		core, err := New(Config{Mode: ProverModeDevPartial, GuestsDir: dir, ShardSize: shardSize})
		require.NoError(t, err)
		return guestInputs(core, id, nil)
	}

	// Warm up the prover (GPU context, twiddles) on a small shard, untimed.
	{
		lazy, err := driver.TryTraceZkcInputs(&zkcdriver.PreReadInputs{Inputs: mixedInputs(40000)})
		require.NoError(t, err)
		shard, err := traceShard(lazy, 0)
		require.NoError(t, err)
		sys.Prove(func(rt *wiop.Runtime) { driver.AssignTraceShard(rt, shard, field.Octuplet{}) })
	}
	runtime.GC()

	// The guest: the real l2-execution guest on DEV_PARTIAL_BLOCKS with
	// REAL_GUEST_TESTS=1 (and GUEST_ELF), else the mixed loop of MIXED_N.
	var inputs map[string]bit.Array
	what := fmt.Sprintf("mixed guest n=%d (%d instructions)", n, 13*n)
	if os.Getenv("REAL_GUEST_TESTS") != "" {
		core, id, blocks := realGuestCore(t)
		payload, err := os.ReadFile(blockPath(blocks[0]))
		require.NoError(t, err)
		inputs = guestInputs(core, id, payload)
		what = "real guest, block " + blocks[0]
	} else {
		inputs = mixedInputs(n)
	}

	start, cpu0 := time.Now(), zzCPUTime()
	lazy, err := driver.TryTraceZkcInputs(&zkcdriver.PreReadInputs{Inputs: inputs})
	require.NoError(t, err)
	fast := time.Since(start)
	shards := int(lazy.Len())
	if v := os.Getenv("SHARDS"); v != "" {
		shards, _ = strconv.Atoi(v)
		if os.Getenv("REAL_GUEST_TESTS") == "" {
			require.LessOrEqual(t, shards, 13*n/shardSize, "MIXED_N too small for that many full shards")
		}
	} else if os.Getenv("REAL_GUEST_TESTS") == "" {
		shards = 13 * n / shardSize // full shards only
	}
	t.Logf("GOMAXPROCS %d, %s, %d of %d shards proved, %d tracing workers, accel %q",
		runtime.GOMAXPROCS(0), what, shards, lazy.Len(), workers, os.Getenv("PROVER_ACCEL"))

	type traced struct {
		i     int
		shard zkcdriver.Shard
		d     time.Duration
	}
	queue := make(chan traced, 2) // bounded: about 2 traced shards wait for the prover
	next := make(chan int)
	go func() {
		for i := range shards {
			next <- i
		}
		close(next)
	}()
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range next {
				s := time.Now()
				shard, err := traceShard(lazy, uint(i))
				require.NoError(t, err)
				queue <- traced{i, shard, time.Since(s)}
			}
		}()
	}
	go func() { wg.Wait(); close(queue) }()

	var sumTrace, sumProve, sumVerify, sumWait time.Duration
	waitStart := time.Now()
	for tr := range queue {
		sumWait += time.Since(waitStart)
		s := time.Now()
		proof, pub := sys.Prove(func(rt *wiop.Runtime) { driver.AssignTraceShard(rt, tr.shard, field.Octuplet{}) })
		p := time.Since(s)
		s = time.Now()
		require.NoError(t, sys.Verify(proof, pub))
		v := time.Since(s)
		sumTrace, sumProve, sumVerify = sumTrace+tr.d, sumProve+p, sumVerify+v
		t.Logf("  shard %2d: traced in %-8s prove %-8s verify %s", tr.i, tr.d.Round(time.Millisecond), p.Round(time.Millisecond), v.Round(time.Millisecond))
		waitStart = time.Now()
	}
	wall, cpu := time.Since(start), zzCPUTime()-cpu0
	k := time.Duration(shards)
	per := wall / k
	t.Logf("fast pass %s (%s per shard)", fast.Round(time.Millisecond), (fast / k).Round(time.Millisecond))
	t.Logf("per shard: trace %s (one core), prove %s, verify %s; prover idle waiting for traces %s per shard",
		(sumTrace / k).Round(time.Millisecond), (sumProve / k).Round(time.Millisecond), (sumVerify / k).Round(time.Millisecond), (sumWait / k).Round(time.Millisecond))
	if b, err := os.ReadFile("/proc/self/status"); err == nil {
		for _, l := range strings.Split(string(b), "\n") {
			if strings.HasPrefix(l, "VmHWM") {
				t.Logf("peak memory (%s)", strings.Join(strings.Fields(l), " "))
			}
		}
	}
	t.Logf("TOTAL wall %s for %d shards: %s per shard, %.0f instructions/s, cpu %.1f cores, $%.5f per shard at $%.3f/h",
		wall.Round(time.Millisecond), shards, per.Round(time.Millisecond), float64(shards)*shardSize/wall.Seconds(),
		cpu.Seconds()/wall.Seconds(), price*per.Hours(), price)
}
