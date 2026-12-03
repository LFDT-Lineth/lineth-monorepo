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

// hostTree copies the tree of the last commit of ws to the host.
func (ws *Workspace) hostTree(witness fri.MultiSizeTable) *fri.Tree {
	syncStream(streamCompute)
	nNodes := 2*ws.numLeaves - 1
	nodes := field.OctupletPool.Get(2 * ws.numLeaves)[:nNodes]
	d2hSync(unsafe.Pointer(&nodes[0]), ws.dev, 4*ws.nodesOff, 32*nNodes)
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
	return fri.NewTreeFromLevels(nodes, inj)
}

// deepMinN is the smallest codeword the DEEP backend takes when every
// column is in host memory; below it the upload costs more than the CPU.
const deepMinN = 1 << 14

var deepMu sync.Mutex

// deepBackend computes [fri.DeepInput] on the device, see [fri.Level.EvalsAt].
func deepBackend(in *fri.DeepInput) ([]field.Ext, bool) {
	onDevice := false
	for _, g := range in.Groups {
		for _, c := range g.Columns {
			if c.Device != nil {
				if _, ok := c.Device.Codewords.(*deviceCommit); !ok {
					return nil, false
				}
				onDevice = true
			}
		}
	}
	if len(in.Groups) == 0 || (!onDevice && in.N < deepMinN) {
		return nil, false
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
	planar(dbi, in.DenomBaseInv)
	var runningPtr *C.uint32_t
	if in.Running != nil {
		planar(running, in.Running)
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
	out := field.ExtPool.Get(n)
	PlanarToAoS(evals, n, aos, n)
	aos.DownloadExts(out)
	return out, true
}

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
