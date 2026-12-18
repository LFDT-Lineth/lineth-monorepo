package backend

import (
	"cmp"
	"os"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/profile"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/zkcdriver"
	minimal_elf "github.com/LFDT-Lineth/lineth-monorepo/prover-ray/zkcdriver/minimal-elf"
	"github.com/stretchr/testify/require"
)

// TestZZColumnCopy traces one shard and checks that the fast copy of its
// columns into prover vectors gives the same elements as the element-by-
// element copy, on every column. It reports where the cells are stored, the
// time of both copies on one goroutine, and the time of PrepareShard, on all
// cores, with each copy (mean of COPY_REPS):
//
//	DUMP_GUEST=mixed:40000 [PROF_SHARD=0] go test ./backend -run TestZZColumnCopy -v -timeout 0
//
// Without DUMP_GUEST it traces the real guest, with the settings of
// [TestZZShardDump].
func TestZZColumnCopy(t *testing.T) {
	var (
		core    *Core
		id      [32]byte
		payload []byte
		err     error
	)
	if guest := os.Getenv("DUMP_GUEST"); guest != "" {
		kind, arg, _ := strings.Cut(guest, ":")
		require.Equal(t, "mixed", kind, "DUMP_GUEST: only mixed:<n>")
		n, _ := strconv.Atoi(arg)
		dir := t.TempDir()
		id = writeGuest(t, dir, minimal_elf.ZZMixedELF(n))
		core, err = New(Config{Mode: ProverModeDevPartial, GuestsDir: dir, Profile: profile.DevPartial().WithShardSize(500000)})
		require.NoError(t, err)
	} else {
		var blocks []string
		core, id, blocks = realGuestCore(t)
		payload, err = os.ReadFile(blockPath(blocks[0]))
		require.NoError(t, err)
	}
	idx, _ := strconv.Atoi(cmp.Or(os.Getenv("PROF_SHARD"), "0"))
	sys, driver := zzCompileShardSystem(t, core.profile.ShardSize)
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

	report, err := zkcdriver.ZZColumnCopyReport(shard)
	require.NoError(t, err)
	t.Logf("shard %d, one goroutine:\n%s", idx, report)

	reps, _ := strconv.Atoi(cmp.Or(os.Getenv("COPY_REPS"), "5"))
	for _, slow := range []bool{true, false} {
		zkcdriver.ZZSlowColumnCopy = slow
		var sum time.Duration
		for range reps {
			runtime.GC()
			s := time.Now()
			driver.PrepareShard(sys, shard)
			sum += time.Since(s)
		}
		t.Logf("PrepareShard on %d cores, element by element %t: %v (mean of %d)", runtime.GOMAXPROCS(0), slow,
			(sum / time.Duration(reps)).Round(time.Millisecond), reps)
	}
	zkcdriver.ZZSlowColumnCopy = false
}
