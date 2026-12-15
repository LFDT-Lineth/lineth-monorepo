package backend

// The end-to-end cost of the field accelerator on real blocks: execute, fast
// pass, shard tracing and proving, recursion and conglomeration up to the root,
// for the pinned arithmetization with a guest that does not use the
// accelerator against the arithmetization with the accelerator
// (arithmetization PR #4495) and a guest that uses it. Modelled on
// TestDevPartial_Benchmark of prover-ray/dev-partial-bench-2 (issue #4526),
// with the PCS on and the production node programs of the conglomeration tree
// (recursionguests/node) verifying with the in-machine verifier (#4690).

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
	"maps"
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
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/crypto/koalabear/fri"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/internal/fieldopair"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/recursion/verifier"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/recursionguests/node"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers/messagebus"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers/pcs"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/zkcdriver"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/zkcdriver/risc5"
	"github.com/LFDT-Lineth/zkc/pkg/ir"
	"github.com/LFDT-Lineth/zkc/pkg/util"
	"github.com/LFDT-Lineth/zkc/pkg/zkc/vm"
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
	e2eRecursionEnv      = "FIELDOP_E2E_RECURSION"        // node (default) or mock
	e2eRootEnv           = "FIELDOP_E2E_ROOT"             // the root's target verifier, [e2eRootTargets] (default zig)
	e2ePCSEnv            = "FIELDOP_E2E_PCS"              // 0 checks the shards instead of proving them (then mock)
	e2eShardSizeEnv      = "FIELDOP_E2E_SHARD_SIZE"       // instructions per shard (default 500000)
	e2eWorkersEnv        = "FIELDOP_E2E_WORKERS"          // shards in progress at once (default 10)
	e2eMergesInFlightEnv = "FIELDOP_E2E_MERGES_IN_FLIGHT" // concurrent merges (default 1, as in production)
	e2eGoGenEnv          = "FIELDOP_E2E_GOGEN"            // 0 runs execute and the fast pass on the interpreter (default gogen)
	e2eSetupOnlyEnv      = "FIELDOP_E2E_SETUP_ONLY"       // 1 stops after the setup, on the first block: the programs' sizes, cheap
	e2eFastPassOnlyEnv   = "FIELDOP_E2E_FASTPASS_ONLY"    // 1 stops after the fast pass: the shard counts, cheap
	e2eTraceOnlyEnv      = "FIELDOP_E2E_TRACE_ONLY"       // 1 traces the shards (FIELDOP_E2E_SHARDS), without proof: trace times, field ops, profile
	e2eUnpaddedEnv       = "FIELDOP_E2E_UNPADDED"         // 1 traces without zkc's padding (trace only): the modules' logical rows
	e2eDirEnv            = "FIELDOP_E2E_DIR"              // report folder (default prover-ray/fieldop-e2e/<time>)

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
	e2eNode = "node" // e2eNodeMerger: the node programs and the in-machine verifier, real recursion proofs
	e2eMock = "mock" // conglomeration.MockMerger: no recursion
)

// e2eRootTargets are the compiler options of the root program, by the target
// verifier of its proof (FIELDOP_E2E_ROOT), as in
// recursionguests/node/root_options_test.go with the production number of
// FRI queries: column elision and a Merkle cap for the Zig verifier (the
// rollup guest verifying an l2-execution proof), the BNPacked Merkle hash for
// a gnark BN254 verifier.
var e2eRootTargets = map[string][]compilers.Option{
	"zig":   {compilers.ConfigurePCS(pcs.WithColumnElision(), pcs.WithOptimalMerkleCap())},
	"gnark": {compilers.ConfigurePCS(pcs.WithMerkleHash(fri.MerkleHashBNPacked))},
}

const e2ePass = "pass"

// e2eSettings are the settings of a run.
type e2eSettings struct {
	modes          []string
	blocks         []string
	recursion      string
	root           string
	pcs            bool
	shardSize      uint64
	workers        int
	mergesInFlight int
	gogen          bool
	setupOnly      bool
	fastPassOnly   bool
	traceOnly      bool
	shards         string // FIELDOP_E2E_SHARDS, for a trace-only run
	unpadded       bool   // FIELDOP_E2E_UNPADDED, for a trace-only run
}

func e2eSettingsFromEnv(t *testing.T) e2eSettings {
	t.Helper()
	s := e2eSettings{
		modes:          []string{"baseline", "field-op"},
		blocks:         e2eDefaultBlocks,
		recursion:      cmp.Or(os.Getenv(e2eRecursionEnv), e2eNode),
		root:           cmp.Or(os.Getenv(e2eRootEnv), "zig"),
		pcs:            os.Getenv(e2ePCSEnv) != "0",
		shardSize:      uint64(e2eIntEnv(t, e2eShardSizeEnv, 500_000)),
		workers:        e2eIntEnv(t, e2eWorkersEnv, 10),
		mergesInFlight: e2eIntEnv(t, e2eMergesInFlightEnv, conglomeration.DefaultMaxInFlightMerges),
		gogen:          os.Getenv(e2eGoGenEnv) != "0",
		setupOnly:      os.Getenv(e2eSetupOnlyEnv) == "1",
		fastPassOnly:   os.Getenv(e2eFastPassOnlyEnv) == "1",
		traceOnly:      os.Getenv(e2eTraceOnlyEnv) == "1",
		shards:         os.Getenv(e2eShardsEnv),
		unpadded:       os.Getenv(e2eUnpaddedEnv) == "1",
	}
	if v := os.Getenv(e2eModesEnv); v != "" {
		s.modes = strings.Split(v, ",")
	}
	if v := os.Getenv(e2eBlocksEnv); v != "" {
		s.blocks = strings.Split(v, ",")
	}
	if s.setupOnly {
		// The setup does not depend on the block.
		s.blocks = s.blocks[:1]
	}
	for _, m := range s.modes {
		_, ok := e2eModes[m]
		require.True(t, ok, "%s: unknown mode %q, want baseline, field-op or field-op-nofa", e2eModesEnv, m)
	}
	require.Contains(t, []string{e2eNode, e2eMock}, s.recursion, e2eRecursionEnv)
	require.Contains(t, slices.Sorted(maps.Keys(e2eRootTargets)), s.root, e2eRootEnv)
	require.True(t, s.shards == "" || s.traceOnly, "%s needs %s=1: the root covers every shard", e2eShardsEnv,
		e2eTraceOnlyEnv)
	require.True(t, !s.unpadded || s.traceOnly, "%s needs %s=1: a proof needs the padding", e2eUnpaddedEnv,
		e2eTraceOnlyEnv)
	if !s.pcs || s.fastPassOnly || s.traceOnly {
		// Checked shards have no proof to verify; the fast pass or the traces
		// alone merge nothing.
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
	Root           string `json:"root,omitempty"` // the root's target verifier, with the node recursion
	GoGen          bool   `json:"gogen"`
	// Unpadded is a trace-only run traced without zkc's padding: its zkc rows
	// are the modules' logical rows (see FIELDOP_E2E_UNPADDED).
	Unpadded bool `json:"unpadded,omitempty"`

	// The shard system: committed columns and opened width W (felts per row:
	// a base column is 1, an extension column 6).
	Columns int `json:"columns"`
	Width   int `json:"width"`
	// Programs is the size of the recursion programs compiled: leaf,
	// internal, root.
	Programs []e2eProgram `json:"programs,omitempty"`

	Result    string `json:"result"`
	NumShards uint   `json:"numShards"`

	// Setup is the one-off work, apart from the block: compiling the AIR, the
	// shard system and the recursion programs, and a first run of execute and
	// the fast pass that builds their gogen binaries.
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
	// Cells is the zkc trace's cells: the rows times the registers of every
	// module but the static ones, before the padding to a power of two and
	// without the columns the prover-ray compilers add.
	Cells   uint64 `json:"cells"`
	Largest string `json:"largest"`
	// CommittedCells is the cells the shard's proof commits (see
	// [e2eCommittedCells]), and Modules the rows of each module of the shard
	// system in it: the trace profile, which the run's modules CSV details.
	CommittedCells uint64           `json:"committedCells,omitempty"`
	Modules        []e2eShardModule `json:"modules,omitempty"`
	// FieldOps counts the shard's field accelerator calls (see [e2eFieldOps]).
	FieldOps e2eFieldOpCounts `json:"fieldOps"`
}

// e2eFields names the fields of the field accelerator, by id (a1 of
// FIELD_OP_SYSCALL, the index into FIELD_MODULUS of lib/field/field.zkc); no
// call can have id 0.
var e2eFields = [...]string{
	"", "secp256k1 Fp", "secp256k1 Fr", "secp256r1 Fp", "secp256r1 Fr",
	"BN254 Fp", "BN254 Fr", "BLS12-381 Fr", "BLS12-381 Fp",
}

// e2eFieldOps are the operations of the field accelerator (a0 of
// FIELD_OP_SYSCALL).
var e2eFieldOpNames = [...]string{"MUL", "DIV", "SQRT"}

// e2eFieldOpCounts counts field accelerator calls by field id ([e2eFields])
// and operation ([e2eFieldOpNames]).
type e2eFieldOpCounts [len(e2eFields)][len(e2eFieldOpNames)]uint64

// add adds o to c.
func (c *e2eFieldOpCounts) add(o e2eFieldOpCounts) {
	for f := range c {
		for op := range c[f] {
			c[f][op] += o[f][op]
		}
	}
}

// byOp returns the calls by operation, over every field.
func (c *e2eFieldOpCounts) byOp() (res [len(e2eFieldOpNames)]uint64) {
	for f := range c {
		for op := range c[f] {
			res[op] += c[f][op]
		}
	}
	return res
}

// e2eProgram is the size of a compiled recursion program.
type e2eProgram struct {
	Kind string `json:"kind"` // leaf, internal or root
	// Columns and Width are its committed columns and opened width, as for
	// the shard system.
	Columns int `json:"columns"`
	Width   int `json:"width"`
	// Cells is the cells it commits per proof: the rows of each committed
	// column but the precomputed ones, padded to a power of two, an extension
	// column counting 6. It is the same for every proof.
	Cells uint64 `json:"cells"`
	// Chip is its chip with the most rows, ChipRows those rows before the
	// padding: how close the program is to wiop.ColumnSizeMaxSupported.
	Chip     string `json:"chip"`
	ChipRows int    `json:"chipRows"`
	// Chips is the rows of every chip before the padding, by name.
	Chips map[string]int `json:"chips"`
}

// e2eMerge is one merge of the conglomeration tree, step by step.
type e2eMerge struct {
	Kind     string `json:"kind"` // leaf, internal or root
	Children int    `json:"children"`
	// LeafChildren is the children of an internal or root merge that are
	// leaf nodes; the others are internal nodes.
	LeafChildren int     `json:"leafChildren"`
	StartSec     float64 `json:"startSec"` // from the start of the block
	InputsSec    float64 `json:"inputsSec"`
	ExecSec      float64 `json:"execSec"`
	TraceSec     float64 `json:"traceSec"`
	ProveSec     float64 `json:"proveSec"`
	VerifySec    float64 `json:"verifySec"`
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
// do it: execute and the fast pass (both with gogen, as #4717 does), then the
// shards, FIELDOP_E2E_WORKERS at a time, each traced, proved and verified with
// the PCS and given to the production [conglomeration.Reducer] (leaf arity
// [node.LeafArity], tree arity [node.Arity], root arity [node.RootArity]) as
// it is done, which merges with the production node programs (see
// [e2eNodeMerger]), FIELDOP_E2E_MERGES_IN_FLIGHT merges at a time; then the
// tail: the merges left after the last shard, and the root. The setup
// (compiling the AIR, the shard system and the recursion programs, and a
// first execute and fast pass that build the gogen binaries) is timed apart:
// it is one-off.
//
// The shard system is compiled as the full mode compiles it: size-oblivious,
// as recursion needs, with the program VK check (pcs.CommitmentCheck, which
// the in-machine verifier runs), in both modes and both recursions.
// FIELDOP_E2E_RECURSION=mock uses the mock merger instead (no recursion),
// FIELDOP_E2E_PCS=0 checks the shards instead of proving them, as dev-partial
// does (a constraint check of the accelerator on real blocks),
// FIELDOP_E2E_SETUP_ONLY=1 stops after the setup (whether the leaf program
// fits, in minutes), FIELDOP_E2E_FASTPASS_ONLY=1 after the fast pass (the
// shard counts, in minutes) and FIELDOP_E2E_TRACE_ONLY=1 after tracing the
// shards (the trace times, the field ops and the trace profile, without
// proving; FIELDOP_E2E_SHARDS, e.g. "0-9,40", selects some, and
// FIELDOP_E2E_UNPADDED=1 traces without zkc's padding to a power of two, so
// that the profile has each module's logical rows).
//
// The report goes to FIELDOP_E2E_DIR, by default a new folder in
// prover-ray/fieldop-e2e (git-ignored): report.md, e2e.jsonl (a record per
// run: every step, shard and merge, and the programs' sizes), and the record
// and log of each run. Peak memory is read from /proc on Linux only (-1
// elsewhere).
//
// Each run also writes the trace profile of its shards (see
// fieldop_e2e_profile_test.go), next to its record:
//
//   - <mode>-<block>.columns.csv: a row per column of the shard system, with
//     its module, kind (a zkc register, or a column a prover-ray compiler adds:
//     nonnative digits and carries, lookup multiplicities, log-derivative and
//     bus accumulators, quotients), felts per row, and whether a proof commits
//     it. W is the felts' sum: every query opens a row of every column.
//   - <mode>-<block>.modules.csv: a row per shard, module and kind of column,
//     with the module's height in the zkc trace, its rows in the proof (padded
//     to a power of two) and the cells a proof commits for those columns. A
//     proving run reads the rows from each proof; a trace-only run computes
//     them from the trace, checked on its first shard against a runtime it
//     assigns but does not commit.
//
// From prover-ray/backend, with Go on the PATH (gogen builds Go binaries):
//
//	DIR=../fieldop-e2e/aws-parallel; mkdir -p $DIR
//	REAL_GUEST_TESTS=1 FIELDOP_E2E_DIR=$DIR FIELDOP_E2E_ELF_BASELINE=$HOME/elf/nofa FIELDOP_E2E_ELF_FIELDOP=$HOME/elf/fa \
//		go test . -run '^TestFieldOp_EndToEnd$' -v -timeout 0 -count=1 2>&1 | tee $DIR/console.log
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

// e2eDir returns the report folder, absolute: FIELDOP_E2E_DIR, or a new
// folder in prover-ray/fieldop-e2e (git-ignored), next to the code.
func e2eDir(t *testing.T) string {
	t.Helper()
	dir := os.Getenv(e2eDirEnv)
	if dir == "" {
		// The test runs in prover-ray/backend.
		dir = filepath.Join("..", "fieldop-e2e", time.Now().Format("20060102-150405"))
	}
	dir, err := filepath.Abs(dir)
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(dir, 0o750)) //nolint:gosec // G703: test-controlled path
	return dir
}

// e2eConstantine returns the Constantine commit pinned by this checkout's
// guest_crypto_ctt, which the ELFs are expected to be built with.
func e2eConstantine() string {
	data, err := os.ReadFile(filepath.Join("..", "..", "riscv-guests", "guest_crypto_ctt", "build.zig.zon"))
	if err != nil {
		return "unknown"
	}
	for line := range strings.Lines(string(data)) {
		if _, url, ok := strings.Cut(line, "constantine#"); ok {
			return strings.Trim(strings.TrimSpace(url), `",`)
		}
	}
	return "unknown"
}

// e2eHeader describes the machine, the commit and the settings.
func e2eHeader(s e2eSettings) string {
	commit := "unknown"
	if out, err := exec.Command("git", "describe", "--always", "--dirty", "--abbrev=12").Output(); err == nil {
		commit = strings.TrimSpace(string(out))
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s. Commit %s, %s, GOMAXPROCS %d. Constantine pinned at %s.\n\n", e2eMachine(), commit,
		runtime.Version(), runtime.GOMAXPROCS(0), e2eConstantine())
	proof := "shards proved and verified with the size-oblivious PCS"
	if !s.pcs {
		proof = "shards checked against every constraint without the PCS, as dev-partial does"
	}
	recursion := "none (mock merger)"
	if s.recursion == e2eNode {
		recursion = fmt.Sprintf("the production node programs (leaf of %d shard proofs, internal of %d nodes, "+
			"root of %d node for the %s verifier) with the in-machine wiop verifier, every merge proved and verified",
			node.LeafArity, node.Arity, node.RootArity, s.root)
	}
	fmt.Fprintf(&b, "Shard size %d, %d shards in progress at once, %d merges in flight; %s; recursion: %s; "+
		"execute and fast pass with gogen %t.\n\n", s.shardSize, s.workers, s.mergesInFlight, proof, recursion, s.gogen)
	switch {
	case s.setupOnly:
		b.WriteString("**Setup only**: each run stops after compiling the AIR, the shard system and the recursion " +
			"programs, for their sizes.\n\n")
	case s.fastPassOnly:
		b.WriteString("**Fast pass only**: each run stops after the fast pass, for the shard counts.\n\n")
	case s.traceOnly:
		shards := "every shard"
		if s.shards != "" {
			shards = "shards " + s.shards
		}
		fmt.Fprintf(&b, "**Trace only**: each run traces %s and stops, without proof, check or merge, for the "+
			"trace times, the field ops and the trace profile.\n\n", shards)
		if s.unpadded {
			b.WriteString("**Unpadded**: the shards are traced without zkc's padding to a power of two, so that the " +
				"zkc rows are each module's logical rows; the committed rows are modelled from them.\n\n")
		}
	}
	for _, m := range s.modes {
		fmt.Fprintf(&b, "- **%s**: %s (`%s`).\n", m, e2eModes[m].what, os.Getenv(e2eModes[m].elfEnv))
	}
	b.WriteString("\nNot sound, for cost only: the shard system has no shared randomness, as the full prover mode.\n")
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
		PCS: s.pcs, Recursion: s.recursion, GoGen: s.gogen, Unpadded: s.unpadded, Result: "did not finish",
	}
	if s.recursion == e2eNode {
		rec.Root = s.root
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
	setup := func(name string, step func() error) error { return e2eRun(&rec.Setup, name, step) }
	var binf *embedded.BinaryFile
	if err := setup("compile the AIR", func() error {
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
	if err := setup("compile the shard system", func() error {
		// Without a proof, the PCS is left out: a trace-only run sizes the
		// shards' modules on a runtime it does not commit (see e2eSizeShard).
		// The PCS adds no column, so the columns and W are the same.
		shardSettings := s
		shardSettings.pcs = s.pcs && !s.traceOnly
		var err error
		sys, driver, err = e2eShardSystem(binf, shardSettings)
		return err
	}); err != nil {
		return err.Error()
	}
	rec.Columns, rec.Width, _ = e2eSystemSize(sys)
	// The trace profile's files, next to the run's record.
	profileBase := strings.TrimSuffix(os.Getenv(e2eRecordEnv), ".json")
	if err := e2eWriteColumnsCSV(profileBase+".columns.csv", sys); err != nil {
		return "the columns' profile: " + err.Error()
	}
	save()

	var (
		merger conglomeration.Merger
		root   conglomeration.Finalizer
		nodes  *e2eNodeMerger
	)
	switch s.recursion {
	case e2eNode:
		layout, err := node.LayoutOf(sys, e2eRoles)
		if err != nil {
			return err.Error()
		}
		nodes, err = newE2ENodeMerger(sys, layout, nil, e2eRootTargets[s.root], setup)
		rec.Programs = nodes.programs()
		save()
		if err != nil {
			return err.Error()
		}
		merger, root = nodes, nodes
	default:
		mock := conglomeration.NewMockMerger(sys)
		merger, root = mock, mock
	}
	if s.setupOnly {
		return e2ePass
	}

	proverMode := ProverModeFull
	if !s.pcs {
		proverMode = ProverModeDevPartial
	}
	// One gogen manager for the run, used by execute and the tracing fast
	// pass, as [New] does.
	var gogen *vm.GoGenManager
	if s.gogen {
		gogen = vm.NewGoGenManager()
		driver.TracingConfig = driver.TracingConfig.WithGoGen(util.Some(gogen))
	}
	c := &Core{
		cfg: Config{
			Mode: proverMode, GuestsDir: guestsDir, ShardSize: s.shardSize, ShardWorkers: s.workers, GoGen: s.gogen,
		},
		mode: proverMode, sys: sys, driver: driver, guests: guests.Store{Dir: guestsDir},
		merger: merger, root: root, gogen: gogen,
	}
	defer func() {
		if err := c.Close(); err != nil {
			t.Logf("removing the gogen binaries: %v", err)
		}
	}()
	g, err := c.loadGuest(id)
	require.NoError(t, err)
	inputs, err := c.encodeGuestInputs(Job{Payload: extended}, g)
	require.NoError(t, err)

	// gogen builds a binary at its first use, for execute and for the fast
	// pass: a first run of both, in the setup, keeps the builds out of the
	// block's steps.
	if s.unpadded {
		// The modules' logical rows (at least their minimums): zkc pads each to
		// a power of two, which e2eModelSizes does as the prover would.
		driver.TracingConfig = driver.TracingConfig.WithPadding(ir.NaryRowPadding(0))
	}
	if gogen != nil {
		err := setup("gogen: build, execute and fast pass", func() error {
			if _, _, err := executeGuestPublicInputs(c.driver.BinaryFile, inputs, ProofTypeL2Execution, gogen); err != nil {
				return fmt.Errorf("execute: %w", err)
			}
			if _, err := c.driver.TryTraceZkcInputs(&zkcdriver.PreReadInputs{Inputs: inputs}); err != nil {
				return fmt.Errorf("fast pass: %w", err)
			}
			return nil
		})
		save()
		if err != nil {
			return "gogen warm-up: " + err.Error()
		}
	}

	// The block.
	if nodes != nil {
		nodes.start = time.Now()
	}
	var out []byte
	err = e2eRun(&rec.Steps, "execute", func() error {
		var err error
		out, _, err = executeGuestPublicInputs(c.driver.BinaryFile, inputs, ProofTypeL2Execution, c.gogen)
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

	var reducer *conglomeration.Reducer
	if !s.traceOnly {
		reducer = conglomeration.NewReducer(c.merger, s.mergesInFlight)
	}
	selected, err := e2eSelectedShards(s.shards, rec.NumShards)
	if err != nil {
		return err.Error()
	}
	err = e2eRun(&rec.Steps, "shards", func() error {
		return e2eShards(t, c, lazyTrace, selected, s.workers, reducer, rec)
	})
	slices.SortFunc(rec.Shards, func(a, b e2eShard) int { return cmp.Compare(a.Index, b.Index) })
	if nodes != nil {
		rec.Merges = nodes.records()
	}
	save()
	if perr := e2eWriteModulesCSV(profileBase+".modules.csv", sys, *rec); perr != nil {
		t.Logf("the modules' profile: %v", perr)
	}
	if err != nil {
		return err.Error()
	}
	if s.traceOnly {
		return e2ePass
	}

	var rootNode conglomeration.Node
	err = e2eRun(&rec.Steps, "tail", func() error {
		var err error
		rootNode, err = reducer.Close(func(children []conglomeration.Node) (conglomeration.Node, error) {
			return c.root.Finalize(children, rec.NumShards)
		})
		return err
	})
	if nodes != nil {
		rec.Merges = nodes.records()
	}
	save()
	if err != nil {
		return "tail: " + err.Error()
	}
	// The root's public inputs bind the guest output: the executed one.
	rootSys := sys
	if nodes != nil {
		rootSys = nodes.root.Sys
	}
	if err := e2eCheckGuestOutput(rootSys, rootNode.Pub, out[:guestOutputHashSize]); err != nil {
		return "public inputs: " + err.Error()
	}
	return e2ePass
}

// e2eCheckGuestOutput checks that the guest output hash in the public inputs
// pub of a root proof over rootSys is hash: the root program publishes its
// statement under the shard system's tags, the mock root the shard system's
// public inputs.
func e2eCheckGuestOutput(rootSys *wiop.System, pub wiop.PublicInput, hash []byte) error {
	for i, b := range hash {
		_, pos := rootSys.LookupPublicInputByTag(risc5.GuestPublicOutputsPI, i)
		if pos < 0 || pos >= len(pub) {
			return fmt.Errorf("no guest output byte %d in the root's public inputs", i)
		}
		var e field.Element
		e.SetUint64(uint64(b))
		if diff := pub[pos].Sub(field.ElemFromBase(e)); !diff.IsZero() {
			return fmt.Errorf("the root's guest output byte %d is %v, the executed one %d", i, pub[pos], b)
		}
	}
	return nil
}

// e2eShardSystem compiles the R5 shard system of binf as full does (with the
// size-oblivious PCS), or without the PCS as dev-partial does.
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
	return sys, driver, nil
}

// e2eSystemSize returns the committed columns of sys, its opened width W
// (felts per row: a base column is 1, an extension column 6, precomputed
// columns included) and the cells it commits per proof (see
// [e2eProgram.Cells]), zero if a committed module has a size per proof, as
// the shard system's do.
func e2eSystemSize(sys *wiop.System) (columns, width int, cells uint64) {
	dynamic := false
	for _, b := range pcs.CommittedBatches(sys) {
		for _, col := range b.Round.Columns {
			felts := 1
			if col.IsExtension {
				felts = 6
			}
			columns++
			width += felts
			switch {
			case b.IsPrecomp:
			case col.Module.IsDynamic():
				dynamic = true
			default:
				cells += uint64(col.Module.Size()) * uint64(felts) //nolint:gosec // G115: a size is positive
			}
		}
	}
	if dynamic {
		cells = 0
	}
	return columns, width, cells
}

// e2eShards traces and proves the selected shards, workers at a time, and
// gives each to reducer when it is done, as [Core.proveShards] does, recording
// the modules of each proof (the trace profile). With a nil reducer it only
// traces them, and sizes their modules from the trace (see [e2eModelSizes],
// checked against a runtime on the first shard).
func e2eShards(
	t *testing.T, c *Core, lazyTrace zkcdriver.LazyTrace, selected []uint, workers int,
	reducer *conglomeration.Reducer, rec *e2eRecord,
) error {
	t.Helper()
	var mu sync.Mutex
	shards, ctx := errgroup.WithContext(context.Background())
	shards.SetLimit(max(workers, 1))
	for _, i := range selected {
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
			stats.FieldOps = e2eFieldOps(shard)
			var (
				proof wiop.Proof
				pub   wiop.PublicInput
			)
			if reducer != nil {
				start = time.Now()
				proof, pub, stats.Modules, err = e2eProveShard(c, shard)
				stats.ProveSec = time.Since(start).Seconds()
			} else {
				// The size model, checked once against a runtime.
				if i == selected[0] {
					err = e2eCheckModelSizes(c.sys, c.driver, shard)
				}
				if err == nil {
					stats.Modules, err = e2eModelSizes(c.sys, shard)
				}
			}
			if stats.Modules != nil {
				stats.CommittedCells = e2eCommittedCells(c.sys, stats.Modules)
			}
			mu.Lock()
			rec.Shards = append(rec.Shards, stats)
			done := len(rec.Shards)
			mu.Unlock()
			if err != nil {
				return fmt.Errorf("shard %d: %w", i, err)
			}
			t.Logf("shard %d: trace %.1f s, prove %.1f s, largest %s, %.1fM committed cells, field ops (MUL, DIV, SQRT) "+
				"%v: %d of %d", i, stats.TraceSec, stats.ProveSec, stats.Largest, float64(stats.CommittedCells)/1e6,
				stats.FieldOps.byOp(), done, len(selected))
			if reducer == nil {
				return nil
			}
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

// e2eFieldOpsModule is the native module of the field accelerator's hint
// (hint_field_op_384 of lib/field/field.zkc): a row per call, whose inputs
// are the operation and the field.
const e2eFieldOpsModule = "hint_field_op_384"

// e2eFieldOps counts the shard's field accelerator calls by field and
// operation, from the rows of the hint module (none with the baseline AIR). A
// row of field 0, which no call can have (it fails), is padding.
//
// What each costs differs at trace time only: every call is one constrained
// product, but the tracer computes the hint, a DIV by an exponentiation to
// p − 2 and a SQRT to (p + 1)/4, hundreds of products where a MUL is one.
func e2eFieldOps(shard zkcdriver.Shard) e2eFieldOpCounts {
	var res e2eFieldOpCounts
	k, ok := shard.HasModule(e2eFieldOpsModule)
	if !ok {
		return res
	}
	m := shard.Module(k)
	if m.IsEmpty() {
		return res
	}
	opCol, okOp := m.Descriptor().ColumnOf("op")
	fieldCol, okField := m.Descriptor().ColumnOf("field")
	if !okOp || !okField {
		return res
	}
	ops, fields := m.Column(opCol), m.Column(fieldCol)
	for i := range m.Height() {
		f, op := fields.Get(i).ToUint32(), ops.Get(i).ToUint32()
		if f != 0 && int(f) < len(res) && int(op) < len(res[f]) {
			res[f][op]++
		}
	}
	return res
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

// e2eRoles is how a node combines each public input of a shard proof: the
// roles of conglomeration.RecursionMerger.
var e2eRoles = map[wiop.PublicInputTag]node.Op{
	messagebus.PublicInputTag:            node.OpMul,
	risc5.ProgramVKPI:                    node.OpEqual,
	risc5.GuestPublicOutputsPI:           node.OpEqual,
	risc5.SharedRandomnessPI:             node.OpSeed,
	risc5.SharedRandomnessContributionPI: node.OpAdd,
}

// e2eNodeMerger is the [conglomeration.Merger] and [conglomeration.Finalizer]
// of the production conglomeration tree: the leaf, internal and root node
// programs of package recursionguests/node, verifying their children with the
// in-machine wiop verifier (verifier.New), as conglomeration.RecursionMerger
// builds them. The leaf program verifies [node.LeafArity] shard proofs, the
// internal program [node.Arity] leaf or internal node proofs (the latter
// under the key and heights of its key box), and the root program, compiled
// for the root's target verifier, [node.RootArity] node proofs, with the root
// checks, publishing the statement only. An unused slot verifies a copy of
// the first child.
//
// It proves a merge as RecursionMerger.Merge does (the child kinds, the
// program, its key), but step by step, to time each, and without the host's
// checks before proving (agreement, bus balance), whose violations the
// programs reject anyway. Merge is safe for concurrent use: the programs are.
type e2eNodeMerger struct {
	leaf, internal, root *node.Program
	// start is the start of the block, for the merge timeline.
	start time.Time

	mu     sync.Mutex
	merges []e2eMerge
}

// newE2ENodeMerger compiles the leaf, internal and root programs over the
// shard system, whose proofs have the public-input layout l, each as a setup
// step: the leaf and internal programs with opts (on top of
// size-obliviousness), the root with rootOpts. On an error, it returns the
// programs compiled so far.
func newE2ENodeMerger(
	shardSys *wiop.System, l node.Layout, opts, rootOpts []compilers.Option, setup func(string, func() error) error,
) (*e2eNodeMerger, error) {
	m := &e2eNodeMerger{}
	if err := setup("compile the leaf program", func() error {
		var err error
		m.leaf, err = node.NewLeaf(l, shardSys, verifier.New, opts...)
		return err
	}); err != nil {
		return m, fmt.Errorf("leaf program: %w", err)
	}
	if err := setup("compile the internal program", func() error {
		var err error
		m.internal, err = node.NewInternal(l, m.leaf, verifier.New, opts...)
		return err
	}); err != nil {
		return m, fmt.Errorf("internal program: %w", err)
	}
	if err := setup("compile the root program", func() error {
		var err error
		m.root, err = node.NewRoot(l, m.leaf, m.internal, verifier.New, rootOpts...)
		return err
	}); err != nil {
		return m, fmt.Errorf("root program: %w", err)
	}
	return m, nil
}

// programs returns the size of the programs compiled.
func (m *e2eNodeMerger) programs() []e2eProgram {
	var res []e2eProgram
	for _, p := range []struct {
		kind string
		p    *node.Program
	}{{"leaf", m.leaf}, {"internal", m.internal}, {"root", m.root}} {
		if p.p == nil {
			continue
		}
		prog := e2eProgram{Kind: p.kind}
		prog.Columns, prog.Width, prog.Cells = e2eSystemSize(p.p.Sys)
		rows := p.p.ChipRows()
		prog.Chips = rows
		for _, name := range slices.Sorted(maps.Keys(rows)) {
			if prog.Chip == "" || rows[name] > prog.ChipRows {
				prog.Chip, prog.ChipRows = name, rows[name]
			}
		}
		res = append(res, prog)
	}
	return res
}

// Merge implements [conglomeration.Merger]: the leaf program over shard
// proofs, the internal program over merged nodes.
func (m *e2eNodeMerger) Merge(children []conglomeration.Node) (conglomeration.Node, error) {
	coverage, err := e2eCoverage(children)
	if err != nil {
		return conglomeration.Node{}, err
	}
	if children[0].Kind == conglomeration.Merged {
		return m.prove("internal", m.internal, children, coverage)
	}
	return m.prove("leaf", m.leaf, children, coverage)
}

// Finalize implements [conglomeration.Finalizer]: the root program, over
// merged nodes that cover every shard.
func (m *e2eNodeMerger) Finalize(children []conglomeration.Node, numShards uint) (conglomeration.Node, error) {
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
	return m.prove("root", m.root, children, coverage)
}

// prove proves p over children, as node.Program.ProveChildren does under the
// internal program's key, timing each step, and verifies the proof. A merged
// child with an empty key box is a leaf node, any other an internal node.
func (m *e2eNodeMerger) prove(
	kind string, p *node.Program, children []conglomeration.Node, coverage []uint,
) (conglomeration.Node, error) {
	rec := e2eMerge{Kind: kind, Children: len(children), StartSec: time.Since(m.start).Seconds()}
	fail := func(err error) (conglomeration.Node, error) {
		return conglomeration.Node{}, fmt.Errorf("%s merge of %v: %w", kind, coverage, err)
	}
	in := make([]node.Child, len(children))
	for i, child := range children {
		in[i] = node.Child{Proof: child.Proof, Pub: child.Pub}
		if child.Kind != conglomeration.Merged {
			continue
		}
		box, err := node.KeyBoxOf(child.Pub)
		if err != nil {
			return fail(err)
		}
		if in[i].Leaf = box == (field.Octuplet{}); in[i].Leaf {
			rec.LeafChildren++
		}
	}
	start := time.Now()
	lap := func(d *float64) {
		now := time.Now()
		*d, start = now.Sub(start).Seconds(), now
	}
	cells, err := p.Inputs(m.internal.Key(), in...)
	lap(&rec.InputsSec)
	if err != nil {
		return fail(err)
	}
	run, err := p.Exec(cells)
	lap(&rec.ExecSec)
	if err != nil {
		return fail(err)
	}
	err = p.Trace(run)
	lap(&rec.TraceSec)
	if err != nil {
		return fail(err)
	}
	proof, pub := p.Prove(run)
	lap(&rec.ProveSec)
	err = p.Verify(proof, pub)
	lap(&rec.VerifySec)
	if err != nil {
		return fail(fmt.Errorf("verifying the node proof: %w", err))
	}
	m.mu.Lock()
	m.merges = append(m.merges, rec)
	m.mu.Unlock()
	return conglomeration.Node{Kind: conglomeration.Merged, Coverage: coverage, Proof: proof, Pub: pub}, nil
}

// records returns the merges so far, in start order.
func (m *e2eNodeMerger) records() []e2eMerge {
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
	shards, columns, width                     float64
	mul, div, sqrt                             float64 // field accelerator calls
	fieldOps                                   e2eFieldOpCounts
	execute, fastPass, shardsWall, tail, total float64
	traceMean, proveMean, shardWork            float64
	// The shards' cells: of the zkc trace, and committed (summed over the
	// shards with a profile), in millions.
	zkcCellsMean, committedMean, committed float64
	leaves, leafMean, leafProveMean        float64
	internals, internalMean, root          float64
	mergeWork, work, peak, setup           float64
	// The recursion programs, by kind.
	programs map[string]e2eProgram
}

func summarize(r e2eRecord) e2eSummary {
	s := e2eSummary{shards: float64(r.NumShards), columns: float64(r.Columns), width: float64(r.Width),
		total: r.TotalSec, peak: max(r.PeakRSSGB, r.ProcessPeakGB), programs: map[string]e2eProgram{}}
	for _, p := range r.Programs {
		s.programs[p.Kind] = p
	}
	for _, sh := range r.Shards {
		s.fieldOps.add(sh.FieldOps)
	}
	ops := s.fieldOps.byOp()
	s.mul, s.div, s.sqrt = float64(ops[0]), float64(ops[1]), float64(ops[2])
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
	var trace, prove, zkcCells, profiled float64
	for _, sh := range r.Shards {
		trace += sh.TraceSec
		prove += sh.ProveSec
		zkcCells += float64(sh.Cells) / 1e6
		if sh.CommittedCells > 0 {
			s.committed += float64(sh.CommittedCells) / 1e6
			profiled++
		}
	}
	if n := float64(len(r.Shards)); n > 0 {
		s.traceMean, s.proveMean, s.zkcCellsMean = trace/n, prove/n, zkcCells/n
	}
	if profiled > 0 {
		s.committedMean = s.committed / profiled
	}
	s.shardWork = trace + prove
	var leaf, leafProve, internal float64
	for _, m := range r.Merges {
		switch m.Kind {
		case "leaf":
			s.leaves++
			leaf += m.totalSec()
			leafProve += m.ProveSec
		case "internal":
			s.internals++
			internal += m.totalSec()
		default:
			s.root += m.totalSec()
		}
	}
	if s.leaves > 0 {
		s.leafMean, s.leafProveMean = leaf/s.leaves, leafProve/s.leaves
	}
	if s.internals > 0 {
		s.internalMean = internal / s.internals
	}
	s.mergeWork = leaf + internal + s.root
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
		"The setup (compiling the AIR, the shard system and the recursion programs, and building the gogen " +
		"binaries) is one-off and left out. Field ops are the field accelerator's calls: each is one constrained " +
		"product, but the tracer computes a DIV or SQRT hint by an exponentiation (hundreds of products), a MUL " +
		"by one.\n\n")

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
	b.WriteString("| Block | Mode | Result | Shards | Merges: leaf + internal + root | Total | Work | Peak memory |\n")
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
			roots := 0
			if s.root > 0 {
				roots = 1
			}
			fmt.Fprintf(&b, "| %s | %s | %s | %s | %.0f + %.0f + %d | %s | %s | %s |\n",
				block, mode, e2eCell(r.Result), e2eDelta(s.shards, base.shards, "%.0f"), s.leaves, s.internals, roots,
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
		{"zkc trace cells per shard (mean)", func(s e2eSummary) float64 { return s.zkcCellsMean }, "%.1f M"},
		{"Committed cells per shard (mean)", func(s e2eSummary) float64 { return s.committedMean }, "%.1f M"},
		{"Committed cells (Σ shards)", func(s e2eSummary) float64 { return s.committed }, "%.0f M"},
		{"Field ops: MUL", func(s e2eSummary) float64 { return s.mul }, "%.0f"},
		{"Field ops: DIV", func(s e2eSummary) float64 { return s.div }, "%.0f"},
		{"Field ops: SQRT", func(s e2eSummary) float64 { return s.sqrt }, "%.0f"},
		{"Execute", func(s e2eSummary) float64 { return s.execute }, "%.1f s"},
		{"Fast pass", func(s e2eSummary) float64 { return s.fastPass }, "%.1f s"},
		{"Trace per shard (mean)", func(s e2eSummary) float64 { return s.traceMean }, "%.2f s"},
		{"Prove + verify per shard (mean)", func(s e2eSummary) float64 { return s.proveMean }, "%.2f s"},
		{"Shard work (Σ trace + prove)", func(s e2eSummary) float64 { return s.shardWork }, "%.1f s"},
		{"Leaf merges", func(s e2eSummary) float64 { return s.leaves }, "%.0f"},
		{"Leaf merge (mean)", func(s e2eSummary) float64 { return s.leafMean }, "%.2f s"},
		{"Leaf merge: prove (mean)", func(s e2eSummary) float64 { return s.leafProveMean }, "%.2f s"},
		{"Internal merges", func(s e2eSummary) float64 { return s.internals }, "%.0f"},
		{"Internal merge (mean)", func(s e2eSummary) float64 { return s.internalMean }, "%.2f s"},
		{"Root merge", func(s e2eSummary) float64 { return s.root }, "%.2f s"},
		{"Merge work (Σ merges)", func(s e2eSummary) float64 { return s.mergeWork }, "%.1f s"},
		{"Shards step (wall, merges overlapping)", func(s e2eSummary) float64 { return s.shardsWall }, "%.1f s"},
		{"Tail (after the last shard)", func(s e2eSummary) float64 { return s.tail }, "%.1f s"},
		{"**Total (wall)**", func(s e2eSummary) float64 { return s.total }, "%.1f s"},
		{"**Work**", func(s e2eSummary) float64 { return s.work }, "%.1f s"},
		{e2ePeakRow, func(s e2eSummary) float64 { return s.peak }, "%.1f"},
		{"Setup, one-off", func(s e2eSummary) float64 { return s.setup }, "%.1f s"},
	}
	for _, kind := range []string{"leaf", "internal", "root"} {
		rows = append(rows, []struct {
			label  string
			value  func(e2eSummary) float64
			format string
		}{
			{kind + " program: committed cells per proof",
				func(s e2eSummary) float64 { return float64(s.programs[kind].Cells) / 1e6 }, "%.1f M"},
			{kind + " program: opened width W",
				func(s e2eSummary) float64 { return float64(s.programs[kind].Width) }, "%.0f"},
			{kind + " program: largest chip, rows before padding",
				func(s e2eSummary) float64 { return float64(s.programs[kind].ChipRows) }, "%.0f"},
		}...)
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
		for i, mode := range present {
			if progs := byBlock[block][mode].Programs; len(progs) > 0 {
				chips := make([]string, len(progs))
				for j, p := range progs {
					chips[j] = fmt.Sprintf("%s %s %d", p.Kind, p.Chip, p.ChipRows)
				}
				fmt.Fprintf(&b, "\nLargest chip of each %s program, rows before padding (of %d): %s.\n", mode,
					wiop.ColumnSizeMaxSupported, strings.Join(chips, "; "))
			}
			var fields []string
			for f, ops := range sums[i].fieldOps {
				if ops != [len(e2eFieldOpNames)]uint64{} {
					fields = append(fields, fmt.Sprintf("%s %d / %d / %d", e2eFields[f], ops[0], ops[1], ops[2]))
				}
			}
			if len(fields) > 0 {
				fmt.Fprintf(&b, "\nField ops of %s by field (MUL / DIV / SQRT): %s.\n", mode, strings.Join(fields, "; "))
			}
		}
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
	for _, p := range r.Programs {
		t.Logf("  %-8s program: %d columns, W %d, %d cells per proof, largest chip %s %d of %d rows", p.Kind,
			p.Columns, p.Width, p.Cells, p.Chip, p.ChipRows, wiop.ColumnSizeMaxSupported)
	}
	for _, m := range r.Merges {
		t.Logf("  %-8s %d children (%d leaves) at %7.1f s: inputs %.2f, exec %.2f, trace %.2f, prove %.2f, verify %.2f",
			m.Kind, m.Children, m.LeafChildren, m.StartSec, m.InputsSec, m.ExecSec, m.TraceSec, m.ProveSec, m.VerifySec)
	}
}
