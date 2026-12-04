//go:build gpu

package gpu

/*
#include "kb.h"
#include "kbq.h"
#include "kbd.h"
*/
import "C"

import (
	"fmt"
	"math/bits"
	"slices"
	"sync"
	"time"
	"unsafe"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/crypto/koalabear/fri"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/sirupsen/logrus"
)

// This file keeps a commit's codewords on the device (the commit's arena),
// as a [fri.DeviceCodewords]: the opening gathers the query rows from it and
// runs the DEEP combination on it ([deepBackend]), so the codewords never go
// back to the host.

// Arenas are recycled: cudaMalloc and cudaFree of gigabytes cost
// milliseconds and cudaFree synchronizes the device.
var (
	arenaMu   sync.Mutex
	arenaFree []devBuf
)

// getArena returns device memory of at least bytes bytes, a recycled arena
// when one is between bytes and twice that.
func getArena(bytes int) devBuf {
	arenaMu.Lock()
	defer arenaMu.Unlock()
	best := -1
	for i, b := range arenaFree {
		if b.bytes >= bytes && b.bytes <= 2*bytes && (best < 0 || b.bytes < arenaFree[best].bytes) {
			best = i
		}
	}
	if best >= 0 {
		b := arenaFree[best]
		arenaFree = slices.Delete(arenaFree, best, best+1)
		return b
	}
	var p unsafe.Pointer
	if call(C.kb_malloc(&p, C.size_t(bytes))) != nil {
		// Out of memory: drop the recycled arenas and retry.
		for i := range arenaFree {
			arenaFree[i].free()
		}
		arenaFree = nil
		must(C.kb_malloc(&p, C.size_t(bytes)))
	}
	return devBuf{ptr: p, bytes: bytes}
}

func putArena(b devBuf) {
	if b.ptr == nil {
		return
	}
	arenaMu.Lock()
	arenaFree = append(arenaFree, b)
	arenaMu.Unlock()
}

// deviceCommit is the codewords of one commit, in its arena with the layout
// of [Workspace.Commit]: per size, (nBase + 6 nExt) word columns of 2n.
type deviceCommit struct {
	arena devBuf
	sizes []sizeLayout
	index []int // index[sizeLog2] into sizes, or -1

	mu   sync.Mutex
	rows map[[2]int]fri.RowOpening

	host fri.MultiSizeTable // check mode: the CPU's codewords, compared with every row
}

// detach moves the arena of the last commit of ws into a deviceCommit.
func (ws *Workspace) detach(numSizes int) *deviceCommit {
	dc := &deviceCommit{arena: ws.dev, sizes: slices.Clone(ws.sizes), index: make([]int, numSizes),
		rows: make(map[[2]int]fri.RowOpening)}
	for i := range dc.index {
		dc.index[i] = -1
	}
	for k := range dc.sizes {
		dc.index[dc.sizes[k].i] = k
	}
	ws.dev = devBuf{}
	return dc
}

func (dc *deviceCommit) size(sizeLog2 int) *sizeLayout {
	if sizeLog2 >= len(dc.index) || dc.index[sizeLog2] < 0 {
		panic(fmt.Sprintf("gpu: no committed codewords of size 2^%d", sizeLog2))
	}
	return &dc.sizes[dc.index[sizeLog2]]
}

// CodewordLen implements [fri.DeviceCodewords].
func (dc *deviceCommit) CodewordLen(sizeLog2 int) int { return 2 << sizeLog2 }

// column is the device address of a codeword (plane 0 of an extension one;
// planes are 2n words apart).
func (dc *deviceCommit) column(sizeLog2 int, isExt bool, idx int) (unsafe.Pointer, int) {
	s := dc.size(sizeLog2)
	N := 2 * s.n
	c := idx
	if isExt {
		c = s.nBase + 6*idx
	}
	return unsafe.Add(dc.arena.ptr, 4*(s.codeOff+c*N)), N
}

// Prefetch implements [fri.DeviceCodewords]: one gather and one download per
// size.
func (dc *deviceCommit) Prefetch(rows [][]int) {
	for sizeLog2, rs := range rows {
		if len(rs) > 0 {
			dc.gather(sizeLog2, rs)
		}
	}
}

func (dc *deviceCommit) gather(sizeLog2 int, rows []int) {
	s := dc.size(sizeLog2)
	W := s.width()
	idx := make([]uint32, len(rows))
	for j, r := range rows {
		idx[j] = uint32(r)
	}
	dev := Alloc(len(idx) + W*len(idx))
	defer dev.Free()
	dev.Upload(idx)
	out := dev.At(len(idx))
	code := unsafe.Add(dc.arena.ptr, 4*s.codeOff)
	must(C.kb_gather_rows((*C.uint32_t)(code), C.uint64_t(2*s.n), C.int(W), dev.u32(), C.int(len(idx)), out.u32(), streamCompute))
	words := make([]uint32, W*len(idx))
	out.Download(words)
	dc.mu.Lock()
	defer dc.mu.Unlock()
	for j, r := range rows {
		w := words[j*W : (j+1)*W]
		ro := fri.RowOpening{Base: make([]field.Element, s.nBase), Ext: make([]field.Ext, s.nExt)}
		for c := range s.nBase {
			ro.Base[c][0] = w[c]
		}
		for e := range s.nExt {
			copy(unsafe.Slice((*uint32)(unsafe.Pointer(&ro.Ext[e])), 6), w[s.nBase+6*e:])
		}
		dc.rows[[2]int{sizeLog2, r}] = ro
	}
}

// Row implements [fri.DeviceCodewords]. It returns a copy: the proof owns it.
func (dc *deviceCommit) Row(sizeLog2, row int) fri.RowOpening {
	dc.mu.Lock()
	ro, ok := dc.rows[[2]int{sizeLog2, row}]
	dc.mu.Unlock()
	if !ok {
		dc.gather(sizeLog2, []int{row})
		dc.mu.Lock()
		ro = dc.rows[[2]int{sizeLog2, row}]
		dc.mu.Unlock()
	}
	ro = fri.RowOpening{Base: slices.Clone(ro.Base), Ext: slices.Clone(ro.Ext)}
	if dc.host != nil {
		t := dc.host[sizeLog2]
		for c := range t.Base {
			if t.Base[c][row] != ro.Base[c] {
				panic(fmt.Sprintf("gpu: row %d of size 2^%d, base column %d differs from the CPU's", row, sizeLog2, c))
			}
		}
		for e := range t.Ext {
			if t.Ext[e][row] != ro.Ext[e] {
				panic(fmt.Sprintf("gpu: row %d of size 2^%d, ext column %d differs from the CPU's", row, sizeLog2, e))
			}
		}
	}
	return ro
}

// CommittedPlaintext returns the device copy of the plaintext of a committed
// column, as [fri.DeviceColumn] locates it in a commit of this backend: the
// natural-order values written down to the column's size, n = 2^SizeLog2
// words for a base column, n gnark E6 values (6n words, AoS) for an
// extension one. ok is false for a commit of another backend. The view is
// valid until the commit's state is released.
func CommittedPlaintext(col fri.DeviceColumn) (b Buf, ok bool) {
	dc, ok := col.Codewords.(*deviceCommit)
	if !ok || dc.arena.ptr == nil {
		return Buf{}, false
	}
	s := dc.size(col.SizeLog2)
	off, words := s.stageOff+col.Index*s.n, s.n
	if col.IsExt {
		off, words = s.stageOff+s.nBase*s.n+6*s.n*col.Index, 6*s.n
	}
	return Buf{ptr: unsafe.Add(dc.arena.ptr, 4*off), words: words}, true
}

// Release implements [fri.DeviceCodewords].
func (dc *deviceCommit) Release() {
	dc.mu.Lock()
	defer dc.mu.Unlock()
	if dc.arena.ptr != nil {
		syncStream(streamCompute)
		putArena(dc.arena)
		dc.arena = devBuf{}
	}
	dc.rows = nil
}

// shapeOnly is the table of witness's shape with nil codewords.
func shapeOnly(witness fri.MultiSizeTable) fri.MultiSizeTable {
	enc := make(fri.MultiSizeTable, len(witness))
	for i := range witness {
		enc[i].Groups = witness[i].Groups
		enc[i].Base = make([][]field.Element, len(witness[i].Base))
		enc[i].Ext = make([][]field.Ext, len(witness[i].Ext))
	}
	return enc
}

// devNodes is a [fri.TreeNodes]: the n tree nodes of a detached commit, at
// word off of its arena. The arena is freed with the commit's codewords.
type devNodes struct {
	dc  *deviceCommit
	off int
	n   int
}

func (d *devNodes) Len() int { return d.n }

func (d *devNodes) Get(idx []int) []field.Octuplet {
	d.dc.mu.Lock()
	defer d.dc.mu.Unlock()
	if d.dc.arena.ptr == nil {
		panic("gpu: a committed tree is read after its commit was released")
	}
	rows := make([]uint32, len(idx))
	for j, i := range idx {
		rows[j] = uint32(8 * i)
	}
	dev := Alloc(len(rows) + 8*len(rows))
	defer dev.Free()
	dev.Upload(rows)
	out := dev.At(len(rows))
	nodes := unsafe.Add(d.dc.arena.ptr, 4*d.off)
	must(C.kb_gather_rows((*C.uint32_t)(nodes), 1, 8, dev.u32(), C.int(len(rows)), out.u32(), streamCompute))
	res := make([]field.Octuplet, len(idx))
	out.Download(unsafe.Slice((*uint32)(unsafe.Pointer(&res[0])), 8*len(res)))
	return res
}

// Release implements [fri.TreeNodes]: the commit's Release frees the arena.
func (d *devNodes) Release() {}

// hostInjections copies the digests the last commit of ws injected into its
// tree (one level per non-bottom size, per group) to the host.
func (ws *Workspace) hostInjections(witness fri.MultiSizeTable) [][][]field.Octuplet {
	syncStream(streamCompute)
	levels := bits.Len(uint(ws.numLeaves)) - 1
	inj := make([][][]field.Octuplet, levels)
	bottom := len(witness) - 1
	for k := range ws.sizes {
		s := &ws.sizes[k]
		if s.i == bottom {
			continue
		}
		for _, g := range s.groups {
			d := make([]field.Octuplet, s.n)
			d2hSync(unsafe.Pointer(&d[0]), ws.dev, 4*g.digestOff, 32*s.n)
			inj[s.i] = append(inj[s.i], d)
		}
	}
	return inj
}

// deepMinN is the smallest codeword the DEEP backend takes when every
// column is in host memory; below it the upload costs more than the CPU.
const deepMinN = 1 << 14

var deepMu sync.Mutex

// deepBackend computes [fri.DeepInput] on the device, see [fri.Level.EvalsAt].
func deepBackend(in *fri.DeepInput) ([]field.Ext, bool) {
	dev, ok := deepCore(in, nil)
	if !ok {
		return nil, false
	}
	out := field.ExtPool.Get(in.N)
	dev.DownloadExts(out)
	layers.put(out, dev)
	return out, true
}

// deepCore computes in on the device into an AoS extension vector, with the
// running codeword from runningDev when it is set, else from in.Running.
func deepCore(in *fri.DeepInput, runningDev *devLayer) (Buf, bool) {
	onDevice := false
	for _, g := range in.Groups {
		for _, c := range g.Columns {
			if c.Device != nil {
				if _, ok := c.Device.Codewords.(*deviceCommit); !ok {
					return Buf{}, false
				}
				onDevice = true
			}
		}
	}
	if len(in.Groups) == 0 || (!onDevice && in.N < deepMinN) {
		return Buf{}, false
	}
	deepMu.Lock()
	defer deepMu.Unlock()
	n := in.N
	logn := bits.TrailingZeros(uint(n))

	// Scratch: g, evals, denominators, running (six planes each), one
	// extension vector for the AoS uploads and downloads.
	scratch := Alloc(5 * 6 * n)
	defer scratch.Free()
	g, evals, dbi, running, aos := scratch, scratch.At(6*n), scratch.At(12*n), scratch.At(18*n), scratch.At(24*n)
	planar := func(dst Buf, v []field.Ext) {
		aos.UploadExts(v)
		AoSToPlanar(aos, dst, n, n)
	}
	if in.DenomLazy {
		var one field.Element
		one.SetOne()
		var zeta C.KbE6
		copy(unsafe.Slice((*uint32)(unsafe.Pointer(&zeta.w[0])), 6), unsafe.Slice((*uint32)(unsafe.Pointer(&in.DenomZeta)), 6))
		must(C.kb_denom_inv(dbi.u32(), C.uint32_t(n), C.uint32_t(in.DenomGen[0]), C.uint32_t(one[0]), zeta, streamCompute))
	} else {
		planar(dbi, in.DenomBaseInv)
	}
	var runningPtr *C.uint32_t
	if runningDev != nil {
		AoSToPlanar(runningDev.buf, running, n, n)
		runningPtr = running.u32()
	} else if in.Running != nil {
		if src, ok := layers.take(in.Running); ok {
			AoSToPlanar(src, running, n, n)
			src.Free()
		} else {
			planar(running, in.Running)
		}
		runningPtr = running.u32()
	}

	var temps []Buf
	defer func() {
		for i := range temps {
			temps[i].Free()
		}
	}()
	for gi, grp := range in.Groups {
		cols := make([]C.KbDeepCol, len(grp.Columns))
		for i, c := range grp.Columns {
			d := &cols[i]
			copy(unsafe.Slice((*uint32)(unsafe.Pointer(&d.alpha[0])), 6), unsafe.Slice((*uint32)(unsafe.Pointer(&c.AlphaPow)), 6))
			switch {
			case c.Device != nil: // device first, host copies are only for checks
				dc := c.Device.Codewords.(*deviceCommit)
				ptr, stride := dc.column(c.Device.SizeLog2, c.Device.IsExt, c.Device.Index)
				d.ptr, d.planeStride = (*C.uint32_t)(ptr), C.uint64_t(stride)
				if c.Device.IsExt {
					d.isExt = 1
				}
			case c.Base != nil:
				t := Alloc(n)
				temps = append(temps, t)
				t.UploadElements(c.Base)
				d.ptr = t.u32()
			default:
				t := Alloc(6 * n)
				temps = append(temps, t)
				planar(t, c.Ext)
				d.ptr, d.planeStride, d.isExt = t.u32(), C.uint64_t(n), 1
			}
		}
		pts := make([]C.KbDeepPoint, len(grp.Points))
		for i, p := range grp.Points {
			pts[i].rot = C.uint32_t(p.Rot)
			pts[i].scale = C.uint32_t(p.Scale[0])
			copy(unsafe.Slice((*uint32)(unsafe.Pointer(&pts[i].claim[0])), 6), unsafe.Slice((*uint32)(unsafe.Pointer(&p.Claim)), 6))
		}
		// One upload for the descriptors and alphaTop.
		colBytes, ptBytes := int(unsafe.Sizeof(C.KbDeepCol{}))*len(cols), int(unsafe.Sizeof(C.KbDeepPoint{}))*len(pts)
		desc := Alloc((colBytes+ptBytes)/4 + 8)
		temps = append(temps, desc)
		blob := make([]uint32, (colBytes+ptBytes)/4+6)
		if len(cols) > 0 {
			copy(blob, unsafe.Slice((*uint32)(unsafe.Pointer(&cols[0])), colBytes/4))
		}
		if len(pts) > 0 {
			copy(blob[colBytes/4:], unsafe.Slice((*uint32)(unsafe.Pointer(&pts[0])), ptBytes/4))
		}
		copy(blob[(colBytes+ptBytes)/4:], unsafe.Slice((*uint32)(unsafe.Pointer(&in.AlphaTop)), 6))
		desc.Upload(blob)
		must(C.kb_deep_combine((*C.KbDeepCol)(desc.ptr), C.int(len(cols)), C.uint32_t(n), g.u32(), streamCompute))
		init := C.int(0)
		if gi == 0 {
			init = 1
		}
		must(C.kb_deep_points(g.u32(), C.uint32_t(n), C.int(logn), (*C.KbDeepPoint)(desc.At(colBytes/4).ptr), C.int(len(pts)),
			dbi.u32(), evals.u32(), runningPtr, desc.At((colBytes+ptBytes)/4).u32(), init, streamCompute))
	}
	dev := Alloc(6 * n)
	PlanarToAoS(evals, n, dev, n)
	return dev, true
}

// layerCache keeps the device copies (AoS) of the last few extension
// vectors the opening computed on the device, the DEEP evaluations and the
// folded layers, by their host slice, so that the next fold or DEEP
// combination reads them there instead of uploading them. A sample of the
// values is checked as well as the address.
type layerCache struct {
	mu      sync.Mutex
	entries []layerEntry
}

type layerEntry struct {
	ptr    *field.Ext
	n      int
	sample [16]field.Ext
	dev    Buf
}

var layers layerCache

func sampleOf(v []field.Ext) (s [16]field.Ext) {
	for i := range s {
		s[i] = v[(i*len(v))/len(s)]
	}
	return s
}

func (c *layerCache) put(host []field.Ext, dev Buf) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i := range c.entries {
		if c.entries[i].ptr == &host[0] {
			c.entries[i].dev.Free()
			c.entries = slices.Delete(c.entries, i, i+1)
			break
		}
	}
	if len(c.entries) == 3 {
		c.entries[0].dev.Free()
		c.entries = slices.Delete(c.entries, 0, 1)
	}
	c.entries = append(c.entries, layerEntry{ptr: &host[0], n: len(host), sample: sampleOf(host), dev: dev})
}

// take removes the device copy of host from the cache and returns it, owned
// by the caller. An entry is used once, by the step right after the one that
// made it, while its host slice is still held: it cannot have been reused.
func (c *layerCache) take(host []field.Ext) (Buf, bool) {
	if len(host) == 0 {
		return Buf{}, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for i, e := range c.entries {
		if e.ptr == &host[0] && e.n == len(host) && e.sample == sampleOf(host) {
			c.entries = slices.Delete(c.entries, i, i+1)
			return e.dev, true
		}
	}
	return Buf{}, false
}

// foldMinN is the smallest layer folded on the device.
const foldMinN = 1 << 12

// foldBackend is [fri.FoldBackend] on the device.
func foldBackend(layer []field.Ext, alpha field.Ext, genInv field.Element, tree bool) ([]field.Ext, []field.Octuplet, bool) {
	n := len(layer)
	if n < foldMinN {
		return nil, nil, false
	}
	deepMu.Lock()
	defer deepMu.Unlock()
	start := time.Now()
	src, ok := layers.take(layer)
	if !ok {
		src = Alloc(6 * n)
		src.UploadExts(layer)
	}
	defer src.Free()
	dev, nb := foldCore(src, n, alpha, genInv, tree)
	var nodes []field.Octuplet
	if tree {
		nn := n - 1
		nodes = field.OctupletPool.Get(n)[:nn]
		nb.Download(unsafe.Slice((*uint32)(unsafe.Pointer(&nodes[0])), 8*nn))
		nb.Free()
	}
	next := field.ExtPool.Get(n / 2)
	dev.DownloadExts(next)
	layers.put(next, dev)
	if backendTiming {
		logrus.Infof("[gpu fold] layer %d, tree %v: %v", n, tree, time.Since(start))
	}
	return next, nodes, true
}

// foldCore folds the AoS layer src of n values into a new AoS vector, and
// with tree builds the nodes of its Merkle tree (heap order, n/2·2−1
// octuplets) into nb.
func foldCore(src Buf, n int, alpha field.Ext, genInv field.Element, tree bool) (dev, nb Buf) {
	half := n / 2
	consts := Alloc(6)
	defer consts.Free()
	consts.UploadExts([]field.Ext{alpha})
	var inv2, one field.Element
	one.SetOne()
	inv2.SetUint64(2)
	inv2.Inverse(&inv2)
	dev = Alloc(6 * half)
	must(C.kb_fold(src.u32(), dev.u32(), C.uint32_t(half), C.int(bits.TrailingZeros(uint(half))), C.uint32_t(genInv[0]),
		C.uint32_t(inv2[0]), C.uint32_t(one[0]), consts.u32(), streamCompute))
	if tree {
		nn := 2*half - 1
		nb = Alloc(8 * nn)
		must(C.kb_ext_leaves(dev.u32(), nb.At(8*(half-1)).u32(), C.uint32_t(half), streamCompute))
		for L := half / 2; L > 0; L /= 2 {
			must(C.kb_tree_level(nb.u32(), C.uint32_t(L), nil, 0, streamCompute))
		}
	}
	return dev, nb
}

// layerBackend is [fri.LayerBackend] on the device: the layers of the
// opening and the trees of the folded layers stay in device memory.
type layerBackend struct{}

// devLayer is a [fri.DeviceLayer]: n extension values, AoS.
type devLayer struct {
	buf Buf
	n   int
}

func (l *devLayer) Len() int { return l.n }

func (l *devLayer) Download() []field.Ext {
	out := field.ExtPool.Get(l.n)
	l.buf.DownloadExts(out)
	return out
}

func (l *devLayer) Release() { l.buf.Free() }

func (layerBackend) Deep(in *fri.DeepInput, running fri.DeviceLayer) (fri.DeviceLayer, bool) {
	var rl *devLayer
	if running != nil {
		var ok bool
		if rl, ok = running.(*devLayer); !ok {
			return nil, false
		}
	}
	start := time.Now()
	dev, ok := deepCore(in, rl)
	if !ok {
		return nil, false
	}
	if backendTiming {
		logrus.Infof("[gpu deep, resident] N %d, %d groups: %v", in.N, len(in.Groups), time.Since(start))
	}
	return &devLayer{buf: dev, n: in.N}, true
}

func (layerBackend) Fold(layer fri.DeviceLayer, alpha field.Ext, genInv field.Element, tree bool) (fri.DeviceLayer, fri.DeviceTree, bool) {
	l, ok := layer.(*devLayer)
	if !ok || l.n < foldMinN {
		return nil, nil, false
	}
	deepMu.Lock()
	defer deepMu.Unlock()
	start := time.Now()
	dev, nb := foldCore(l.buf, l.n, alpha, genInv, tree)
	var t fri.DeviceTree
	if tree {
		t = newDevTree(nb, l.n-1)
	}
	if backendTiming {
		logrus.Infof("[gpu fold, resident] layer %d, tree %v: %v", l.n, tree, time.Since(start))
	}
	return &devLayer{buf: dev, n: l.n / 2}, t, true
}

// devTree is a [fri.DeviceTree]: the nn nodes in device memory, heap order,
// with no injections, and a host cache of the nodes read so far.
type devTree struct {
	nb    Buf
	nn    int
	mu    sync.Mutex
	nodes map[int]field.Octuplet
}

func newDevTree(nb Buf, nn int) *devTree {
	t := &devTree{nb: nb, nn: nn, nodes: map[int]field.Octuplet{}}
	t.fetch([]int{0})
	return t
}

// fetch reads the nodes idx into the cache, in one gather.
func (t *devTree) fetch(idx []int) {
	if len(idx) == 0 {
		return
	}
	rows := make([]uint32, len(idx))
	for j, i := range idx {
		rows[j] = uint32(8 * i)
	}
	dev := Alloc(len(rows) + 8*len(rows))
	defer dev.Free()
	dev.Upload(rows)
	out := dev.At(len(rows))
	must(C.kb_gather_rows(t.nb.u32(), 1, 8, dev.u32(), C.int(len(rows)), out.u32(), streamCompute))
	words := make([]uint32, 8*len(rows))
	out.Download(words)
	for j, i := range idx {
		var o field.Octuplet
		copy(unsafe.Slice((*uint32)(unsafe.Pointer(&o)), 8), words[8*j:])
		t.nodes[i] = o
	}
}

// node returns node i, fetching it when it is not cached. The caller holds
// t.mu.
func (t *devTree) node(i int) field.Octuplet {
	o, ok := t.nodes[i]
	if !ok {
		t.fetch([]int{i})
		o = t.nodes[i]
	}
	return o
}

func (t *devTree) numLeaves() int { return (t.nn + 1) / 2 }
func (t *devTree) numLevel() int  { return bits.Len(uint(t.nn)) } // nn = 2^L − 1

func (t *devTree) Root() field.Octuplet {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.node(0)
}

func (t *devTree) OpenCap(depth int) fri.MerkleCap {
	if depth < 0 || depth > t.numLevel()-1 {
		panic("fri: treeCap depth out of bounds")
	}
	if depth == 0 {
		return fri.MerkleCap{}
	}
	start := 1<<depth - 1
	end := 2*start + 1
	t.mu.Lock()
	defer t.mu.Unlock()
	var missing []int
	for i := start; i < end; i++ {
		if _, ok := t.nodes[i]; !ok {
			missing = append(missing, i)
		}
	}
	t.fetch(missing)
	c := fri.MerkleCap{Nodes: make([]field.Octuplet, end-start), Aux: make([]*field.Octuplet, start)}
	for i := start; i < end; i++ {
		c.Nodes[i-start] = t.nodes[i]
	}
	return c
}

// branchNodes calls f with the leaf node and the siblings of the branch of
// leaf idx down to depth, from the leaf up, as fri.Tree.OpenBranchToDepth
// walks it.
func (t *devTree) branchNodes(idx, depth int, f func(level, node int)) {
	current := t.numLeaves() - 1 + idx
	f(-1, current)
	for level := t.numLevel() - 2; level >= depth; level-- {
		parent := (current - 1) / 2
		f(level, 2*parent+2-(idx&1))
		idx >>= 1
		current = parent
	}
}

func (t *devTree) Prefetch(idx []int, depth int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	seen := map[int]bool{}
	var missing []int
	for _, i := range idx {
		t.branchNodes(i, depth, func(_, node int) {
			if _, ok := t.nodes[node]; !ok && !seen[node] {
				seen[node] = true
				missing = append(missing, node)
			}
		})
	}
	t.fetch(missing)
}

func (t *devTree) OpenBranchToDepth(idx, depth int) fri.Branch {
	if idx < 0 || idx >= t.numLeaves() {
		panic("out of bound opening")
	}
	if depth < 0 || depth > t.numLevel()-1 {
		panic("fri: cap depth out of bounds")
	}
	n := t.numLevel() - 1 - depth
	b := fri.Branch{Siblings: make([]field.Octuplet, n), AuxSiblings: make([][]field.Octuplet, n)}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.branchNodes(idx, depth, func(level, node int) {
		if level < 0 {
			b.Leaf = t.node(node)
		} else {
			b.Siblings[level-depth] = t.node(node)
		}
	})
	return b
}

func (t *devTree) Nodes() []field.Octuplet {
	nodes := make([]field.Octuplet, t.nn)
	t.nb.Download(unsafe.Slice((*uint32)(unsafe.Pointer(&nodes[0])), 8*t.nn))
	return nodes
}

func (t *devTree) Release() { t.nb.Free() }

// timedDeepBackend is [deepBackend], timed in timing mode.
func timedDeepBackend(in *fri.DeepInput) ([]field.Ext, bool) {
	start := time.Now()
	out, ok := deepBackend(in)
	if ok && backendTiming {
		cols := 0
		for _, g := range in.Groups {
			cols += len(g.Columns)
		}
		logrus.Infof("[gpu deep] N %d, %d columns in %d groups: %v", in.N, cols, len(in.Groups), time.Since(start))
	}
	return out, ok
}
