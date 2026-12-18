//go:build gpu

package logderivativesum

import (
	"os"
	"unsafe"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/crypto/koalabear/gpu"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/utils/parallel"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/internal/vecprog"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/internal/vecprog/gpuprog"
)

// The GPU Z columns: [computeZ] on the device, with the same results bit for
// bit, under PROVER_ACCEL=gpu.

func init() {
	if os.Getenv("PROVER_ACCEL") == "gpu" {
		zAccel = gpuZ
	}
}

// zBatchBytes bounds the device memory of the planar Z rows of one batch;
// the columns of a batch are computed with a handful of host round trips
// instead of a handful per column.
const zBatchBytes = 2 << 30

func gpuZ(rt *wiop.Runtime, zCols []*wiop.Column, packed [][]wiop.Fraction, sizes []int) (zs []*wiop.ConcreteVector, cs, totals []field.Ext) {
	k := len(zCols)
	zs, cs, totals = make([]*wiop.ConcreteVector, k), make([]field.Ext, k), make([]field.Ext, k)
	for lo := 0; lo < k; {
		hi, bytes := lo, 0
		for hi < k && (hi == lo || bytes+24*sizes[hi] <= zBatchBytes) {
			bytes += 24 * sizes[hi]
			hi++
		}
		failed := deviceZ(rt, zCols[lo:hi], packed[lo:hi], sizes[lo:hi], zs[lo:hi], cs[lo:hi], totals[lo:hi])
		for _, i := range failed {
			// A Check failed: the CPU code raises the same panic.
			j := lo + i
			wz, wc, wt := computeZ(rt, packed[j], sizes[j], 0)
			zs[j], cs[j], totals[j] = &wiop.ConcreteVector{Plain: field.VecFromExt(wz)}, wc, wt
		}
		lo = hi
	}
	return zs, cs, totals
}

// deviceZ is [computeZ] on the device for the columns zCols, writing into zs,
// cs and totals; it returns the columns where a fraction has a zero
// denominator under a non-zero filter, which it leaves unset.
//
// The work of every column is queued on the one compute stream and the host
// waits three times in all: for the Check results of the programs, for the
// columns' totals, and for the upload of their averages.
func deviceZ(rt *wiop.Runtime, zCols []*wiop.Column, packed [][]wiop.Fraction, sizes []int, zs []*wiop.ConcreteVector, cs, totals []field.Ext) (failed []int) {
	k := len(zCols)
	var one field.Ext
	one.SetOne()
	// One set of leaves per size: columns of a module share their tables.
	leavesBySize := map[int]*gpuprog.HostLeaves{}
	rows := make([]gpu.Buf, k)
	progs := make([]*gpu.Program, k)
	scratchWords := 0
	defer func() {
		for i := range rows {
			rows[i].Free()
		}
		for _, l := range leavesBySize {
			l.Free()
		}
	}()
	// The programs of computeFilteredPrefixSum, rows standing for the device
	// rows, lowered concurrently as the CPU code does.
	exports := make([]vecprog.Export, k)
	parallel.Execute(k, func(start, stop int) {
		for i := start; i < stop; i++ {
			n := sizes[i]
			l := wiop.NewRowLowering(rt, n)
			b := l.B
			rowsTok := make([]field.Ext, 1)
			for _, p := range packed[i] {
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
			exports[i] = b.Compile(n, 1, 1).Export()
		}
	})
	for i := range k {
		n := sizes[i]
		ex := &exports[i]
		leaves := leavesBySize[n]
		if leaves == nil {
			leaves = gpuprog.NewHostLeaves(n)
			leaves.Device = gpuprog.CommittedColumns(rt)
			leavesBySize[n] = leaves
		}
		rows[i] = gpu.Alloc(6 * n)
		rows[i].Zero() // AddTo adds into zero rows
		dst := rows[i]
		progs[i] = gpuprog.Encode(ex, gpuprog.Resolver{
			Leaf:   leaves.Leaf,
			Cancel: func([]field.Element) gpu.Buf { panic("logderivativesum: unexpected cancellation") },
			Dst:    func([]field.Ext) gpu.Buf { return dst },
		})
		progs[i].OutsPlane = n
		scratchWords = max(scratchWords, gpu.PrefixSumScratch(6, n))
	}
	ok := make([]bool, k)
	for i, at := range gpu.RunPrograms(progs) {
		if ok[i] = at < 0; !ok[i] {
			failed = append(failed, i)
		}
	}

	// Prefix sums, sharing one scratch, then the last row of every column,
	// six planes, gathered for one download.
	scratch := gpu.Alloc(scratchWords)
	defer scratch.Free()
	last := gpu.Alloc(6 * k)
	defer last.Free()
	for i := range k {
		if !ok[i] {
			continue
		}
		n := sizes[i]
		gpu.PrefixSumWith(rows[i], n, 6, n, scratch)
		for l := range 6 {
			gpu.Copy(last.At(6*i+l), rows[i].At(l*n+n-1), 1)
		}
	}
	lastHost := make([]uint32, 6*k)
	last.Download(lastHost)
	for i := range k {
		if !ok[i] {
			continue
		}
		tw := (*[6]uint32)(unsafe.Pointer(&totals[i]))
		copy(tw[:], lastHost[6*i:6*i+6])
		var nInv field.Element
		nInv.SetUint64(uint64(sizes[i]))
		nInv.Inverse(&nInv)
		cs[i].MulByElement(&totals[i], &nInv)
	}
	cBuf := gpu.Alloc(6 * k)
	defer cBuf.Free()
	cBuf.UploadExts(cs)
	// The planar rows of a column, once laid out as AoS, are the AoS buffer
	// of the next column of the same size: every column's work is queued in
	// turn on the one stream, and the step keeps one spare buffer per size,
	// as when each column freed its rows before the next.
	spare := map[int]int{} // size -> index in rows of its spare buffer
	for i := range k {
		if !ok[i] {
			continue
		}
		n := sizes[i]
		gpu.SubRamp(rows[i], n, n, cBuf.At(6*i))
		var aos gpu.Buf
		if j, has := spare[n]; has {
			aos, rows[j] = rows[j], gpu.Buf{}
		} else {
			aos = gpu.Alloc(6 * n)
		}
		gpu.PlanarToAoS(rows[i], n, aos, n)
		spare[n] = i
		// The r3 commit takes Z from the device.
		zs[i] = gpuprog.DeviceBackedExt(rt, zCols[i], aos, n)
	}
	return failed
}
