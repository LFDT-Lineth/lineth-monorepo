package stats_test

import (
	"bytes"
	"encoding/csv"
	"io"
	"slices"
	"strconv"
	"testing"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers/pcs"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers/stats"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/wioptest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The CSV fields the tests read.
const (
	stepField  = "step"
	rowsField  = "rows"
	widthField = "width"
	cellsField = "cells"
)

// fibonacciRows is the size of the module of
// [wioptest.NewFibonacciVanishingScenario].
const fibonacciRows = 8

// compileFibonacci compiles the Fibonacci scenario with a PCS and a recorder,
// and returns the recorder and the compiled System.
func compileFibonacci(t *testing.T) (*stats.Recorder, *wiop.System) {
	t.Helper()
	sc := wioptest.NewFibonacciVanishingScenario()
	rec := stats.NewRecorder(sc.Sys)
	opts := append([]compilers.Option{compilers.ConfigurePCS(pcs.WithFRINumQueries(2))}, rec.Options()...)
	require.NoError(t, compilers.CompileFull(sc.Sys, opts...), "compiling the Fibonacci scenario")
	return rec, sc.Sys
}

// stepIndex returns the index of the step named name.
func stepIndex(t *testing.T, rec *stats.Recorder, name string) int {
	t.Helper()
	i := slices.IndexFunc(rec.Steps(), func(s stats.Step) bool { return s.Name == name })
	require.GreaterOrEqual(t, i, 0, "no step %s", name)
	return i
}

// readCSV parses r, and returns the records keyed by the header's columns.
func readCSV(t *testing.T, r io.Reader) []map[string]string {
	t.Helper()
	records, err := csv.NewReader(r).ReadAll()
	require.NoError(t, err, "the output must be valid CSV")
	require.NotEmpty(t, records, "the output must have a header")
	res := make([]map[string]string, 0, len(records)-1)
	for _, record := range records[1:] {
		line := make(map[string]string, len(record))
		for i, name := range records[0] {
			line[name] = record[i]
		}
		res = append(res, line)
	}
	return res
}

// atoi parses s, failing the test if it is not an integer.
func atoi(t *testing.T, s string) int {
	t.Helper()
	n, err := strconv.Atoi(s)
	require.NoError(t, err, "%q must be an integer", s)
	return n
}

// committedWidth returns the felts in one row of the columns the PCS of sys
// commits.
func committedWidth(sys *wiop.System) int {
	width := 0
	for _, b := range pcs.CommittedBatches(sys) {
		for _, col := range b.Round.Columns {
			if col.IsExtension {
				width += field.ExtensionDegree
			} else {
				width++
			}
		}
	}
	return width
}

// TestRecorder checks the snapshots of a full compilation: one per step, each
// column attributed to the pass that added it, and the queries each pass
// reduces.
func TestRecorder(t *testing.T) {
	rec, _ := compileFibonacci(t)
	steps := rec.Steps()

	names := make([]string, len(steps))
	for i, s := range steps {
		names[i] = s.Name
	}
	want := []string{stats.InputStep}
	for p := compilers.NonNative; p <= compilers.PCS; p++ {
		want = append(want, p.String())
	}
	require.Equal(t, want, names, "one snapshot before the passes, then one after each")

	global := stepIndex(t, rec, compilers.Global.String())
	assert.Equal(t, 1, steps[0].Columns, "the input has the Fibonacci column")
	assert.Equal(t, stats.QueryCount{Total: 1, Unreduced: 1}, steps[0].Queries[stats.KindVanishing],
		"the input has one unreduced vanishing")
	assert.Greater(t, steps[global].Columns, steps[global-1].Columns, "Global adds the quotient columns")
	for _, col := range rec.Columns()[1:] {
		assert.Equal(t, global, col.Step, "only Global adds columns, %s does not", col.Context.Path())
		assert.True(t, col.IsExtension, "the quotient column %s is an extension one", col.Context.Path())
	}
	assert.Zero(t, steps[global].Queries[stats.KindVanishing].Unreduced, "Global reduces the vanishing")
	assert.Positive(t, steps[global].Queries[stats.KindLagrangeEval].Unreduced, "Global opens the columns")

	last := steps[len(steps)-1]
	assert.Zero(t, last.Queries[stats.KindLagrangeEval].Unreduced, "PCS reduces the openings")
	assert.Greater(t, last.Rounds, steps[global].Rounds, "PCS appends the opening round")
	assert.Positive(t, last.Duration, "a pass is timed")
}

// TestRecorder_WriteStepsCSV checks the totals of the steps CSV: the width is
// what the PCS opens, and the cells are the rows times the width.
func TestRecorder_WriteStepsCSV(t *testing.T) {
	rec, sys := compileFibonacci(t)
	var buf bytes.Buffer
	require.NoError(t, rec.WriteStepsCSV(&buf, map[int]int{}), "a static System needs no dynamic size")
	lines := readCSV(t, &buf)
	require.Len(t, lines, len(rec.Steps()), "one line per step")

	last := lines[len(lines)-1]
	width := atoi(t, last[widthField])
	assert.Equal(t, committedWidth(sys), width, "the width is the felts of a row of the committed columns")
	assert.Equal(t, "0", last["precomputed_columns"], "the scenario has no precomputed column")
	assert.Equal(t, fibonacciRows*width, atoi(t, last[cellsField]), "every column has the module's rows")

	cells := 0
	for _, line := range lines {
		cells += atoi(t, line["cells_added"])
	}
	assert.Equal(t, atoi(t, last[cellsField]), cells, "the steps' cells add up to the total")
	assert.Equal(t, "0", last["Vanishing_unreduced"], "the vanishing is reduced")
}

// TestRecorder_WriteModulesCSV checks the modules CSV: one line per step that
// added columns to the module.
func TestRecorder_WriteModulesCSV(t *testing.T) {
	rec, _ := compileFibonacci(t)
	var buf bytes.Buffer
	require.NoError(t, rec.WriteModulesCSV(&buf, map[int]int{}), "a static System needs no dynamic size")
	lines := readCSV(t, &buf)
	require.Len(t, lines, 2, "the input and Global add columns to the module")

	assert.Equal(t, []string{stats.InputStep, compilers.Global.String()},
		[]string{lines[0][stepField], lines[1][stepField]}, "the lines are ordered by step")
	for _, line := range lines {
		assert.Equal(t, "mod", line["module"], "the module is named by its path below the System")
		assert.Equal(t, strconv.Itoa(fibonacciRows), line[rowsField], "the module's static size")
		assert.Equal(t, fibonacciRows*atoi(t, line[widthField]), atoi(t, line[cellsField]), "cells are rows times width")
	}
}

// TestRecorder_WriteColumnsCSV checks the columns CSV: one line per column,
// with its step, field and source.
func TestRecorder_WriteColumnsCSV(t *testing.T) {
	rec, _ := compileFibonacci(t)
	var buf bytes.Buffer
	source := func(col *wiop.Column) string { return "src:" + col.Context.Label }
	require.NoError(t, rec.WriteColumnsCSV(&buf, map[int]int{}, source), "a static System needs no dynamic size")
	lines := readCSV(t, &buf)
	require.Len(t, lines, len(rec.Columns()), "one line per column")

	assert.Equal(t, map[string]string{
		stepField: stats.InputStep, "module": "mod", "column": "col", "source": "src:col", "round": "0",
		"field": "base", rowsField: strconv.Itoa(fibonacciRows), widthField: "1", cellsField: strconv.Itoa(fibonacciRows),
	}, lines[0], "the Fibonacci column")
	for _, line := range lines[1:] {
		assert.Equal(t, compilers.Global.String(), line[stepField], "the other columns are Global's")
		assert.Equal(t, "ext", line["field"], "a quotient column is an extension one")
		assert.Equal(t, strconv.Itoa(field.ExtensionDegree), line[widthField], "an extension row has its degree in felts")
	}
}

// TestRecorder_WriteCSV_NilSizes checks that every writer leaves the rows and
// cells empty when no size is given.
func TestRecorder_WriteCSV_NilSizes(t *testing.T) {
	rec, _ := compileFibonacci(t)
	for _, tc := range []struct {
		name   string
		write  func(io.Writer) error
		fields []string
	}{
		{"steps", func(w io.Writer) error { return rec.WriteStepsCSV(w, nil) }, []string{cellsField, "cells_added"}},
		{"modules", func(w io.Writer) error { return rec.WriteModulesCSV(w, nil) }, []string{rowsField, cellsField}},
		{"columns", func(w io.Writer) error { return rec.WriteColumnsCSV(w, nil, nil) }, []string{rowsField, cellsField}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			require.NoError(t, tc.write(&buf), "nil sizes are accepted")
			for _, line := range readCSV(t, &buf) {
				for _, f := range tc.fields {
					assert.Empty(t, line[f], "%s must be empty without sizes", f)
				}
			}
		})
	}
}

// TestRecorder_WriteCSV_MissingDynamicSize checks that a writer rejects sizes
// that miss a dynamic module, rather than report partial cells.
func TestRecorder_WriteCSV_MissingDynamicSize(t *testing.T) {
	sys := wiop.NewSystemf("dynamic")
	round := sys.NewRound()
	module := sys.NewDynamicModule(sys.Context.Childf("mod"), wiop.PaddingDirectionLeft)
	module.NewColumn(module.Context.Childf("col"), round)
	rec := stats.NewRecorder(sys)
	require.NoError(t, rec.Record(stats.InputStep, 0), "recording a System")

	err := rec.WriteStepsCSV(io.Discard, map[int]int{})
	require.ErrorContains(t, err, `dynamic module "dynamic/mod" has no size`, "the module without a size is named")
	require.NoError(t, rec.WriteStepsCSV(io.Discard, map[int]int{0: 4}), "a size for each dynamic module suffices")
}

// TestRecorder_Options_OtherSystem checks that the hooks reject a System other
// than the recorder's.
func TestRecorder_Options_OtherSystem(t *testing.T) {
	rec := stats.NewRecorder(wioptest.NewFibonacciVanishingScenario().Sys)
	other := wioptest.NewGeometricProgressionVanishingScenario().Sys
	err := compilers.CompileFull(other, append([]compilers.Option{compilers.WithoutPCS()}, rec.Options()...)...)
	require.ErrorContains(t, err, `the recorder of "fib" is run on "geo"`, "the hook rejects the other System")
	assert.Empty(t, rec.Steps(), "nothing is recorded from the other System")
}
