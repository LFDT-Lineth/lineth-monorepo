package backend

import (
	"bytes"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/LFDT-Lineth/lineth-monorepo/arithmetization/gopkg/embedded"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/profile"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/zkcdriver"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop"
	"github.com/stretchr/testify/require"
)

func zzTab(t wiop.Table) string {
	var b strings.Builder
	if t.Module() != nil {
		b.WriteString(strings.TrimPrefix(t.Module().Context.Path(), "lineth-riscv/module-"))
	}
	b.WriteString("(")
	for i, e := range t.Columns {
		if i > 0 {
			b.WriteString(",")
		}
		if cv, ok := wiop.EntryView(e); ok {
			n := cv.Column.Context.Path()
			b.WriteString(n[strings.LastIndex(n, "column-")+7:])
		} else {
			b.WriteString("const")
		}
	}
	b.WriteString(")")
	if t.Selector != nil {
		n := t.Selector.Column.Context.Path()
		b.WriteString(" if " + n[strings.LastIndex(n, "column-")+7:])
	}
	return b.String()
}

// TestZZModuleQueries lists, before compilation, the lookups, range checks and
// bus entries touching the modules whose path contains MODULE.
func TestZZModuleQueries(t *testing.T) {
	want := os.Getenv("MODULE")
	binf, err := embedded.CompiledBinaryFile()
	require.NoError(t, err)
	bin, err := binf.MarshalBinary()
	require.NoError(t, err)
	sys := wiop.NewSystemf(wiopSystemName)
	sys.NewRound()
	zkcdriver.NewZkCDriver(sys, zkcdriver.Settings{TraceRound: 1, Sharding: profile.Full().WithShardSize(1 << 19).ShardingStrategy()}, bytes.NewReader(bin))
	in := func(t wiop.Table) bool { return t.Module() != nil && strings.Contains(t.Module().Context.Path(), want) }
	for _, q := range sys.TableRelations {
		for _, a := range q.A {
			for _, b := range q.B {
				if in(a) || in(b) {
					fmt.Printf("ZZQ %v %s -> %s\n", q.Kind, zzTab(a), zzTab(b))
				}
			}
		}
	}
	for _, m := range sys.Modules {
		if strings.Contains(m.Context.Path(), want) {
			for _, rc := range m.RangeChecks {
				fmt.Printf("ZZQ range %s B=%d\n", rc.String(), rc.B)
			}
		}
	}
	for _, q := range sys.MessageBuses {
		if in(q.Tab) {
			fmt.Printf("ZZQ bus %s %v %s\n", q.Handle, q.Direction, zzTab(q.Tab))
		}
	}
}
