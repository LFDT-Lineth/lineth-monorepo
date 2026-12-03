//go:build gpu

package gpu

import (
	"cmp"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/crypto/koalabear/fri"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/stretchr/testify/require"
)

// sizeSpec is one size of a synthetic round: plaintext 2^log, widths, and
// how many groups (modules) its columns split into.
type sizeSpec struct{ log, base, ext, groups int }

// syntheticShapes are the commit rounds of one 500k-instruction shard, with
// the committed cell totals of the single-shard profile (r1 252M base cells,
// r3 228M and r4 318M base cells as extension columns) spread over the
// module sizes by guess, grouped by module. GPU_SHAPES replaces them with a
// real shard's shapes (backend TestZZShardProf, PROF_SHAPES).
var syntheticShapes = map[string][]sizeSpec{
	"r1": {{19, 300, 0, 20}, {18, 250, 0, 20}, {17, 150, 0, 15}, {16, 100, 0, 10}, {15, 80, 0, 10},
		{14, 60, 0, 8}, {13, 40, 0, 5}, {12, 40, 0, 5}, {11, 30, 0, 4}, {10, 30, 0, 4}},
	"r3": {{19, 0, 50, 20}, {18, 0, 30, 15}, {17, 0, 20, 10}, {16, 0, 15, 8}, {15, 0, 10, 5}},
	"r4": {{19, 0, 70, 20}, {18, 0, 45, 20}, {17, 0, 25, 15}, {16, 0, 15, 10}, {15, 0, 10, 5}},
}

func shapeFromSpec(specs []sizeSpec) fri.Shape {
	top := 0
	for _, s := range specs {
		top = max(top, s.log)
	}
	shape := make(fri.Shape, top+1)
	ord := 0
	for _, s := range specs {
		sh := fri.SizedShape{BaseWidth: s.base, ExtWidth: s.ext}
		// split base and ext columns evenly over the groups
		for g := range s.groups {
			b := s.base*(g+1)/s.groups - s.base*g/s.groups
			e := s.ext*(g+1)/s.groups - s.ext*g/s.groups
			if b+e == 0 {
				continue
			}
			sh.Groups = append(sh.Groups, fri.GroupShape{BaseWidth: b, ExtWidth: e, Ordinal: ord})
			ord++
		}
		shape[s.log] = sh
	}
	return shape
}

// tableOfShape fills a table of the given shape with random field elements,
// in parallel.
func tableOfShape(shape fri.Shape) fri.MultiSizeTable {
	table := make(fri.MultiSizeTable, len(shape))
	var fills []func()
	for i, s := range shape {
		n := 1 << i
		table[i].Groups = s.Groups
		for range s.BaseWidth {
			col := make([]field.Element, n)
			table[i].Base = append(table[i].Base, col)
			fills = append(fills, func() { fillRandom(unsafe.Slice((*uint32)(unsafe.Pointer(&col[0])), n)) })
		}
		for range s.ExtWidth {
			col := make([]field.Ext, n)
			table[i].Ext = append(table[i].Ext, col)
			fills = append(fills, func() { fillRandom(unsafe.Slice((*uint32)(unsafe.Pointer(&col[0])), 6*n)) })
		}
	}
	var wg sync.WaitGroup
	ch := make(chan func())
	for range runtime.GOMAXPROCS(0) {
		wg.Go(func() {
			for f := range ch {
				f()
			}
		})
	}
	for _, f := range fills {
		ch <- f
	}
	close(ch)
	wg.Wait()
	return table
}

// fillRandom writes values below p, which are valid Montgomery forms.
func fillRandom(v []uint32) {
	rng := rand.New(rand.NewPCG(rand.Uint64(), rand.Uint64()))
	for i := range v {
		v[i] = uint32(rng.Uint64N(2130706433))
	}
}

func cells(shape fri.Shape) (base, ext int) {
	for i, s := range shape {
		base += s.BaseWidth << i
		ext += s.ExtWidth << i
	}
	return
}

func median(d []time.Duration) time.Duration {
	s := slices.Clone(d)
	slices.Sort(s)
	return s[len(s)/2]
}

func ms(d time.Duration) string { return fmt.Sprintf("%.1f", float64(d.Microseconds())/1000) }

// TestZZCommitBench measures the device commit of one shard's rounds against
// the CPU commit on this machine, and the host-device transfer rates.
//
//	make -C crypto/koalabear/gpu
//	GPU_BENCH=1 [GPU_SHAPES=shapes.json] [GPU_REPS=7] [GPU_OUT=file.md] \
//	  go test -tags gpu ./crypto/koalabear/gpu -run TestZZCommitBench -v -timeout 0
func TestZZCommitBench(t *testing.T) {
	if os.Getenv("GPU_BENCH") == "" {
		t.Skip("set GPU_BENCH=1")
	}
	reps, _ := strconv.Atoi(cmp.Or(os.Getenv("GPU_REPS"), "7"))
	cpuReps, _ := strconv.Atoi(cmp.Or(os.Getenv("GPU_CPU_REPS"), "5"))
	var out strings.Builder
	logf := func(format string, a ...any) {
		s := fmt.Sprintf(format, a...)
		t.Log(s)
		out.WriteString(s + "\n")
	}

	shapes := map[string]fri.Shape{}
	source := "synthetic (cell totals of the single-shard profile, guessed size spread)"
	if path := os.Getenv("GPU_SHAPES"); path != "" {
		b, err := os.ReadFile(path)
		require.NoError(t, err)
		var byRound map[int]fri.Shape
		require.NoError(t, json.Unmarshal(b, &byRound))
		for r, s := range byRound {
			// drop trailing empty sizes
			for len(s) > 0 && s[len(s)-1].BaseWidth+s[len(s)-1].ExtWidth == 0 {
				s = s[:len(s)-1]
			}
			if len(s) > 0 {
				shapes[fmt.Sprintf("r%d", r)] = s
			}
		}
		source = path
	} else {
		for r, specs := range syntheticShapes {
			shapes[r] = shapeFromSpec(specs)
		}
	}
	rounds := slices.Sorted(func(yield func(string) bool) {
		for r := range shapes {
			if !yield(r) {
				return
			}
		}
	})
	if only := os.Getenv("GPU_ROUNDS"); only != "" {
		rounds = slices.DeleteFunc(rounds, func(r string) bool { return !slices.Contains(strings.Split(only, ","), r) })
	}

	logf("device: %s; host: %d CPUs (GOMAXPROCS)", DeviceName(), runtime.GOMAXPROCS(0))
	logf("shapes: %s; %d reps on the GPU, %d on the CPU, medians", source, reps, cpuReps)
	logf("")

	// Transfers.
	{
		const size = 1 << 30
		dev := alloc(size)
		pinned := allocPinned(size)
		pageable := make([]byte, size)
		for i := range pageable {
			pageable[i] = byte(i)
		}
		var hp, hpg, dp, dpg []time.Duration
		for range reps {
			s := time.Now()
			h2d(dev, 0, pinned.ptr, size, streamCopy)
			syncStream(streamCopy)
			hp = append(hp, time.Since(s))
			s = time.Now()
			h2dSync(dev, 0, unsafe.Pointer(&pageable[0]), size)
			hpg = append(hpg, time.Since(s))
			s = time.Now()
			d2h(pinned.ptr, dev, 0, size, streamCopy)
			syncStream(streamCopy)
			dp = append(dp, time.Since(s))
			s = time.Now()
			d2hSync(unsafe.Pointer(&pageable[0]), dev, 0, size)
			dpg = append(dpg, time.Since(s))
		}
		gbs := func(d time.Duration) string { return fmt.Sprintf("%.1f GB/s", float64(size)/d.Seconds()/1e9) }
		logf("1 GiB transfer | pinned | pageable")
		logf("---|---|---")
		logf("host to device | %s ms (%s) | %s ms (%s)", ms(median(hp)), gbs(median(hp)), ms(median(hpg)), gbs(median(hpg)))
		logf("device to host | %s ms (%s) | %s ms (%s)", ms(median(dp)), gbs(median(dp)), ms(median(dpg)), gbs(median(dpg)))
		logf("")
		dev.free()
		pinned.free()
	}

	type modeT struct {
		name string
		opt  Options
	}
	modes := []modeT{
		{"pageable, blocking uploads", Options{}},
		{"pinned, uploads overlapped", Options{Pinned: true}},
		{"pinned, phased (breakdown)", Options{Pinned: true, Phased: true}},
		{"pinned, overlapped + copy back", Options{Pinned: true, CopyBack: true}},
	}
	var ws Workspace
	defer ws.Free()
	totals := map[string]time.Duration{}
	var cpuTotal time.Duration
	for _, r := range rounds {
		shape := shapes[r]
		b, e := cells(shape)
		table := tableOfShape(shape)
		logf("### %s: %d sizes, base cells %dM, ext cells %dM (x6 = %dM)", r, len(shape), b>>20, e>>20, 6*e>>20)
		logf("")

		// CPU reference, and the root to check against.
		enc := encodersFor(table)
		var cpu []time.Duration
		var want field.Octuplet
		for range cpuReps {
			runtime.GC()
			s := time.Now()
			st := fri.Commit(enc, table)
			cpu = append(cpu, time.Since(s))
			want = st.Tree.Nodes[0]
			st.Release()
		}
		if cpuReps > 0 {
			cpuTotal += median(cpu)
		}

		logf("mode | pack | upload | encode | leaves | tree | copy back | total (ms)")
		logf("---|---|---|---|---|---|---|---")
		if cpuReps > 0 {
			logf("CPU fri.Commit, this host | | | | | | | %s", ms(median(cpu)))
		}
		var split string
		for _, m := range modes {
			root, _, err := ws.Commit(table, m.opt) // warm-up
			require.NoError(t, err)
			if cpuReps > 0 {
				require.Equal(t, want, root, "%s %s: root differs from the CPU's", r, m.name)
			}
			want = root
			var ts []Timings
			for range reps {
				root, tm, err := ws.Commit(table, m.opt)
				require.NoError(t, err)
				require.Equal(t, want, root)
				ts = append(ts, tm)
			}
			col := func(f func(Timings) time.Duration) time.Duration {
				d := make([]time.Duration, len(ts))
				for i := range ts {
					d[i] = f(ts[i])
				}
				return median(d)
			}
			total := col(func(t Timings) time.Duration { return t.Total })
			totals[m.name] += total
			cell := func(f func(Timings) time.Duration) string {
				d := col(f)
				if d == 0 {
					return ""
				}
				return ms(d)
			}
			if m.opt.Phased {
				split = fmt.Sprintf("encode split: bit-reversed copy %s, inverse NTT + twist %s, forward NTT %s ms",
					ms(col(func(t Timings) time.Duration { return t.Spread })),
					ms(col(func(t Timings) time.Duration { return t.INTT })),
					ms(col(func(t Timings) time.Duration { return t.NTT })))
			}
			logf("GPU %s | %s | %s | %s | %s | %s | %s | %s", m.name,
				cell(func(t Timings) time.Duration { return t.Pack }),
				cell(func(t Timings) time.Duration { return t.Upload }),
				cell(func(t Timings) time.Duration { return t.Encode }),
				cell(func(t Timings) time.Duration { return t.Leaves }),
				cell(func(t Timings) time.Duration { return t.Tree }),
				cell(func(t Timings) time.Duration { return t.CopyBack }),
				ms(total))
		}
		logf("")
		logf("%s", split)
		logf("")
		if cpuReps > 0 {
			logf("roots equal to the CPU's: yes")
		}
		logf("")
	}
	logf("### all rounds")
	logf("")
	logf("mode | total (ms)")
	logf("---|---")
	logf("CPU fri.Commit, this host | %s", ms(cpuTotal))
	for _, m := range modes {
		logf("GPU %s | %s", m.name, ms(totals[m.name]))
	}
	if path := os.Getenv("GPU_OUT"); path != "" {
		require.NoError(t, os.WriteFile(path, []byte(out.String()), 0o644))
	}
}
