//go:build gpu

package grandproduct

import (
	"fmt"
	"os"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/crypto/koalabear/gpu"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/internal/vecprog"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/internal/vecprog/gpuprog"
)

// The GPU grand product: the Z columns of [computePrefixProduct] on the
// device, kept there (see [gpuprog.DeviceBackedExt]), and the Result from
// their last values, under PROVER_ACCEL=gpu.

func init() {
	if os.Getenv("PROVER_ACCEL") == "gpu" {
		zsAccel = gpuZs
	}
}

// lastKey is the runtime state holding the last value of a Z column the
// device computed.
func lastKey(col *wiop.Column) string {
	return fmt.Sprintf("grandproduct/gpu-last/%d", col.Context.ID)
}

func gpuZs(rt *wiop.Runtime, entries []zEntry) ([]field.Ext, bool) {
	type devZ struct {
		e    zEntry
		n    int
		aos  gpu.Buf
		last field.Ext
	}
	var todo []devZ
	free := func() {
		for _, d := range todo {
			d.aos.Free()
		}
	}
	for _, e := range entries {
		if rt.HasColumnAssignment(e.zCol) {
			continue
		}
		n := e.zCol.Module.RuntimeSize(rt)
		if n == 0 {
			free()
			return nil, false
		}
		aos, last, ok := deviceZ(rt, e, n)
		if !ok {
			free()
			return nil, false
		}
		todo = append(todo, devZ{e: e, n: n, aos: aos, last: last})
	}
	for _, d := range todo {
		rt.AssignColumn(d.e.zCol, gpuprog.DeviceBackedExt(rt, d.e.zCol, d.aos, d.n))
		rt.SetState(lastKey(d.e.zCol), d.last)
	}
	lasts := make([]field.Ext, len(entries))
	for i, e := range entries {
		v, ok := rt.GetState(lastKey(e.zCol))
		if !ok {
			lasts = nil
			break
		}
		lasts[i] = v.(field.Ext)
	}
	return lasts, true
}

// deviceZ is [computePrefixProduct] on the device: Z of n rows, as gnark E6
// values, and its last value; ok is false on a zero denominator.
func deviceZ(rt *wiop.Runtime, e zEntry, n int) (aos gpu.Buf, last field.Ext, ok bool) {
	l := wiop.NewRowLowering(rt, n)
	b := l.B
	var one field.Ext
	one.SetOne()
	den := l.Lower(e.zDen)
	b.Check(den, b.Scalar(one, true), func(int) {})
	tok := make([]field.Ext, 1)
	b.Store(b.Op(vecprog.Div, l.Lower(e.zNum), den), tok)
	ex := b.Compile(n, 1, 1).Export()

	leaves := gpuprog.NewHostLeaves(n)
	leaves.Device = gpuprog.CommittedColumns(rt)
	defer leaves.Free()
	rows := gpu.Alloc(6 * n)
	defer rows.Free()
	prog := gpuprog.Encode(&ex, gpuprog.Resolver{
		Leaf:   leaves.Leaf,
		Cancel: func([]field.Element) gpu.Buf { panic("grandproduct: unexpected cancellation") },
		Dst:    func([]field.Ext) gpu.Buf { return rows },
	})
	prog.OutsPlane = n
	if prog.Run() >= 0 {
		return gpu.Buf{}, last, false
	}
	gpu.PrefixProduct(rows, n, n)
	aos = gpu.Alloc(6 * n)
	gpu.PlanarToAoS(rows, n, aos, n)
	lastv := make([]field.Ext, 1)
	aos.At(6 * (n - 1)).DownloadExts(lastv)
	return aos, lastv[0], true
}
