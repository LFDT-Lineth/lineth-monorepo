//go:build gpu

package gpu

/*
#cgo CFLAGS: -I/usr/local/cuda/include
#include <stdlib.h>
#include <cuda_runtime_api.h>
#include <cuda_profiler_api.h>
#include <nvtx3/nvToolsExt.h>
static unsigned long long zzRangeStart(const char* s) { return nvtxRangeStartA(s); }
static void zzRangeEnd(unsigned long long id) { nvtxRangeEnd(id); }
*/
import "C"

import "unsafe"

// ZZProfilerStart and ZZProfilerStop bracket the part of a run that Nsight
// Systems records (nsys profile -c cudaProfilerApi). Stop also flushes the
// trace, which a Go program never does on exit (profiling only).
func ZZProfilerStart() { C.cudaProfilerStart() }

// ZZProfilerStop: see [ZZProfilerStart].
func ZZProfilerStop() { C.cudaDeviceSynchronize(); C.cudaProfilerStop() }

// ZZRange opens a process-wide NVTX range (start/end, not push/pop: a
// goroutine may change OS thread) named name and returns the function that
// closes it (profiling only).
func ZZRange(name string) func() {
	s := C.CString(name)
	id := C.zzRangeStart(s)
	C.free(unsafe.Pointer(s))
	return func() { C.zzRangeEnd(id) }
}
