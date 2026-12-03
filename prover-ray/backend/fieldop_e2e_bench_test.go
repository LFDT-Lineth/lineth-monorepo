package backend

// The end-to-end cost of the field accelerator on real blocks: execute, fast
// pass, shard tracing and proving, recursion and conglomeration, for the
// pinned arithmetization with a guest that does not use the accelerator
// against the arithmetization with the accelerator (arithmetization PR #4495)
// and a guest that uses it. Modelled on TestDevPartial_Benchmark of
// prover-ray/dev-partial-bench-2 (issue #4526), with the PCS on and the
// recursion merger of the benchmark plan's Track A (bare programs).

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/LFDT-Lineth/lineth-monorepo/arithmetization/gopkg/embedded"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/backend/guests"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/conglomeration"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/internal/fieldopair"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/recursion"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers/messagebus"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers/pcs"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/zkcdriver"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/zkcdriver/risc5"
	"github.com/stretchr/testify/require"
	"golang.org/x/sync/errgroup"
)

// The settings of [TestFieldOp_EndToEnd]. Only the ELFs of the modes run are
// required.
const (
	e2eModesEnv          = "FIELDOP_E2E_MODES"            // comma list of [e2eModes] (default baseline,field-op)
	e2eBlocksEnv         = "FIELDOP_E2E_BLOCKS"           // comma list of block files (default [e2eDefaultBlocks])
	e2eELFBaselineEnv    = "FIELDOP_E2E_ELF_BASELINE"     // guest built with CTT_FIELD_ACCEL=false
	e2eELFFieldOpEnv     = "FIELDOP_E2E_ELF_FIELDOP"      // guest built with CTT_FIELD_ACCEL=true
	e2eRecursionEnv      = "FIELDOP_E2E_RECURSION"        // bare (default) or mock
	e2ePCSEnv            = "FIELDOP_E2E_PCS"              // 0 checks the shards instead of proving them (then mock)
	e2eShardSizeEnv      = "FIELDOP_E2E_SHARD_SIZE"       // instructions per shard (default 500000)
	e2eWorkersEnv        = "FIELDOP_E2E_WORKERS"          // shards in progress at once (default 10)
	e2eMergesInFlightEnv = "FIELDOP_E2E_MERGES_IN_FLIGHT" // concurrent merges (default 1, as in production)
	e2eGoGenEnv          = "FIELDOP_E2E_GOGEN"            // 0 runs Execute on the interpreter (default gogen)
	e2eFastPassOnlyEnv   = "FIELDOP_E2E_FASTPASS_ONLY"    // 1 stops after the fast pass: the shard counts, cheap
	e2eDirEnv            = "FIELDOP_E2E_DIR"              // report folder (default a new folder in the home folder)

	// Set by the parent for each run process.
	e2eRunEnv    = "FIELDOP_E2E_RUN"    // <mode>/<block>
	e2eRecordEnv = "FIELDOP_E2E_RECORD" // the file the run writes its record to
)

// e2eMode is one way to prove a block: an AIR and a guest ELF.
type e2eMode struct {
	air    string // fieldopair.Baseline or fieldopair.FieldOp
	elfEnv string // the setting naming the guest ELF
	what   string
}

// e2eModes are the modes, by FIELDOP_E2E_MODES name.
var e2eModes = map[string]e2eMode{
	"baseline": {fieldopair.Baseline, e2eELFBaselineEnv,
		"pinned AIR, guest without the field accelerator"},
	"field-op": {fieldopair.FieldOp, e2eELFFieldOpEnv,
		"AIR with the field accelerator, guest using it"},
	"field-op-nofa": {fieldopair.FieldOp, e2eELFBaselineEnv,
		"AIR with the field accelerator, guest not using it: the cost of the columns alone"},
}

// e2eDefaultBlocks are the blocks of issue #4526 but 17M, whose shard 0 is
// over the column limit.
var e2eDefaultBlocks = []string{
	"stateless_input.ssz",
	"block_amsterdam_175k.ssz",
	"block_amsterdam_786k.ssz",
	"block_amsterdam_51584_500k.ssz",
	"block_amsterdam_52861_2M.ssz",
}

// The recursion of a run.
const (
	e2eBare = "bare" // e2eBareMerger: the in-machine verifier, real recursion proofs
	e2eMock = "mock" // conglomeration.MockMerger: no recursion
)

const e2ePass = "pass"

// e2eSettings are the settings of a run.
type e2eSettings struct {
	modes          []string
	blocks         []string
	recursion      string
	pcs            bool
	shardSize      uint64
	workers        int
	mergesInFlight int
	gogen          bool
	fastPassOnly   bool
}

func e2eSettingsFromEnv(t *testing.T) e2eSettings {
	t.Helper()
	s := e2eSettings{
		modes:          []string{"baseline", "field-op"},
		blocks:         e2eDefaultBlocks,
		recursion:      cmp.Or(os.Getenv(e2eRecursionEnv), e2eBare),
		pcs:            os.Getenv(e2ePCSEnv) != "0",
		shardSize:      uint64(e2eIntEnv(t, e2eShardSizeEnv, 500_000)),
		workers:        e2eIntEnv(t, e2eWorkersEnv, 10),
		mergesInFlight: e2eIntEnv(t, e2eMergesInFlightEnv, conglomeration.DefaultMaxInFlightMerges),
		gogen:          os.Getenv(e2eGoGenEnv) != "0",
		fastPassOnly:   os.Getenv(e2eFastPassOnlyEnv) == "1",
	}
	if v := os.Getenv(e2eModesEnv); v != "" {
		s.modes = strings.Split(v, ",")
	}
	if v := os.Getenv(e2eBlocksEnv); v != "" {
		s.blocks = strings.Split(v, ",")
	}
	for _, m := range s.modes {
		_, ok := e2eModes[m]
		require.True(t, ok, "%s: unknown mode %q, want baseline, field-op or field-op-nofa", e2eModesEnv, m)
	}
	require.Contains(t, []string{e2eBare, e2eMock}, s.recursion, e2eRecursionEnv)
	if !s.pcs || s.fastPassOnly {
		// Checked shards have no proof to verify; the fast pass alone merges nothing.
		s.recursion = e2eMock
	}
	return s
}

func e2eIntEnv(t *testing.T, env string, def int) int {
	t.Helper()
	v := os.Getenv(env)
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	require.NoError(t, err, "parsing "+env)
	require.Positive(t, n, env)
	return n
}

// e2eRecord is what one run (one mode, one block) measures.
type e2eRecord struct {
	Mode      string `json:"mode"`
	AIR       string `json:"air"`
	ELF       string `json:"elf"`
	ELFSHA256 string `json:"elfSha256"`

	Block      string `json:"block"`
	InputBytes int    `json:"inputBytes"`

	ShardSize      uint64 `json:"shardSize"`
	Workers        int    `json:"workers"`
	MergesInFlight int    `json:"mergesInFlight"`
	PCS            bool   `json:"pcs"`
	Recursion      string `json:"recursion"`
	GoGen          bool   `json:"gogen"`

	// The shard system: committed columns and opened width W (felts per row:
	// a base column is 1, an extension column 6). Zero without the PCS.
	Columns int `json:"columns"`
	Width   int `json:"width"`
	// The chip with the most rows of the leaf program, against the 2^22 cap.
	LeafLimiter string `json:"leafLimiter,omitempty"`

	Result    string `json:"result"`
	NumShards uint   `json:"numShards"`

	// Setup is the one-off work, apart from the block: compiling the AIR, the
	// shard system and the recursion programs.
	Setup []e2eStep `json:"setup"`
	// Steps are the block's, one after the other: execute, fast pass, shards
	// (with the merges that overlap them) and tail (the merges after the last
	// shard, and the root).
	Steps  []e2eStep  `json:"steps"`
	Shards []e2eShard `json:"shards"`
	Merges []e2eMerge `json:"merges"`

	// TotalSec is the block's wall time, the sum of Steps.
	TotalSec      float64 `json:"totalSec"`
	PeakRSSGB     float64 `json:"peakRssGb"`
	ProcessPeakGB float64 `json:"processPeakGb"`
}

// e2eStep is the time and peak resident memory of one step.
type e2eStep struct {
	Name      string  `json:"name"`
	Sec       float64 `json:"sec"`
	PeakRSSGB float64 `json:"peakRssGb"`
	Err       string  `json:"err,omitempty"`
}

// e2eShard is the size of one shard and the time to trace and prove it.
type e2eShard struct {
	Index    uint    `json:"index"`
	TraceSec float64 `json:"traceSec"`
	// ProveSec is the proof and its native verification, or the check without
	// the PCS.
	ProveSec float64 `json:"proveSec"`
	Cells    uint64  `json:"cells"`
	Largest  string  `json:"largest"`
}

// e2eMerge is one merge of the conglomeration tree, step by step.
type e2eMerge struct {
	Kind     string `json:"kind"` // leaf, internal or root
	Children int    `json:"children"`
	// StandIns is the internal proofs verified as a leaf proof (see
	// [e2eBareMerger]).
	StandIns  int     `json:"standIns"`
	StartSec  float64 `json:"startSec"` // from the start of the block
	InputsSec float64 `json:"inputsSec"`
	ExecSec   float64 `json:"execSec"`
	TraceSec  float64 `json:"traceSec"`
	ProveSec  float64 `json:"proveSec"`
	VerifySec float64 `json:"verifySec"`
}

func (m e2eMerge) totalSec() float64 {
	return m.InputsSec + m.ExecSec + m.TraceSec + m.ProveSec + m.VerifySec
}

// TestFieldOp_EndToEnd proves real blocks end to end in each mode of
// FIELDOP_E2E_MODES, and reports the time and peak memory of each step, side
// by side:
//
//   - baseline: the pinned arithmetization, and the guest built with
//     CTT_FIELD_ACCEL=false (FIELDOP_E2E_ELF_BASELINE);
//   - field-op: the arithmetization with the field accelerator (package
//     internal/fieldopair), and the guest built with CTT_FIELD_ACCEL=true,
//     whose Constantine calls the accelerator (FIELDOP_E2E_ELF_FIELDOP);
//   - field-op-nofa (optional): the accelerator AIR with the baseline guest,
//     which splits the net effect into the cost of the columns and the gain
//     from the cycles.
//
// Build both ELFs from the same checkout, so that they differ by the
// accelerator only (not KECCAK_ACCEL=true: the pinned arithmetization fails
// "keccak accelerator unsupported for now"):
//
//	make -C riscv-guests/l2_execution compile CTT_FIELD_ACCEL=false  # then copy zig-out/bin/evm_execution_guest
//	make -C riscv-guests/l2_execution compile CTT_FIELD_ACCEL=true
//
// A run is one mode on one block, in its own process, as [Core.Prove] would
// do it: execute (gogen), the fast pass, then the shards, FIELDOP_E2E_WORKERS
// at a time, each traced, proved and verified with the PCS and given to the
// production [conglomeration.Reducer] (leaf arity 3, tree arity 6) as it is
// done, which merges with the bare recursion merger (see [e2eBareMerger]),
// FIELDOP_E2E_MERGES_IN_FLIGHT merges at a time; then the tail, the merges
// left after the last shard and the root. The setup (compiling the AIR, the
// shard system and the recursion programs) is timed apart: it is one-off.
//
// The shard system is compiled size-oblivious, as recursion needs, and drops
// risc5.ProgramVKChecker, which the in-machine verifier does not support yet
// (8 equality checks), in both modes and both recursions.
// FIELDOP_E2E_RECURSION=mock uses the mock merger instead (no recursion),
// FIELDOP_E2E_PCS=0 checks the shards instead of proving them, as dev-partial
// does (a constraint check of the accelerator on real blocks), and
// FIELDOP_E2E_FASTPASS_ONLY=1 stops after the fast pass (the shard counts, in
// minutes).
//
// The report goes to FIELDOP_E2E_DIR: report.md, e2e.jsonl, and the record and
// log of each run. Peak memory is read from /proc on Linux only (-1
// elsewhere).
//
//	REAL_GUEST_TESTS=1 FIELDOP_E2E_ELF_BASELINE=$HOME/elf/v0-nofa FIELDOP_E2E_ELF_FIELDOP=$HOME/elf/v2-fa \
//		go test ./backend -run '^TestFieldOp_EndToEnd$' -v -timeout 0
func TestFieldOp_EndToEnd(t *testing.T) {
	if os.Getenv("REAL_GUEST_TESTS") == "" {
		t.Skip("set REAL_GUEST_TESTS=1 to run the real guest tests (heavy: proves real blocks)")
	}
	if run := os.Getenv(e2eRunEnv); run != "" {
		e2eRunOne(t, run)
		return
	}
	s := e2eSettingsFromEnv(t)
	// Every ELF up front, rather than after hours of runs.
	for _, m := range s.modes {
		env := e2eModes[m].elfEnv
		path := os.Getenv(env)
		require.NotEmpty(t, path, "mode %s needs %s", m, env)
		_, err := os.Stat(path)
		require.NoError(t, err, "%s", env)
	}
	dir := e2eDir(t)
	t.Logf("writing the report to %s", dir)
	header := e2eHeader(s)
	var recs []e2eRecord
	for _, block := range s.blocks {
		for _, mode := range s.modes {
			t.Logf("=== %s, %s", block, mode)
			rec := e2eInProcess(t, dir, mode, block)
			recs = append(recs, rec)
			line, err := json.Marshal(rec)
			require.NoError(t, err)
			e2eAppendFile(t, filepath.Join(dir, "e2e.jsonl"), append(line, '\n'))
			report := []byte(renderE2EReport(header, s.modes, recs))
			require.NoError(t, os.WriteFile(filepath.Join(dir, "report.md"), report, 0o600)) //nolint:gosec // G703: test-controlled path
			t.Logf("=== %s, %s: %s, %.0f s", block, mode, rec.Result, rec.TotalSec)
		}
	}
	t.Logf("report: %s", filepath.Join(dir, "report.md"))
	for _, rec := range recs {
		if rec.Result != e2ePass {
			t.Errorf("%s on %s: %s", rec.Mode, rec.Block, rec.Result)
		}
	}
}

// e2eDir returns the report folder: FIELDOP_E2E_DIR, or a new folder in the
// home folder.
func e2eDir(t *testing.T) string {
	t.Helper()
	dir := os.Getenv(e2eDirEnv)
	if dir == "" {
		home, err := os.UserHomeDir()
		require.NoError(t, err)
		dir = filepath.Join(home, "fieldop-e2e-"+time.Now().Format("20060102-150405"))
	}
	require.NoError(t, os.MkdirAll(dir, 0o750)) //nolint:gosec // G703: test-controlled path
	return dir
}

// e2eHeader describes the machine, the commit and the settings.
func e2eHeader(s e2eSettings) string {
	commit := "unknown"
	if out, err := exec.Command("git", "describe", "--always", "--dirty", "--abbrev=12").Output(); err == nil {
		commit = strings.TrimSpace(string(out))
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s. Commit %s, %s.\n\n", e2eMachine(), commit, runtime.Version())
	proof := "shards proved and verified with the size-oblivious PCS"
	if !s.pcs {
		proof = "shards checked against every constraint without the PCS, as dev-partial does"
	}
	fmt.Fprintf(&b, "Shard size %d, %d shards in progress at once, %d merges in flight; %s; recursion %s; "+
		"execute with gogen %t.\n\n", s.shardSize, s.workers, s.mergesInFlight, proof, s.recursion, s.gogen)
	if s.fastPassOnly {
		b.WriteString("**Fast pass only**: each run stops after the fast pass, for the shard counts.\n\n")
	}
	for _, m := range s.modes {
		fmt.Fprintf(&b, "- **%s**: %s (`%s`).\n", m, e2eModes[m].what, os.Getenv(e2eModes[m].elfEnv))
	}
	b.WriteString("\nNot sound, for cost only: the shard system drops `risc5.ProgramVKChecker`")
	if s.recursion == e2eBare {
		b.WriteString("; the merges are bare recursion programs (the in-machine verifiers of their children, " +
			"without the node logic); an internal proof is verified as a leaf proof, a cost-equivalent stand-in; " +
			"the root is one more internal merge")
	}
	b.WriteString(".\n")
	return b.String()
}

// e2eInProcess runs one mode on one block in a new process of this test
// binary, and returns its record with the peak memory of the whole process.
func e2eInProcess(t *testing.T, dir, mode, block string) e2eRecord {
	t.Helper()
	name := mode + "-" + filepath.Base(block)
	recordPath := filepath.Join(dir, name+".json")
	logFile, err := os.Create(filepath.Join(dir, name+".log")) //nolint:gosec // G304: test-controlled path
	require.NoError(t, err)
	defer func() { require.NoError(t, logFile.Close()) }()

	//nolint:gosec // G204: this test binary
	cmd := exec.Command(os.Args[0], "-test.run=^TestFieldOp_EndToEnd$", "-test.v", "-test.timeout=0")
	cmd.Env = append(os.Environ(), e2eRunEnv+"="+mode+"/"+block, e2eRecordEnv+"="+recordPath)
	cmd.Stdout = io.MultiWriter(os.Stdout, logFile)
	cmd.Stderr = cmd.Stdout
	runErr := cmd.Run()

	rec := e2eRecord{Mode: mode, Block: block}
	if data, err := os.ReadFile(recordPath); err == nil { //nolint:gosec // G304: test-controlled path
		require.NoError(t, json.Unmarshal(data, &rec))
	}
	rec.ProcessPeakGB = e2eMaxRSSGB(cmd.ProcessState)
	if rec.Result == "" {
		rec.Result = e2eChildFailure(runErr)
	}
	return rec
}

// e2eChildFailure says how a run process that wrote no result ended.
func e2eChildFailure(err error) string {
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		return "did not finish, see the log"
	}
	if e2eKilled(exitErr) {
		return "killed by SIGKILL, most likely out of memory"
	}
	return fmt.Sprintf("failed (%v), see the log", err)
}

// e2eRunOne runs one mode on one block in this process, and writes its
// record to FIELDOP_E2E_RECORD after each step, so that a killed process
// leaves what it did.
func e2eRunOne(t *testing.T, run string) {
	t.Helper()
	modeName, block, ok := strings.Cut(run, "/")
	require.True(t, ok, "%s=%q, want <mode>/<block>", e2eRunEnv, run)
	s := e2eSettingsFromEnv(t)
	mode, ok := e2eModes[modeName]
	require.True(t, ok, "unknown mode %q", modeName)
	rec := e2eRecord{
		Mode: modeName, AIR: mode.air, ELF: os.Getenv(mode.elfEnv), Block: block,
		ShardSize: s.shardSize, Workers: s.workers, MergesInFlight: s.mergesInFlight,
		PCS: s.pcs, Recursion: s.recursion, GoGen: s.gogen, Result: "did not finish",
	}
	save := func() {
		rec.TotalSec = 0
		rec.PeakRSSGB = 0
		for _, st := range rec.Steps {
			rec.TotalSec += st.Sec
			rec.PeakRSSGB = max(rec.PeakRSSGB, st.PeakRSSGB)
		}
		for _, st := range rec.Setup {
			rec.PeakRSSGB = max(rec.PeakRSSGB, st.PeakRSSGB)
		}
		line, err := json.Marshal(rec)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(os.Getenv(e2eRecordEnv), line, 0o600)) //nolint:gosec // G703: test-controlled path
	}
	save()
	rec.Result = e2eRunBlock(t, s, mode, &rec, save)
	save()
	logE2E(t, rec)
}

// e2eRunBlock sets the run up and proves the block, recording each step in
// rec and calling save after each. It returns "pass" or what failed.
func e2eRunBlock(t *testing.T, s e2eSettings, mode e2eMode, rec *e2eRecord, save func()) string {
	t.Helper()
	elf, err := os.ReadFile(rec.ELF)
	require.NoError(t, err, "reading the guest ELF")
	sum := sha256.Sum256(elf)
	rec.ELFSHA256 = hex.EncodeToString(sum[:])
	guestsDir := t.TempDir()
	id := writeGuest(t, guestsDir, elf)
	extended, err := os.ReadFile(blockPath(rec.Block))
	require.NoError(t, err, "reading the block file")
	rec.InputBytes = len(extended)

	// The setup, one-off.
	var binf *embedded.BinaryFile
	if err := e2eRun(&rec.Setup, "compile the AIR", func() error {
		opts, err := fieldopair.CompileOptions(mode.air)
		if err != nil {
			return err
		}
		binf, err = embedded.CompiledBinaryFile(opts...)
		return err
	}); err != nil {
		return err.Error()
	}
	var (
		sys    *wiop.System
		driver *zkcdriver.ZkCDriver
	)
	if err := e2eRun(&rec.Setup, "compile the shard system", func() error {
		var err error
		sys, driver, err = e2eShardSystem(binf, s)
		return err
	}); err != nil {
		return err.Error()
	}
	if s.pcs {
		rec.Columns, rec.Width = e2eShardWidth(sys)
	}
	save()

	var (
		merger conglomeration.Merger
		root   conglomeration.Finalizer
		bare   *e2eBareMerger
	)
	switch s.recursion {
	case e2eBare:
		bare, err = newE2EBareMerger(sys, func(name string, f func() error) error { return e2eRun(&rec.Setup, name, f) })
		save()
		if err != nil {
			return err.Error()
		}
		rec.LeafLimiter = bare.leafLimiter
		merger, root = bare, bare
	default:
		mock := conglomeration.NewMockMerger(sys)
		merger, root = mock, mock
	}
	proverMode := ProverModeFull
	if !s.pcs {
		proverMode = ProverModeDevPartial
	}
	c := &Core{
		cfg: Config{
			Mode: proverMode, GuestsDir: guestsDir, ShardSize: s.shardSize, ShardWorkers: s.workers, GoGen: s.gogen,
		},
		mode: proverMode, sys: sys, driver: driver, guests: guests.Store{Dir: guestsDir},
		merger: merger, root: root,
	}
	g, err := c.loadGuest(id)
	require.NoError(t, err)
	inputs, err := c.encodeGuestInputs(Job{Payload: extended}, g)
	require.NoError(t, err)

	// The block.
	if bare != nil {
		bare.start = time.Now()
	}
	var out []byte
	err = e2eRun(&rec.Steps, "execute", func() error {
		var err error
		out, _, err = executeGuestPublicInputs(c.driver.BinaryFile, inputs, ProofTypeL2Execution, s.gogen)
		return err
	})
	save()
	if err != nil {
		return "execute: " + err.Error()
	}

	var lazyTrace zkcdriver.LazyTrace
	err = e2eRun(&rec.Steps, "fast pass", func() error {
		var err error
		lazyTrace, err = c.driver.TryTraceZkcInputs(&zkcdriver.PreReadInputs{Inputs: inputs})
		return err
	})
	if err == nil {
		rec.NumShards = lazyTrace.Len()
	}
	save()
	if err != nil {
		return "fast pass: " + err.Error()
	}
	t.Logf("%d shards of %d instructions", rec.NumShards, s.shardSize)
	if s.fastPassOnly {
		return e2ePass
	}

	reducer := conglomeration.NewReducer(c.merger, s.mergesInFlight)
	err = e2eRun(&rec.Steps, "shards", func() error { return e2eShards(t, c, lazyTrace, s.workers, reducer, rec) })
	slices.SortFunc(rec.Shards, func(a, b e2eShard) int { return cmp.Compare(a.Index, b.Index) })
	if bare != nil {
		rec.Merges = bare.records()
	}
	save()
	if err != nil {
		return err.Error()
	}

	var rootNode conglomeration.Node
	err = e2eRun(&rec.Steps, "tail", func() error {
		var err error
		rootNode, err = reducer.Close(func(children []conglomeration.Node) (conglomeration.Node, error) {
			return c.root.Finalize(children, rec.NumShards)
		})
		return err
	})
	if bare != nil {
		rec.Merges = bare.records()
	}
	save()
	if err != nil {
		return "tail: " + err.Error()
	}
	// The bare programs publish no public inputs; the mock merger's root has
	// the shards', which bind the guest output.
	if bare == nil {
		if _, err := c.devmodePublicInputs(rootNode.Pub, out[:guestOutputHashSize]); err != nil {
			return "public inputs: " + err.Error()
		}
	}
	return e2ePass
}

// e2eShardSystem compiles the R5 shard system of binf as full does, but
// size-oblivious (with the PCS) and without risc5.ProgramVKChecker, or without
// the PCS as dev-partial does.
func e2eShardSystem(binf *embedded.BinaryFile, s e2eSettings) (*wiop.System, *zkcdriver.ZkCDriver, error) {
	bin, err := binf.MarshalBinary()
	if err != nil {
		return nil, nil, err
	}
	sys := wiop.NewSystemf(wiopSystemName)
	sys.NewRound()
	driver := zkcdriver.NewZkCDriver(sys, zkcdriver.Settings{TraceRound: 1, ShardSize: s.shardSize}, bytes.NewReader(bin))
	risc5.RegisterPublicInputs(sys)
	opts := []compilers.Option{compilers.ConfigureMessageBus(messagebus.WithoutSharedRandomness())}
	if s.pcs {
		opts = append(opts, compilers.ConfigurePCS(pcs.WithSizeOblivious()))
	} else {
		opts = append(opts, compilers.WithoutPCS())
	}
	if err := compilers.CompileFull(sys, opts...); err != nil {
		return nil, nil, fmt.Errorf("compiling the shard system: %w", err)
	}
	risc5.CheckPublicInputs(sys)
	for _, r := range sys.Rounds {
		r.VerifierActions = slices.DeleteFunc(r.VerifierActions, func(a wiop.VerifierAction) bool {
			_, ok := a.(*risc5.ProgramVKChecker)
			return ok
		})
	}
	return sys, driver, nil
}

// e2eShardWidth returns the committed columns of sys and its opened width.
func e2eShardWidth(sys *wiop.System) (columns, width int) {
	for _, b := range pcs.CommittedBatches(sys) {
		for _, col := range b.Round.Columns {
			columns++
			width++
			if col.IsExtension {
				width += 5
			}
		}
	}
	return columns, width
}

// e2eShards traces and proves every shard, workers at a time, and gives each
// to reducer when it is done, as [Core.proveShards] does.
func e2eShards(
	t *testing.T, c *Core, lazyTrace zkcdriver.LazyTrace, workers int, reducer *conglomeration.Reducer, rec *e2eRecord,
) error {
	t.Helper()
	var mu sync.Mutex
	shards, ctx := errgroup.WithContext(context.Background())
	shards.SetLimit(max(workers, 1))
	for i := range rec.NumShards {
		shards.Go(func() error {
			if err := ctx.Err(); err != nil {
				return err
			}
			stats := e2eShard{Index: i}
			start := time.Now()
			shard, err := traceShard(lazyTrace, i)
			stats.TraceSec = time.Since(start).Seconds()
			if err != nil {
				return err
			}
			// Assigning a module over the limit would panic in this goroutine.
			if err := c.driver.CheckShardFits(shard, wiop.ColumnSizeMaxSupported); err != nil {
				return fmt.Errorf("shard %d does not fit in a column: %w", i, err)
			}
			stats.Cells, stats.Largest = e2eShardSize(c, shard)
			start = time.Now()
			proof, pub, err := c.proveShard(shard)
			stats.ProveSec = time.Since(start).Seconds()
			mu.Lock()
			rec.Shards = append(rec.Shards, stats)
			done := len(rec.Shards)
			mu.Unlock()
			if err != nil {
				return fmt.Errorf("shard %d: %w", i, err)
			}
			t.Logf("shard %d: trace %.1f s, prove %.1f s, largest %s: %d of %d",
				i, stats.TraceSec, stats.ProveSec, stats.Largest, done, rec.NumShards)
			if err := reducer.Add(conglomeration.Node{Coverage: []uint{i}, Proof: proof, Pub: pub}); err != nil {
				return fmt.Errorf("merging after shard %d: %w", i, err)
			}
			return nil
		})
	}
	return shards.Wait()
}

// e2eShardSize returns the cells of the shard's modules and its module with
// the most rows. Static modules are not assigned per shard, so they are left
// out.
func e2eShardSize(c *Core, shard zkcdriver.Shard) (cells uint64, largest string) {
	schema := c.driver.BinaryFile.AirConstraints()
	var top uint
	for k := range shard.Width() {
		if schema.Module(k).IsStatic() {
			continue
		}
		m := shard.Module(k)
		cells += uint64(m.Height()) * uint64(m.Width())
		if m.Height() > top {
			top = m.Height()
			largest = fmt.Sprintf("%s %d rows", m.Name(), m.Height())
		}
	}
	return cells, largest
}

// e2eRun runs one step, from a collected heap so that the peak memory is the
// step's own, and appends its record to steps.
func e2eRun(steps *[]e2eStep, name string, step func() error) error {
	runtime.GC()
	debug.FreeOSMemory()
	e2eResetPeakRSS()
	start := time.Now()
	err := step()
	s := e2eStep{Name: name, Sec: time.Since(start).Seconds(), PeakRSSGB: e2ePeakRSSGB()}
	if err != nil {
		s.Err = err.Error()
	}
	*steps = append(*steps, s)
	return err
}

// e2eBareMerger is the [conglomeration.Merger] and [conglomeration.Finalizer]
// of bare recursion programs, Track A of the benchmark plan: each is a
// recursion.Machine holding the in-machine verifiers of its children
// (recursion.NewVerifier, the real verifier), compiled size-oblivious as the
// node programs are, without the node logic (public-input folding, key box,
// root checks: a few hundred rows next to the verifiers' millions). The leaf
// program verifies [conglomeration.RecursionLeafArity] shard proofs, the
// internal program [conglomeration.RecursionTreeArity] proofs of the leaf
// program. An unused slot verifies a copy of the first child, as in the node
// programs. Every merge is a real recursion proof, verified natively.
//
// It is NOT SOUND, for cost only, and stays in this test file:
//   - the verifier takes its child's key and heights as constants (#4646, which
//     makes them cells, did not land), so the internal program verifies proofs
//     of the leaf program only. In a merge of merged nodes, each leaf proof is
//     verified as is and each internal proof is replaced by the block's first
//     leaf proof: a cost-equivalent stand-in, as a program costs the same
//     whatever valid proof fills a slot (the leaf and internal programs have
//     the same chips and columns, and the opening is size-oblivious);
//   - the root is one more internal merge, compiled size-oblivious, not with a
//     target verifier's options, and without the root checks;
//   - the bare programs publish no public inputs, so nothing is folded.
type e2eBareMerger struct {
	leaf, internal *e2eBareProgram
	leafLimiter    string
	// start is the start of the block, for the merge timeline.
	start time.Time

	mu sync.Mutex
	// leafNode tells, by the first shard of its coverage (live nodes have
	// disjoint coverages), whether a merged node is a proof of the leaf
	// program.
	leafNode map[uint]bool
	standIn  *conglomeration.Node
	merges   []e2eMerge
}

// e2eBareProgram is a compiled bare recursion program: k verifiers of one
// system.
type e2eBareProgram struct {
	prog *recursion.Program
	vs   []*recursion.Verifier
}

// newE2EBareMerger builds the leaf program over the shard system and the
// internal program over the leaf program, each as a setup step.
func newE2EBareMerger(shardSys *wiop.System, step func(string, func() error) error) (*e2eBareMerger, error) {
	m := &e2eBareMerger{leafNode: map[uint]bool{}}
	err := step("compile the leaf program", func() error {
		var (
			err  error
			rows map[string]int
		)
		m.leaf, rows, err = newE2EBareProgram(shardSys, conglomeration.RecursionLeafArity)
		var top string
		for name, r := range rows {
			if r > rows[top] {
				top = name
			}
		}
		m.leafLimiter = fmt.Sprintf("%s %d of %d rows", top, rows[top], wiop.ColumnSizeMaxSupported)
		return err
	})
	if err != nil {
		return nil, err
	}
	err = step("compile the internal program", func() error {
		var err error
		m.internal, _, err = newE2EBareProgram(m.leaf.prog.Sys, conglomeration.RecursionTreeArity)
		return err
	})
	return m, err
}

// newE2EBareProgram compiles a program of k verifiers of child, and returns
// the rows of its chips before padding.
func newE2EBareProgram(child *wiop.System, k int) (*e2eBareProgram, map[string]int, error) {
	m := &recursion.Machine{}
	b := &e2eBareProgram{}
	for range k {
		v, err := recursion.NewVerifier(m, child)
		if err != nil {
			return nil, nil, err
		}
		b.vs = append(b.vs, v)
	}
	rows := m.ChipRows()
	p, err := m.Compile(compilers.ConfigurePCS(pcs.WithSizeOblivious()))
	if err != nil {
		return nil, rows, err
	}
	b.prog = p
	return b, rows, nil
}

// prove proves the program over children, one per slot, the first child in the
// slots left, and verifies the proof. It returns the time of each step.
func (b *e2eBareProgram) prove(children []conglomeration.Node) (wiop.Proof, wiop.PublicInput, e2eMerge, error) {
	rec := e2eMerge{Children: len(children)}
	if len(children) < 1 || len(children) > len(b.vs) {
		return wiop.Proof{}, nil, rec, fmt.Errorf("%d children, want 1 to %d", len(children), len(b.vs))
	}
	lap := func(d *float64, start *time.Time) {
		*d = time.Since(*start).Seconds()
		*start = time.Now()
	}
	start := time.Now()
	var in []recursion.Cell
	for i, v := range b.vs {
		child := children[0]
		if i < len(children) {
			child = children[i]
		}
		cells, err := v.Inputs(child.Proof, child.Pub)
		if err != nil {
			return wiop.Proof{}, nil, rec, fmt.Errorf("slot %d: %w", i, err)
		}
		in = append(in, cells...)
	}
	lap(&rec.InputsSec, &start)
	run, err := b.prog.Exec(in)
	lap(&rec.ExecSec, &start)
	if err != nil {
		return wiop.Proof{}, nil, rec, err
	}
	err = b.prog.Trace(run)
	lap(&rec.TraceSec, &start)
	if err != nil {
		return wiop.Proof{}, nil, rec, err
	}
	proof, pub := b.prog.Prove(run)
	lap(&rec.ProveSec, &start)
	err = b.prog.Verify(proof, pub)
	lap(&rec.VerifySec, &start)
	if err != nil {
		return wiop.Proof{}, nil, rec, fmt.Errorf("verifying the recursion proof: %w", err)
	}
	return proof, pub, rec, nil
}

// Merge implements [conglomeration.Merger].
func (m *e2eBareMerger) Merge(children []conglomeration.Node) (conglomeration.Node, error) {
	coverage, err := e2eCoverage(children)
	if err != nil {
		return conglomeration.Node{}, err
	}
	if children[0].Kind == conglomeration.Merged {
		return m.mergeMerged("internal", children, coverage)
	}
	begin := time.Since(m.start).Seconds()
	proof, pub, rec, err := m.leaf.prove(children)
	if err != nil {
		return conglomeration.Node{}, fmt.Errorf("leaf merge of %v: %w", coverage, err)
	}
	rec.Kind, rec.StartSec = "leaf", begin
	node := conglomeration.Node{Kind: conglomeration.Merged, Coverage: coverage, Proof: proof, Pub: pub}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.leafNode[coverage[0]] = true
	if m.standIn == nil {
		standIn := node
		m.standIn = &standIn
	}
	m.merges = append(m.merges, rec)
	return node, nil
}

// Finalize implements [conglomeration.Finalizer]: one more internal merge,
// over children that cover every shard.
func (m *e2eBareMerger) Finalize(children []conglomeration.Node, numShards uint) (conglomeration.Node, error) {
	coverage, err := e2eCoverage(children)
	if err != nil {
		return conglomeration.Node{}, err
	}
	if children[0].Kind != conglomeration.Merged {
		return conglomeration.Node{}, errors.New("finalizing shard proofs, want merged nodes")
	}
	if uint(len(coverage)) != numShards || coverage[len(coverage)-1] != numShards-1 {
		return conglomeration.Node{}, fmt.Errorf("the root covers %d of %d shards", len(coverage), numShards)
	}
	return m.mergeMerged("root", children, coverage)
}

// mergeMerged proves the internal program over merged nodes, an internal
// proof replaced by the stand-in.
func (m *e2eBareMerger) mergeMerged(kind string, children []conglomeration.Node, coverage []uint) (conglomeration.Node, error) {
	slots := make([]conglomeration.Node, len(children))
	standIns := 0
	m.mu.Lock()
	for i, child := range children {
		switch {
		case m.leafNode[child.Coverage[0]]:
			slots[i] = child
		case m.standIn != nil:
			slots[i] = *m.standIn
			standIns++
		default:
			m.mu.Unlock()
			return conglomeration.Node{}, fmt.Errorf("%s merge of %v: no leaf proof to stand in", kind, coverage)
		}
	}
	m.mu.Unlock()
	begin := time.Since(m.start).Seconds()
	proof, pub, rec, err := m.internal.prove(slots)
	if err != nil {
		return conglomeration.Node{}, fmt.Errorf("%s merge of %v: %w", kind, coverage, err)
	}
	rec.Kind, rec.StandIns, rec.StartSec = kind, standIns, begin
	m.mu.Lock()
	defer m.mu.Unlock()
	m.leafNode[coverage[0]] = false
	m.merges = append(m.merges, rec)
	return conglomeration.Node{Kind: conglomeration.Merged, Coverage: coverage, Proof: proof, Pub: pub}, nil
}

// records returns the merges so far, in start order.
func (m *e2eBareMerger) records() []e2eMerge {
	m.mu.Lock()
	defer m.mu.Unlock()
	res := slices.Clone(m.merges)
	slices.SortFunc(res, func(a, b e2eMerge) int { return cmp.Compare(a.StartSec, b.StartSec) })
	return res
}

// e2eCoverage checks that children are of one kind and returns the sorted
// union of their coverages, failing on a shard covered twice.
func e2eCoverage(children []conglomeration.Node) ([]uint, error) {
	if len(children) == 0 {
		return nil, errors.New("no children")
	}
	var coverage []uint
	for _, child := range children {
		if child.Kind != children[0].Kind {
			return nil, errors.New("children of different kinds")
		}
		coverage = append(coverage, child.Coverage...)
	}
	slices.Sort(coverage)
	for i := 1; i < len(coverage); i++ {
		if coverage[i] == coverage[i-1] {
			return nil, fmt.Errorf("shard %d is covered twice", coverage[i])
		}
	}
	return coverage, nil
}

// e2eAppendFile appends data to the file at path.
func e2eAppendFile(t *testing.T, path string, data []byte) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600) //nolint:gosec // G304: test-controlled path
	require.NoError(t, err)
	_, err = f.Write(data)
	require.NoError(t, err)
	require.NoError(t, f.Close())
}

// e2eSummary is the figures of a record the report compares.
type e2eSummary struct {
	shards, columns, width                       float64
	execute, fastPass, shardsWall, tail, total   float64
	traceMean, proveMean, shardWork              float64
	leaves, internals, leafMean, internalMean    float64
	mergeWork, work, peak, setup, firstShardDone float64
}

func summarize(r e2eRecord) e2eSummary {
	s := e2eSummary{shards: float64(r.NumShards), columns: float64(r.Columns), width: float64(r.Width),
		total: r.TotalSec, peak: max(r.PeakRSSGB, r.ProcessPeakGB)}
	for _, st := range r.Steps {
		switch st.Name {
		case "execute":
			s.execute = st.Sec
		case "fast pass":
			s.fastPass = st.Sec
		case "shards":
			s.shardsWall = st.Sec
		case "tail":
			s.tail = st.Sec
		}
	}
	for _, st := range r.Setup {
		s.setup += st.Sec
	}
	var trace, prove float64
	for _, sh := range r.Shards {
		trace += sh.TraceSec
		prove += sh.ProveSec
	}
	if n := float64(len(r.Shards)); n > 0 {
		s.traceMean, s.proveMean = trace/n, prove/n
	}
	s.shardWork = trace + prove
	var leaf, internal float64
	for _, m := range r.Merges {
		if m.Kind == "leaf" {
			s.leaves++
			leaf += m.totalSec()
		} else {
			s.internals++
			internal += m.totalSec()
		}
	}
	if s.leaves > 0 {
		s.leafMean = leaf / s.leaves
	}
	if s.internals > 0 {
		s.internalMean = internal / s.internals
	}
	s.mergeWork = leaf + internal
	s.work = s.execute + s.fastPass + s.shardWork + s.mergeWork
	return s
}

// renderE2EReport renders the records as a Markdown report: a summary row per
// block and mode, then a table per block comparing the modes, with the change
// from the first mode.
func renderE2EReport(header string, modes []string, recs []e2eRecord) string {
	var b strings.Builder
	b.WriteString("# Field accelerator end to end\n\n" + header + "\n")
	b.WriteString("Total is the block's wall time: execute, fast pass, shards (with the merges that overlap them) " +
		"and tail (the merges after the last shard, and the root). Work is the same steps back to back: execute, " +
		"fast pass, and every shard and merge, as if run one at a time (each still uses every core). " +
		"The setup (compiling the AIR, the shard system and the recursion programs) is one-off and left out.\n\n")

	var blocks []string
	byBlock := map[string]map[string]e2eRecord{}
	for _, r := range recs {
		if byBlock[r.Block] == nil {
			blocks = append(blocks, r.Block)
			byBlock[r.Block] = map[string]e2eRecord{}
		}
		byBlock[r.Block][r.Mode] = r
	}

	b.WriteString("## Summary\n\n")
	b.WriteString("| Block | Mode | Result | Shards | Leaf + internal merges | Total | Work | Peak memory |\n")
	b.WriteString("|---|---|---|---|---|---|---|---|\n")
	for _, block := range blocks {
		var base *e2eSummary
		for _, mode := range modes {
			r, ok := byBlock[block][mode]
			if !ok {
				continue
			}
			s := summarize(r)
			if base == nil {
				base = &s
			}
			fmt.Fprintf(&b, "| %s | %s | %s | %s | %.0f + %.0f | %s | %s | %s |\n",
				block, mode, e2eCell(r.Result), e2eDelta(s.shards, base.shards, "%.0f"), s.leaves, s.internals,
				e2eDelta(s.total, base.total, "%.1f s"), e2eDelta(s.work, base.work, "%.1f s"), e2ePeak(s.peak))
		}
	}

	rows := []struct {
		label  string
		value  func(e2eSummary) float64
		format string
	}{
		{"Shards", func(s e2eSummary) float64 { return s.shards }, "%.0f"},
		{"Committed columns of the shard system", func(s e2eSummary) float64 { return s.columns }, "%.0f"},
		{"Opened width W", func(s e2eSummary) float64 { return s.width }, "%.0f"},
		{"Execute", func(s e2eSummary) float64 { return s.execute }, "%.1f s"},
		{"Fast pass", func(s e2eSummary) float64 { return s.fastPass }, "%.1f s"},
		{"Trace per shard (mean)", func(s e2eSummary) float64 { return s.traceMean }, "%.2f s"},
		{"Prove + verify per shard (mean)", func(s e2eSummary) float64 { return s.proveMean }, "%.2f s"},
		{"Shard work (Σ trace + prove)", func(s e2eSummary) float64 { return s.shardWork }, "%.1f s"},
		{"Leaf merges", func(s e2eSummary) float64 { return s.leaves }, "%.0f"},
		{"Leaf merge (mean)", func(s e2eSummary) float64 { return s.leafMean }, "%.2f s"},
		{"Internal merges, root included", func(s e2eSummary) float64 { return s.internals }, "%.0f"},
		{"Internal merge (mean)", func(s e2eSummary) float64 { return s.internalMean }, "%.2f s"},
		{"Merge work (Σ merges)", func(s e2eSummary) float64 { return s.mergeWork }, "%.1f s"},
		{"Shards step (wall, merges overlapping)", func(s e2eSummary) float64 { return s.shardsWall }, "%.1f s"},
		{"Tail (after the last shard)", func(s e2eSummary) float64 { return s.tail }, "%.1f s"},
		{"**Total (wall)**", func(s e2eSummary) float64 { return s.total }, "%.1f s"},
		{"**Work**", func(s e2eSummary) float64 { return s.work }, "%.1f s"},
		{e2ePeakRow, func(s e2eSummary) float64 { return s.peak }, "%.1f"},
		{"Setup, one-off", func(s e2eSummary) float64 { return s.setup }, "%.1f s"},
	}
	for _, block := range blocks {
		var present []string
		for _, mode := range modes {
			if _, ok := byBlock[block][mode]; ok {
				present = append(present, mode)
			}
		}
		fmt.Fprintf(&b, "\n## %s\n\n| | %s |\n|---|%s\n", block, strings.Join(present, " | "),
			strings.Repeat("---|", len(present)))
		sums := make([]e2eSummary, len(present))
		for i, mode := range present {
			sums[i] = summarize(byBlock[block][mode])
		}
		for _, row := range rows {
			cells := make([]string, len(present))
			for i := range present {
				switch {
				case row.label == e2ePeakRow:
					cells[i] = e2ePeak(sums[i].peak)
				case i == 0:
					cells[i] = fmt.Sprintf(row.format, row.value(sums[0]))
				default:
					cells[i] = e2eDelta(row.value(sums[i]), row.value(sums[0]), row.format)
				}
			}
			fmt.Fprintf(&b, "| %s | %s |\n", row.label, strings.Join(cells, " | "))
		}
		for _, mode := range present {
			if l := byBlock[block][mode].LeafLimiter; l != "" {
				fmt.Fprintf(&b, "\nLeaf program of %s: %s.", mode, l)
			}
		}
		b.WriteString("\n")
	}
	return b.String()
}

// e2eDelta formats v, with its change from base unless they are equal or base
// is zero.
func e2eDelta(v, base float64, format string) string {
	s := fmt.Sprintf(format, v)
	if base == 0 || v == base {
		return s
	}
	return fmt.Sprintf("%s (%+.0f%%)", s, 100*(v-base)/base)
}

// e2ePeakRow is the label of the peak memory row of the block tables.
const e2ePeakRow = "Peak memory"

// e2ePeak formats a peak memory, "-" when it was not read (off Linux).
func e2ePeak(gib float64) string {
	if gib <= 0 {
		return "-"
	}
	return fmt.Sprintf("%.1f GiB", gib)
}

// e2eCell makes s fit in one cell of a Markdown table.
func e2eCell(s string) string {
	if len(s) > 120 {
		s = s[:120] + "…"
	}
	return strings.NewReplacer("|", "/", "\n", " ").Replace(s)
}

// logE2E logs the record of a run in a readable form.
func logE2E(t *testing.T, r e2eRecord) {
	t.Helper()
	t.Logf("%s on %s: %d shards, result %q, %.0f s, peak %.1f GiB", r.Mode, r.Block, r.NumShards, r.Result,
		r.TotalSec, r.PeakRSSGB)
	for _, s := range slices.Concat(r.Setup, r.Steps) {
		t.Logf("  %-28s %8.1f s %6.1f GiB %s", s.Name, s.Sec, s.PeakRSSGB, s.Err)
	}
	for _, m := range r.Merges {
		t.Logf("  %-8s %d children (%d stand-ins) at %7.1f s: inputs %.2f, exec %.2f, trace %.2f, prove %.2f, verify %.2f",
			m.Kind, m.Children, m.StandIns, m.StartSec, m.InputsSec, m.ExecSec, m.TraceSec, m.ProveSec, m.VerifySec)
	}
}
