package wiop

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"io"
	"slices"
	"sync"
	"unsafe"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
)

// zzDumpMagic starts a dump written by [ZZDumpAssign].
const zzDumpMagic uint64 = 0x7a7a_6475_6d70_0002 // "zzdump", v2

// ZZInputAction tells, for [ZZDumpAssign] and [ZZLoadAssign], the prover
// actions that assign prover input in a later round than 0 (from state the
// assign function left in the runtime), such as the trace round of
// zkcdriver. Nil means none.
type ZZInputAction func(a ProverAction) bool

// ZZDumpAssign runs assign on a fresh runtime of sys and writes what it
// assigned, the columns and the cells, to w, so that [ZZLoadAssign] can replay
// it without the assign function's inputs (guest, tracing). When input
// actions are given, it also proves up to the last of them and records the
// columns each one assigns, with their round. Objects are keyed by their
// ObjectID: the dump is only valid for a System compiled the same way.
func ZZDumpAssign(sys *System, assign func(rt *Runtime), input ZZInputAction, w io.Writer) error {
	rt := NewRuntime(sys)
	assigned := func() map[ObjectID]bool {
		m := make(map[ObjectID]bool, len(rt.columns))
		for id := range rt.columns {
			m[id] = true
		}
		return m
	}
	before := assigned()
	beforeCells := make(map[ObjectID]bool, len(rt.cells))
	for id := range rt.cells {
		beforeCells[id] = true
	}
	assign(rt)
	lastInput := -1
	if input != nil {
		for _, rd := range sys.Rounds {
			for _, a := range rd.ProverActions {
				if input(a) {
					lastInput = rd.ID
				}
			}
		}
	}
	if len(rt.state) != 0 && lastInput < 0 {
		return fmt.Errorf("wiop: dump: assign set %d state entries, which a dump does not carry", len(rt.state))
	}

	type rec struct {
		round int
		id    ObjectID
	}
	var cols []rec
	for id := range rt.columns {
		if !before[id] {
			cols = append(cols, rec{0, id})
		}
	}
	var cells []ObjectID
	for id := range rt.cells {
		if !beforeCells[id] {
			cells = append(cells, id)
		}
	}
	// Prove up to the last input action, recording what the input actions
	// assign.
	for lastInput > 0 {
		for _, a := range rt.CurrentRound().ProverActions {
			if !input(a) {
				a.Run(rt)
				continue
			}
			pre := assigned()
			a.Run(rt)
			for id := range rt.columns {
				if !pre[id] {
					cols = append(cols, rec{rt.currentRound.ID, id})
				}
			}
		}
		if rt.currentRound.ID >= lastInput {
			break
		}
		rt.AdvanceRound()
	}
	slices.SortFunc(cols, func(a, b rec) int {
		if a.round != b.round {
			return a.round - b.round
		}
		return int(a.id) - int(b.id)
	})
	slices.Sort(cells)

	bw := bufio.NewWriterSize(w, 1<<20)
	put := func(v uint64) { _ = binary.Write(bw, binary.LittleEndian, v) }
	putWords := func(p unsafe.Pointer, n int) {
		if n > 0 {
			_, _ = bw.Write(unsafe.Slice((*byte)(p), 4*n))
		}
	}
	put(zzDumpMagic)
	put(uint64(len(cols)))
	for _, c := range cols {
		cv := rt.columns[c.id]
		cv.Materialize()
		put(uint64(c.round))
		put(uint64(c.id))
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

type zzColAssign struct {
	col *Column
	cv  *ConcreteVector
	// pre is a copy made by [ZZPrepareReplay] for the next run, if any.
	pre *ConcreteVector
}

func (c *zzColAssign) clone() *ConcreteVector {
	cv := *c.cv
	if c.cv.Plain.IsBase() {
		cv.Plain = field.VecFromBase(slices.Clone(c.cv.Plain.AsBase()))
	} else {
		cv.Plain = field.VecFromExt(slices.Clone(c.cv.Plain.AsExt()))
	}
	return &cv
}

func (c *zzColAssign) assign(rt *Runtime) {
	// A fresh copy per run: a prover may keep or modify assignments.
	cv := c.pre
	c.pre = nil
	if cv == nil {
		cv = c.clone()
	}
	rt.AssignColumn(c.col, cv)
}

// zzReplays holds the columns of each system loaded by [ZZLoadAssign], for
// [ZZPrepareReplay].
var (
	zzReplaysMu sync.Mutex
	zzReplays   = map[*System][]*zzColAssign{}
)

// ZZPrepareReplay makes, ahead of the next prove of a system loaded by
// [ZZLoadAssign], the fresh copies of the dumped columns that the prove
// assigns, in parallel. A prove timed after it leaves the copy out, as a
// production prove does from a shard prepared before it (see
// zkcdriver.PrepareShard). It does nothing for a system not loaded from a dump.
func ZZPrepareReplay(sys *System) {
	zzReplaysMu.Lock()
	cols := zzReplays[sys]
	zzReplaysMu.Unlock()
	var wg sync.WaitGroup
	for _, c := range cols {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c.pre = c.clone()
		}()
	}
	wg.Wait()
	if DevicePreload == nil {
		return
	}
	// The device copies, by round, as zkcdriver.PrepareShard makes them.
	byRound := map[*Round][][]field.Element{}
	for _, c := range cols {
		if c.pre.Plain.IsBase() {
			byRound[c.col.Round()] = append(byRound[c.col.Round()], c.pre.Plain.AsBase())
		}
	}
	zzPreloadsMu.Lock()
	defer zzPreloadsMu.Unlock()
	for round, base := range byRound {
		if release := zzPreloads[round].release; release != nil {
			release()
		}
		stash, release := DevicePreload(base)
		zzPreloads[round] = zzPreload{stash, release}
	}
}

// zzPreloads holds the device copies made by [ZZPrepareReplay], by round,
// stashed when the replay assigns the round.
var (
	zzPreloadsMu sync.Mutex
	zzPreloads   = map[*Round]zzPreload{}
)

type zzPreload struct{ stash, release func() }

func zzStashPreload(round *Round) {
	zzPreloadsMu.Lock()
	p, ok := zzPreloads[round]
	delete(zzPreloads, round)
	zzPreloadsMu.Unlock()
	if ok {
		p.stash()
	}
}

// zzReplayAction replaces an input action of a replayed system: it assigns
// the columns the input action assigned when the dump was taken.
type zzReplayAction struct{ cols []*zzColAssign }

func (a *zzReplayAction) Run(rt *Runtime) {
	for _, c := range a.cols {
		c.assign(rt)
	}
	if len(a.cols) > 0 {
		zzStashPreload(a.cols[0].col.Round())
	}
}

// ZZLoadAssign reads a dump of [ZZDumpAssign] and returns an assign function
// replaying it on a runtime of sys. The input actions of sys are replaced, in
// place, by actions assigning what they assigned in the dump: sys must not be
// proved otherwise afterwards.
func ZZLoadAssign(sys *System, input ZZInputAction, r io.Reader) (func(rt *Runtime), error) {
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
		return nil, fmt.Errorf("wiop: load: not a v2 dump")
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

	type cellAssign struct {
		cell *Cell
		v    field.Gen
	}
	byRound := map[int][]*zzColAssign{}
	for range get() {
		round := int(get())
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
		byRound[round] = append(byRound[round], &zzColAssign{col: col, cv: cv})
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
	if input != nil {
		for _, rd := range sys.Rounds {
			for i, a := range rd.ProverActions {
				if input(a) {
					rd.ProverActions[i] = &zzReplayAction{cols: byRound[rd.ID]}
				}
			}
		}
	}
	for round := range byRound {
		if round != 0 && input == nil {
			return nil, fmt.Errorf("wiop: load: the dump assigns round %d, which needs input actions", round)
		}
	}
	var all []*zzColAssign
	for _, cols := range byRound {
		all = append(all, cols...)
	}
	zzReplaysMu.Lock()
	zzReplays[sys] = all
	zzReplaysMu.Unlock()
	return func(rt *Runtime) {
		for _, c := range byRound[0] {
			c.assign(rt)
		}
		if len(byRound[0]) > 0 {
			zzStashPreload(byRound[0][0].col.Round())
		}
		for _, c := range cells {
			rt.AssignCell(c.cell, c.v)
		}
	}, nil
}
