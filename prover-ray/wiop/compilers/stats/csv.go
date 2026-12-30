package stats

import (
	"encoding/csv"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop"
)

// The names of the CSV fields shared by several writers.
const (
	fieldStep        = "step"
	fieldModule      = "module"
	fieldRows        = "rows"
	fieldColumns     = "columns"
	fieldExtColumns  = "ext_columns"
	fieldPrecomputed = "precomputed_columns"
	fieldWidth       = "width"
	fieldCells       = "cells"
)

// RuntimeSizes returns the size of every dynamic module of rt's System in rt, by
// index in [wiop.System.Modules], as [wiop.Proof.DynamicSizes] holds them.
//
// A dynamic module takes its size from its first assigned column, so rt must
// have one assigned in each: RuntimeSizes panics otherwise. With the zkc driver
// in a single round, assigning the trace to a fresh runtime is enough.
func RuntimeSizes(rt *wiop.Runtime) map[int]int {
	sizes := make(map[int]int)
	for i, m := range rt.System.Modules {
		if m.IsDynamic() {
			sizes[i] = m.RuntimeSize(rt)
		}
	}
	return sizes
}

// WriteStepsCSV writes one line per step: the System's size after the step,
// what the step added, and its queries. The columns are:
//
//	step, pass_ms, rounds,
//	columns, columns_added, ext_columns, precomputed_columns,
//	width, width_added, cells, cells_added,
//	then <Kind> and <Kind>_unreduced for every [Kind].
//
// <Kind> counts every query of the kind declared so far, and <Kind>_unreduced
// those still to be reduced. See the package's CSV notes for width, cells and
// sizes.
func (r *Recorder) WriteStepsCSV(w io.Writer, sizes map[int]int) error {
	rows, err := moduleRows(r.sys, sizes)
	if err != nil {
		return err
	}
	header := []string{
		fieldStep, "pass_ms", "rounds",
		fieldColumns, "columns_added", fieldExtColumns, fieldPrecomputed,
		fieldWidth, "width_added", fieldCells, "cells_added",
	}
	for k := range NumKinds {
		header = append(header, k.String(), k.String()+"_unreduced")
	}
	records := [][]string{header}

	var total tally
	prev := 0
	for _, step := range r.steps {
		// The columns are ordered by step, so a step's are those past the
		// previous step's.
		var added tally
		for _, col := range r.columns[prev:step.Columns] {
			added.add(r.sys, col, rows)
		}
		prev = step.Columns
		total.merge(added)
		record := []string{
			step.Name,
			strconv.FormatFloat(float64(step.Duration.Microseconds())/1000, 'f', 3, 64),
			strconv.Itoa(step.Rounds),
			strconv.Itoa(total.columns),
			strconv.Itoa(added.columns),
			strconv.Itoa(total.ext),
			strconv.Itoa(total.precomputed),
			strconv.Itoa(total.width),
			strconv.Itoa(added.width),
			total.cellsString(rows),
			added.cellsString(rows),
		}
		for _, q := range step.Queries {
			record = append(record, strconv.Itoa(q.Total), strconv.Itoa(q.Unreduced))
		}
		records = append(records, record)
	}
	return writeCSV(w, records)
}

// WriteModulesCSV writes one line per module and step that added columns to
// it, ordered by module, then by step. The columns are:
//
//	module, rows, step, columns, ext_columns, precomputed_columns, width, cells
//
// where module is the module's path below the System's. See the package's CSV
// notes for rows, width, cells and sizes.
func (r *Recorder) WriteModulesCSV(w io.Writer, sizes map[int]int) error {
	rows, err := moduleRows(r.sys, sizes)
	if err != nil {
		return err
	}
	// byModule[m][s] is what step s added to module m.
	byModule := make([][]tally, len(r.sys.Modules))
	for _, col := range r.columns {
		if byModule[col.ModuleIndex] == nil {
			byModule[col.ModuleIndex] = make([]tally, len(r.steps))
		}
		byModule[col.ModuleIndex][col.Step].add(r.sys, col, rows)
	}

	records := [][]string{{
		fieldModule, fieldRows, fieldStep, fieldColumns, fieldExtColumns, fieldPrecomputed, fieldWidth, fieldCells,
	}}
	for moduleIdx, steps := range byModule {
		module := relativePath(r.sys, r.sys.Modules[moduleIdx].Context)
		for stepIdx, t := range steps {
			if t.columns == 0 {
				continue
			}
			records = append(records, []string{
				module,
				rowsString(rows, moduleIdx),
				r.steps[stepIdx].Name,
				strconv.Itoa(t.columns),
				strconv.Itoa(t.ext),
				strconv.Itoa(t.precomputed),
				strconv.Itoa(t.width),
				t.cellsString(rows),
			})
		}
	}
	return writeCSV(w, records)
}

// WriteColumnsCSV writes one line per column, ordered by the step that added
// it, then by module and declaration order. The columns are:
//
//	step, module, column, source, round, field, rows, width, cells
//
// where module and column are paths below the System's, source is what the
// source function, if not nil, returns for the column (e.g. its zkc name),
// round is the round ID or "precomputed", and field is "base" or "ext". See
// the package's CSV notes for rows, width, cells and sizes.
func (r *Recorder) WriteColumnsCSV(w io.Writer, sizes map[int]int, source func(*wiop.Column) string) error {
	rows, err := moduleRows(r.sys, sizes)
	if err != nil {
		return err
	}
	records := [][]string{{
		fieldStep, fieldModule, "column", "source", "round", "field", fieldRows, fieldWidth, fieldCells,
	}}
	for _, col := range r.columns {
		var t tally
		t.add(r.sys, col, rows)
		var src string
		if source != nil {
			src = source(col.Column)
		}
		round, fieldName := strconv.Itoa(col.Round().ID), "base"
		if isPrecomputed(r.sys, col.Column) {
			round = "precomputed"
		}
		if col.IsExtension {
			fieldName = "ext"
		}
		records = append(records, []string{
			r.steps[col.Step].Name,
			relativePath(r.sys, col.Module.Context),
			relativePath(r.sys, col.Context),
			src,
			round,
			fieldName,
			rowsString(rows, col.ModuleIndex),
			strconv.Itoa(t.width),
			t.cellsString(rows),
		})
	}
	return writeCSV(w, records)
}

// tally sums the columns of a set.
type tally struct {
	columns, ext, precomputed, width, cells int
}

// add counts col in t; rows are the module rows ([moduleRows]), nil if unknown.
func (t *tally) add(sys *wiop.System, col Column, rows []int) {
	width := 1
	if col.IsExtension {
		width = field.ExtensionDegree
		t.ext++
	}
	t.columns++
	t.width += width
	if isPrecomputed(sys, col.Column) {
		t.precomputed++
		return
	}
	if rows != nil {
		t.cells += rows[col.ModuleIndex] * width
	}
}

// merge adds the counts of o to t.
func (t *tally) merge(o tally) {
	t.columns += o.columns
	t.ext += o.ext
	t.precomputed += o.precomputed
	t.width += o.width
	t.cells += o.cells
}

// cellsString formats t's cells, empty when the rows are unknown.
func (t *tally) cellsString(rows []int) string {
	if rows == nil {
		return ""
	}
	return strconv.Itoa(t.cells)
}

// rowsString formats the rows of a module, empty when they are unknown.
func rowsString(rows []int, moduleIdx int) string {
	if rows == nil {
		return ""
	}
	return strconv.Itoa(rows[moduleIdx])
}

// moduleRows returns the rows of every module of sys by index: the size of a
// static module, the size in sizes of a dynamic one. It returns nil for nil
// sizes, and fails if a module has no size.
func moduleRows(sys *wiop.System, sizes map[int]int) ([]int, error) {
	if sizes == nil {
		return nil, nil
	}
	rows := make([]int, len(sys.Modules))
	for i, m := range sys.Modules {
		switch {
		case m.IsDynamic():
			n, ok := sizes[i]
			if !ok {
				return nil, fmt.Errorf("stats: the dynamic module %q has no size", m.Context.Path())
			}
			rows[i] = n
		case m.IsSized():
			rows[i] = m.Size()
		default:
			return nil, fmt.Errorf("stats: the module %q is not sized", m.Context.Path())
		}
	}
	return rows, nil
}

// isPrecomputed reports whether col is committed with the setup rather than
// by each proof.
func isPrecomputed(sys *wiop.System, col *wiop.Column) bool {
	return col.Round() == &sys.PrecomputedRound.Round
}

// relativePath returns the path of frame below the root frame of sys.
func relativePath(sys *wiop.System, frame *wiop.ContextFrame) string {
	return strings.TrimPrefix(frame.Path(), sys.Context.Path()+"/")
}

// writeCSV writes records to w.
func writeCSV(w io.Writer, records [][]string) error {
	cw := csv.NewWriter(w)
	if err := cw.WriteAll(records); err != nil {
		return fmt.Errorf("stats: writing CSV: %w", err)
	}
	return nil
}
