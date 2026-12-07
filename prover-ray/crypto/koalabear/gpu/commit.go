//go:build gpu

package gpu

/*
#include "kb.h"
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
)

// Options selects how [Workspace.Commit] moves data and times itself.
type Options struct {
	// Pinned packs the plaintext into pinned host memory (timed as Pack) and
	// uploads it asynchronously, overlapped with the encoding. Otherwise each
	// column is uploaded from the Go heap (pageable) with a blocking copy.
	Pinned bool
	// Phased waits for the device after every phase so that each one is timed
	// on its own. It serializes the upload and the encoding.
	Phased bool
	// CopyBack copies the codewords and the tree nodes to pinned host memory
	// (timed as CopyBack), as needed while the opening still runs on the CPU.
	CopyBack bool
}

// Timings is the wall time of one commit. Upload, Encode, Leaves and Tree
// are only meaningful with [Options.Phased].
type Timings struct {
	Pack, Upload, Encode, Leaves, Tree, CopyBack, Total time.Duration
	// Encode split into the bit-reversed copy, the inverse and the forward
	// NTT (phased only).
	Spread, INTT, NTT time.Duration
	// Compressions is the number of Poseidon2 compressions of the leaves.
	Compressions int
}

func (t Timings) String() string {
	ms := func(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }
	return fmt.Sprintf("pack %.1f upload %.1f encode %.1f leaves %.1f (%dM compressions) tree %.1f copyback %.1f total %.1f ms",
		ms(t.Pack), ms(t.Upload), ms(t.Encode), ms(t.Leaves), t.Compressions>>20, ms(t.Tree), ms(t.CopyBack), ms(t.Total))
}

// Workspace owns the device and pinned memory of commits, grown on demand
// and reused, so that a commit does not pay for allocations. The results of
// a commit live in it until the next commit.
type Workspace struct {
	dev    devBuf
	pinned hostBuf
	back   hostBuf

	// layout of the last commit
	sizes     []sizeLayout
	nodesOff  int // word offset of the tree nodes in dev
	numLeaves int

	// stashed columns of the commit in progress, per size: copied into the
	// plaintext on the device instead of being packed and uploaded
	stashed [][]stashCopy
}

// stashCopy is a stashed column (see [StashExt]) to copy to word dst of the
// workspace's device memory.
type stashCopy struct {
	dst, words int
	src        Buf
	owned      bool
	taken      func()
}

// Free releases the workspace memory.
func (ws *Workspace) Free() {
	ws.dev.free()
	ws.pinned.free()
	ws.back.free()
}

type groupLayout struct {
	baseWidth, extWidth int
	cols                []uint64 // device addresses of the stream columns
	ptrOff              int      // word offset of cols in the pointer table
	digestOff           int      // word offset of the group's digests (non-bottom sizes)
}

type sizeLayout struct {
	i, logn, n    int
	nBase, nExt   int
	stageOff      int // word offset of the plaintext in dev
	codeOff       int // word offset of the codewords in dev, (nBase+6 nExt) columns of 2n
	groups        []groupLayout
	hostStageWord int // word offset of the plaintext in the pinned buffer
}

func (s *sizeLayout) width() int      { return s.nBase + 6*s.nExt }
func (s *sizeLayout) stageWords() int { return s.width() * s.n }

// Commit computes on the device what [fri.Commit] computes for the rate-2
// encoders of table, and returns the Merkle root. With opt.CopyBack it also
// returns the codewords and the tree nodes in host memory.
func (ws *Workspace) Commit(table fri.MultiSizeTable, opt Options) (root field.Octuplet, t Timings, err error) {
	if err = Init(); err != nil {
		return root, t, err
	}
	start := time.Now()
	ws.stashed = nil
	// Every commit empties the stash, taken or not (see [StashExt]).
	defer func() {
		syncStream(streamCompute)
		for _, copies := range ws.stashed {
			for i := range copies {
				if copies[i].owned {
					copies[i].src.Free()
				} else if copies[i].taken != nil {
					copies[i].taken()
				}
			}
		}
		ws.stashed = nil
		dropStash()
	}()
	bottom := len(table) - 1
	grouped := false
	for i := range table {
		grouped = grouped || table[i].Groups != nil
	}

	// Layout of the device arena: plaintext, codewords, digests, nodes,
	// pointer tables.
	words := 0
	take := func(n int) int { o := words; words += n; return o }
	ws.sizes = ws.sizes[:0]
	stageWords := 0
	for i := range table {
		nb, ne := len(table[i].Base), len(table[i].Ext)
		if nb+ne == 0 {
			continue
		}
		s := sizeLayout{i: i, logn: i, n: 1 << i, nBase: nb, nExt: ne}
		s.hostStageWord = stageWords
		stageWords += s.stageWords()
		s.stageOff = take(s.stageWords())
		ws.sizes = append(ws.sizes, s)
	}
	for k := range ws.sizes {
		s := &ws.sizes[k]
		s.codeOff = take(s.width() * 2 * s.n)
	}
	N := 2 << bottom
	ws.numLeaves = N
	if grouped {
		ws.numLeaves = N / 2
	}
	for k := range ws.sizes {
		s := &ws.sizes[k]
		shapes := table[s.i].Groups
		if !grouped || shapes == nil {
			shapes = []fri.GroupShape{{BaseWidth: s.nBase, ExtWidth: s.nExt}}
		}
		b, e := 0, 0
		for _, g := range shapes {
			gl := groupLayout{baseWidth: g.BaseWidth, extWidth: g.ExtWidth}
			for c := b; c < b+g.BaseWidth; c++ {
				gl.cols = append(gl.cols, uint64(c))
			}
			for c := e; c < e+g.ExtWidth; c++ {
				for l := range 6 {
					gl.cols = append(gl.cols, uint64(s.nBase+6*c+l))
				}
			}
			b, e = b+g.BaseWidth, e+g.ExtWidth
			if s.i != bottom {
				gl.digestOff = take(8 * s.n)
			}
			s.groups = append(s.groups, gl)
		}
	}
	ws.nodesOff = take(8 * (2*ws.numLeaves - 1))
	// pointer tables: the group columns, then per level the injected digests
	var ptrs []uint64
	for k := range ws.sizes {
		s := &ws.sizes[k]
		for g := range s.groups {
			s.groups[g].ptrOff = len(ptrs)
			ptrs = append(ptrs, s.groups[g].cols...) // column indexes, fixed below
		}
	}
	levels := bits.Len(uint(ws.numLeaves)) - 1
	injOff := make([]int, levels)
	injCount := make([]int, levels)
	for lvl := range levels {
		injOff[lvl] = len(ptrs)
		for k := range ws.sizes {
			s := &ws.sizes[k]
			if s.i == bottom || s.i != lvl {
				continue
			}
			for g := range s.groups {
				ptrs = append(ptrs, uint64(s.groups[g].digestOff))
				injCount[lvl]++
			}
		}
	}
	// Leaf-hashing jobs: one per group of the upper sizes, and one for the
	// bottom size, whose groups chain into the tree leaves. Longest chains
	// first, so that they start first.
	var jobs []leafJob
	var groups []leafGroup
	var jobSize []int // size index of each group
	for k := range ws.sizes {
		s := &ws.sizes[k]
		for g := range s.groups {
			gl := &s.groups[g]
			var h [3]field.Element
			h[0].SetUint64(fri.LeafDomainTag)
			h[1].SetUint64(uint64(gl.baseWidth))
			h[2].SetUint64(uint64(gl.extWidth))
			if s.i != bottom || g == 0 {
				jb := leafJob{g0: uint32(len(groups)), paired: 1, nLeaves: uint32(s.n)}
				if s.i == bottom && !grouped {
					jb.paired, jb.nLeaves = 0, uint32(2*s.n)
				}
				jobs = append(jobs, jb)
			}
			jobs[len(jobs)-1].ng++
			groups = append(groups, leafGroup{W: uint32(len(gl.cols)), h0: h[0][0], h1: h[1][0], h2: h[2][0]})
			jobSize = append(jobSize, k)
		}
	}
	chainLen := func(jb *leafJob) int {
		n := int(jb.ng) - 1
		for g := jb.g0; g < jb.g0+jb.ng; g++ {
			n += (3 + int(1+jb.paired)*int(groups[g].W) + 7) / 8
		}
		return n
	}
	slices.SortStableFunc(jobs, func(a, b leafJob) int { return chainLen(&b) - chainLen(&a) })
	leafBlocks := 0
	for i := range jobs {
		jobs[i].blockStart = uint32(leafBlocks)
		leafBlocks += (int(jobs[i].nLeaves) + C.KB_LEAF_THREADS - 1) / C.KB_LEAF_THREADS
		t.Compressions += int(jobs[i].nLeaves) * chainLen(&jobs[i])
	}
	groupsAt := len(ptrs)
	ptrs = append(ptrs, make([]uint64, len(groups)*int(unsafe.Sizeof(leafGroup{}))/8)...)
	jobsAt := len(ptrs)
	ptrs = append(ptrs, make([]uint64, len(jobs)*int(unsafe.Sizeof(leafJob{}))/8)...)

	ptrOff := take(2*len(ptrs) + 2)
	ptrOff += ptrOff & 1 // 8-byte alignment
	ws.ensure(4 * words)
	// Turn indexes and offsets into device addresses.
	for k := range ws.sizes {
		s := &ws.sizes[k]
		for g := range s.groups {
			gl := &s.groups[g]
			for c := range gl.cols {
				ptrs[gl.ptrOff+c] = ws.dev.addr(s.codeOff + int(gl.cols[c])*2*s.n)
			}
		}
	}
	for lvl := range levels {
		for c := range injCount[lvl] {
			ptrs[injOff[lvl]+c] = ws.dev.addr(int(ptrs[injOff[lvl]+c]))
		}
	}
	gi := 0
	for k := range ws.sizes {
		for g := range ws.sizes[k].groups {
			groups[gi].cols = ws.dev.addr(ptrOff + 2*ws.sizes[k].groups[g].ptrOff)
			gi++
		}
	}
	for i := range jobs {
		jb := &jobs[i]
		if s := &ws.sizes[jobSize[jb.g0]]; s.i == bottom {
			jb.out = ws.dev.addr(ws.nodesOff + 8*(ws.numLeaves-1))
		} else {
			jb.out = ws.dev.addr(s.groups[int(jb.g0)-firstGroup(ws.sizes, jobSize[jb.g0])].digestOff)
		}
	}
	if len(groups) > 0 {
		copy(ptrs[groupsAt:jobsAt], unsafe.Slice((*uint64)(unsafe.Pointer(&groups[0])), jobsAt-groupsAt))
	}
	if len(jobs) > 0 {
		copy(ptrs[jobsAt:], unsafe.Slice((*uint64)(unsafe.Pointer(&jobs[0])), len(ptrs)-jobsAt))
	}
	if len(ptrs) > 0 {
		h2dSync(ws.dev, 4*ptrOff, unsafe.Pointer(&ptrs[0]), 8*len(ptrs))
	}

	phase := func(d *time.Duration, from time.Time) time.Time {
		if opt.Phased {
			syncDevice()
			now := time.Now()
			*d = now.Sub(from)
			return now
		}
		return from
	}

	// Upload.
	mark := time.Now()
	if opt.Pinned {
		ws.ensurePinned(4 * stageWords)
		ws.pack(table)
		t.Pack = time.Since(mark)
		mark = time.Now()
		if opt.Phased {
			for k := range ws.sizes {
				ws.upload(k, streamCopy)
			}
		}
	} else {
		for k := range ws.sizes {
			s := &ws.sizes[k]
			off := s.stageOff
			for _, col := range table[s.i].Base {
				h2dSync(ws.dev, 4*off, unsafe.Pointer(&col[0]), 4*s.n)
				off += s.n
			}
			for _, col := range table[s.i].Ext {
				h2dSync(ws.dev, 4*off, unsafe.Pointer(&col[0]), 24*s.n)
				off += 6 * s.n
			}
		}
	}
	mark = phase(&t.Upload, mark)

	// Encode, largest size first. Pinned and not phased, each size's upload is
	// queued on the copy stream just before its encode, which waits for it:
	// the encode of a size overlaps the uploads of the smaller ones.
	for k := len(ws.sizes) - 1; k >= 0; k-- {
		s := &ws.sizes[k]
		if opt.Pinned && !opt.Phased {
			ws.upload(k, streamCopy)
			wait(streamCompute, streamCopy)
		}
		if k < len(ws.stashed) {
			// After the upload of the size, which leaves their slots stale.
			for _, sc := range ws.stashed[k] {
				must(C.kb_d2d(unsafe.Pointer(ws.dev.u32(sc.dst)), sc.src.ptr, C.size_t(4*sc.words), streamCompute))
			}
		}
		tw := twiddlesFor(s.logn)
		code := ws.dev.u32(s.codeOff)
		sub := func(d *time.Duration, f func()) {
			if !opt.Phased {
				f()
				return
			}
			s := time.Now()
			f()
			syncStream(streamCompute)
			*d += time.Since(s)
		}
		second := ws.dev.u32(s.codeOff + s.n)
		sub(&t.Spread, func() {
			must(C.kb_spread(ws.dev.u32(s.stageOff), code, C.int(s.logn), C.int(s.nBase), C.int(s.nExt), streamCompute))
		})
		sub(&t.INTT, func() {
			must(C.kb_ntt(second, C.uint64_t(2*s.n), C.int(s.width()), C.int(s.logn), 0, tw.inv.u32(0), tw.twist.u32(0), streamCompute))
		})
		sub(&t.NTT, func() {
			must(C.kb_ntt(second, C.uint64_t(2*s.n), C.int(s.width()), C.int(s.logn), 1, tw.fwd.u32(0), nil, streamCompute))
		})
	}
	mark = phase(&t.Encode, mark)

	// Leaves.
	must(C.kb_hash_leaf_jobs((*C.KbLeafJob)(unsafe.Pointer(ws.dev.u32(ptrOff+2*jobsAt))), C.int(len(jobs)),
		(*C.KbLeafGroup)(unsafe.Pointer(ws.dev.u32(ptrOff+2*groupsAt))), C.uint32_t(leafBlocks), streamCompute))
	mark = phase(&t.Leaves, mark)

	// Internal levels.
	for L := ws.numLeaves / 2; L > 0; L /= 2 {
		lvl := bits.Len(uint(L)) - 1
		inj := (**C.uint32_t)(unsafe.Pointer(ws.dev.u32(ptrOff + 2*injOff[lvl])))
		must(C.kb_tree_level(ws.dev.u32(ws.nodesOff), C.uint32_t(L), inj, C.int(injCount[lvl]), streamCompute))
	}
	syncStream(streamCompute)
	if opt.Phased {
		t.Tree = time.Since(mark)
	}
	d2hSync(unsafe.Pointer(&root[0]), ws.dev, 4*ws.nodesOff, 32)

	if opt.CopyBack {
		mark = time.Now()
		ws.copyBack()
		t.CopyBack = time.Since(mark)
	}
	t.Total = time.Since(start)
	return root, t, nil
}

// leafGroup and leafJob are KbLeafGroup and KbLeafJob (see kb.h).
type leafGroup struct {
	cols          uint64
	W, h0, h1, h2 uint32
}

type leafJob struct {
	out                                    uint64
	g0, ng, paired, nLeaves, blockStart, _ uint32
}

func init() {
	if unsafe.Sizeof(leafGroup{}) != C.sizeof_KbLeafGroup || unsafe.Sizeof(leafJob{}) != C.sizeof_KbLeafJob {
		panic("gpu: leaf job layouts differ from kb.h")
	}
}

// firstGroup is the index, among all groups of sizes in order, of the first
// group of size k.
func firstGroup(sizes []sizeLayout, k int) int {
	n := 0
	for i := range k {
		n += len(sizes[i].groups)
	}
	return n
}

// upload queues the pinned plaintext of size k on stream, but for its
// stashed columns.
func (ws *Workspace) upload(k int, stream int) {
	s := &ws.sizes[k]
	host := ws.pinned.words()
	put := func(from, to int) { // device words [from, to) of the size's plaintext
		if to > from {
			h2d(ws.dev, 4*from, unsafe.Pointer(&host[s.hostStageWord+from-s.stageOff]), 4*(to-from), stream)
		}
	}
	// Skip the stashed columns, which the device copies over (their slots in
	// the pinned buffer are stale): they are in column order.
	at := s.stageOff
	if k < len(ws.stashed) {
		for _, sc := range ws.stashed[k] {
			put(at, sc.dst)
			at = sc.dst + sc.words
		}
	}
	put(at, s.stageOff+s.stageWords())
}

// pack copies the plaintext of every size into the pinned buffer, in the
// device staging layout, in parallel over columns.
func (ws *Workspace) pack(table fri.MultiSizeTable) {
	host := ws.pinned.words()
	ws.stashed = make([][]stashCopy, len(ws.sizes))
	type job struct {
		dst []uint32
		src unsafe.Pointer
	}
	var jobs []job
	for k := range ws.sizes {
		s := &ws.sizes[k]
		off := s.hostStageWord
		for _, col := range table[s.i].Base {
			src := unsafe.Pointer(&col[0])
			if buf, owned, taken, ok := takeStash(src, s.n); ok {
				ws.stashed[k] = append(ws.stashed[k], stashCopy{dst: s.stageOff + off - s.hostStageWord, words: s.n, src: buf, owned: owned, taken: taken})
			} else {
				jobs = append(jobs, job{host[off : off+s.n], src})
			}
			off += s.n
		}
		for _, col := range table[s.i].Ext {
			src := unsafe.Pointer(&col[0])
			if buf, owned, taken, ok := takeStash(src, 6*s.n); ok {
				ws.stashed[k] = append(ws.stashed[k], stashCopy{dst: s.stageOff + off - s.hostStageWord, words: 6 * s.n, src: buf, owned: owned, taken: taken})
			} else {
				jobs = append(jobs, job{host[off : off+6*s.n], src})
			}
			off += 6 * s.n
		}
	}
	var wg sync.WaitGroup
	ch := make(chan job)
	for range 8 {
		wg.Go(func() {
			for j := range ch {
				copy(j.dst, unsafe.Slice((*uint32)(j.src), len(j.dst)))
			}
		})
	}
	for _, j := range jobs {
		ch <- j
	}
	close(ch)
	wg.Wait()
}

// copyBack copies the codewords and the tree nodes of the last commit into
// the pinned copy-back buffer, as one transfer per size.
func (ws *Workspace) copyBack() {
	total := 8 * (2*ws.numLeaves - 1)
	for k := range ws.sizes {
		total += ws.sizes[k].width() * 2 * ws.sizes[k].n
	}
	ws.ensureBack(4 * total)
	off := 0
	for k := range ws.sizes {
		s := &ws.sizes[k]
		w := s.width() * 2 * s.n
		d2h(unsafe.Add(ws.back.ptr, 4*off), ws.dev, 4*s.codeOff, 4*w, streamCopy)
		off += w
	}
	d2h(unsafe.Add(ws.back.ptr, 4*off), ws.dev, 4*ws.nodesOff, 4*8*(2*ws.numLeaves-1), streamCopy)
	syncStream(streamCopy)
}

// Host returns the codewords and tree nodes of the last commit made with
// [Options.CopyBack], in fri's layout (extension codewords as E6 values).
func (ws *Workspace) Host(table fri.MultiSizeTable) (fri.MultiSizeTable, []field.Octuplet) {
	back := ws.back.words()
	enc := make(fri.MultiSizeTable, len(table))
	off := 0
	for k := range ws.sizes {
		s := &ws.sizes[k]
		N := 2 * s.n
		col := func(c int) []uint32 { return back[off+c*N : off+(c+1)*N] }
		for c := range s.nBase {
			v := make([]field.Element, N)
			for r := range N {
				v[r][0] = col(c)[r]
			}
			enc[s.i].Base = append(enc[s.i].Base, v)
		}
		for e := range s.nExt {
			v := make([]field.Ext, N)
			for r := range N {
				w := (*[6]uint32)(unsafe.Pointer(&v[r]))
				for l := range 6 {
					w[l] = col(s.nBase + 6*e + l)[r]
				}
			}
			enc[s.i].Ext = append(enc[s.i].Ext, v)
		}
		enc[s.i].Groups = table[s.i].Groups
		off += s.width() * N
	}
	nodes := make([]field.Octuplet, 2*ws.numLeaves-1)
	copy(unsafe.Slice((*uint32)(unsafe.Pointer(&nodes[0])), 8*len(nodes)), back[off:])
	return enc, nodes
}

func (ws *Workspace) ensure(bytes int) {
	if ws.dev.bytes < bytes {
		putArena(ws.dev)
		ws.dev = getArena(bytes)
	}
}

func (ws *Workspace) ensurePinned(bytes int) {
	if ws.pinned.bytes < bytes {
		ws.pinned.free()
		ws.pinned = allocPinned(bytes)
	}
}

func (ws *Workspace) ensureBack(bytes int) {
	if ws.back.bytes < bytes {
		ws.back.free()
		ws.back = allocPinned(bytes)
	}
}
