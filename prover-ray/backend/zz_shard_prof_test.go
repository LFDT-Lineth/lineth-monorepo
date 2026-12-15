package backend

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"runtime/pprof"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/LFDT-Lineth/lineth-monorepo/arithmetization/gopkg/embedded"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/crypto/koalabear/fri"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers/messagebus"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers/pcs"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/zkcdriver"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/zkcdriver/risc5"
	"github.com/stretchr/testify/require"
)

// TestZZShardProf profiles the production shard prove (full mode, default PCS).
func TestZZShardProf(t *testing.T) {
	core, id, blocks := realGuestCore(t)
	idx, _ := strconv.Atoi(cmp.Or(os.Getenv("PROF_SHARD"), "1"))
	reps, _ := strconv.Atoi(cmp.Or(os.Getenv("PROF_REPS"), "4"))
	dir := os.Getenv("PROF_DIR")

	binf, err := embedded.CompiledBinaryFile()
	require.NoError(t, err)
	bin, err := binf.MarshalBinary()
	require.NoError(t, err)
	sys := wiop.NewSystemf(wiopSystemName)
	sys.NewRound()
	driver := zkcdriver.NewZkCDriver(sys, zkcdriver.Settings{TraceRound: 1, ShardSize: core.cfg.ShardSize}, bytes.NewReader(bin))
	risc5.RegisterPublicInputs(sys)
	require.NoError(t, compilers.CompileFull(sys, compilers.ConfigureMessageBus(messagebus.WithoutSharedRandomness())))
	risc5.CheckPublicInputs(sys)
	core.sys, core.driver = sys, driver
	t.Logf("rounds %d, modules %d", len(sys.Rounds), len(sys.Modules))

	g, err := core.loadGuest(id)
	require.NoError(t, err)
	payload, err := os.ReadFile(blockPath(blocks[0]))
	require.NoError(t, err)
	inputs, err := core.encodeGuestInputs(Job{Payload: payload}, g)
	require.NoError(t, err)
	lazy, err := driver.TryTraceZkcInputs(&zkcdriver.PreReadInputs{Inputs: inputs})
	require.NoError(t, err)
	shard, err := traceShard(lazy, uint(idx))
	require.NoError(t, err)
	assign := func(rt *wiop.Runtime) { driver.AssignTraceShard(rt, shard, field.Octuplet{}) }

	// module sizes of the shard
	type mi struct {
		name       string
		rows, cols int
	}
	var mods []mi
	total := 0
	for k := range shard.Width() {
		m := shard.Module(k)
		mods = append(mods, mi{m.Name(), int(m.Height()), int(m.Width())})
		total += int(m.Height()) * int(m.Width())
	}
	slices.SortFunc(mods, func(a, b mi) int { return cmp.Compare(b.rows*b.cols, a.rows*a.cols) })
	t.Logf("shard %d of %d: %d modules, %d trace cells", idx, lazy.Len(), len(mods), total)
	for _, m := range mods[:min(20, len(mods))] {
		t.Logf("  MOD %-30s rows %8d cols %4d cells %10d %.1f%%", m.name, m.rows, m.cols, m.rows*m.cols, 100*float64(m.rows*m.cols)/float64(total))
	}

	proof, pub := sys.Prove(assign) // warm-up
	require.NoError(t, sys.Verify(proof, pub))

	// PROF_SHAPES=<file> writes the shape of every committed round (per size:
	// base and ext widths, groups) as JSON, for the GPU commit benchmark
	// (crypto/koalabear/gpu, GPU_SHAPES).
	if path := os.Getenv("PROF_SHAPES"); path != "" {
		shapes := map[int]fri.Shape{}
		wiop.ZZAfterAction = func(rt *wiop.Runtime) {
			for r := range sys.Rounds {
				if _, done := shapes[r]; done {
					continue
				}
				if st, ok := pcs.CommittedState(rt, r); ok {
					shapes[r] = st.EncodedTable.Shape()
				}
			}
		}
		sys.ProveTimed(assign)
		wiop.ZZAfterAction = nil
		b, err := json.MarshalIndent(shapes, "", " ")
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(path, b, 0o644))
		t.Logf("wrote the shapes of rounds %v to %s", slices.Sorted(maps.Keys(shapes)), path)
	}

	zzProfileProve(t, sys, assign, reps, dir)

}

// zzProfileProve proves reps times with [wiop.System.ProveTimed] and logs the
// mean time of every prover action, the per-round committed cells, and, when
// dir is set, a CPU profile in dir.
func zzProfileProve(t *testing.T, sys *wiop.System, assign func(rt *wiop.Runtime), reps int, dir string) {
	type agg struct {
		d, cpu time.Duration
		n      int
	}
	by := map[string]*agg{}
	var keys []string
	var sumTot, sumAssign, sumAdv, sumTrim time.Duration
	var pf *os.File
	var totals []time.Duration
	if dir != "" {
		var err error
		pf, err = os.Create(filepath.Join(dir, "prove.cpu.pprof"))
		require.NoError(t, err)
		require.NoError(t, pprof.StartCPUProfile(pf))
	}
	var m0, m1 runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&m0)
	for rep := range reps {
		s := time.Now()
		ad, acts, adv, trim := sys.ProveTimed(assign)
		tot := time.Since(s)
		var advTot time.Duration
		for _, d := range adv {
			advTot += d
		}
		t.Logf("REP %d: total %s  assign %s  advance %s  trim %s", rep, tot.Round(time.Millisecond), ad.Round(time.Millisecond), advTot.Round(time.Millisecond), trim.Round(time.Millisecond))
		sumTot += tot
		totals = append(totals, tot)
		sumAssign += ad
		sumAdv += advTot
		sumTrim += trim
		for _, a := range acts {
			k := fmt.Sprintf("r%d %s", a.Round, a.Name)
			if by[k] == nil {
				by[k] = &agg{}
				keys = append(keys, k)
			}
			by[k].d += a.Dur
			by[k].cpu += a.CPU
			by[k].n++
		}
	}
	runtime.ReadMemStats(&m1)
	for _, l := range wiop.ZZRoundCells {
		t.Logf("ROUND %s", l)
	}
	if os.Getenv("PROF_ROUNDS_ONLY") != "" {
		return
	}
	if pf != nil {
		pprof.StopCPUProfile()
		pf.Close()
	}
	r := time.Duration(reps)
	t.Logf("MEAN total %s  assign %s  advance %s  trim %s  alloc/rep %.2f GiB  gc/rep %.1f",
		(sumTot / r).Round(time.Millisecond), (sumAssign / r).Round(time.Millisecond), (sumAdv / r).Round(time.Millisecond), (sumTrim / r).Round(time.Millisecond),
		float64(m1.TotalAlloc-m0.TotalAlloc)/float64(reps)/(1<<30), float64(m1.NumGC-m0.NumGC)/float64(reps))
	slices.Sort(totals)
	t.Logf("MEDIAN total %s over %d reps (min %s, max %s)", totals[len(totals)/2].Round(time.Millisecond), len(totals),
		totals[0].Round(time.Millisecond), totals[len(totals)-1].Round(time.Millisecond))
	zzMinAct := 5 * time.Millisecond
	if v := os.Getenv("PROF_MIN_ACT"); v != "" {
		zzMinAct, _ = time.ParseDuration(v)
	}
	slices.SortStableFunc(keys, func(a, b string) int { return cmp.Compare(by[b].d, by[a].d) })
	for _, k := range keys {
		a := by[k]
		if a.d/r < zzMinAct {
			continue
		}
		t.Logf("  ACT %-75s wall %-7s %5.1f%%  cores %.1f  (x%d)", k, (a.d / r).Round(time.Millisecond), 100*float64(a.d)/float64(sumTot), a.cpu.Seconds()/a.d.Seconds(), a.n/reps)
	}
}
