package backend

import (
	"bytes"
	"cmp"
	"fmt"
	"math"
	"os"
	"runtime"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/LFDT-Lineth/lineth-monorepo/arithmetization/gopkg/embedded"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/recursion"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers/messagebus"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers/pcs"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/zkcdriver"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/zkcdriver/risc5"
	"github.com/stretchr/testify/require"
)

// TestRecursionShard_Integration proves one shard of a real block with the
// real l2-execution guest, then builds the in-machine verifier of that proof
// (recursion.NewVerifier, the real PCS verifier, not a mock) and times its
// Execute, Prove and Verify. It is the benchmark of the recursion program on
// a real verifier: none of the recursion package's own tests builds one.
//
// Gated on REAL_GUEST_TESTS=1, with the guest and block settings of
// [TestDevPartial_Integration] (the first block of DEV_PARTIAL_BLOCKS). Also:
//
//   - RECURSION_SHARD: the shard to prove (default 1);
//   - RECURSION_REPS: the timed repetitions, after one warm-up (default 3);
//   - RECURSION_BLOWUP, RECURSION_QUERIES: the shard's RS blowup and FRI
//     queries (default: production);
//   - RECURSION_OUTER_QUERIES: the recursion program's own FRI queries
//     (default: production).
//
// The shard system is compiled as full mode, plus pcs.WithSizeOblivious: the
// zkc modules are dynamic, which the static in-machine opening rejects. It has
// no program VK, whose verifier action (risc5.ProgramVKChecker) has no
// in-machine counterpart yet.
//
//	make -C riscv-guests/l2_execution compile
//	REAL_GUEST_TESTS=1 go test ./backend -run TestRecursionShard_Integration -v -timeout 0
func TestRecursionShard_Integration(t *testing.T) {
	core, id, blocks := realGuestCore(t)
	block := blocks[0]
	idx := envInt(t, "RECURSION_SHARD", 1)
	reps := envInt(t, "RECURSION_REPS", 3)

	pcsOpts := []pcs.Option{pcs.WithSizeOblivious()}
	if b := envInt(t, "RECURSION_BLOWUP", 0); b != 0 {
		pcsOpts = append(pcsOpts, pcs.WithRSBlowup(b))
	}
	if q := envInt(t, "RECURSION_QUERIES", 0); q != 0 {
		pcsOpts = append(pcsOpts, pcs.WithFRINumQueries(q))
	}
	var outerOpts []compilers.Option
	var outerPCS []pcs.Option
	if q := envInt(t, "RECURSION_OUTER_QUERIES", 0); q != 0 {
		outerPCS = append(outerPCS, pcs.WithFRINumQueries(q))
	}
	if b := envInt(t, "RECURSION_OUTER_BLOWUP", 0); b != 0 {
		outerPCS = append(outerPCS, pcs.WithRSBlowup(b))
	}
	if len(outerPCS) > 0 {
		outerOpts = append(outerOpts, compilers.ConfigurePCS(outerPCS...))
	}

	// The shard system.
	start := time.Now()
	binf, err := embedded.CompiledBinaryFile()
	require.NoError(t, err)
	bin, err := binf.MarshalBinary()
	require.NoError(t, err)
	sys := wiop.NewSystemf(wiopSystemName)
	sys.NewRound()
	driver := zkcdriver.NewZkCDriver(sys, zkcdriver.Settings{TraceRound: 1, Sharding: core.profile.ShardingStrategy()}, bytes.NewReader(bin))
	risc5.RegisterGuestPublicOutputs(sys)
	require.NoError(t, compilers.CompileFull(sys,
		compilers.ConfigureMessageBus(messagebus.WithoutSharedRandomness()),
		compilers.ConfigurePCS(pcsOpts...),
	))
	core.sys, core.driver = sys, driver
	t.Logf("shard system: %d modules, compiled in %s", len(sys.Modules), since(start))

	// One shard proof.
	g, err := core.loadGuest(id)
	require.NoError(t, err)
	payload, err := os.ReadFile(blockPath(block)) //nolint:gosec // G703: test-controlled path
	require.NoError(t, err)
	inputs, err := core.encodeGuestInputs(Job{Payload: payload}, g)
	require.NoError(t, err)
	lazy, err := driver.TryTraceZkcInputs(&zkcdriver.PreReadInputs{Inputs: inputs})
	require.NoError(t, err)
	require.Less(t, uint(idx), lazy.Len(), "RECURSION_SHARD out of range")
	shard, err := traceShard(lazy, uint(idx))
	require.NoError(t, err)
	start = time.Now()
	proof, pub := sys.Prove(func(rt *wiop.Runtime) { driver.AssignTraceShard(rt, shard, field.Octuplet{}) })
	tProve := since(start)
	require.NoError(t, sys.Verify(proof, pub))
	t.Logf("shard %s #%d of %d: prove %s", block, idx, lazy.Len(), tProve)
	shard = zkcdriver.Shard{}
	runtime.GC()

	// The in-machine verifier of that proof.
	start = time.Now()
	m := &recursion.Machine{}
	v, err := recursion.NewVerifier(m, sys)
	require.NoError(t, err)
	tBuild := since(start)
	start = time.Now()
	p, err := m.Compile(outerOpts...)
	require.NoError(t, err)
	t.Logf("recursion program: build %s, compile %s", tBuild, since(start))
	logModules(t, p.Sys)

	in, err := v.Inputs(proof, pub)
	require.NoError(t, err)
	for rep := range reps + 1 { // rep 0 is a warm-up
		runtime.GC()
		start = time.Now()
		r, err := p.Execute(in)
		require.NoError(t, err)
		tExec := since(start)
		start = time.Now()
		oproof, opub := p.Prove(r)
		tOProve := since(start)
		start = time.Now()
		require.NoError(t, p.Verify(oproof, opub))
		tag := fmt.Sprintf("rep %d", rep)
		if rep == 0 {
			tag = "warm-up"
		}
		t.Logf("%s: execute %s  prove %s  verify %s", tag, tExec, tOProve, since(start))
	}
}

// logModules logs the size of every sized module of sys, the largest first,
// and their total cells.
func logModules(t *testing.T, sys *wiop.System) {
	t.Helper()
	type info struct {
		name       string
		rows, cols int
	}
	var mods []info
	cells := 0
	for _, mod := range sys.Modules {
		if !mod.IsSized() {
			continue
		}
		mods = append(mods, info{mod.Context.Path(), mod.Size(), len(mod.Columns)})
		cells += mod.Size() * len(mod.Columns)
	}
	slices.SortFunc(mods, func(a, b info) int { return cmp.Compare(b.rows*b.cols, a.rows*a.cols) })
	t.Logf("%d modules, %d cells (2^%.1f)", len(mods), cells, math.Log2(float64(cells)))
	for _, mi := range mods {
		t.Logf("  %-40s rows 2^%-4.1f cols %4d", mi.name, math.Log2(float64(mi.rows)), mi.cols)
	}
}

// envInt returns the integer the environment variable k holds, or d if unset.
func envInt(t *testing.T, k string, d int) int {
	t.Helper()
	s := os.Getenv(k)
	if s == "" {
		return d
	}
	n, err := strconv.Atoi(s)
	require.NoError(t, err, "parsing %s", k)
	return n
}

func since(start time.Time) time.Duration { return time.Since(start).Round(time.Millisecond) }
