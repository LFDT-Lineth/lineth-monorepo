//go:build gpu

package gpu

/*
#include "kb.h"
#include "kbq.h"
#include "kbd.h"
*/
import "C"

import (
	"math/bits"
	"sort"
	"sync"
	"unsafe"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/utils/parallel"
)

// This file is the general device API used outside this package (the global
// quotient's GPU path): buffers of 32-bit words and the kernels on them. Every
// kernel is queued on the compute stream; downloads wait for it.

// Buf is device memory of 32-bit words, or a view into it.
type Buf struct {
	ptr   unsafe.Pointer
	words int
	owned bool
}

// Buffers are recycled by size class: a quotient or a Z column allocates and
// frees gigabytes per module, and cudaMalloc and cudaFree cost milliseconds
// each, cudaFree also synchronizing the device. A class rounds a size up by
// at most 1/8. The pool keeps at most poolCap bytes; on an allocation failure
// it is emptied and the allocation retried.
const poolCap = 8 << 30

var (
	poolMu    sync.Mutex
	poolFree  = map[int][]unsafe.Pointer{} // class bytes -> free buffers
	poolBytes int
)

// sizeClass rounds bytes up to its class: 4 KiB, else a multiple of 1/8 of
// the power of two at or above it.
func sizeClass(bytes int) int {
	if bytes <= 4096 {
		return 4096
	}
	step := 1 << (bits.Len(uint(bytes-1)) - 3)
	return (bytes + step - 1) / step * step
}

func poolGet(class int) unsafe.Pointer {
	poolMu.Lock()
	if free := poolFree[class]; len(free) > 0 {
		p := free[len(free)-1]
		poolFree[class] = free[:len(free)-1]
		poolBytes -= class
		poolMu.Unlock()
		return p
	}
	poolMu.Unlock()
	return deviceMalloc(class)
}

// deviceMalloc allocates bytes of device memory. Out of memory, it frees every
// cached buffer (the pool and the recycled arenas) and retries once.
func deviceMalloc(bytes int) unsafe.Pointer {
	var p unsafe.Pointer
	if call(C.kb_malloc(&p, C.size_t(bytes))) != nil {
		poolDrain()
		arenaDrain()
		must(C.kb_malloc(&p, C.size_t(bytes)))
	}
	return p
}

func poolPut(p unsafe.Pointer, class int) {
	poolMu.Lock()
	if poolBytes+class <= poolCap {
		poolFree[class] = append(poolFree[class], p)
		poolBytes += class
		poolMu.Unlock()
		return
	}
	poolMu.Unlock()
	must(C.kb_free(p))
}

// poolDrain frees every recycled buffer.
func poolDrain() {
	poolMu.Lock()
	defer poolMu.Unlock()
	for class, free := range poolFree {
		for _, p := range free {
			must(C.kb_free(p))
		}
		delete(poolFree, class)
	}
	poolBytes = 0
}

// Alloc returns an uninitialized buffer of words 32-bit words.
func Alloc(words int) Buf {
	if err := Init(); err != nil {
		panic(err)
	}
	return Buf{ptr: poolGet(sizeClass(4 * max(words, 1))), words: words, owned: true}
}

// Free releases b, which must not be a view, once the queued work is done.
func (b *Buf) Free() {
	if b.owned && b.ptr != nil {
		syncStream(streamCompute)
		poolPut(b.ptr, sizeClass(4*max(b.words, 1)))
	}
	b.ptr = nil
}

// freeIdle is [Buf.Free] for a buffer whose queued work is known done (the
// caller waited for it): it does not wait again.
func (b *Buf) freeIdle() {
	if b.owned && b.ptr != nil {
		poolPut(b.ptr, sizeClass(4*max(b.words, 1)))
	}
	b.ptr = nil
}

// Zero queues the zeroing of b.
func (b Buf) Zero() {
	if b.words > 0 {
		must(C.kb_memset(b.ptr, C.size_t(4*b.words), streamCompute))
	}
}

// At is the view of b from word off on.
func (b Buf) At(off int) Buf {
	if off > b.words {
		panic("gpu: Buf.At out of range")
	}
	return Buf{ptr: unsafe.Add(b.ptr, 4*off), words: b.words - off}
}

// Words is the size of b in 32-bit words.
func (b Buf) Words() int { return b.words }

func (b Buf) u32() *C.uint32_t { return (*C.uint32_t)(b.ptr) }

// Upload copies src into b (blocking).
func (b Buf) Upload(src []uint32) {
	if len(src) == 0 {
		return
	}
	if len(src) > b.words {
		panic("gpu: Upload overflows the buffer")
	}
	must(C.kb_h2d_sync(b.ptr, unsafe.Pointer(&src[0]), C.size_t(4*len(src))))
}

// UploadElements copies src into b (blocking). Large uploads go through
// pinned staging, see [Buf.uploadStaged].
func (b Buf) UploadElements(src []field.Element) {
	if len(src) == 0 {
		return
	}
	words := unsafe.Slice((*uint32)(unsafe.Pointer(&src[0])), len(src))
	if 4*len(words) < 2*stageChunk {
		b.Upload(words)
		return
	}
	b.uploadStaged(words)
}

// UploadExts copies src, as gnark E6 values (6 words each), into b.
func (b Buf) UploadExts(src []field.Ext) {
	if len(src) > 0 {
		b.Upload(unsafe.Slice((*uint32)(unsafe.Pointer(&src[0])), 6*len(src)))
	}
}

// DownloadElements copies len(dst) words of b into dst; large downloads go
// through pinned staging, see [Buf.downloadStaged].
func (b Buf) DownloadElements(dst []field.Element) {
	if len(dst) == 0 {
		return
	}
	words := unsafe.Slice((*uint32)(unsafe.Pointer(&dst[0])), len(dst))
	if 4*len(words) < 2*stageChunk {
		b.Download(words)
		return
	}
	b.downloadStaged(words)
}

// Download copies the start of b into dst, after the queued work.
func (b Buf) Download(dst []uint32) {
	if len(dst) == 0 {
		return
	}
	syncStream(streamCompute)
	must(C.kb_d2h_sync(unsafe.Pointer(&dst[0]), b.ptr, C.size_t(4*len(dst))))
}

// DownloadExts copies 6·len(dst) words of b, as gnark E6 values, into dst.
// Large downloads go through pinned staging, see [Buf.downloadStaged].
func (b Buf) DownloadExts(dst []field.Ext) {
	if len(dst) == 0 {
		return
	}
	words := unsafe.Slice((*uint32)(unsafe.Pointer(&dst[0])), 6*len(dst))
	if 4*len(words) < 2*stageChunk {
		b.Download(words)
		return
	}
	b.downloadStaged(words)
}

// A download from the device into pageable memory runs at a fraction of the
// bus speed, the driver staging it through a small pinned buffer of its own.
// downloadStaged does that staging itself, in chunks of stageChunk bytes
// through two pinned buffers: the transfer of a chunk overlaps the copy of the
// previous one out of its buffer, spread over the CPUs.
const stageChunk = 16 << 20

var (
	stageMu  sync.Mutex
	stageBuf [2]unsafe.Pointer
)

// uploadStaged is [Buf.downloadStaged] the other way: the copy of a chunk
// into its pinned buffer overlaps the transfer of the previous one.
func (b Buf) uploadStaged(src []uint32) {
	if len(src) > b.words {
		panic("gpu: upload overflows the buffer")
	}
	stageMu.Lock()
	defer stageMu.Unlock()
	for i := range stageBuf {
		if stageBuf[i] == nil {
			must(C.kb_host_alloc(&stageBuf[i], stageChunk))
		}
	}
	const chunkWords = stageChunk / 4
	// The buffer may still be read or written by queued work.
	syncStream(streamCompute)
	for c := 0; c*chunkWords < len(src); c++ {
		lo, hi := c*chunkWords, min((c+1)*chunkWords, len(src))
		dst := unsafe.Slice((*uint32)(stageBuf[c%2]), hi-lo)
		in := src[lo:hi]
		parallel.Execute(len(in), func(start, stop int) {
			copy(dst[start:stop], in[start:stop])
		})
		// Transfer c-1 is done before c is queued: its buffer is the next
		// one filled.
		syncStream(streamCopy)
		must(C.kb_h2d(unsafe.Add(b.ptr, 4*lo), stageBuf[c%2], C.size_t(4*(hi-lo)), streamCopy))
	}
	syncStream(streamCopy)
}

// UploadMany copies every srcs[i] into dsts[i], as [Buf.UploadElements]
// would, through the pinned staging buffers of [Buf.uploadStaged]: the
// columns are packed into 16 MiB chunks, the packing of a chunk spread over
// the CPUs and overlapping the transfer of the previous one, so that many
// columns, small ones included, cost a few waits instead of one each.
func UploadMany(dsts []Buf, srcs [][]field.Element) {
	uploadMany(dsts, srcs, &stageMu, &stageBuf, streamCopy, true)
}

// uploadMany is [UploadMany] through the staging buffers stage, which mu
// guards, on stream; afterCompute orders it after the queued compute work,
// which may still read or write the buffers.
func uploadMany(dsts []Buf, srcs [][]field.Element, mu *sync.Mutex, stage *[2]unsafe.Pointer, stream int, afterCompute bool) {
	if len(dsts) != len(srcs) {
		panic("gpu: UploadMany length mismatch")
	}
	type piece struct {
		dst   unsafe.Pointer
		src   []uint32
		stage int // word offset in the chunk
	}
	mu.Lock()
	defer mu.Unlock()
	for i := range stage {
		if stage[i] == nil {
			must(C.kb_host_alloc(&stage[i], stageChunk))
		}
	}
	const chunkWords = stageChunk / 4
	if afterCompute {
		syncStream(streamCompute)
	}
	var pieces []piece
	used, chunk := 0, 0
	flush := func() {
		if len(pieces) == 0 {
			return
		}
		buf := unsafe.Slice((*uint32)(stage[chunk%2]), chunkWords)
		// Pack the chunk: worker ranges of stage words, each copying the
		// parts of the pieces it covers.
		parallel.Execute(used, func(start, stop int) {
			k := sort.Search(len(pieces), func(k int) bool { return pieces[k].stage+len(pieces[k].src) > start })
			for ; k < len(pieces) && pieces[k].stage < stop; k++ {
				p := pieces[k]
				lo, hi := max(start, p.stage), min(stop, p.stage+len(p.src))
				copy(buf[lo:hi], p.src[lo-p.stage:hi-p.stage])
			}
		})
		// Transfer chunk-1, from the other buffer, is done before this one
		// is queued: its buffer is the next one packed.
		syncStream(stream)
		for _, p := range pieces {
			must(C.kb_h2d(p.dst, unsafe.Pointer(&buf[p.stage]), C.size_t(4*len(p.src)), C.int(stream)))
		}
		pieces, used = pieces[:0], 0
		chunk++
	}
	for i, src := range srcs {
		if len(src) == 0 {
			continue
		}
		if len(src) > dsts[i].words {
			panic("gpu: UploadMany overflows a buffer")
		}
		words := unsafe.Slice((*uint32)(unsafe.Pointer(&src[0])), len(src))
		for off := 0; off < len(words); {
			if used == chunkWords {
				flush()
			}
			n := min(len(words)-off, chunkWords-used)
			pieces = append(pieces, piece{dst: unsafe.Add(dsts[i].ptr, 4*off), src: words[off : off+n], stage: used})
			used += n
			off += n
		}
	}
	flush()
	syncStream(stream)
}

func (b Buf) downloadStaged(dst []uint32) {
	if len(dst) > b.words {
		panic("gpu: download overflows the buffer")
	}
	stageMu.Lock()
	defer stageMu.Unlock()
	for i := range stageBuf {
		if stageBuf[i] == nil {
			must(C.kb_host_alloc(&stageBuf[i], stageChunk))
		}
	}
	// The copy stream must see the buffer's queued producers.
	syncStream(streamCompute)
	b.copyOut(dst)
}

// copyOut runs the chunked transfer of [Buf.downloadStaged] on the copy
// stream, which must already be ordered after the producers of b. The caller
// holds stageMu and has allocated the staging buffers.
func (b Buf) copyOut(dst []uint32) {
	const chunkWords = stageChunk / 4
	nChunks := (len(dst) + chunkWords - 1) / chunkWords
	issue := func(c int) {
		lo, hi := c*chunkWords, min((c+1)*chunkWords, len(dst))
		must(C.kb_d2h(stageBuf[c%2], unsafe.Add(b.ptr, 4*lo), C.size_t(4*(hi-lo)), streamCopy))
	}
	issue(0)
	for c := range nChunks {
		syncStream(streamCopy) // chunk c is in its buffer
		if c+1 < nChunks {
			issue(c + 1) // into the other buffer, emptied at c-1
		}
		lo, hi := c*chunkWords, min((c+1)*chunkWords, len(dst))
		src := unsafe.Slice((*uint32)(stageBuf[c%2]), hi-lo)
		out := dst[lo:hi]
		parallel.Execute(len(out), func(start, stop int) {
			copy(out[start:stop], src[start:stop])
		})
	}
}

// Pending is a download running in the background, see
// [Buf.DownloadExtsAsync].
type Pending struct{ done chan struct{} }

// Wait blocks until the download, and what runs after it, is done.
func (p *Pending) Wait() { <-p.done }

// DownloadExtsAsync is [Buf.DownloadExts] in the background: the transfer is
// ordered after the work queued so far on the compute stream, without
// waiting for it, and the call returns at once. then, when not nil, runs once
// dst is written. b must stay valid, and dst unread, until [Pending.Wait]
// returns. It must be called from the goroutine queueing the device work.
func (b Buf) DownloadExtsAsync(dst []field.Ext, then func()) *Pending {
	p := &Pending{done: make(chan struct{})}
	if len(dst) > 0 && 6*len(dst) > b.words {
		panic("gpu: download overflows the buffer")
	}
	wait(streamCopy, streamCompute)
	go func() {
		defer close(p.done)
		if len(dst) > 0 {
			stageMu.Lock()
			for i := range stageBuf {
				if stageBuf[i] == nil {
					must(C.kb_host_alloc(&stageBuf[i], stageChunk))
				}
			}
			b.copyOut(unsafe.Slice((*uint32)(unsafe.Pointer(&dst[0])), 6*len(dst)))
			stageMu.Unlock()
		}
		if then != nil {
			then()
		}
	}()
	return p
}

// Copy queues the copy of the first words words of src into dst.
func Copy(dst, src Buf, words int) {
	if words > dst.words || words > src.words {
		panic("gpu: Copy out of range")
	}
	if words > 0 {
		must(C.kb_d2d(dst.ptr, src.ptr, C.size_t(4*words), streamCompute))
	}
}

// MemInfo returns the free and total device memory, in bytes.
func MemInfo() (free, total int) {
	if err := Init(); err != nil {
		panic(err)
	}
	var f, t C.size_t
	must(C.kb_mem_info(&f, &t))
	return int(f), int(t)
}

// Sync waits for the queued work.
func Sync() { syncStream(streamCompute) }

// INTT runs, on ncols columns of 2^logn words stride apart, the inverse NTT of
// the size-2^logn domain with DIF butterflies: natural-order evaluations in,
// bit-reversed coefficients out, NOT divided by n.
func INTT(b Buf, stride, ncols, logn int) {
	if logn == 0 || ncols == 0 {
		return
	}
	tw := twiddlesFor(logn)
	must(C.kb_ntt(b.u32(), C.uint64_t(stride), C.int(ncols), C.int(logn), 1, tw.inv.u32(0), nil, streamCompute))
}

// NTT runs the forward NTT of the size-2^logn domain with DIT butterflies:
// bit-reversed coefficients in, natural-order evaluations out.
func NTT(b Buf, stride, ncols, logn int) {
	if logn == 0 || ncols == 0 {
		return
	}
	tw := twiddlesFor(logn)
	must(C.kb_ntt(b.u32(), C.uint64_t(stride), C.int(ncols), C.int(logn), 0, tw.fwd.u32(0), nil, streamCompute))
}

// NTTScaled is [MulTable] of src by table into dst, then [NTT] of dst, in
// one memory pass fewer: the NTT's first pass reads src and scales.
func NTTScaled(dst, src Buf, stride, ncols, logn int, table Buf) {
	if ncols == 0 {
		return
	}
	if logn == 0 {
		MulTable(dst, src, stride, ncols, 1, table)
		return
	}
	tw := twiddlesFor(logn)
	must(C.kb_ntt_from(dst.u32(), src.u32(), table.u32(), C.uint64_t(stride), C.int(ncols), C.int(logn), 0, tw.fwd.u32(0), nil, streamCompute))
}

// MulTable sets dst[c·stride + i] = src[c·stride + i]·table[i], i < n, c < ncols.
func MulTable(dst, src Buf, stride, ncols, n int, table Buf) {
	must(C.kb_mul_table(dst.u32(), src.u32(), C.uint64_t(stride), C.int(ncols), C.uint32_t(n), table.u32(), streamCompute))
}

// AoSToPlanar splits n gnark E6 values of src into six planes of dst.
func AoSToPlanar(src, dst Buf, planeStride, n int) {
	must(C.kb_aos_to_planar(src.u32(), dst.u32(), C.uint64_t(planeStride), C.uint32_t(n), streamCompute))
}

// PlanarToAoS is the inverse of [AoSToPlanar].
func PlanarToAoS(src Buf, planeStride int, dst Buf, n int) {
	must(C.kb_planar_to_aos(src.u32(), C.uint64_t(planeStride), dst.u32(), C.uint32_t(n), streamCompute))
}

// Selector writes out[k·n + i] = num[k] / (shifts[k]·pw[i] − omegaP) for the
// R cosets.
func Selector(out Buf, n, R int, shifts, pw, num Buf, omegaP field.Element) {
	must(C.kb_selector(out.u32(), C.uint32_t(n), C.uint32_t(R), shifts.u32(), pw.u32(), num.u32(), C.uint32_t(omegaP[0]), streamCompute))
}

// Cancellation writes out[k·n + i] = Π_j (shifts[k]·pw[i] − roots[j]); roots
// holds nroots roots followed by one.
func Cancellation(out Buf, n, R int, shifts, pw, roots Buf, nroots int) {
	must(C.kb_cancellation(out.u32(), C.uint32_t(n), C.uint32_t(R), shifts.u32(), pw.u32(), roots.u32(), C.int(nroots), streamCompute))
}

// CombineShares writes share m, limb plane l, row r:
// Σ_k coefs[m·ratio + k]·agg[l·aggPlane + k·n + r], shares laid out
// [m·shareStride + l·sharePlane + r].
func CombineShares(agg Buf, aggPlane int, shares Buf, sharePlane, shareStride, n, ratio int, coefs Buf) {
	must(C.kb_combine_shares(agg.u32(), C.uint64_t(aggPlane), shares.u32(), C.uint64_t(sharePlane), C.uint64_t(shareStride),
		C.uint32_t(n), C.int(ratio), coefs.u32(), streamCompute))
}

// AddWords sets dst[i] += src[i] (field addition), i < count.
func AddWords(dst, src Buf, count int) {
	must(C.kb_add_words(dst.u32(), src.u32(), C.uint64_t(count), streamCompute))
}

// Leaf is a table read by a program: plane 0 of its values (an extension
// table has 6 planes, PlaneStride words apart), read at Offset within a coset.
type Leaf struct {
	Table       Buf
	PlaneStride int
	Offset      int
}

// Program is a constraint program in the device bytecode (see kbq.cu,
// k_program) with what it reads and writes.
type Program struct {
	Code, Consts  []uint32
	Leaves        []Leaf
	Cancels       []Buf // Accumulate cancellation tables
	Outs          []Buf // Store / AddTo destinations, six planes of OutsPlane words
	OutsPlane     int
	NbBase, NbExt int
	N, Ratio      int
	Stride        int // table words between the program's consecutive cosets
	AnnInv        Buf // optional per-coset scale of the aggregate
	Agg           Buf // the Accumulate aggregate, six planes of AggPlane words; nil when none
	AggPlane      int
}

// Run evaluates p on its N·Ratio points. It returns the first point where a
// Check sink fails, or -1.
func (p *Program) Run() int { return RunPrograms([]*Program{p})[0] }

// RunPrograms runs ps in turn, as [Program.Run] would, with one upload of
// their descriptions and one download of their Check results: out[i] is the
// first point where a Check sink of ps[i] fails, or -1.
func RunPrograms(ps []*Program) []int {
	out := make([]int, len(ps))
	if len(ps) == 0 {
		return out
	}
	// The blob starts with one flag pair per program, then each program's
	// code, constants, leaves, cancellation and output pointers.
	type kbLeaf struct {
		ptr         uint64
		planeStride uint64
		offset      uint32
		pad         uint32
	}
	type offs struct{ code, consts, leaves, cancels, outs int }
	blob := make([]uint32, 0, 2*len(ps))
	for range ps {
		blob = append(blob, 0xffffffff, 0)
	}
	put := func(w []uint32) int {
		for len(blob)%2 != 0 { // 8-byte alignment
			blob = append(blob, 0)
		}
		off := len(blob)
		blob = append(blob, w...)
		return off
	}
	words := func(ptr unsafe.Pointer, bytes int) []uint32 {
		if bytes == 0 {
			return nil
		}
		return unsafe.Slice((*uint32)(ptr), bytes/4)
	}
	ptrs := func(bs []Buf) []uint64 {
		out := make([]uint64, len(bs))
		for i, b := range bs {
			out[i] = uint64(uintptr(b.ptr))
		}
		return out
	}
	at := make([]offs, len(ps))
	for i, p := range ps {
		ls := make([]kbLeaf, len(p.Leaves))
		for j, l := range p.Leaves {
			ls[j] = kbLeaf{ptr: uint64(uintptr(l.Table.ptr)), planeStride: uint64(l.PlaneStride), offset: uint32(l.Offset)}
		}
		cs, os := ptrs(p.Cancels), ptrs(p.Outs)
		at[i].code = put(p.Code)
		at[i].consts = put(p.Consts)
		at[i].leaves = put(words(unsafe.Pointer(unsafe.SliceData(ls)), 24*len(ls)))
		at[i].cancels = put(words(unsafe.Pointer(unsafe.SliceData(cs)), 8*len(cs)))
		at[i].outs = put(words(unsafe.Pointer(unsafe.SliceData(os)), 8*len(os)))
	}
	put(nil)
	dev := Alloc(len(blob) + 2)
	defer dev.Free()
	dev.Upload(blob)
	for i, p := range ps {
		var ann, agg *C.uint32_t
		if p.AnnInv.ptr != nil {
			ann = p.AnnInv.u32()
		}
		if p.Agg.ptr != nil {
			agg = p.Agg.u32()
		}
		o := at[i]
		must(C.kb_program(dev.At(o.code).u32(), C.int(len(p.Code)/5), dev.At(o.consts).u32(),
			(*C.KbLeaf)(dev.At(o.leaves).ptr), (*C.uint64_t)(dev.At(o.cancels).ptr),
			C.int(p.NbBase), C.int(p.NbExt), C.uint32_t(p.N), C.uint32_t(p.Ratio), C.uint64_t(p.Stride), ann,
			agg, C.uint64_t(p.AggPlane), (*C.uint64_t)(dev.At(o.outs).ptr), C.uint64_t(p.OutsPlane),
			dev.At(2*i).u32(), streamCompute))
	}
	flags := make([]uint32, 2*len(ps))
	dev.Download(flags)
	for i := range ps {
		out[i] = -1
		if f := flags[2*i]; f != 0xffffffff {
			out[i] = int(f)
		}
	}
	return out
}

// PrefixSum replaces ncols columns of n words, stride apart, by their
// inclusive prefix sums.
func PrefixSum(b Buf, stride, ncols, n int) {
	scratch := Alloc(PrefixSumScratch(ncols, n))
	defer scratch.Free()
	PrefixSumWith(b, stride, ncols, n, scratch)
}

// PrefixSumScratch is the size in words of the scratch of [PrefixSumWith].
func PrefixSumScratch(ncols, n int) int {
	words := 0
	for m := n; ; {
		m = (m + 1023) / 1024
		words += ncols * m
		if m <= 1 {
			break
		}
	}
	return words
}

// PrefixSumWith is [PrefixSum] with a caller's scratch of at least
// [PrefixSumScratch] words, which it neither frees nor waits for: prefix sums
// queued in turn may share one scratch.
func PrefixSumWith(b Buf, stride, ncols, n int, scratch Buf) {
	if scratch.words < PrefixSumScratch(ncols, n) {
		panic("gpu: PrefixSumWith scratch too small")
	}
	must(C.kb_prefix_sum(b.u32(), C.uint64_t(stride), C.int(ncols), C.uint32_t(n), scratch.u32(), streamCompute))
}

// PrefixProduct replaces the extension column of n values in b, six planes
// plane words apart, by its inclusive prefix products.
func PrefixProduct(b Buf, plane, n int) {
	if n == 0 {
		return
	}
	words := 0
	for m := n; ; {
		m = (m + 255) / 256
		words += 6 * m
		if m <= 1 {
			break
		}
	}
	tot := Alloc(words)
	defer tot.Free()
	var one field.Element
	one.SetOne()
	must(C.kb_prefix_product(b.u32(), C.uint64_t(plane), C.uint32_t(n), tot.u32(), C.uint32_t(one[0]), streamCompute))
}

// SubRamp sets z[l][k] -= (k+1)·c over the six planes of an extension
// column of n values; c is a device extension value (6 words).
func SubRamp(z Buf, plane, n int, c Buf) {
	// kb_mul(k, r2) with r2 = 2^64 mod p is k in Montgomery form; the raw
	// word of the field element 2^32 is 2^32·2^32 mod p.
	var r field.Element
	r.SetUint64(1 << 32)
	must(C.kb_sub_ramp(z.u32(), C.uint64_t(plane), C.uint32_t(n), c.u32(), C.uint32_t(r[0]), streamCompute))
}

// E6Test runs op on count gnark E6 values on the device, for tests: 0 a·b,
// 1 1/a, 2 the base inverse of a's first limb.
func E6Test(a, b []field.Ext, op int) []field.Ext {
	n := len(a)
	da, db, do := Alloc(6*n), Alloc(6*n), Alloc(6*n)
	defer da.Free()
	defer db.Free()
	defer do.Free()
	da.UploadExts(a)
	db.UploadExts(b)
	must(C.kb_e6_test(da.u32(), db.u32(), do.u32(), C.uint64_t(n), C.int(op), streamCompute))
	out := make([]field.Ext, n)
	do.DownloadExts(out)
	return out
}

// LagrangeWeights writes w[j] = ω^j / (z − ω^j), j < n, as six planes n
// apart: the weights of a Lagrange evaluation at z over the domain of
// generator ω.
func LagrangeWeights(w Buf, n int, omega field.Element, z field.Ext) {
	zb := Alloc(6)
	defer zb.Free()
	zb.UploadExts([]field.Ext{z})
	var one field.Element
	one.SetOne()
	must(C.kb_lagrange_weights(w.u32(), C.uint32_t(n), C.uint32_t(omega[0]), C.uint32_t(one[0]), zb.u32(), streamCompute))
}

// InnerProducts returns Σ_j w[j]·col[j], j < n, for every column: n base
// words, or with isExt n gnark E6 values (6n words); w is six planes n
// apart.
func InnerProducts(cols []Buf, isExt []bool, w Buf, n int) []field.Ext {
	if len(cols) == 0 {
		return nil
	}
	bpc := min(max(n/(256*16), 1), 64)
	desc := make([]C.KbEvalCol, len(cols))
	for i, c := range cols {
		desc[i].ptr = c.u32()
		if isExt[i] {
			desc[i].isExt = 1
		}
	}
	dbytes := int(unsafe.Sizeof(C.KbEvalCol{})) * len(desc)
	dev := Alloc(dbytes/4 + 6*bpc*len(cols))
	defer dev.Free()
	dev.Upload(unsafe.Slice((*uint32)(unsafe.Pointer(&desc[0])), dbytes/4))
	parts := dev.At(dbytes / 4)
	must(C.kb_inner_products((*C.KbEvalCol)(dev.ptr), C.int(len(cols)), w.u32(), C.uint32_t(n), parts.u32(), C.int(bpc), streamCompute))
	host := make([]field.Ext, bpc*len(cols))
	parts.DownloadExts(host)
	out := make([]field.Ext, len(cols))
	for i := range cols {
		for b := range bpc {
			out[i].Add(&out[i], &host[i*bpc+b])
		}
	}
	return out
}
