package recursion

import (
	"fmt"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop"
)

// Witness columns of the p2 chip (besides the AIR's, see p2_air.go).
const (
	p2Cnt = "cnt" // the row's number of reads
)

// numPerms is the number of compressions the program computes: the rows of
// the P2 core, the MD hashes' blocks and the Merkle paths' steps.
func (m *Machine) numPerms() int { return m.numMDBlocks() + m.numPathSteps() + m.numDPathHashes() }

// p2Chip: the P2 core, one Poseidon2 permutation per row (see p2_air.go).
//
// Witness: the AIR's columns (in0..15, …, out0..15) and cnt. Bus: writes the
// compression tuple (in0..15, c0..7), c_i = out_(8+i) + in_(8+i), with
// multiplicity cnt (its number of reads) on the p2 sum. The rows the program
// does not use, padding included, are the permutation of zero, read by none.
type p2Chip struct{ m *Machine }

func (c p2Chip) name() string { return p2Mod }

func (c p2Chip) rows() int { return c.m.numPerms() }

func (c p2Chip) setup(*cols) {}

func (c p2Chip) define(m *module, bus *Bus) error {
	defineP2(m)
	var in [P2Width]wiop.Expression
	for i := range in {
		in[i] = m.w(laneName(p2In, i))
	}
	var out [p2Half]wiop.Expression
	for i := range out {
		out[i] = wiop.Add(m.w(laneName(p2Out, p2Half+i)), in[p2Half+i])
	}
	bus.WriteP2(m, in, out, m.w(p2Cnt))
	return nil
}

// trace fills every row (padding included) with a permutation: the program's
// compressions, then the permutation of zero.
func (c p2Chip) trace(cs *cols, r *Run) error {
	// the dynamic paths compress on some of their rows only (not before
	// their first leaf): rows() bounds an execution's compressions, and the
	// module's padded height any trace's; the rows left are padding
	if len(r.p2) > cs.n {
		return fmt.Errorf("%d compressions recorded, for %d rows", len(r.p2), cs.n)
	}
	columns := make([][]field.Element, len(p2Cols))
	for k, name := range p2Cols {
		columns[k] = cs.get(name)
	}
	cnt := cs.get(p2Cnt)
	var zero [P2Width]field.Element
	padding := make([]field.Element, len(p2Cols))
	p2Trace(zero, padding)
	cs.forEach(cs.n, cs.n, func(start, stop int) {
		vals := make([]field.Element, len(p2Cols))
		for row := start; row < stop; row++ {
			v := padding
			if row < len(r.p2) {
				p2Trace(r.p2[row], vals)
				v = vals
				cnt[row].SetOne()
			}
			for k, x := range v {
				columns[k][row] = x
			}
		}
	})
	return nil
}
