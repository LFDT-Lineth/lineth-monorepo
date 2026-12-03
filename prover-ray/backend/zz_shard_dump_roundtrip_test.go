package backend

import (
	"bytes"
	"testing"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/backend/devmode"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop"
	"github.com/stretchr/testify/require"
)

// TestZZDumpRoundtrip checks [wiop.ZZDumpAssign] and [wiop.ZZLoadAssign] on
// the devmode system: the proof from the replayed dump has the same bytes.
func TestZZDumpRoundtrip(t *testing.T) {
	sys, err := devmode.NewSystem()
	require.NoError(t, err)
	assign := func(rt *wiop.Runtime) {
		var sum field.Element
		for i := range devmode.NumPublicInputs {
			x := field.ElemFromBase(field.NewElement(uint64(7*i + 1)))
			rt.AssignCell(sys.Rounds[0].Cells[i], x)
			v := x.AsBase()
			sum.Add(&sum, &v)
		}
		vals := make([]field.Element, devmode.ModuleSize)
		for r := range vals {
			vals[r] = sum
		}
		rt.AssignColumn(sys.Rounds[0].Columns[0], &wiop.ConcreteVector{Plain: field.VecFromBase(vals)})
	}
	var buf bytes.Buffer
	require.NoError(t, wiop.ZZDumpAssign(sys, assign, nil, &buf))
	replay, err := wiop.ZZLoadAssign(sys, nil, &buf)
	require.NoError(t, err)
	p1, pub1 := sys.Prove(assign)
	p2, pub2 := sys.Prove(replay)
	require.NoError(t, sys.Verify(p2, pub2))
	require.Equal(t, zzProofBytes(t, sys, p1, pub1), zzProofBytes(t, sys, p2, pub2))
}
