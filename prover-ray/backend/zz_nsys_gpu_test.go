//go:build gpu

package backend

import (
	"cmp"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/crypto/koalabear/gpu"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop"
	"github.com/stretchr/testify/require"
)

// TestZZShardNsys proves a dumped shard under Nsight Systems: one warm-up
// prove, then PROF_REPS proves inside a cudaProfilerStart/Stop range, with an
// NVTX range per prover action. Run with PROVER_ACCEL=gpu and
//
//	nsys profile -t cuda,nvtx -s none --cpuctxsw=none -c cudaProfilerApi <test binary> -test.run TestZZShardNsys
func TestZZShardNsys(t *testing.T) {
	dumpPath, _, shardSize := zzDumpPaths(t)
	sys, _ := zzCompileShardSystem(t, shardSize)
	f, err := os.Open(dumpPath)
	require.NoError(t, err)
	replay, err := wiop.ZZLoadAssign(sys, zzTraceInput, f)
	require.NoError(t, err)
	require.NoError(t, f.Close())
	reps, _ := strconv.Atoi(cmp.Or(os.Getenv("PROF_REPS"), "3"))
	wiop.ZZPrepareReplay(sys)
	sys.ProveTimed(replay)
	wiop.ZZActionRange = gpu.ZZRange
	defer func() { wiop.ZZActionRange = nil }()
	for rep := range reps {
		wiop.ZZPrepareReplay(sys)
		gpu.ZZProfilerStart()
		end := gpu.ZZRange("prove")
		s := time.Now()
		sys.ProveTimed(replay)
		d := time.Since(s)
		end()
		gpu.ZZProfilerStop()
		t.Logf("rep %d: prove %v", rep, d.Round(time.Millisecond))
	}
}
