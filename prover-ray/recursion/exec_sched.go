package recursion

import (
	"errors"
	"fmt"
	"runtime"
	"sync/atomic"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/utils/parallel"
)

// schedule is the order a program's instructions execute in: by levels, an
// instruction's level above those of the instructions it depends on, so that
// the instructions of a level execute concurrently. It also fixes where the
// instructions record their compressions, so that the records do not depend
// on the order they execute in.
type schedule struct {
	levels    []level
	maxChunks int // the most chunks of a level

	// mdComp[i] and pathComp[i] are the index in Run.comps of the first
	// compression of MD hash i and Merkle path i: the order of the
	// compressions of a sequential execution. nComps is their number.
	mdComp, pathComp []int
	nComps           int

	// hashes are the MD hashes, Merkle paths and dynamic paths in program
	// order, which is the order of their permutations in the P2 core.
	hashes []instr
}

// level is the instructions of a level, in program order, cut into chunks of
// about the same cost: chunk c is instrs[cuts[c]:cuts[c+1]].
type level struct {
	instrs []int32
	cuts   []int32
}

// costs, in about nanoseconds, of an instruction's parts to execute: a
// compression, an E6 operation, any other instruction.
const (
	costPerm = 500
	costE6   = 100
	costCell = 40
)

// minParallelCost is the cost of a level below which it executes inline.
var minParallelCost = 50_000

// spinWait is the number of times a worker checks whether a level is done
// before it sleeps until it is: about 100µs.
const spinWait = 1 << 16

// access calls read with every cell the instruction reads, table with every
// table it reads entries of, and write with every cell it writes. It returns
// false for an instruction whose accesses are not known (a test's func),
// which then executes alone.
func (m *Machine) access(in instr, read, table, write func(int)) bool {
	switch in.kind {
	case instrPack:
		p := m.packs[in.idx]
		for _, a := range p.items {
			read(a)
		}
		for _, a := range p.stream {
			write(a)
		}
		if p.last >= 0 {
			write(p.last)
		}
	case instrLanes:
		l := m.lanes[in.idx]
		read(l.src)
		write(l.out)
	case instrBits:
		b := m.bits[in.idx]
		read(b.v)
		for i := range b.n {
			write(b.out.Shr[i])
			write(b.out.Bit[i])
		}
	case instrE6:
		op := m.e6Insts[in.idx]
		for _, a := range op.args {
			read(a)
		}
		if op.out >= 0 {
			write(op.out)
		}
		if op.kind == opMulAddChain {
			for _, row := range op.rows[1:] {
				write(row.o.addr)
			}
		}
	case instrSelect:
		s := m.selects[in.idx]
		read(s.bit)
		read(s.a)
		read(s.b)
		write(s.out.addr)
	case instrLookup:
		l := m.lookups[in.idx]
		read(l.idx)
		table(l.tag)
		write(l.out.addr)
	case instrMD:
		d := m.mds[in.idx]
		read(d.init)
		for _, a := range d.blocks {
			read(a)
		}
		write(d.out.addr)
	case instrPath:
		p := m.paths[in.idx]
		read(p.leaf)
		read(p.index)
		read(p.root)
		for _, st := range p.steps {
			read(st.op)
		}
		if p.gens != nil {
			write(p.xb.addr)
		}
	case instrDPath:
		p := m.dpaths[in.idx]
		read(p.Index)
		read(p.Root)
		for _, t := range []Table{p.Leaves, p.Heights, p.Order, p.Siblings} {
			table(t.tag)
		}
	case instrDeep:
		d := m.deeps[in.idx]
		read(d.alpha)
		for _, sg := range d.segs {
			for _, row := range sg.rows {
				read(row.Cell)
			}
			write(sg.out.addr)
		}
	default:
		return false
	}
	return true
}

// cost estimates the time an instruction takes to execute.
func (m *Machine) cost(in instr) int {
	switch in.kind {
	case instrMD:
		return costPerm * len(m.mds[in.idx].blocks)
	case instrPath:
		return costPerm * len(m.paths[in.idx].steps)
	case instrDPath:
		p := m.dpaths[in.idx]
		return costPerm * (p.Siblings.Len() + p.Order.Len())
	case instrE6:
		return costE6 * len(m.e6Insts[in.idx].rows)
	case instrDeep:
		n := 0
		for _, sg := range m.deeps[in.idx].segs {
			n += len(sg.rows)
		}
		return costE6 / 2 * n
	case instrPack:
		return costCell * (len(m.packs[in.idx].items) + len(m.packs[in.idx].stream))
	}
	return costCell
}

// schedule computes the program's schedule. An instruction's level is above
// the levels of the writers of the cells it reads (and of a table's cells).
// The memory is write-once: an instruction writes cells it allocated, never
// one already written, so a write waits on no earlier read or write. An
// instruction of unknown accesses has a level of its own, above every earlier
// one, and below every later one.
func (m *Machine) schedule() *schedule {
	s := &schedule{}

	// lastW[a] is the level of cell a's writer, 0 for an input, a constant or
	// a cell no instruction wrote yet. tabW[tag] is the highest level of the
	// writers of a table's cells, computed when an instruction first reads
	// it (-1 until then): its cells are written by then.
	lastW := make([]int32, m.nCells)
	tabW := make([]int32, len(m.tables))
	for tag := range tabW {
		tabW[tag] = -1
	}
	var writes []int // the cells the instruction writes

	lvl := make([]int32, len(m.instrs))
	var top, floor int32 // the highest level so far, the last barrier's
	for i, in := range m.instrs {
		l := floor
		writes = writes[:0]
		known := m.access(in,
			func(a int) { l = max(l, lastW[a]) },
			func(tag int) {
				if tabW[tag] < 0 {
					tabW[tag] = 0
					for _, a := range m.tables[tag].src {
						tabW[tag] = max(tabW[tag], lastW[a])
					}
				}
				l = max(l, tabW[tag])
			},
			func(a int) {
				if lastW[a] != 0 {
					panic(fmt.Sprintf("schedule: instruction %d writes cell %d, written already", i, a))
				}
				writes = append(writes, a)
			})
		l++
		if !known {
			l = top + 1
			floor = l
		}
		lvl[i] = l
		top = max(top, l)
		for _, a := range writes {
			lastW[a] = l
		}
	}

	// the instructions of every level, in program order
	count := make([]int32, top+1)
	for _, l := range lvl {
		count[l]++
	}
	s.levels = make([]level, top)
	for l := range s.levels {
		s.levels[l].instrs = make([]int32, 0, count[l+1])
	}
	for i, l := range lvl {
		s.levels[l-1].instrs = append(s.levels[l-1].instrs, int32(i))
	}
	workers := runtime.GOMAXPROCS(0)
	for l := range s.levels {
		s.levels[l].cuts = m.chunks(s.levels[l].instrs, workers)
	}
	// consecutive levels of one chunk execute as one: in level order, on one
	// worker, saving the others a wait for each
	merged := s.levels[:0]
	for _, lv := range s.levels {
		if k := len(merged) - 1; k >= 0 && len(lv.cuts) == 2 && len(merged[k].cuts) == 2 {
			merged[k].instrs = append(merged[k].instrs, lv.instrs...)
			merged[k].cuts[1] = int32(len(merged[k].instrs))
			continue
		}
		merged = append(merged, lv)
		s.maxChunks = max(s.maxChunks, len(lv.cuts)-1)
	}
	s.levels = merged

	// the compressions' records, in program order
	s.mdComp = make([]int, len(m.mds))
	s.pathComp = make([]int, len(m.paths))
	for _, in := range m.instrs {
		switch in.kind {
		case instrMD:
			s.mdComp[in.idx] = s.nComps
			s.nComps += len(m.mds[in.idx].blocks)
		case instrPath:
			s.pathComp[in.idx] = s.nComps
			s.nComps += len(m.paths[in.idx].steps)
		case instrDPath:
		default:
			continue
		}
		s.hashes = append(s.hashes, in)
	}
	return s
}

// chunks cuts a level's instructions into chunks of about the same cost,
// about four per worker so that they balance, and in one chunk if the level
// costs less than minParallelCost. It returns the cuts.
func (m *Machine) chunks(instrs []int32, workers int) []int32 {
	total := 0
	for _, i := range instrs {
		total += m.cost(m.instrs[i])
	}
	cuts := []int32{0}
	if total >= minParallelCost {
		target := max(total/(4*workers), minParallelCost/4)
		acc := 0
		for k, i := range instrs {
			acc += m.cost(m.instrs[i])
			if acc >= target && k+1 < len(instrs) {
				cuts = append(cuts, int32(k+1))
				acc = 0
			}
		}
	}
	return append(cuts, int32(len(instrs)))
}

// errLevel stops a scheduled execution at the level an instruction failed.
var errLevel = errors.New("an instruction failed")

// execLevels executes the instructions level by level, the chunks of a level
// concurrently. Its workers live through the execution, and wait at the end of
// every level (spinning, as most levels are short) for its last chunk: a
// goroutine started per level would wait to be scheduled longer than most
// levels take. With one worker, it executes in program order and returns the
// first error. Else it returns errLevel if an instruction fails: the error of
// a sequential execution may be another instruction's, of a later level.
func (p *Program) execLevels(r *Run) error {
	workers := min(runtime.GOMAXPROCS(0), p.sched.maxChunks)
	if workers <= 1 {
		return p.execSequential(r)
	}
	m, levels := p.m, p.sched.levels
	var failed atomic.Bool
	var panicked atomic.Pointer[any]
	chunk := func(lv *level, c int32) {
		defer func() {
			if e := recover(); e != nil {
				panicked.CompareAndSwap(nil, &e)
				failed.Store(true)
			}
		}()
		for _, i := range lv.instrs[lv.cuts[c]:lv.cuts[c+1]] {
			if m.exec(m.instrs[i], r) != nil {
				failed.Store(true)
				return
			}
		}
	}
	next := make([]atomic.Int32, len(levels))  // the next chunk to execute
	done := make([]atomic.Int32, len(levels))  // the chunks executed
	over := make([]chan struct{}, len(levels)) // closed when a level is done
	for l := range over {
		over[l] = make(chan struct{})
	}
	parallel.ExecuteWithNbTasks(workers, workers, func(_, _ int) {
		for l := range levels {
			lv := &levels[l]
			n := int32(len(lv.cuts) - 1)
			for c := next[l].Add(1) - 1; c < n; c = next[l].Add(1) - 1 {
				if !failed.Load() {
					chunk(lv, c)
				}
				if done[l].Add(1) == n {
					close(over[l])
				}
			}
			// spin for the short levels, most of them; then sleep, not to
			// hold the CPUs of the ones still executing (and of the race
			// detector, whose atomics are slow)
			for spin := 0; done[l].Load() < n; spin++ {
				if spin == spinWait {
					<-over[l]
					break
				}
			}
			if failed.Load() {
				return
			}
		}
	})
	if e := panicked.Load(); e != nil {
		panic(*e)
	}
	if failed.Load() {
		return errLevel
	}
	return nil
}

// execSequential executes the instructions in program order, and returns the
// first error.
func (p *Program) execSequential(r *Run) error {
	for _, in := range p.m.instrs {
		if err := p.m.exec(in, r); err != nil {
			return err
		}
	}
	return nil
}

// collectP2 lays out the permutations of the MD hashes, Merkle paths and
// dynamic paths in program order, as the P2 core's rows.
func (p *Program) collectP2(r *Run) {
	m, s := p.m, p.sched
	off := make([]int, len(s.hashes)+1)
	for k, in := range s.hashes {
		n := 0
		switch in.kind {
		case instrMD:
			n = len(m.mds[in.idx].blocks)
		case instrPath:
			n = len(m.paths[in.idx].steps)
		case instrDPath:
			n = len(r.dpathP2[in.idx])
		}
		off[k+1] = off[k] + n
	}
	r.p2 = make([][P2Width]field.Element, off[len(s.hashes)], m.numPerms())
	parallel.Execute(len(s.hashes), func(start, stop int) {
		for k := start; k < stop; k++ {
			in, dst := s.hashes[k], r.p2[off[k]:off[k+1]]
			var first int
			switch in.kind {
			case instrMD:
				first = s.mdComp[in.idx]
			case instrPath:
				first = s.pathComp[in.idx]
			case instrDPath:
				copy(dst, r.dpathP2[in.idx])
				continue
			}
			for j := range dst {
				c := &r.comps[first+j]
				dst[j] = p2Input(c.state, c.block)
			}
		}
	})
}
