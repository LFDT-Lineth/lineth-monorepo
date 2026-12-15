package backend

import (
	"cmp"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop"
	"github.com/stretchr/testify/require"
)

// errZZCellsDone stops the prover once the module sizes are known.
var errZZCellsDone = fmt.Errorf("zz cells: sizes known")

// TestZZShardCells reports the committed cells of a dumped shard, per round
// and per module, from the module sizes once the trace round is assigned. It
// does not prove, so it works for dumps without a golden proof:
//
//	DUMP_NAME=fib-shard0 DUMP_DIR=/home/ubuntu/gpu-proving/shards [INSTRUCTIONS=500000] \
//	  go test ./backend -run TestZZShardCells -v -timeout 0
func TestZZShardCells(t *testing.T) {
	dumpPath, _, shardSize := zzDumpPaths(t)
	instr, _ := strconv.Atoi(cmp.Or(os.Getenv("INSTRUCTIONS"), strconv.Itoa(int(shardSize))))
	sys, _ := zzCompileShardSystem(t, shardSize)
	f, err := os.Open(dumpPath)
	require.NoError(t, err)
	assign, err := wiop.ZZLoadAssign(sys, zzTraceInput, f)
	require.NoError(t, err)
	require.NoError(t, f.Close())

	type mod struct {
		name       string
		size, cols int // r1 base columns
		base, ext  [8]int
	}
	var mods map[string]*mod
	wiop.ZZAfterAction = func(rt *wiop.Runtime) {
		if rt.CurrentRound().ID < 1 {
			return
		}
		// The sizes are known once the trace is assigned: try after every
		// action from round 1 on (RuntimeSize panics before).
		ok := func() (ok bool) {
			defer func() {
				if recover() != nil {
					ok = false
				}
			}()
			for _, r := range sys.Rounds {
				for _, c := range r.Columns {
					c.Module.RuntimeSize(rt)
				}
			}
			return true
		}()
		if !ok {
			return
		}
		mods = map[string]*mod{}
		for _, r := range sys.Rounds {
			for _, c := range r.Columns {
				name := c.Module.Context.Path()
				m := mods[name]
				if m == nil {
					m = &mod{name: name, size: c.Module.RuntimeSize(rt)}
					mods[name] = m
				}
				n := c.Module.RuntimeSize(rt)
				if c.IsExtension {
					m.ext[r.ID] += n
				} else {
					m.base[r.ID] += n
					if r.ID == 1 {
						m.cols++
					}
				}
			}
		}
		for _, c := range sys.Rounds[1].Columns {
			n := c.Context.Path()
			if !strings.HasSuffix(n, "/column-$exec") && !strings.HasSuffix(n, "/column-$exec_read") &&
				!strings.HasSuffix(n, "/column-$exec_write") && !strings.HasSuffix(n, "module-interpreter_a/column-$ret") {
				continue
			}
			if !rt.HasColumnAssignment(c) || !rt.PeekColumnAssignment(c).HostReady() {
				continue
			}
			ones := 0
			for _, x := range rt.PeekColumnAssignment(c).Plain.AsBase() {
				if !x.IsZero() {
					ones++
				}
			}
			t.Logf("active rows %-70s %d", n, ones)
		}
		panic(errZZCellsDone)
	}
	defer func() { wiop.ZZAfterAction = nil }()
	func() {
		defer func() {
			if v := recover(); v != nil && v != errZZCellsDone {
				panic(v)
			}
		}()
		sys.ProveTimed(assign)
	}()
	require.NotNil(t, mods, "the prover stopped before the module sizes were known")

	var tot [8]int // base-field cells per round, extension cells counted 6 times
	l := make([]*mod, 0, len(mods))
	for _, m := range mods {
		l = append(l, m)
		for r := range tot {
			tot[r] += m.base[r] + 6*m.ext[r]
		}
	}
	slices.SortFunc(l, func(a, b *mod) int { return cmp.Compare(b.base[1], a.base[1]) })
	all := 0
	for r, c := range tot {
		if c > 0 {
			t.Logf("round %d: %11d base-field cells, %7.1f per instruction", r, c, float64(c)/float64(instr))
			all += c
		}
	}
	t.Logf("all rounds: %d base-field cells, %.1f per instruction (%d instructions)", all, float64(all)/float64(instr), instr)
	t.Logf("r1 trace by module (rows padded to the module size):")
	for _, m := range l[:min(25, len(l))] {
		t.Logf("  %-45s rows %8d  cols %4d  r1 cells %10d (%5.1f/instr)  r3+r4 %10d", m.name, m.size, m.cols, m.base[1],
			float64(m.base[1])/float64(instr), 6*(m.ext[3]+m.ext[4])+m.base[3]+m.base[4])
	}
}
