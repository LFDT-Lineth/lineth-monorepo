//go:build linux

package backend

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"runtime/pprof"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/conglomeration"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/proofserialization"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/zkcdriver"
	"github.com/stretchr/testify/require"
	"golang.org/x/sync/errgroup"
)

// benchCase is one block of the benchmark plan. A block with maxShards > 0 is
// stopped after that many shards, and its full time is estimated from them.
type benchCase struct {
	block     string
	maxShards uint
}

// benchPlan is the benchmark plan, smallest block first, every block in full.
// The shard counts are at 500000 instructions per shard, from the issue
// (#4526); take the counts of a run from its records.
var benchPlan = []benchCase{
	{"stateless_input.ssz", 0},            // 3 shards
	{"block_amsterdam_175k.ssz", 0},       // 39 shards
	{"block_amsterdam_786k.ssz", 0},       // 65 shards
	{"block_amsterdam_51584_500k.ssz", 0}, // 69 shards
	{"block_amsterdam_52861_2M.ssz", 0},   // 171 shards
	{"block_amsterdam_52866_17M.ssz", 0},  // 977 shards, shard 0 over the column limit
}

// benchPlanEnv replaces [benchPlan]: a comma list of block[:maxShards], for
// example block_amsterdam_175k.ssz,block_amsterdam_52861_2M.ssz:20. It is the
// way to cap the shards of a block (BENCH_MAX_SHARDS is set per process).
const benchPlanEnv = "BENCH_PLAN"

// The environment of a block process, set by [TestDevPartial_Benchmark].
const (
	benchBlockEnv     = "BENCH_BLOCK"
	benchMaxShardsEnv = "BENCH_MAX_SHARDS"
	benchRecordEnv    = "BENCH_RECORD"
)

// benchWorkers is the number of shards in progress at once, the same for
// every block so that the blocks compare (BENCH_SHARD_WORKERS overrides it).
// 17M fits on r8a.24xlarge (742 GiB) at 500000 instructions per shard: its
// checkpoints take ~200 GiB, and a shard in progress needs up to ~32 GiB.
var benchWorkers = 10

// benchWorkersEnv sets the number of shards in progress at once, instead of
// benchWorkers. 1 checks the shards one at a time, with the memory of each step.
const benchWorkersEnv = "BENCH_SHARD_WORKERS"

// benchPCSEnv turns the PCS on: with BENCH_PCS=1 each shard is proved and
// verified as in full, instead of checked, still with the mock merger (no
// recursion). The "check" time of a shard is then the time of its proof.
const benchPCSEnv = "BENCH_PCS"

// benchObliviousEnv compiles the shards with pcs.WithSizeOblivious, which
// recursion needs (with BENCH_PCS).
const benchObliviousEnv = "BENCH_PCS_OBLIVIOUS"

// benchActionsEnv records every prover step of each shard proof: time, CPU,
// peak memory, allocations, by compiler pass (with BENCH_PCS, one shard at a
// time). One shard in 10 is also proved without the hook, for its overhead.
const benchActionsEnv = "BENCH_ACTIONS"

// benchRecursionEnv set to "bare" merges the shard proofs with bare verifier
// programs in the production Reducer (see benchBareMerger), instead of the
// mock merger: the proving time of the block then includes recursion. It
// implies BENCH_PCS and BENCH_PCS_OBLIVIOUS, and drops ProgramVKChecker.
const benchRecursionEnv = "BENCH_RECURSION"

// benchMergesInFlightEnv replaces [conglomeration.DefaultMaxInFlightMerges].
const benchMergesInFlightEnv = "BENCH_MERGES_IN_FLIGHT"

// benchLeafArityEnv and benchInternalArityEnv set the shard proofs per leaf
// merge (default a_L, the most verifiers of a shard that fit in one program)
// and the merged nodes per internal merge (default the leaf arity).
const (
	benchLeafArityEnv     = "BENCH_LEAF_ARITY"
	benchInternalArityEnv = "BENCH_INTERNAL_ARITY"
)

// benchIntEnv returns the integer in env, or def if it is not set.
func benchIntEnv(t *testing.T, env string, def int) int {
	t.Helper()
	s := os.Getenv(env)
	if s == "" {
		return def
	}
	n, err := strconv.Atoi(s)
	require.NoError(t, err, "parsing "+env)
	return n
}

// benchShardsStep is the name of the step that traces and checks the shards
// in parallel.
const benchShardsStep = "shards"

// benchExecuteStep is the name of the step that runs the guest for its output.
const benchExecuteStep = "execute"

// benchMergeStep is the name of the step from the shards to the root: the
// merges left, and the root merge.
const benchMergeStep = "merge"

// benchUnfinished is the result of a block until it ends: a block process
// killed before the end leaves it in its record.
const benchUnfinished = "did not finish"

// benchPass is the result of a block that passed.
const benchPass = "pass"

// benchOverLimit is the result of a block with a shard over the column limit.
// The other shards are still checked.
const benchOverLimit = "over the column limit"

// benchFastPass is the name of the step that splits the trace into shards.
const benchFastPass = "fast pass"

// benchBlock is the benchmark record of one block file.
type benchBlock struct {
	Block         string       `json:"block"`
	Guest         string       `json:"guest"`
	InputBytes    int          `json:"inputBytes"`
	ShardSize     uint64       `json:"shardSize"`
	NumShards     uint         `json:"numShards"`
	ShardsRun     uint         `json:"shardsRun"`
	MaxShards     uint         `json:"maxShards"`
	Workers       int          `json:"workers"`
	PCS           bool         `json:"pcs"`
	Oblivious     bool         `json:"oblivious"`
	GoGen         bool         `json:"gogen"`
	Result        string       `json:"result"`
	TotalSec      float64      `json:"totalSec"` // from execute to the root: the proving time of the block
	CPUSec        float64      `json:"cpuSec"`   // user+sys of the process over TotalSec
	PeakRSSGB     float64      `json:"peakRssGb"`
	ProcessPeakGB float64      `json:"processPeakGb"`
	Steps         []benchStep  `json:"steps"`
	ShardsStats   []benchShard `json:"shards"`

	// Recursion is "bare" with the bare merger, "" with the mock merger.
	Recursion         string          `json:"recursion,omitempty"`
	LeafArity         int             `json:"leafArity,omitempty"`
	InternalArity     int             `json:"internalArity,omitempty"`
	MergesInFlight    int             `json:"mergesInFlight,omitempty"`
	RecursionBuildSec float64         `json:"recursionBuildSec,omitempty"` // one-off, before TotalSec
	LastShardSec      float64         `json:"lastShardSec,omitempty"`      // the last shard done, from the start
	Merges            []benchMergeRun `json:"merges,omitempty"`

	start time.Time // the block start
}

// benchShard is the size of one shard and the cost of tracing and checking it.
type benchShard struct {
	Index     uint          `json:"index"`
	Trace     benchStep     `json:"trace"`
	Check     benchStep     `json:"check"`
	Cells     uint64        `json:"cells"`
	Largest   []benchModule `json:"largest"`
	OverLimit []string      `json:"overLimit,omitempty"`

	// With BENCH_ACTIONS: the hooked proof by step, its native verification,
	// and, one shard in 10, the time of the same proof without the hook.
	Prove      benchStep     `json:"prove"`
	Verify     benchStep     `json:"verify"`
	Unhooked   *benchStep    `json:"unhooked,omitempty"`
	Actions    []benchAction `json:"actions,omitempty"`
	ProofBytes int           `json:"proofBytes,omitempty"`
}

// benchModule is the size of one module of a shard.
type benchModule struct {
	Name    string `json:"name"`
	Rows    uint   `json:"rows"`
	Columns uint   `json:"columns"`
}

// benchRunOpts are the per-process options of a block run. The zero value
// records no prover step and writes no profile.
type benchRunOpts struct {
	actions *benchRecorder // BENCH_ACTIONS: record the prover steps of each shard
	prof    *benchProfiler // BENCH_PPROF
	// proved, if set, saves the record of a shard proved step by step before
	// its unhooked proof, so a process killed meanwhile keeps it.
	proved func(benchShard)
}

// TestDevPartial_Benchmark runs dev-partial step by step on the blocks of
// [benchPlan] (or BENCH_PLAN), as [Core.Prove] does, and reports for each
// block the time and peak memory of each step and the result. Each block runs
// in its own process, so that a block killed for lack of memory is reported
// and the next one still runs. The shards are traced and checked benchWorkers
// at a time, or one at a time with the memory of each step with
// BENCH_SHARD_WORKERS=1. Both use the Go default settings, so that they
// compare. Each shard is recorded with its size. A shard with a module over
// [wiop.ColumnSizeMaxSupported] rows is reported and not checked, as its
// assignment would panic, and the other shards still run.
//
// BENCH_PCS=1 proves the shards with the PCS instead of checking them,
// BENCH_PCS_OBLIVIOUS=1 with the size-oblivious PCS, BENCH_ACTIONS=1 records
// every prover step of each shard, BENCH_RECURSION=bare merges the shard
// proofs with bare verifier programs (the proving time then includes
// recursion), BENCH_PPROF=1 writes pprof files. See the other bench* settings
// above, and prover-ray/docs/proving-and-recursion-bench-plan.md.
//
// Execute runs with gogen, so Go must be on PATH. GUEST_ELF sets the guest,
// BENCH_SHARD_SIZE the instructions per shard (default benchShardLimit). The
// report goes to BENCH_DIR, by default a new folder in the home folder:
// report.md, bench.jsonl, and the record, log and profiles of each block.
// Linux only (peak memory is read from /proc).
//
//	REAL_GUEST_TESTS=1 go test ./backend -run TestDevPartial_Benchmark -v -timeout 0
func TestDevPartial_Benchmark(t *testing.T) {
	if os.Getenv("REAL_GUEST_TESTS") == "" {
		t.Skip("set REAL_GUEST_TESTS=1 to run the real guest tests (heavy: runs real blocks)")
	}
	if block := os.Getenv(benchBlockEnv); block != "" {
		benchOneBlock(t, block)
		return
	}

	plan := benchPlanFromEnv(t)
	dir := benchDir(t)
	t.Logf("writing the report to %s", dir)
	machine := benchMachine()
	var recs []benchBlock
	for _, bc := range plan {
		t.Logf("=== %s", bc.block)
		rec := benchInProcess(t, dir, bc)
		recs = append(recs, rec)
		line, err := json.Marshal(rec)
		require.NoError(t, err)
		appendFile(t, filepath.Join(dir, "bench.jsonl"), append(line, '\n'))
		report := []byte(renderBenchReport(machine, recs))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "report.md"), report, 0o600)) //nolint:gosec // G703: test-controlled path
		t.Logf("=== %s: %s", bc.block, rec.Result)
	}
	t.Logf("report: %s", filepath.Join(dir, "report.md"))
}

// benchPlanFromEnv returns the blocks of BENCH_PLAN, or [benchPlan].
func benchPlanFromEnv(t *testing.T) []benchCase {
	t.Helper()
	s := os.Getenv(benchPlanEnv)
	if s == "" {
		return benchPlan
	}
	var plan []benchCase
	for item := range strings.SplitSeq(s, ",") {
		block, capStr, hasCap := strings.Cut(strings.TrimSpace(item), ":")
		bc := benchCase{block: block}
		if hasCap {
			n, err := strconv.ParseUint(capStr, 10, 32)
			require.NoError(t, err, "parsing the shard cap of %q in %s", item, benchPlanEnv)
			bc.maxShards = uint(n)
		}
		plan = append(plan, bc)
	}
	return plan
}

// benchDir returns the report folder: BENCH_DIR, or a new folder in the home
// folder.
func benchDir(t *testing.T) string {
	t.Helper()
	dir := os.Getenv("BENCH_DIR")
	if dir == "" {
		home, err := os.UserHomeDir()
		require.NoError(t, err)
		dir = filepath.Join(home, "dev-partial-bench-"+time.Now().Format("20060102-150405"))
	}
	require.NoError(t, os.MkdirAll(dir, 0o750)) //nolint:gosec // G703: test-controlled path
	return dir
}

// benchMachine describes the machine and the settings of the run.
func benchMachine() string {
	cpu := "unknown CPU"
	if data, err := os.ReadFile("/proc/cpuinfo"); err == nil {
		for line := range strings.Lines(string(data)) {
			if v, ok := strings.CutPrefix(line, "model name"); ok {
				cpu = strings.TrimSpace(strings.TrimLeft(v, " \t:"))
				break
			}
		}
	}
	memGB := -1.0
	if kb, ok := procKB("/proc/meminfo", "MemTotal:"); ok {
		memGB = kb / (1 << 20)
	}
	commit := "unknown"
	if out, err := exec.Command("git", "rev-parse", "HEAD").Output(); err == nil {
		commit = strings.TrimSpace(string(out))
	}
	elf := os.Getenv("GUEST_ELF")
	if elf == "" {
		elf = "default (riscv-guests/l2_execution/zig-out/bin/evm_execution_guest)"
	}
	return fmt.Sprintf("Machine: %d CPUs (%s), %.0f GB memory. Commit %s, %s. Guest ELF: %s.",
		runtime.NumCPU(), cpu, memGB, commit, runtime.Version(), elf)
}

// benchInProcess runs one block in a new process of this test binary and
// returns its record, with the peak memory of the whole process.
func benchInProcess(t *testing.T, dir string, bc benchCase) benchBlock {
	t.Helper()
	recordPath := filepath.Join(dir, bc.block+".json")
	logFile, err := os.Create(filepath.Join(dir, bc.block+".log")) //nolint:gosec // G304: test-controlled path
	require.NoError(t, err)
	defer func() { require.NoError(t, logFile.Close()) }()

	//nolint:gosec // G204: this test binary
	cmd := exec.Command(os.Args[0], "-test.run=^TestDevPartial_Benchmark$", "-test.v", "-test.timeout=0")
	cmd.Env = append(os.Environ(),
		benchBlockEnv+"="+bc.block,
		benchMaxShardsEnv+"="+strconv.FormatUint(uint64(bc.maxShards), 10),
		benchRecordEnv+"="+recordPath,
	)
	cmd.Stdout = io.MultiWriter(os.Stdout, logFile)
	cmd.Stderr = cmd.Stdout
	runErr := cmd.Run()

	rec := benchBlock{Block: bc.block, MaxShards: bc.maxShards}
	if data, err := os.ReadFile(recordPath); err == nil { //nolint:gosec // G304: test-controlled path
		require.NoError(t, json.Unmarshal(data, &rec))
	}
	if ru, ok := cmd.ProcessState.SysUsage().(*syscall.Rusage); ok {
		rec.ProcessPeakGB = float64(ru.Maxrss) / (1 << 20) // Maxrss is in kB on Linux
	}
	if rec.Result == "" || rec.Result == benchUnfinished {
		rec.Result = benchChildFailure(runErr)
	}
	return rec
}

// benchChildFailure says how a block process that wrote no result ended.
func benchChildFailure(err error) string {
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		return "did not finish, see the log"
	}
	if ws, ok := exitErr.Sys().(syscall.WaitStatus); ok && ws.Signaled() && ws.Signal() == syscall.SIGKILL {
		return "killed by SIGKILL, most likely out of memory"
	}
	return fmt.Sprintf("failed (%v), see the log", err)
}

// benchRealGuestCore builds a dev-partial Core for the real guest, as
// [realGuestCore] does, at the benchmark's instructions per shard.
func benchRealGuestCore(t *testing.T) (*Core, [32]byte) {
	t.Helper()
	dir, id := realGuest(t)
	core, err := New(Config{Mode: ProverModeDevPartial, GuestsDir: dir, ShardSize: benchShardSizeFromEnv(t)})
	require.NoError(t, err, "building dev-partial core")
	return core, id
}

// benchOneBlock runs one block in this process and writes its record to
// BENCH_RECORD after each step, so a killed process leaves what it did.
func benchOneBlock(t *testing.T, block string) {
	t.Helper()
	core, id := benchRealGuestCore(t)
	// Execute runs with gogen, as in the prover by default.
	core.cfg.GoGen = true
	recursionMode := os.Getenv(benchRecursionEnv)
	require.Contains(t, []string{"", "bare"}, recursionMode, benchRecursionEnv+" is bare or unset")
	pcsOn := os.Getenv(benchPCSEnv) != "" || recursionMode != ""
	oblivious := os.Getenv(benchObliviousEnv) != "" || recursionMode != ""
	if pcsOn {
		core = benchPCSCore(t, core, benchShardOpts{pcs: true, oblivious: oblivious, stripVK: recursionMode != ""})
	}
	g, err := core.loadGuest(id)
	require.NoError(t, err)
	maxShards, err := strconv.ParseUint(os.Getenv(benchMaxShardsEnv), 10, 32)
	require.NoError(t, err, "parsing "+benchMaxShardsEnv)
	workers := benchIntEnv(t, benchWorkersEnv, benchWorkers)
	extended, err := os.ReadFile(blockPath(block)) //nolint:gosec // G703: test-controlled path
	require.NoError(t, err, "reading block file")

	rec := benchBlock{
		Block: block, Guest: fmt.Sprintf("%x", id), InputBytes: len(extended),
		ShardSize: core.cfg.ShardSize, MaxShards: uint(maxShards), Result: benchUnfinished, Oblivious: pcsOn && oblivious,
		MergesInFlight: benchIntEnv(t, benchMergesInFlightEnv, conglomeration.DefaultMaxInFlightMerges),
	}
	var opts benchRunOpts
	opts.prof = newBenchProfiler(filepath.Dir(os.Getenv(benchRecordEnv)), block)
	if os.Getenv(benchActionsEnv) != "" {
		require.True(t, pcsOn, benchActionsEnv+" records the steps of a proof: it needs "+benchPCSEnv)
		require.Empty(t, recursionMode, benchActionsEnv+" runs one shard at a time: merges in the background would skew it")
		opts.actions = &benchRecorder{prof: opts.prof}
		workers = 1
	}
	var merger *benchBareMerger
	if recursionMode != "" {
		merger = benchBuildBareMerger(t, core, &rec)
		core.merger = merger
		rec.Recursion = recursionMode
	}

	stopCPU := opts.prof.startCPU(t)
	rec.start = time.Now()
	cpu0 := benchCPUSec()
	if merger != nil {
		merger.start = rec.start
	}
	save := func() {
		rec.TotalSec = time.Since(rec.start).Seconds()
		rec.CPUSec = benchCPUSec() - cpu0
		for _, s := range rec.Steps {
			rec.PeakRSSGB = max(rec.PeakRSSGB, s.PeakRSSGB)
		}
		for _, s := range rec.ShardsStats {
			rec.PeakRSSGB = max(rec.PeakRSSGB, s.Trace.PeakRSSGB, s.Check.PeakRSSGB)
		}
		if merger != nil {
			rec.Merges = merger.mergeRuns()
		}
		line, err := json.Marshal(rec)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(os.Getenv(benchRecordEnv), line, 0o600)) //nolint:gosec // G703: test-controlled path
	}
	save()
	result := benchDevPartial(t, core, g, extended, uint(maxShards), workers, &rec, save, opts)
	rec.Result = result
	save()
	stopCPU()
	logBench(t, rec)
}

// benchBuildBareMerger builds the bare leaf and internal programs over the
// shard system of c (one-off, before the block starts) and returns their
// merger, recording the arities and the build time in rec.
func benchBuildBareMerger(t *testing.T, c *Core, rec *benchBlock) *benchBareMerger {
	t.Helper()
	_, aL, _, err := benchMaxSlots(c.sys)
	require.NoError(t, err, "one verifier of the shard system")
	rec.LeafArity = benchIntEnv(t, benchLeafArityEnv, aL)
	rec.InternalArity = benchIntEnv(t, benchInternalArityEnv, rec.LeafArity)
	require.GreaterOrEqual(t, rec.InternalArity, 2, "an internal merge of one node does not reduce the tree")
	t.Logf("building the bare programs: leaf of %d shard proofs (at most %d fit), internal of %d nodes",
		rec.LeafArity, aL, rec.InternalArity)
	leaf, err := newBenchBare(c.sys, rec.LeafArity)
	require.NoError(t, err, "the bare leaf program")
	internal, err := newBenchBare(leaf.prog.Sys, rec.InternalArity)
	require.NoError(t, err, "the bare internal program")
	rec.RecursionBuildSec = leaf.buildSec + internal.buildSec
	t.Logf("built in %.1f s (leaf %.1f s, internal %.1f s)", rec.RecursionBuildSec, leaf.buildSec, internal.buildSec)
	return newBenchBareMerger(leaf, internal, conglomeration.NewMockMerger(c.sys))
}

// benchDevPartial runs the steps of dev-partial on one input, records them in
// rec, calls save after each step, and returns the result: "pass", "over the
// column limit", "stopped after N shards", or the error. workers is the number
// of shards in progress at once.
func benchDevPartial(
	t *testing.T, c *Core, g guestProgram, extended []byte, maxShards uint, workers int, rec *benchBlock, save func(),
	opts benchRunOpts,
) string {
	t.Helper()
	rec.PCS = c.sys.PCSMode() == 1
	rec.GoGen = c.cfg.GoGen
	if rec.start.IsZero() {
		rec.start = time.Now()
	}
	inputs, err := c.encodeGuestInputs(Job{Payload: extended}, g)
	require.NoError(t, err)

	var out []byte
	err = benchRun(&rec.Steps, benchExecuteStep, opts.prof, func() error {
		var err error
		out, _, err = executeGuestPublicInputs(c.driver.BinaryFile, inputs, ProofTypeL2Execution, c.cfg.GoGen)
		return err
	})
	save()
	if err != nil {
		return err.Error()
	}

	var lazyTrace zkcdriver.LazyTrace
	err = benchRun(&rec.Steps, benchFastPass, opts.prof, func() error {
		var err error
		lazyTrace, err = c.driver.TryTraceZkcInputs(&zkcdriver.PreReadInputs{Inputs: inputs})
		return err
	})
	if err == nil {
		rec.NumShards = lazyTrace.Len()
	}
	save()
	if err != nil {
		return err.Error()
	}

	sharded := c.cfg.ShardSize > 0
	var reducer *conglomeration.Reducer
	if sharded {
		leafArity, internalArity := conglomeration.RecursionTreeArity, conglomeration.RecursionTreeArity
		if rec.LeafArity > 0 {
			leafArity, internalArity = rec.LeafArity, rec.InternalArity
		}
		reducer = conglomeration.NewReducerWithArity(c.merger, max(rec.MergesInFlight, 1), leafArity, internalArity)
	}
	workers = benchShardWorkers(workers, rec.NumShards)
	rec.Workers = workers
	if workers > 1 && sharded && maxShards == 0 {
		return benchShardsParallel(t, c, lazyTrace, workers, reducer, out, rec, save, opts)
	}

	var pub wiop.PublicInput
	result := benchPass
	// A shard proved step by step is saved before its unhooked proof.
	opts.proved = func(s benchShard) {
		rec.ShardsStats = append(rec.ShardsStats, s)
		save()
		rec.ShardsStats = rec.ShardsStats[:len(rec.ShardsStats)-1]
	}
	opts.prof.heap("shard.heap-start")
	for i := range rec.NumShards {
		if maxShards > 0 && i >= maxShards {
			opts.prof.heap("shard.heap-end")
			return fmt.Sprintf("stopped after %d shards", maxShards)
		}
		var (
			stats benchShard
			node  *conglomeration.Node
		)
		pprof.Do(context.Background(), pprof.Labels("phase", "shard"), func(context.Context) {
			stats, node, err = benchShardRun(t, c, lazyTrace, i, benchStepOf, opts)
		})
		rec.ShardsStats = append(rec.ShardsStats, stats)
		save()
		if err != nil {
			return err.Error()
		}
		if node == nil {
			result = benchOverLimit
			continue
		}
		t.Logf("shard %d done: trace %.1f s, check %.1f s, peak %.1f GB: %d of %d",
			i, stats.Trace.Sec, stats.Check.Sec, max(stats.Trace.PeakRSSGB, stats.Check.PeakRSSGB), i+1, rec.NumShards)
		pub = node.Pub
		rec.LastShardSec = time.Since(rec.start).Seconds()
		if sharded {
			if err := reducer.Add(*node); err != nil {
				return err.Error()
			}
		}
		rec.ShardsRun = i + 1
	}
	opts.prof.heap("shard.heap-end")
	if result != benchPass {
		return result
	}
	if sharded {
		return benchMerge(c, rec, reducer, out, save, opts)
	}
	if _, err := c.devmodePublicInputs(pub, out[:guestOutputHashSize]); err != nil {
		return err.Error()
	}
	return result
}

// benchShardsParallel runs [benchShardRun] on all the shards, workers at a
// time, with a worker pool like that of [Core.proveShards], then merges them.
// The shards overlap, so each records its time only, and the memory is that of
// all the shards as one step. The shards are labelled "shard" in the CPU
// profile, the merges by their kind.
func benchShardsParallel(
	t *testing.T, c *Core, lazyTrace zkcdriver.LazyTrace, workers int,
	reducer *conglomeration.Reducer, out []byte, rec *benchBlock, save func(), opts benchRunOpts,
) string {
	t.Helper()
	var mu sync.Mutex
	result := benchPass
	err := benchRun(&rec.Steps, benchShardsStep, opts.prof, func() error {
		shards, ctx := errgroup.WithContext(context.Background())
		shards.SetLimit(max(workers, 1))
		for i := range rec.NumShards {
			shards.Go(func() error {
				if err := ctx.Err(); err != nil {
					return err
				}
				var (
					stats benchShard
					node  *conglomeration.Node
					err   error
				)
				pprof.Do(ctx, pprof.Labels("phase", "shard"), func(context.Context) {
					stats, node, err = benchShardRun(t, c, lazyTrace, i, benchTime, benchRunOpts{})
				})
				mu.Lock()
				rec.ShardsStats = append(rec.ShardsStats, stats)
				if node == nil && err == nil {
					result = benchOverLimit
				}
				if node != nil {
					rec.LastShardSec = max(rec.LastShardSec, time.Since(rec.start).Seconds())
				}
				mu.Unlock()
				if node == nil {
					return err
				}
				if err := reducer.Add(*node); err != nil {
					return fmt.Errorf("merging after shard %d: %w", i, err)
				}
				return nil
			})
		}
		return shards.Wait()
	})
	slices.SortFunc(rec.ShardsStats, func(a, b benchShard) int { return cmp.Compare(a.Index, b.Index) })
	rec.ShardsRun = uint(len(rec.ShardsStats))
	save()
	if err != nil {
		return err.Error()
	}
	if result != benchPass {
		return result
	}
	return benchMerge(c, rec, reducer, out, save, opts)
}

// benchShardRun traces shard i and records its size, then checks it, unless a
// module is over the column limit: its assignment would panic. measure runs
// and records each step. The node is nil when the shard is not checked. With
// opts.actions (and the PCS), the proof is recorded step by step.
func benchShardRun(
	t *testing.T, c *Core, lazyTrace zkcdriver.LazyTrace, i uint, measure benchMeasure, opts benchRunOpts,
) (benchShard, *conglomeration.Node, error) {
	t.Helper()
	stats := benchShard{Index: i}
	var shard zkcdriver.Shard
	stats.Trace = measure("trace", func() error {
		var err error
		shard, err = traceShard(lazyTrace, i)
		return err
	})
	if err := benchStepErr(stats.Trace); err != nil {
		return stats, nil, err
	}
	benchShardModules(c, shard, &stats)
	if len(stats.OverLimit) > 0 {
		t.Logf("shard %d: %v over the column limit, not checked", i, stats.OverLimit)
		return stats, nil, nil
	}
	node := conglomeration.Node{Coverage: []uint{i}}
	pcsOn := c.sys.PCSMode() == 1
	if opts.actions != nil && pcsOn {
		benchShardActions(c, shard, i, measure, opts, &stats, &node)
	} else {
		stats.Check = measure("check", func() error {
			var err error
			node.Proof, node.Pub, err = c.proveShard(shard)
			return err
		})
	}
	if err := benchStepErr(stats.Check); err != nil {
		return stats, nil, err
	}
	if pcsOn {
		stats.ProofBytes = proofserialization.Measure(c.sys, node.Proof, node.Pub).Total
	}
	return stats, &node, nil
}

// benchShardActions proves shard i with the step hook, then verifies it, and
// one shard in 10 proves it again without the hook. The check of the shard is
// the proof and the verification.
func benchShardActions(
	c *Core, shard zkcdriver.Shard, i uint, measure benchMeasure, opts benchRunOpts, stats *benchShard, node *conglomeration.Node,
) {
	r := opts.actions
	assign := func(rt *wiop.Runtime) { c.driver.AssignTraceShard(rt, shard, field.Octuplet{}) }
	// Timed only: the hook resets the peak memory at each step.
	stats.Prove = benchTime("assign+prove", func() error {
		node.Proof, node.Pub = c.sys.Prove(assign, wiop.ProveOptions{Hook: r.hook("shard", int(i), &stats.Actions)})
		return nil
	})
	for _, a := range stats.Actions {
		stats.Prove.PeakRSSGB = max(stats.Prove.PeakRSSGB, a.PeakRSSGB)
	}
	stats.Verify = measure("verify", func() error { return c.sys.Verify(node.Proof, node.Pub) })
	if opts.proved != nil {
		opts.proved(*stats)
	}
	if i%10 == 0 {
		unhooked := measure("check", func() error {
			_, _, err := c.proveShard(shard)
			return err
		})
		stats.Unhooked = &unhooked
	}
	stats.Check = benchStep{
		Name: "check", Sec: stats.Prove.Sec + stats.Verify.Sec,
		PeakRSSGB: max(stats.Prove.PeakRSSGB, stats.Verify.PeakRSSGB),
	}
	if err := benchStepErr(stats.Verify); err != nil {
		stats.Check.Name = stats.Verify.Name
	}
}

// benchMerge runs the last merges and the root merge, then reads the public
// inputs from the root.
func benchMerge(c *Core, rec *benchBlock, reducer *conglomeration.Reducer, out []byte, save func(), opts benchRunOpts) string {
	var pub wiop.PublicInput
	err := benchRun(&rec.Steps, benchMergeStep, opts.prof, func() error {
		root, err := reducer.Close(func(children []conglomeration.Node) (conglomeration.Node, error) {
			return c.merger.Finalize(children, rec.NumShards)
		})
		pub = root.Pub
		return err
	})
	save()
	if err != nil {
		return err.Error()
	}
	if _, err := c.devmodePublicInputs(pub, out[:guestOutputHashSize]); err != nil {
		return err.Error()
	}
	return benchPass
}

// benchPCSCore returns a Core like c that proves the shards as full does: the
// arithmetization and settings of dev-partial, compiled as in newDevPartial
// but with the PCS of o, and the mock merger.
func benchPCSCore(t *testing.T, c *Core, o benchShardOpts) *Core {
	t.Helper()
	sys, driver, err := benchShardSystem(c.cfg.ShardSize, o)
	require.NoError(t, err)
	// Mode full: proveShard proves and verifies, as in full.
	return &Core{
		cfg: c.cfg, mode: ProverModeFull, sys: sys, driver: driver, guests: c.guests,
		merger: conglomeration.NewMockMerger(sys),
	}
}

// benchShardWorkers returns the number of shards in progress at once: the
// workers asked for, no more than the shards, at least 1.
func benchShardWorkers(workers int, shards uint) int {
	return max(1, min(workers, int(shards)))
}

// benchShardModules records the cells, the largest modules and the modules
// over the column limit of the shard. Static modules are not assigned per
// shard, so they are left out.
func benchShardModules(c *Core, shard zkcdriver.Shard, stats *benchShard) {
	schema := c.driver.BinaryFile.AirConstraints()
	var modules []benchModule
	for k := range shard.Width() {
		if schema.Module(k).IsStatic() {
			continue
		}
		m := shard.Module(k)
		mod := benchModule{Name: m.Name(), Rows: m.Height(), Columns: m.Width()}
		stats.Cells += uint64(mod.Rows) * uint64(mod.Columns)
		if mod.Rows > wiop.ColumnSizeMaxSupported {
			stats.OverLimit = append(stats.OverLimit, mod.Name)
		}
		modules = append(modules, mod)
	}
	slices.SortFunc(modules, func(a, b benchModule) int { return cmp.Compare(b.Rows, a.Rows) })
	stats.Largest = modules[:min(5, len(modules))]
}

// benchRun runs one step and appends its record to steps, labelled with its
// name as phase in the CPU profile, with heap profiles around it if prof is
// on.
func benchRun(steps *[]benchStep, name string, prof *benchProfiler, step func() error) error {
	var stepErr error
	phase := strings.ReplaceAll(name, " ", "-")
	prof.around(phase, func() {
		pprof.Do(context.Background(), pprof.Labels("phase", phase), func(context.Context) {
			s := benchStepOf(name, func() error {
				stepErr = step()
				return stepErr
			})
			*steps = append(*steps, s)
		})
	})
	return stepErr
}

// benchStepOf runs one step and returns its time and peak resident memory. On
// an error the name becomes "error in <name>: <error>".
func benchStepOf(name string, step func() error) benchStep {
	// Start from a collected heap, so the peak is the step's own.
	runtime.GC()
	debug.FreeOSMemory()
	resetPeakRSS()
	s := benchTime(name, step)
	s.PeakRSSGB = peakRSSGB()
	return s
}

// resetPeakRSS resets the peak resident memory of the process.
func resetPeakRSS() {
	_ = os.WriteFile("/proc/self/clear_refs", []byte("5"), 0)
}

// peakRSSGB returns the peak resident memory of the process since the last
// reset, in GB, or -1 if /proc cannot be read.
func peakRSSGB() float64 {
	kb, ok := procKB("/proc/self/status", "VmHWM:")
	if !ok {
		return -1
	}
	return kb / (1 << 20)
}

// procKB returns the value in kB of the line of the /proc file that starts
// with key.
func procKB(path, key string) (float64, bool) {
	data, err := os.ReadFile(path) //nolint:gosec // G304: /proc file
	if err != nil {
		return 0, false
	}
	sc := bufio.NewScanner(bytes.NewReader(data))
	for sc.Scan() {
		if v, ok := strings.CutPrefix(sc.Text(), key); ok {
			kb, err := strconv.ParseFloat(strings.TrimSuffix(strings.TrimSpace(v), " kB"), 64)
			return kb, err == nil
		}
	}
	return 0, false
}

// appendFile appends data to the file at path.
func appendFile(t *testing.T, path string, data []byte) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600) //nolint:gosec // G304: test-controlled path
	require.NoError(t, err)
	_, err = f.Write(data)
	require.NoError(t, err)
	require.NoError(t, f.Close())
}

// renderBenchReport renders the records as a Markdown report: one row per
// block. The full time of a block stopped before its last shard is estimated
// from the time of its steps and the average time of its shards. Blocks with
// recursion get a table of their merges, and blocks recorded by prover step
// a table per compiler pass.
func renderBenchReport(machine string, recs []benchBlock) string {
	var b strings.Builder
	b.WriteString("# dev-partial benchmark\n\n" + machine + "\n\n")
	if slices.ContainsFunc(recs, func(r benchBlock) bool { return r.GoGen }) {
		b.WriteString("Execute runs with gogen, as in the prover by default. " +
			"The fast pass and the trace run on the zkc interpreter.\n\n")
	}
	if slices.ContainsFunc(recs, func(r benchBlock) bool { return r.PCS }) {
		mode := "default"
		if slices.ContainsFunc(recs, func(r benchBlock) bool { return r.Oblivious }) {
			mode = "size-oblivious"
		}
		b.WriteString("PCS on (" + mode + "): each shard is proved and verified as in full. " +
			"The time per shard includes the proof.\n\n")
	}
	b.WriteString("| Block | Shards run | Result | Time | Peak memory | Fast pass | Time per shard " +
		"| Largest module | Shards over the limit | Full time (estimated) | Workers |\n")
	b.WriteString("|---|---|---|---|---|---|---|---|---|---|---|\n")
	for _, r := range recs {
		fastPass := "-"
		var stepsSec, parallelSec float64
		for _, s := range r.Steps {
			stepsSec += s.Sec
			switch s.Name {
			case benchFastPass:
				fastPass = fmt.Sprintf("%s, %.1f GB", benchDuration(s.Sec), s.PeakRSSGB)
			case benchShardsStep:
				parallelSec = s.Sec
			}
		}
		perShard, largest, over := "-", "-", 0
		var shardsSec float64
		var top benchModule
		for _, s := range r.ShardsStats {
			shardsSec += s.Trace.Sec + s.Check.Sec
			if len(s.Largest) > 0 && s.Largest[0].Rows > top.Rows {
				top = s.Largest[0]
			}
			if len(s.OverLimit) > 0 {
				over++
			}
		}
		run := max(r.ShardsRun, uint(len(r.ShardsStats)))
		if len(r.ShardsStats) > 0 {
			perShard = benchDuration(shardsSec / float64(len(r.ShardsStats)))
			largest = fmt.Sprintf("%s %d rows", top.Name, top.Rows)
		}
		// In parallel the shards overlap: the time per shard is the shards
		// step over the shards.
		if parallelSec > 0 && run > 0 {
			perShard = benchDuration(parallelSec / float64(run))
		}
		estimate := "-"
		if n := len(r.ShardsStats); n > 0 && uint(n) < r.NumShards && parallelSec == 0 {
			estimate = benchDuration(stepsSec + shardsSec/float64(n)*float64(r.NumShards))
		}
		peak := max(r.ProcessPeakGB, r.PeakRSSGB)
		fmt.Fprintf(&b, "| %s | %d of %d | %s | %s | %.1f GB | %s | %s | %s | %d | %s | %d |\n",
			r.Block, run, r.NumShards, benchCell(r.Result), benchDuration(r.TotalSec), peak,
			fastPass, perShard, largest, over, estimate, max(r.Workers, 1))
	}
	renderRecursionTable(&b, recs)
	for _, r := range recs {
		var shards [][]benchAction
		var overhead []string
		for _, s := range r.ShardsStats {
			if len(s.Actions) == 0 {
				continue
			}
			shards = append(shards, s.Actions)
			if s.Unhooked != nil {
				var sum float64
				for _, a := range s.Actions {
					sum += a.Sec
				}
				overhead = append(overhead, fmt.Sprintf("shard %d: %.1f s unhooked, %.1f s in steps", s.Index, s.Unhooked.Sec, sum))
			}
		}
		if len(shards) > 0 {
			renderPassTable(&b, fmt.Sprintf("%s: one shard by compiler pass (%d shards)", r.Block, len(shards)), shards)
			if len(overhead) > 0 {
				b.WriteString("Hook overhead: " + strings.Join(overhead, "; ") + ".\n\n")
			}
		}
	}
	return b.String()
}

// renderRecursionTable renders the blocks run with recursion: the proving
// time of the block from execute to the root, the merges and the tail after
// the last shard.
func renderRecursionTable(b *strings.Builder, recs []benchBlock) {
	if !slices.ContainsFunc(recs, func(r benchBlock) bool { return r.Recursion != "" }) {
		return
	}
	b.WriteString("\n## Recursion\n\n" +
		"Bare verifier programs in the production Reducer: NOT SOUND, a cost-equivalent stand-in " +
		"(no public-input folding or root checks in the programs, ProgramVKChecker dropped, the internal " +
		"merges verify leaf proofs in place of their children). The public inputs are still combined and " +
		"checked at the root, as with the mock merger.\n\n")
	b.WriteString("| Block | Shards | Result | Proving time with recursion | Tail after the last shard " +
		"| Merges (leaf + internal + root) | Merge time, sum | Leaf merge, mean | Internal merge, mean " +
		"| Arities (leaf, internal) | Merges in flight | CPU | Peak memory | Build (once) |\n")
	b.WriteString("|---|---|---|---|---|---|---|---|---|---|---|---|---|---|\n")
	for _, r := range recs {
		if r.Recursion == "" {
			continue
		}
		count := map[string]int{}
		sum := map[string]float64{}
		var total float64
		for _, m := range r.Merges {
			count[m.Kind]++
			sum[m.Kind] += m.Sec
			total += m.Sec
		}
		mean := func(kinds ...string) string {
			var n int
			var s float64
			for _, k := range kinds {
				n += count[k]
				s += sum[k]
			}
			if n == 0 {
				return "-"
			}
			return benchDuration(s / float64(n))
		}
		tail := "-"
		if r.LastShardSec > 0 && r.Result == benchPass {
			tail = benchDuration(r.TotalSec - r.LastShardSec)
		}
		fmt.Fprintf(b, "| %s | %d | %s | %s | %s | %d + %d + %d | %s | %s | %s | %d, %d | %d | %s | %.1f GB | %s |\n",
			r.Block, r.NumShards, benchCell(r.Result), benchDuration(r.TotalSec), tail,
			count[benchLeafKind], count[benchInternalKind], count[benchRootKind], benchDuration(total),
			mean(benchLeafKind), mean(benchInternalKind, benchRootKind),
			r.LeafArity, r.InternalArity, max(r.MergesInFlight, 1), benchDuration(r.CPUSec),
			max(r.ProcessPeakGB, r.PeakRSSGB), benchDuration(r.RecursionBuildSec))
	}
	b.WriteString("\n")
}

// renderPassTable renders the steps of several prover runs (one per shard,
// or per merge) by compiler pass: per run, the time of a pass is the sum of
// its steps, and the table gives its mean, median and max over the runs, its
// CPU over wall time, its peak memory, its allocations and its share of the
// run.
func renderPassTable(b *strings.Builder, title string, runs [][]benchAction) {
	type passRun struct{ sec, cpu, rss, heap, alloc float64 }
	byPass := map[string][]passRun{}
	rounds := map[string]map[int]bool{}
	var order []string
	totals := make([]float64, 0, len(runs))
	for _, run := range runs {
		perRun := map[string]*passRun{}
		var total float64
		for _, a := range run {
			p, ok := perRun[a.Pass]
			if !ok {
				p = &passRun{}
				perRun[a.Pass] = p
				if _, seen := byPass[a.Pass]; !seen {
					order = append(order, a.Pass)
					byPass[a.Pass] = nil
					rounds[a.Pass] = map[int]bool{}
				}
			}
			p.sec += a.Sec
			p.cpu += a.CPUSec
			p.rss = max(p.rss, a.PeakRSSGB)
			p.heap = max(p.heap, a.PeakHeapGB)
			p.alloc += a.AllocGB
			total += a.Sec
			if a.Round >= 0 {
				rounds[a.Pass][a.Round] = true
			}
		}
		for name, p := range perRun {
			byPass[name] = append(byPass[name], *p)
		}
		totals = append(totals, total)
	}
	var meanTotal float64
	for _, s := range totals {
		meanTotal += s / float64(len(totals))
	}
	fmt.Fprintf(b, "\n### %s\n\nMean run: %.2f s in steps.\n\n", title, meanTotal)
	b.WriteString("| Pass | Round(s) | Mean s | p50 s | Max s | CPU/wall | Peak RSS GiB | Peak heap GiB | Alloc GiB | % of run |\n")
	b.WriteString("|---|---|---|---|---|---|---|---|---|---|\n")
	for _, name := range order {
		ps := byPass[name]
		secs := make([]float64, len(ps))
		var sec, cpu, rss, heap, alloc float64
		for i, p := range ps {
			secs[i] = p.sec
			sec += p.sec
			cpu += p.cpu
			rss, heap = max(rss, p.rss), max(heap, p.heap)
			alloc += p.alloc
		}
		slices.Sort(secs)
		mean := sec / float64(len(ps))
		ratio := 0.0
		if sec > 0 {
			ratio = cpu / sec
		}
		var rs []int
		for r := range rounds[name] {
			rs = append(rs, r)
		}
		slices.Sort(rs)
		share := 0.0
		if meanTotal > 0 {
			share = 100 * mean / meanTotal
		}
		fmt.Fprintf(b, "| %s | %s | %.3f | %.3f | %.3f | %.1f | %.1f | %.1f | %.2f | %.1f |\n",
			name, strings.Trim(fmt.Sprint(rs), "[]"), mean, secs[len(secs)/2], secs[len(secs)-1], ratio,
			rss, heap, alloc/float64(len(ps)), share)
	}
	b.WriteString("\n")
}

// benchDuration formats seconds as a duration, to the second.
func benchDuration(sec float64) string {
	return (time.Duration(sec * float64(time.Second))).Round(time.Second).String()
}

// benchCell makes s fit in one cell of a Markdown table.
func benchCell(s string) string {
	return strings.NewReplacer("|", "/", "\n", " ").Replace(s)
}

// logBench logs the record of one block in a readable form.
func logBench(t *testing.T, rec benchBlock) {
	t.Helper()
	t.Logf("%s: %d bytes, %d shards of %d instructions, %d workers, PCS %t (size-oblivious %t), gogen %t, result %q, %.0f s, CPU %.0f s, peak %.1f GB",
		rec.Block, rec.InputBytes, rec.NumShards, rec.ShardSize, max(rec.Workers, 1), rec.PCS, rec.Oblivious, rec.GoGen,
		rec.Result, rec.TotalSec, rec.CPUSec, rec.PeakRSSGB)
	for _, s := range rec.Steps {
		t.Logf("  %-12s %8.1f s %6.1f GB", s.Name, s.Sec, s.PeakRSSGB)
	}
	for _, s := range rec.ShardsStats {
		over := ""
		if len(s.OverLimit) > 0 {
			over = fmt.Sprintf(", OVER THE LIMIT: %v", s.OverLimit)
		}
		// A failed trace has no module.
		largest := "no module"
		if len(s.Largest) > 0 {
			largest = fmt.Sprintf("largest %s %d rows", s.Largest[0].Name, s.Largest[0].Rows)
		}
		t.Logf("  shard %3d: trace %7.1f s %5.1f GB, check %7.1f s %5.1f GB, %d cells, %s%s",
			s.Index, s.Trace.Sec, s.Trace.PeakRSSGB, s.Check.Sec, s.Check.PeakRSSGB, s.Cells, largest, over)
	}
	if rec.Recursion != "" {
		t.Logf("  recursion %s: leaf arity %d, internal arity %d, %d merges in flight, built in %.1f s, last shard at %.1f s",
			rec.Recursion, rec.LeafArity, rec.InternalArity, rec.MergesInFlight, rec.RecursionBuildSec, rec.LastShardSec)
		for _, m := range rec.Merges {
			t.Logf("  merge %-8s %d of %d slots: start %7.1f s, %6.1f s, proof %d bytes", m.Kind, m.Children, m.Slots, m.StartSec, m.Sec, m.ProofBytes)
		}
	}
}

// TestLogBench_FailedTrace checks that a shard whose trace failed, so with no
// module, is logged.
func TestLogBench_FailedTrace(t *testing.T) {
	logBench(t, benchBlock{
		Block:       "block.ssz",
		Result:      "error in trace: boom",
		ShardsStats: []benchShard{{Index: 3, Trace: benchStep{Name: "error in trace: boom"}}},
	})
}
