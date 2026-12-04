//go:build gpu

package logderivativesum

import (
	"fmt"
	"os"
	"slices"
	"time"
	"unsafe"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/crypto/koalabear/gpu"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/internal/vecprog"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/internal/vecprog/gpuprog"
	"github.com/sirupsen/logrus"
)

// The GPU Z columns: [computeZ] on the device, with the same results bit for
// bit, under PROVER_ACCEL=gpu. PROVER_ACCEL_CHECK=1 also runs the CPU code
// and panics on a difference; PROVER_ACCEL_TIMING=1 logs every column.
var gpuCheck, gpuTiming bool

func init() {
	if os.Getenv("PROVER_ACCEL") == "gpu" {
		zAccel = gpuZ
		gpuCheck = os.Getenv("PROVER_ACCEL_CHECK") != ""
		gpuTiming = os.Getenv("PROVER_ACCEL_TIMING") != ""
	}
}

func gpuZ(rt *wiop.Runtime, zCol *wiop.Column, packed []wiop.Fraction, n int) (*wiop.ConcreteVector, field.Ext, field.Ext) {
	start := time.Now()
	z, c, total, ok := deviceZ(rt, zCol, packed, n)
	if !ok {
		// A Check failed: the CPU code raises the same panic.
		wz, wc, wt := computeZ(rt, packed, n, 0)
		return &wiop.ConcreteVector{Plain: field.VecFromExt(wz)}, wc, wt
	}
	if gpuCheck {
		z.Materialize()
		wz, wc, wt := computeZ(rt, packed, n, 0)
		if !slices.Equal(wz, z.Plain.AsExt()) || wc != c || wt != total {
			panic(fmt.Sprintf("logderivativesum: GPU Z column of %d rows differs from the CPU's", n))
		}
	}
	if gpuTiming {
		logrus.Infof("[gpu logderiv] Z column: n %d, %d fractions, %v", n, len(packed), time.Since(start))
	}
	return z, c, total
}

// deviceZ is [computeZ] on the device; ok is false when a fraction has a zero
// denominator under a non-zero filter.
func deviceZ(rt *wiop.Runtime, zCol *wiop.Column, packed []wiop.Fraction, n int) (z *wiop.ConcreteVector, c, total field.Ext, ok bool) {
	// The program of computeFilteredPrefixSum, rows standing for the device
	// rows.
	l := wiop.NewRowLowering(rt, n)
	b := l.B
	var one field.Ext
	one.SetOne()
	rowsTok := make([]field.Ext, 1)
	for _, p := range packed {
		den := l.Lower(p.Denominator)
		term := b.Op(vecprog.Div, l.Lower(p.Numerator), den)
		guard := b.Scalar(one, true)
		if p.Filter != nil {
			guard = l.Lower(p.Filter)
			term = b.Op(vecprog.Mul, term, guard)
		}
		b.Check(den, guard, func(int) {})
		b.AddTo(term, rowsTok)
	}
	ex := b.Compile(n, 1, 1).Export()

	leaves := gpuprog.NewHostLeaves(n)
	leaves.Device = gpuprog.CommittedColumns(rt)
	defer leaves.Free()
	rows := gpu.Alloc(6 * n)
	defer rows.Free()
	rows.Zero() // AddTo adds into zero rows
	prog := gpuprog.Encode(&ex, gpuprog.Resolver{
		Leaf:   leaves.Leaf,
		Cancel: func([]field.Element) gpu.Buf { panic("logderivativesum: unexpected cancellation") },
		Dst:    func([]field.Ext) gpu.Buf { return rows },
	})
	prog.OutsPlane = n
	if prog.Run() >= 0 {
		return nil, c, total, false
	}
	gpu.PrefixSum(rows, n, 6, n)
	last := make([]uint32, 6)
	for l := range 6 {
		rows.At(l*n + n - 1).Download(last[l : l+1])
	}
	total = field.Ext{}
	tw := (*[6]uint32)(unsafe.Pointer(&total))
	copy(tw[:], last)
	var nInv field.Element
	nInv.SetUint64(uint64(n))
	nInv.Inverse(&nInv)
	c.MulByElement(&total, &nInv)
	cBuf := gpu.Alloc(6)
	defer cBuf.Free()
	cBuf.UploadExts([]field.Ext{c})
	gpu.SubRamp(rows, n, n, cBuf)
	aos := gpu.Alloc(6 * n)
	gpu.PlanarToAoS(rows, n, aos, n)
	// The r3 commit takes Z from the device.
	return gpuprog.DeviceBackedExt(rt, zCol, aos, n), c, total, true
}
