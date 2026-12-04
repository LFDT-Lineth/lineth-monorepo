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
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/utils/hugepage"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers/pcs"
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
		zAccelFlush = flushZ
		gpuCheck = os.Getenv("PROVER_ACCEL_CHECK") != ""
		gpuTiming = os.Getenv("PROVER_ACCEL_TIMING") != ""
	}
}

func gpuZ(rt *wiop.Runtime, packed []wiop.Fraction, n int) ([]field.Ext, field.Ext, field.Ext) {
	start := time.Now()
	z, c, total, ok := deviceZ(rt, packed, n)
	if !ok {
		// A Check failed: the CPU code raises the same panic.
		return computeZ(rt, packed, n, 0)
	}
	if gpuCheck {
		flushZ()
		wz, wc, wt := computeZ(rt, packed, n, 0)
		if !slices.Equal(wz, z) || wc != c || wt != total {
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
func deviceZ(rt *wiop.Runtime, packed []wiop.Fraction, n int) (z []field.Ext, c, total field.Ext, ok bool) {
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
	leaves.Device = committedColumns(rt)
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
	z = make([]field.Ext, n)
	hugepage.Advise(z)
	// Z downloads in the background until [flushZ]; the r3 commit takes it
	// from the device.
	pendingZ = append(pendingZ, aos.DownloadExtsAsync(z, func() { gpu.StashExt(z, aos) }))
	return z, c, total, true
}

// pendingZ are the Z downloads in flight; only the goroutine running the
// logderivative action touches the list.
var pendingZ []*gpu.Pending

// flushZ waits for every Z download in flight.
func flushZ() {
	for _, p := range pendingZ {
		p.Wait()
	}
	pendingZ = nil
}

// committedColumns is a [gpuprog.HostLeaves] Device function: the device
// copies of the columns of rt committed to the device so far, by the address
// of their host values. Built once per round, kept in the runtime.
func committedColumns(rt *wiop.Runtime) func(unsafe.Pointer, bool) (gpu.Buf, bool) {
	key := fmt.Sprintf("logderivativesum/gpu-committed/%d", rt.CurrentRound().ID)
	var m map[unsafe.Pointer]gpu.Buf
	if v, ok := rt.GetState(key); ok {
		m = v.(map[unsafe.Pointer]gpu.Buf)
	} else {
		m = map[unsafe.Pointer]gpu.Buf{}
		for _, rd := range rt.System.Rounds {
			for _, col := range rd.Columns {
				dcol, ok := pcs.DeviceColumn(rt, col)
				if !ok || !rt.HasColumnAssignment(col) {
					continue
				}
				src, ok := gpu.CommittedPlaintext(dcol)
				if !ok {
					continue
				}
				cv := rt.GetColumnAssignment(col)
				if cv.Plain.Len() == 0 {
					continue
				}
				var p unsafe.Pointer
				if cv.Plain.IsBase() {
					p = unsafe.Pointer(unsafe.SliceData(cv.Plain.AsBase()))
				} else {
					p = unsafe.Pointer(unsafe.SliceData(cv.Plain.AsExt()))
				}
				m[p] = src
			}
		}
		rt.SetState(key, m)
	}
	return func(p unsafe.Pointer, _ bool) (gpu.Buf, bool) {
		b, ok := m[p]
		return b, ok
	}
}
