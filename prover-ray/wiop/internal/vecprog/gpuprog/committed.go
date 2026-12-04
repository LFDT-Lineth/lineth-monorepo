//go:build gpu

package gpuprog

import (
	"fmt"
	"unsafe"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/crypto/koalabear/gpu"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers/pcs"
)

// CommittedColumns is a [HostLeaves] Device function: the device
// copies of the columns of rt committed to the device so far, by the address
// of their host values. Built once per round, kept in the runtime.
func CommittedColumns(rt *wiop.Runtime) func(unsafe.Pointer, bool) (gpu.Buf, bool) {
	key := fmt.Sprintf("gpuprog/committed/%d", rt.CurrentRound().ID)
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
				cv := rt.PeekColumnAssignment(col)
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
