package backend

import (
	"cmp"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"runtime/pprof"
	"slices"
	"testing"
	"time"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop"
	"github.com/stretchr/testify/require"
)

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
		// A replayed shard's columns are copied before the timer, as
		// production copies them before the prove.
		wiop.ZZPrepareReplay(sys)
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
