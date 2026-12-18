package wiop

import (
	"context"
	"fmt"
	"runtime/pprof"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
)

// ActionTiming is the wall and CPU time of one prover action (profiling only).
type ActionTiming struct {
	Round int
	Name  string
	Dur   time.Duration
	CPU   time.Duration
}

func cpuNow() time.Duration {
	var ru syscall.Rusage
	_ = syscall.Getrusage(syscall.RUSAGE_SELF, &ru)
	return time.Duration(ru.Utime.Nano() + ru.Stime.Nano())
}

// ZZRoundCells describes each round's columns after ProveTimed.
var ZZRoundCells []string

// ProveTimed runs the prover loop of Prove, labelling each action for pprof.
// ZZAfterAction, if set, runs after every prover action of [System.ProveTimed].
var ZZAfterAction func(rt *Runtime)

// ZZActionRange, if set, opens a range named after each prover action of
// [System.ProveTimed] and returns the function that closes it (for NVTX).
var ZZActionRange func(label string) func()

func zzRange(label string) func() {
	if ZZActionRange == nil {
		return func() {}
	}
	return ZZActionRange(label)
}

func (sys *System) ProveTimed(assign func(rt *Runtime)) (assignDur time.Duration, acts []ActionTiming, advance []time.Duration, trim time.Duration) {
	rt := NewRuntime(sys)
	s := time.Now()
	end := zzRange("assign")
	pprof.Do(context.Background(), pprof.Labels("act", "assign"), func(context.Context) { assign(rt) })
	end()
	assignDur = time.Since(s)
	for rt.currentRound.ID < len(sys.Rounds) {
		for _, a := range rt.CurrentRound().ProverActions {
			s, c := time.Now(), cpuNow()
			name := strings.TrimPrefix(fmt.Sprintf("%T", a), "*")
			lbl := fmt.Sprintf("r%d.%s", rt.currentRound.ID, name)
			end := zzRange(lbl)
			pprof.Do(context.Background(), pprof.Labels("act", lbl), func(context.Context) { a.Run(rt) })
			end()
			acts = append(acts, ActionTiming{rt.currentRound.ID, name, time.Since(s), cpuNow() - c})
			if ZZAfterAction != nil {
				ZZAfterAction(rt)
			}
		}
		if rt.currentRound.ID == sys.DynamicSizeRound {
			if err := rt.CheckMinRuntimeSizes(); err != nil {
				panic(err)
			}
		}
		if rt.currentRound.ID == len(sys.Rounds)-1 {
			break
		}
		s := time.Now()
		end := zzRange(fmt.Sprintf("r%d.AdvanceRound", rt.currentRound.ID))
		pprof.Do(context.Background(), pprof.Labels("act", fmt.Sprintf("r%d.AdvanceRound", rt.currentRound.ID)), func(context.Context) { rt.AdvanceRound() })
		end()
		advance = append(advance, time.Since(s))
	}
	ZZRoundCells = ZZRoundCells[:0]
	for _, r := range sys.Rounds {
		var base, ext, ncol int
		for _, c := range r.Columns {
			n := c.Module.RuntimeSize(rt)
			ncol++
			if c.IsExtension {
				ext += n
			} else {
				base += n
			}
		}
		if r.ID == 4 {
			zeroCols, zeroCells := 0, 0
			byRatio := map[string][2]int{}
			for _, c := range r.Columns {
				a := run(rt, c)
				name := c.Context.Path()
				key := name[strings.LastIndex(name, "/")+1:]
				if i := strings.LastIndex(key, "-s"); i > 0 {
					key = key[:i]
				}
				v := byRatio[key]
				v[0] += c.Module.RuntimeSize(rt)
				if a {
					zeroCols++
					zeroCells += c.Module.RuntimeSize(rt)
					v[1] += c.Module.RuntimeSize(rt)
				}
				byRatio[key] = v
			}
			ZZRoundCells = append(ZZRoundCells, fmt.Sprintf("r4 zero share columns: %d, ext cells %d; by ratio (cells, zero cells): %v", zeroCols, zeroCells, byRatio))
		}
		if r.ID == 3 || r.ID == 4 {
			type mc struct {
				cells, cols int
				ratios      map[string]int
			}
			by := map[string]*mc{}
			for _, c := range r.Columns {
				mn := c.Module.Context.Path()
				if by[mn] == nil {
					by[mn] = &mc{ratios: map[string]int{}}
				}
				by[mn].cells += c.Module.RuntimeSize(rt)
				by[mn].cols++
				name := c.Context.Path()
				key := name[strings.LastIndex(name, "/")+1:]
				if i := strings.LastIndex(key, "-s"); i > 0 && r.ID == 4 {
					key = key[:i]
				} else if r.ID == 3 {
					key = "z"
				}
				by[mn].ratios[key]++
			}
			type kv struct {
				k string
				v *mc
			}
			var l []kv
			for k, v := range by {
				l = append(l, kv{k, v})
			}
			sort.Slice(l, func(i, j int) bool { return l[i].v.cells > l[j].v.cells })
			for _, e := range l[:min(12, len(l))] {
				ZZRoundCells = append(ZZRoundCells, fmt.Sprintf("  r%d %-40s ext cells %9d cols %3d %v", r.ID, e.k, e.v.cells, e.v.cols, e.v.ratios))
			}
		}
		ZZRoundCells = append(ZZRoundCells, fmt.Sprintf("r%d: %d cols, base cells %d, ext cells %d (x6 = %d)", r.ID, ncol, base, ext, 6*ext))
	}
	rt.ReleaseDeviceCopies()
	s = time.Now()
	field.TrimPools()
	trim = time.Since(s)
	return
}

func run(rt *Runtime, c *Column) bool {
	if !rt.HasColumnAssignment(c) {
		return false
	}
	cv := rt.PeekColumnAssignment(c)
	if !cv.HostReady() {
		return false // device-backed: not read for the statistics
	}
	v := cv.Plain
	if v.IsBase() {
		for _, x := range v.AsBase() {
			if !x.IsZero() {
				return false
			}
		}
		return true
	}
	for _, x := range v.AsExt() {
		if !x.IsZero() {
			return false
		}
	}
	return true
}
