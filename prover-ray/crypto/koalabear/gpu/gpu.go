//go:build gpu

package gpu

/*
#cgo CFLAGS: -I${SRCDIR}/cuda
#cgo LDFLAGS: -L${SRCDIR}/cuda/build -lkbgpu -L/usr/local/cuda/lib64 -lcudart_static -ldl -lrt -lpthread -lstdc++
#include "kb.h"
*/
import "C"

import (
	"errors"
	"fmt"
	"sync"
	"time"
	"unsafe"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	gposeidon2 "github.com/consensys/gnark-crypto/field/koalabear/poseidon2"
	"github.com/consensys/gnark-crypto/field/koalabear/fft"
)

// Streams of the library: copies and compute run on separate streams so that
// uploads overlap the encoding.
const (
	streamCopy    = 0
	streamCompute = 1
)

func call(rc C.int) error {
	if rc != 0 {
		return errors.New("gpu: " + C.GoString(C.kb_last_error()))
	}
	return nil
}

func must(rc C.int) {
	if err := call(rc); err != nil {
		panic(err)
	}
}

var (
	initOnce sync.Once
	initErr  error
)

// Init sets up the device: streams and the Poseidon2 constants. It is called
// by every entry point; calling it first only moves the cost.
func Init() error {
	initOnce.Do(func() {
		if initErr = call(C.kb_init()); initErr != nil {
			return
		}
		rk, diag := poseidon2Constants()
		initErr = call(C.kb_set_constants((*C.uint32_t)(&rk[0]), (*C.uint32_t)(&diag[0])))
	})
	return initErr
}

// DeviceName describes the device in use.
func DeviceName() string {
	if err := Init(); err != nil {
		return err.Error()
	}
	var buf [256]C.char
	must(C.kb_device_name(&buf[0], C.int(len(buf))))
	return C.GoString(&buf[0])
}

// poseidon2Constants returns gnark-crypto's width-16 (6 full, 21 partial)
// round keys flattened to 27 rows of 16 (a partial round's single key in
// entry 0), and the internal-matrix diagonal, all in Montgomery form.
func poseidon2Constants() (rk [27 * 16]uint32, diag [16]uint32) {
	params := gposeidon2.NewParameters(16, 6, 21)
	if len(params.RoundKeys) != 27 {
		panic(fmt.Sprintf("gpu: %d Poseidon2 rounds, want 27", len(params.RoundKeys)))
	}
	for r, keys := range params.RoundKeys {
		partial := r >= 3 && r < 24
		if (partial && len(keys) != 1) || (!partial && len(keys) != 16) {
			panic(fmt.Sprintf("gpu: round %d has %d keys", r, len(keys)))
		}
		for i, k := range keys {
			rk[r*16+i] = k[0]
		}
	}
	// diag16 of gnark-crypto's matMulInternalInPlace:
	// [-2, 1, 2, 1/2, 3, 4, -1/2, -3, -4, 1/2^8, 1/8, 1/2^24, -1/2^8, -1/8, -1/16, -1/2^24]
	pow2inv := func(k uint64) field.Element {
		var e field.Element
		e.SetUint64(1 << k)
		e.Inverse(&e)
		return e
	}
	small := func(v int64) field.Element {
		var e field.Element
		if v < 0 {
			e.SetUint64(uint64(-v))
			e.Neg(&e)
		} else {
			e.SetUint64(uint64(v))
		}
		return e
	}
	neg := func(e field.Element) field.Element { e.Neg(&e); return e }
	d := [16]field.Element{
		small(-2), small(1), small(2), pow2inv(1), small(3), small(4), neg(pow2inv(1)), small(-3),
		small(-4), pow2inv(8), pow2inv(3), pow2inv(24), neg(pow2inv(8)), neg(pow2inv(3)), neg(pow2inv(4)), neg(pow2inv(24)),
	}
	for i := range d {
		diag[i] = d[i][0]
	}
	return rk, diag
}

// devBuf is a device allocation.
type devBuf struct {
	ptr   unsafe.Pointer
	bytes int
}

func alloc(bytes int) devBuf {
	var p unsafe.Pointer
	if bytes == 0 {
		return devBuf{}
	}
	must(C.kb_malloc(&p, C.size_t(bytes)))
	return devBuf{ptr: p, bytes: bytes}
}

func (b *devBuf) free() {
	if b.ptr != nil {
		must(C.kb_free(b.ptr))
		b.ptr = nil
	}
}

// u32 returns the device address of the i-th 32-bit word of b.
func (b devBuf) u32(i int) *C.uint32_t {
	return (*C.uint32_t)(unsafe.Add(b.ptr, 4*i))
}

// addr is the device address of the i-th 32-bit word, as a plain integer to
// store in device pointer tables.
func (b devBuf) addr(i int) uint64 { return uint64(uintptr(b.ptr)) + 4*uint64(i) }

// hostBuf is pinned (page-locked) host memory.
type hostBuf struct {
	ptr   unsafe.Pointer
	bytes int
}

func allocPinned(bytes int) hostBuf {
	var p unsafe.Pointer
	must(C.kb_host_alloc(&p, C.size_t(bytes)))
	return hostBuf{ptr: p, bytes: bytes}
}

func (h *hostBuf) free() {
	if h.ptr != nil {
		must(C.kb_host_free(h.ptr))
		h.ptr = nil
	}
}

func (h hostBuf) words() []uint32 { return unsafe.Slice((*uint32)(h.ptr), h.bytes/4) }

func h2d(dst devBuf, off int, src unsafe.Pointer, bytes int, stream int) {
	must(C.kb_h2d(unsafe.Add(dst.ptr, off), src, C.size_t(bytes), C.int(stream)))
}

func h2dSync(dst devBuf, off int, src unsafe.Pointer, bytes int) {
	must(C.kb_h2d_sync(unsafe.Add(dst.ptr, off), src, C.size_t(bytes)))
}

func d2hSync(dst unsafe.Pointer, src devBuf, off int, bytes int) {
	must(C.kb_d2h_sync(dst, unsafe.Add(src.ptr, off), C.size_t(bytes)))
}

func d2h(dst unsafe.Pointer, src devBuf, off int, bytes int, stream int) {
	must(C.kb_d2h(dst, unsafe.Add(src.ptr, off), C.size_t(bytes), C.int(stream)))
}

func syncStream(s int) { must(C.kb_sync(C.int(s))) }
func syncDevice()      { must(C.kb_device_sync()) }
func wait(waiter, signaler int) {
	must(C.kb_wait(C.int(waiter), C.int(signaler)))
}

// twiddles holds the device tables of one plaintext size n = 2^logn: the n/2
// first powers of the forward and inverse roots of the size-n domain, and the
// coset twist (1/n)·g^k, k < n, where g generates the size-2n domain.
type twiddles struct {
	fwd, inv, twist devBuf
}

var (
	twMu    sync.Mutex
	twCache = map[int]*twiddles{}
)

func twiddlesFor(logn int) *twiddles {
	twMu.Lock()
	defer twMu.Unlock()
	if t, ok := twCache[logn]; ok {
		return t
	}
	n := 1 << logn
	small := fft.NewDomain(uint64(n))
	big := fft.NewDomain(uint64(2 * n))
	half := max(n/2, 1)
	fwd := make([]field.Element, half)
	inv := make([]field.Element, half)
	twist := make([]field.Element, n)
	fwd[0].SetOne()
	inv[0].SetOne()
	for i := 1; i < half; i++ {
		fwd[i].Mul(&fwd[i-1], &small.Generator)
		inv[i].Mul(&inv[i-1], &small.GeneratorInv)
	}
	twist[0] = small.CardinalityInv
	for i := 1; i < n; i++ {
		twist[i].Mul(&twist[i-1], &big.Generator)
	}
	up := func(v []field.Element) devBuf {
		b := alloc(4 * len(v))
		h2dSync(b, 0, unsafe.Pointer(&v[0]), 4*len(v))
		return b
	}
	t := &twiddles{fwd: up(fwd), inv: up(inv), twist: up(twist)}
	twCache[logn] = t
	return t
}

// Permute applies the Poseidon2 permutation to each state of 16 elements on
// the device, for tests and benchmarks; states is overwritten. It returns the
// device time, transfers excluded.
func Permute(states []field.Element) (time.Duration, error) {
	if err := Init(); err != nil {
		return 0, err
	}
	count := len(states) / 16
	b := alloc(4 * len(states))
	defer b.free()
	h2dSync(b, 0, unsafe.Pointer(&states[0]), 4*len(states))
	syncDevice()
	start := time.Now()
	must(C.kb_permute(b.u32(0), b.u32(0), C.uint64_t(count), streamCompute))
	syncStream(streamCompute)
	d := time.Since(start)
	d2hSync(unsafe.Pointer(&states[0]), b, 0, 4*len(states))
	return d, nil
}

// CompressPairs sets left[i] = Compress(left[i], right[i]) on the device.
func CompressPairs(left, right []field.Octuplet) error {
	if err := Init(); err != nil {
		return err
	}
	n := len(left)
	l, r := alloc(32*n), alloc(32*n)
	defer l.free()
	defer r.free()
	h2dSync(l, 0, unsafe.Pointer(&left[0]), 32*n)
	h2dSync(r, 0, unsafe.Pointer(&right[0]), 32*n)
	must(C.kb_compress(l.u32(0), r.u32(0), l.u32(0), C.uint64_t(n), streamCompute))
	syncStream(streamCompute)
	d2hSync(unsafe.Pointer(&left[0]), l, 0, 32*n)
	return nil
}
