package backend

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/LFDT-Lineth/lineth-monorepo/arithmetization/gopkg/embedded"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/backend/devmode"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/profile"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers/messagebus"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/proofserialization"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/zkcdriver"
	minimal_elf "github.com/LFDT-Lineth/lineth-monorepo/prover-ray/zkcdriver/minimal-elf"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/zkcdriver/risc5"
	"github.com/stretchr/testify/require"
)

// zzCompileShardSystem compiles the production shard system (full mode,
// default PCS). It needs no guest: the system only
// depends on the embedded zkc binary and the shard size.
func zzCompileShardSystem(t *testing.T, shardSize uint64) (*wiop.System, *zkcdriver.ZkCDriver) {
	t.Helper()
	binf, err := embedded.CompiledBinaryFile()
	require.NoError(t, err)
	bin, err := binf.MarshalBinary()
	require.NoError(t, err)
	sys := wiop.NewSystemf(wiopSystemName)
	sys.NewRound()
	driver := zkcdriver.NewZkCDriver(sys, zkcdriver.Settings{TraceRound: 1, Sharding: profile.Full().WithShardSize(shardSize).ShardingStrategy()}, bytes.NewReader(bin))
	risc5.RegisterPublicInputs(sys)
	require.NoError(t, compilers.CompileFull(sys, compilers.ConfigureMessageBus(messagebus.WithoutSharedRandomness())))
	risc5.CheckPublicInputs(sys)
	return sys, driver
}

// zzProofBytes is the canonical image of a proof (proofserialization, at devmode.GuestBase),
// to compare proofs byte for byte.
func zzProofBytes(t *testing.T, sys *wiop.System, proof wiop.Proof, pub wiop.PublicInput) []byte {
	t.Helper()
	input, err := proofserialization.Project(sys, proof, pub)
	require.NoError(t, err)
	b, err := proofserialization.Encode(input, devmode.GuestBase)
	require.NoError(t, err)
	return b
}

// zzTraceInput is the input action of the shard system: zkcdriver's
// assignment of the trace round, from the shard the assign function leaves in
// the runtime.
func zzTraceInput(a wiop.ProverAction) bool {
	return strings.HasSuffix(fmt.Sprintf("%T", a), ".assignTraceRoundAction")
}

func zzDumpPaths(t *testing.T) (dump, golden string, shardSize uint64) {
	dir := os.Getenv("DUMP_DIR")
	if dir == "" {
		t.Skip("set DUMP_DIR to the folder of the shard dumps")
	}
	idx := cmp.Or(os.Getenv("PROF_SHARD"), "1")
	shardSize, err := strconv.ParseUint(cmp.Or(os.Getenv("DEV_PARTIAL_SHARD_SIZE"), "500000"), 10, 64)
	require.NoError(t, err)
	base := filepath.Join(dir, cmp.Or(os.Getenv("DUMP_NAME"), fmt.Sprintf("shard%s-size%d", idx, shardSize)))
	return base + ".dump", base + ".proof", shardSize
}

// TestZZShardDump traces one shard of the real guest (Phase 0 of the GPU
// plan), writes its prover input (what the trace assigns) and the bytes of
// its proof, and checks that proving from the dump gives the same bytes:
//
//	REAL_GUEST_TESTS=1 DUMP_DIR=/home/ubuntu/gpu-proving/shards [PROF_SHARD=1] \
//	  [DEV_PARTIAL_BLOCKS=…] go test ./backend -run TestZZShardDump -v -timeout 0
//
// With DUMP_GUEST=minimal it traces the minimal test guest of
// [TestProveDevPartial] instead, and with mixed:<n> the mixed loop of n
// iterations of package minimal-elf (13 instructions each: n = 40000 makes
// shard 0 a full shard of 500k instructions); none needs a guest folder.
// (fib:<n> and mem:<n> trace but do not prove: their 8-byte output is
// shorter than the 32 bytes the shard system binds.) Use
// PROF_SHARD=0 for the first shard. DUMP_NAME changes the files' base name.
//
// Copy the two files to another machine and check them there with
// [TestZZShardReplay], which needs no guest.
func TestZZShardDump(t *testing.T) {
	dumpPath, goldenPath, shardSize := zzDumpPaths(t)
	var (
		core    *Core
		id      [32]byte
		payload []byte
		err     error
	)
	if guest := os.Getenv("DUMP_GUEST"); guest != "" {
		var elf []byte
		kind, arg, _ := strings.Cut(guest, ":")
		n, _ := strconv.Atoi(cmp.Or(arg, "0"))
		switch kind {
		case "minimal":
			hash, framed := referenceFrame(t)
			elf = minimal_elf.OutputAndLogELF(hash, framed)
		case "fib":
			elf, _ = minimal_elf.FibonacciELF(n)
		case "mem":
			elf, _ = minimal_elf.MemoryELF(n)
		case "mixed":
			elf = minimal_elf.ZZMixedELF(n)
		default:
			t.Fatalf("DUMP_GUEST %q: want minimal, fib:<n>, mem:<n> or mixed:<n>", guest)
		}
		dir := t.TempDir()
		id = writeGuest(t, dir, elf)
		core, err = New(Config{Mode: ProverModeDevPartial, GuestsDir: dir, Profile: profile.DevPartial().WithShardSize(shardSize)})
		require.NoError(t, err)
	} else {
		var blocks []string
		core, id, blocks = realGuestCore(t)
		payload, err = os.ReadFile(blockPath(blocks[0]))
		require.NoError(t, err)
	}
	idx, _ := strconv.Atoi(cmp.Or(os.Getenv("PROF_SHARD"), "1"))
	sys, driver := zzCompileShardSystem(t, core.profile.ShardSize)
	core.sys, core.driver = sys, driver

	g, err := core.loadGuest(id)
	require.NoError(t, err)
	job := devPartialJob(id)
	job.Payload = payload
	inputs, err := core.encodeGuestInputs(job, g)
	require.NoError(t, err)
	lazy, err := driver.TryTraceZkcInputs(&zkcdriver.PreReadInputs{Inputs: inputs})
	require.NoError(t, err)
	shard, err := traceShard(lazy, uint(idx))
	require.NoError(t, err)
	assign := func(rt *wiop.Runtime) { driver.AssignTraceShard(rt, shard, field.Octuplet{}) }

	require.NoError(t, os.MkdirAll(filepath.Dir(dumpPath), 0o755))
	f, err := os.Create(dumpPath)
	require.NoError(t, err)
	require.NoError(t, wiop.ZZDumpAssign(sys, assign, zzTraceInput, f))
	require.NoError(t, f.Close())

	proof, pub := sys.Prove(assign)
	require.NoError(t, sys.Verify(proof, pub))
	golden := zzProofBytes(t, sys, proof, pub)
	require.NoError(t, os.WriteFile(goldenPath, golden, 0o644))

	f, err = os.Open(dumpPath)
	require.NoError(t, err)
	replay, err := wiop.ZZLoadAssign(sys, zzTraceInput, f)
	require.NoError(t, err)
	require.NoError(t, f.Close())
	proof2, pub2 := sys.Prove(replay)
	require.Equal(t, golden, zzProofBytes(t, sys, proof2, pub2), "the proof from the dump differs from the traced one")
	t.Logf("shard %d of %d: dump %s, proof %s (%d bytes, sha256 %x)", idx, lazy.Len(), dumpPath, goldenPath, len(golden), sha256.Sum256(golden))
}

// TestZZShardReplay proves a shard from a dump of [TestZZShardDump] and
// requires the golden proof bytes. It needs no guest, so it runs on any box:
//
//	DUMP_DIR=/home/ubuntu/gpu-proving/shards [PROF_SHARD=1] [PROF_REPS=3] [PROF_TIMED=1] \
//	  go test ./backend -run TestZZShardReplay -v -timeout 0
//
// PROF_TIMED=1 logs the time of every prover action (see [zzProfileProve]).
func TestZZShardReplay(t *testing.T) {
	dumpPath, goldenPath, shardSize := zzDumpPaths(t)
	golden, err := os.ReadFile(goldenPath)
	require.NoError(t, err)
	sys, _ := zzCompileShardSystem(t, shardSize)
	f, err := os.Open(dumpPath)
	require.NoError(t, err)
	replay, err := wiop.ZZLoadAssign(sys, zzTraceInput, f)
	require.NoError(t, err)
	require.NoError(t, f.Close())
	reps, _ := strconv.Atoi(cmp.Or(os.Getenv("PROF_REPS"), "1"))
	if os.Getenv("PROF_TIMED") != "" {
		// Per-action times (one untimed warm-up first); the bytes are
		// checked below.
		sys.Prove(replay)
		zzProfileProve(t, sys, replay, reps, os.Getenv("PROF_DIR"))
		reps = 1
	}
	for rep := range reps {
		// The dump's columns are copied before the timer, as production
		// copies a shard's columns before the prove (zkcdriver.PrepareShard).
		wiop.ZZPrepareReplay(sys)
		s := time.Now()
		proof, pub := sys.Prove(replay)
		d := time.Since(s)
		require.Equal(t, golden, zzProofBytes(t, sys, proof, pub), "rep %d: proof bytes differ from the golden ones", rep)
		t.Logf("rep %d: prove %v, proof bytes equal to the golden ones", rep, d.Round(time.Millisecond))
	}
	proof, pub := sys.Prove(replay)
	require.NoError(t, sys.Verify(proof, pub))
}
