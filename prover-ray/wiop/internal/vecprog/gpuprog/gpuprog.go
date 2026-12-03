//go:build gpu

// Package gpuprog lowers compiled [vecprog] programs to the device bytecode
// of crypto/koalabear/gpu, for the GPU paths of the wiop compilers.
package gpuprog

import (
	"unsafe"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/crypto/koalabear/gpu"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/internal/vecprog"
)

// Operand kinds of the device programs (kbq.cu).
const (
	opBReg   = 0
	opEReg   = 1
	opBLeaf  = 2
	opELeaf  = 3
	opBConst = 4
	opEConst = 5
)

// Device opcodes beyond the arithmetic ones (kbq.h).
const (
	opLinSet = 16
	opLinMac = 17
	opAcc    = 18
	opStore  = 19
	opAddTo  = 20
	opCheck  = 21
)

// Resolver maps what an exported program reads and writes on the host to
// device buffers.
type Resolver struct {
	// Leaf returns the device table of a leaf node (Offset is set by the
	// encoder from the node).
	Leaf func(nd *vecprog.ExportNode) gpu.Leaf
	// Cancel returns the device table of an Accumulate cancellation.
	Cancel func(c []field.Element) gpu.Buf
	// Dst returns the device planes of a Store or AddTo destination.
	Dst func(d []field.Ext) gpu.Buf
}

// Encode lowers ex to a device program: 5 words per instruction (op, dst, a,
// b, c), operands as kind<<28 | index. The caller sets the program's
// aggregate, scale and destination plane size.
func Encode(ex *vecprog.Export, r Resolver) *gpu.Program {
	p := &gpu.Program{NbBase: ex.NbBase, NbExt: ex.NbExt, N: ex.N, Ratio: ex.Ratio, Stride: ex.Stride}
	constIdx := func(v field.Ext) uint32 {
		p.Consts = append(p.Consts, unsafe.Slice((*uint32)(unsafe.Pointer(&v)), 6)...)
		return uint32(len(p.Consts)/6 - 1)
	}
	leafIdx := map[int]uint32{}
	operand := func(id int) uint32 {
		nd := &ex.Nodes[id]
		switch nd.Kind {
		case vecprog.NodeScalar:
			if nd.IsBase {
				return opBConst<<28 | constIdx(nd.S)
			}
			return opEConst<<28 | constIdx(nd.S)
		case vecprog.NodeVecBase, vecprog.NodeVecExt:
			idx, ok := leafIdx[id]
			if !ok {
				lf := r.Leaf(nd)
				lf.Offset = nd.Offset
				idx = uint32(len(p.Leaves))
				p.Leaves = append(p.Leaves, lf)
				leafIdx[id] = idx
			}
			if nd.Kind == vecprog.NodeVecBase {
				return opBLeaf<<28 | idx
			}
			return opELeaf<<28 | idx
		}
		if nd.IsBase {
			return opBReg<<28 | uint32(ex.Reg[id])
		}
		return opEReg<<28 | uint32(ex.Reg[id])
	}
	cancelIdx := map[*field.Element]uint32{}
	dstIdx := map[*field.Ext]uint32{}
	emit := func(w ...uint32) { p.Code = append(p.Code, w...) }
	for _, st := range ex.Steps {
		if st.Sink >= 0 {
			sk := &ex.Sinks[st.Sink]
			switch sk.Kind {
			case vecprog.SinkAccumulate:
				c := uint32(0xffffffff)
				if sk.Cancellation != nil {
					ptr := unsafe.SliceData(sk.Cancellation)
					idx, ok := cancelIdx[ptr]
					if !ok {
						idx = uint32(len(p.Cancels))
						p.Cancels = append(p.Cancels, r.Cancel(sk.Cancellation))
						cancelIdx[ptr] = idx
					}
					c = idx
				}
				emit(opAcc, 0, operand(sk.Root), constIdx(sk.Coef), c)
			case vecprog.SinkStore, vecprog.SinkAddTo:
				ptr := unsafe.SliceData(sk.Dst)
				idx, ok := dstIdx[ptr]
				if !ok {
					idx = uint32(len(p.Outs))
					p.Outs = append(p.Outs, r.Dst(sk.Dst))
					dstIdx[ptr] = idx
				}
				op := uint32(opStore)
				if sk.Kind == vecprog.SinkAddTo {
					op = opAddTo
				}
				emit(op, idx, operand(sk.Root), 0, 0)
			case vecprog.SinkCheck:
				emit(opCheck, 0, operand(sk.Root), 0, operand(sk.Guard))
			}
			continue
		}
		nd := &ex.Nodes[st.Node]
		dst := uint32(ex.Reg[st.Node])
		if nd.Kind == vecprog.NodeLinear {
			emit(opLinSet, dst, 0, constIdx(nd.S), 0)
			for i, a := range nd.Atoms {
				emit(opLinMac, dst, 0, constIdx(nd.Coefs[i]), operand(a))
			}
			continue
		}
		op := uint32(nd.Op)
		if !nd.IsBase {
			op += 8
		}
		a := operand(nd.Args[0])
		var b uint32
		if len(nd.Args) > 1 {
			b = operand(nd.Args[1])
		}
		emit(op, dst, a, b, 0)
	}
	return p
}

// HostLeaves uploads the host tables of leaves on demand, as full single
// cosets of n rows (padded leaves expanded), each once, and frees them.
type HostLeaves struct {
	n     int
	bufs  map[hostKey]gpu.Buf
	stage gpu.Buf
	owned map[hostKey]bool

	// Device, when set, returns a device copy of the host table starting at
	// ptr, written down to n rows (n words for a base table, 6n AoS words for
	// an extension one), which is then read instead of uploading the table.
	Device func(ptr unsafe.Pointer, ext bool) (gpu.Buf, bool)
}

type hostKey struct {
	ptr        unsafe.Pointer
	ext        bool
	padded     bool
	start, len int
	pad        field.Element
}

// NewHostLeaves serves leaves of n rows.
func NewHostLeaves(n int) *HostLeaves {
	return &HostLeaves{n: n, bufs: map[hostKey]gpu.Buf{}, owned: map[hostKey]bool{}}
}

// Leaf is a [Resolver.Leaf] for program leaves over host tables.
func (h *HostLeaves) Leaf(nd *vecprog.ExportNode) gpu.Leaf {
	ext := nd.Kind == vecprog.NodeVecExt
	k := hostKey{ext: ext, padded: nd.Padded, start: nd.Start, pad: nd.Pad}
	if ext {
		k.ptr, k.len = unsafe.Pointer(unsafe.SliceData(nd.TableExt)), len(nd.TableExt)
	} else {
		k.ptr, k.len = unsafe.Pointer(unsafe.SliceData(nd.TableBase)), len(nd.TableBase)
	}
	if b, ok := h.bufs[k]; ok {
		return gpu.Leaf{Table: b, PlaneStride: h.n}
	}
	n := h.n
	var b gpu.Buf
	if h.Device != nil {
		if src, ok := h.Device(k.ptr, ext); ok {
			if !ext && src.Words() == n {
				h.bufs[k] = src
				return gpu.Leaf{Table: src, PlaneStride: n}
			}
			if ext && src.Words() == 6*n {
				b = gpu.Alloc(6 * n)
				gpu.AoSToPlanar(src, b, n, n)
				h.bufs[k], h.owned[k] = b, true
				return gpu.Leaf{Table: b, PlaneStride: n}
			}
		}
	}
	if !ext {
		rows := nd.TableBase
		if nd.Padded {
			rows = expand(nd.TableBase, nd.Pad, nd.Start, n)
		}
		if len(rows) != n {
			panic("gpuprog: a base leaf is not a single coset of n rows")
		}
		b = gpu.Alloc(n)
		b.UploadElements(rows)
	} else {
		rows := nd.TableExt
		if nd.Padded {
			rows = expand(nd.TableExt, field.Lift(nd.Pad), nd.Start, n)
		}
		if len(rows) != n {
			panic("gpuprog: an extension leaf is not a single coset of n rows")
		}
		if h.stage.Words() < 6*n {
			h.stage.Free()
			h.stage = gpu.Alloc(6 * n)
		}
		h.stage.UploadExts(rows)
		b = gpu.Alloc(6 * n)
		gpu.AoSToPlanar(h.stage, b, n, n)
	}
	h.bufs[k], h.owned[k] = b, true
	return gpu.Leaf{Table: b, PlaneStride: n}
}

// Free releases the uploaded tables.
func (h *HostLeaves) Free() {
	for k, b := range h.bufs {
		if h.owned[k] {
			b.Free()
		}
		delete(h.bufs, k)
		delete(h.owned, k)
	}
	h.stage.Free()
}

// expand lays a padded coset out in full: rows [start, start+len(data)) hold
// data (a start below zero drops the first -start rows), the others pad.
func expand[T any](data []T, pad T, start, n int) []T {
	out := make([]T, n)
	for i := range out {
		out[i] = pad
	}
	skip := max(-start, 0)
	copy(out[max(start, 0):], data[skip:])
	return out
}
