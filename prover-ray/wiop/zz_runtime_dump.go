package wiop

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"io"
	"slices"
	"unsafe"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
)

// zzDumpMagic starts a dump written by [ZZDumpAssign].
const zzDumpMagic uint64 = 0x7a7a_6475_6d70_0001 // "zzdump", v1

// ZZDumpAssign runs assign on a fresh runtime of sys and writes what it
// assigned, the columns and the cells, to w, so that [ZZLoadAssign] can replay
// it without the assign function's inputs (guest, tracing). Objects are keyed
// by their ObjectID: the dump is only valid for a System compiled the same
// way.
func ZZDumpAssign(sys *System, assign func(rt *Runtime), w io.Writer) error {
	rt := NewRuntime(sys)
	before := make(map[ObjectID]bool, len(rt.columns))
	for id := range rt.columns {
		before[id] = true
	}
	beforeCells := make(map[ObjectID]bool, len(rt.cells))
	for id := range rt.cells {
		beforeCells[id] = true
	}
	assign(rt)
	if len(rt.state) != 0 {
		return fmt.Errorf("wiop: dump: assign set %d state entries, which a dump does not carry", len(rt.state))
	}
	bw := bufio.NewWriterSize(w, 1<<20)
	put := func(v uint64) { _ = binary.Write(bw, binary.LittleEndian, v) }
	putWords := func(p unsafe.Pointer, n int) {
		if n > 0 {
			_, _ = bw.Write(unsafe.Slice((*byte)(p), 4*n))
		}
	}
	put(zzDumpMagic)

	var cols []ObjectID
	for id := range rt.columns {
		if !before[id] {
			cols = append(cols, id)
		}
	}
	slices.Sort(cols)
	put(uint64(len(cols)))
	for _, id := range cols {
		cv := rt.columns[id]
		put(uint64(id))
		put(uint64(cv.Padding[0]))
		n := cv.Plain.Len()
		switch {
		case n == 0:
			put(0)
			put(0)
		case cv.Plain.IsBase():
			put(0)
			put(uint64(n))
			putWords(unsafe.Pointer(&cv.Plain.AsBase()[0]), n)
		default:
			put(1)
			put(uint64(n))
			putWords(unsafe.Pointer(&cv.Plain.AsExt()[0]), 6*n)
		}
	}

	var cells []ObjectID
	for id := range rt.cells {
		if !beforeCells[id] {
			cells = append(cells, id)
		}
	}
	slices.Sort(cells)
	put(uint64(len(cells)))
	for _, id := range cells {
		v := rt.cells[id]
		put(uint64(id))
		if v.IsBase() {
			put(0)
		} else {
			put(1)
		}
		putWords(unsafe.Pointer(&v.Ext), 6)
	}
	return bw.Flush()
}

// ZZLoadAssign reads a dump of [ZZDumpAssign] and returns an assign function
// replaying it on a runtime of sys.
func ZZLoadAssign(sys *System, r io.Reader) (func(rt *Runtime), error) {
	br := bufio.NewReaderSize(r, 1<<20)
	get := func() uint64 {
		var v uint64
		if err := binary.Read(br, binary.LittleEndian, &v); err != nil {
			panic(fmt.Errorf("wiop: load: %w", err))
		}
		return v
	}
	getWords := func(p unsafe.Pointer, n int) {
		if n == 0 {
			return
		}
		if _, err := io.ReadFull(br, unsafe.Slice((*byte)(p), 4*n)); err != nil {
			panic(fmt.Errorf("wiop: load: %w", err))
		}
	}
	if get() != zzDumpMagic {
		return nil, fmt.Errorf("wiop: load: not a dump")
	}
	colByID := map[ObjectID]*Column{}
	cellByID := map[ObjectID]*Cell{}
	for _, rd := range sys.Rounds {
		for _, c := range rd.Columns {
			colByID[c.Context.ID] = c
		}
		for _, c := range rd.Cells {
			cellByID[c.Context.ID] = c
		}
	}

	type colAssign struct {
		col *Column
		cv  *ConcreteVector
	}
	type cellAssign struct {
		cell *Cell
		v    field.Gen
	}
	var cols []colAssign
	for range get() {
		id := ObjectID(get())
		col := colByID[id]
		if col == nil {
			return nil, fmt.Errorf("wiop: load: no column %d in the system", id)
		}
		cv := &ConcreteVector{}
		cv.Padding[0] = uint32(get())
		isExt, n := get(), int(get())
		switch {
		case n == 0:
			cv.Plain = field.VecFromBase([]field.Element{})
		case isExt == 0:
			v := make([]field.Element, n)
			getWords(unsafe.Pointer(&v[0]), n)
			cv.Plain = field.VecFromBase(v)
		default:
			v := make([]field.Ext, n)
			getWords(unsafe.Pointer(&v[0]), 6*n)
			cv.Plain = field.VecFromExt(v)
		}
		cols = append(cols, colAssign{col, cv})
	}
	var cells []cellAssign
	for range get() {
		id := ObjectID(get())
		cell := cellByID[id]
		if cell == nil {
			return nil, fmt.Errorf("wiop: load: no cell %d in the system", id)
		}
		isExt := get()
		var e field.Ext
		getWords(unsafe.Pointer(&e), 6)
		v := field.ElemFromExt(e)
		if isExt == 0 {
			v = field.ElemFromBase(e.B0.A0)
		}
		cells = append(cells, cellAssign{cell, v})
	}
	return func(rt *Runtime) {
		for _, c := range cols {
			// A fresh copy per run: a prover may keep or modify assignments.
			cv := *c.cv
			if c.cv.Plain.IsBase() {
				cv.Plain = field.VecFromBase(slices.Clone(c.cv.Plain.AsBase()))
			} else {
				cv.Plain = field.VecFromExt(slices.Clone(c.cv.Plain.AsExt()))
			}
			rt.AssignColumn(c.col, &cv)
		}
		for _, c := range cells {
			rt.AssignCell(c.cell, c.v)
		}
	}, nil
}
