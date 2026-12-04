//go:build gpu

package gpuprog

import (
	"fmt"
	"os"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"unsafe"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/crypto/koalabear/gpu"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/utils/hugepage"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers/pcs"
	"github.com/sirupsen/logrus"
)

// DeviceBackedExt returns the values of the full-size extension column col,
// n rows that aos holds as gnark E6 values, as a device-backed column (see
// [wiop.NewDeviceBackedVector]); it takes ownership of aos. The commit of col
// reads aos (see [gpu.StashExtShared]) and frees it; a reader of the host
// values downloads them from aos, or from the committed plaintext once the
// commit has run; a reader of single values (an endpoint opening) downloads
// only those.
func DeviceBackedExt(rt *wiop.Runtime, col *wiop.Column, aos gpu.Buf, n int) *wiop.ConcreteVector {
	host, unmap := untouchedExt(n)
	var (
		mu   sync.Mutex
		live = true // aos not freed yet
	)
	free := func() {
		mu.Lock()
		defer mu.Unlock()
		if live {
			aos.Free()
			live = false
		}
	}
	// source returns where the values are: aos, or the committed plaintext
	// once the commit freed aos. The caller holds mu.
	source := func() gpu.Buf {
		if live {
			return aos
		}
		if dcol, ok := pcs.DeviceColumn(rt, col); ok && 1<<dcol.SizeLog2 == n && dcol.IsExt {
			if src, ok := gpu.CommittedPlaintext(dcol); ok {
				return src
			}
		}
		panic(fmt.Sprintf("gpuprog: the device copy of %q is gone", col.Context.Path()))
	}
	fill := func() {
		mu.Lock()
		defer mu.Unlock()
		hugepage.Advise(host)
		source().DownloadExts(host)
		if fillTiming {
			logrus.Infof("[gpu device-backed] %q, %d rows, downloaded (%d so far)", col.Context.Path(), n, fills.Add(1))
		}
	}
	cv := wiop.NewDeviceBackedVector(field.VecFromExt(host), fill, func() {
		gpu.UnstashShared(host)
		free()
	})
	cv.SetElementReader(func(i int) field.Ext {
		mu.Lock()
		defer mu.Unlock()
		v := make([]field.Ext, 1)
		source().At(6 * i).DownloadExts(v)
		return v[0]
	})
	gpu.StashExtShared(host, aos, cv.Materialize, free)
	if unmap != nil {
		runtime.AddCleanup(cv, func(struct{}) { unmap() }, struct{}{})
	}
	return cv
}

// untouchedExt returns n extension values, all zero, for a host column that
// is usually never written: anonymous memory costs nothing until touched,
// where a large Go allocation reusing freed heap is zeroed up front (hundreds
// of milliseconds for the shares of a prove). unmap, when not nil, releases
// it; the caller runs it once nothing references the values.
func untouchedExt(n int) (v []field.Ext, unmap func()) {
	const minBytes = 1 << 20
	size := n * int(unsafe.Sizeof(field.Ext{}))
	if size < minBytes {
		return make([]field.Ext, n), nil
	}
	mem, err := syscall.Mmap(-1, 0, size, syscall.PROT_READ|syscall.PROT_WRITE, syscall.MAP_ANON|syscall.MAP_PRIVATE)
	if err != nil {
		return make([]field.Ext, n), nil
	}
	v = unsafe.Slice((*field.Ext)(unsafe.Pointer(unsafe.SliceData(mem))), n)
	return v, func() { _ = syscall.Munmap(mem) }
}

var (
	fillTiming = os.Getenv("PROVER_ACCEL_TIMING") != ""
	fills      atomic.Int64
)
