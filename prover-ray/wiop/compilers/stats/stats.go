// Package stats reports what each pass of [compilers.CompileFull] adds to a
// [wiop.System]: its columns, the felts a PCS query opens, the cells a proof
// commits, and its queries, reduced or not.
//
// A [Recorder] snapshots the System before the first pass, under the name
// [InputStep], and after every pass, under the pass's name. Each column is
// attributed to the step that added it, which is exact because columns are
// never removed. The column structure is fixed at compile time, while the
// height of a dynamic module is only known from a trace. The CSV writers
// therefore take the module sizes of one proof (see [RuntimeSizes]), and
// count every step's columns at those sizes: the cells a step adds are the
// cells its columns cost in that proof.
//
// # CSV notes
//
// The CSV writers share these quantities:
//
//   - width: the felts in one row of the columns, 1 for a base column and
//     field.ExtensionDegree for an extension one. Summed over every column,
//     it is the felts a PCS query opens.
//   - rows: the height of a column in the proof the sizes describe: its
//     module's static size, or the dynamic module's size in that proof.
//   - cells: the felts a proof commits, rows × width. A precomputed column
//     counts none: it is committed once, with the setup, not by each proof.
//
// A writer given nil sizes leaves rows and cells empty. Given non-nil sizes, it
// fails if one dynamic module has none, rather than report partial totals.
//
// # Typical use
//
//	rec := stats.NewRecorder(sys)
//	if err := compilers.CompileFull(sys, append(opts, rec.Options()...)...); err != nil {
//		return err
//	}
//	// ... assign a trace to a runtime rt of sys (a proof's DynamicSizes also do) ...
//	return rec.WriteStepsCSV(w, stats.RuntimeSizes(rt))
package stats

import (
	"fmt"
	"time"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers"
)

// InputStep names the snapshot taken before the first pass: the System as its
// author, e.g. the zkc driver, defined it.
const InputStep = "Input"

// Kind is a kind of query. The kinds are listed in the order of the passes
// that reduce them.
type Kind int

const (
	// KindNonNative is a [wiop.NonNative], reduced by the NonNative pass.
	KindNonNative Kind = iota
	// KindRangeCheck is a [wiop.RangeCheck], reduced by the RangeCheck pass.
	KindRangeCheck
	// KindInclusion is an inclusion [wiop.TableRelationQuery], reduced by the
	// LookupToLogDerivativeSum pass.
	KindInclusion
	// KindMessageBus is a [wiop.MessageBus], reduced by the MessageBus pass.
	KindMessageBus
	// KindPermutation is a permutation [wiop.TableRelationQuery], reduced by
	// the GrandProduct pass.
	KindPermutation
	// KindGrandProduct is a [wiop.GrandProduct], reduced by the GrandProduct
	// pass.
	KindGrandProduct
	// KindLogDerivativeSum is a [wiop.LogDerivativeSum], reduced by the
	// LogDerivativeSum pass.
	KindLogDerivativeSum
	// KindLocalVanishing is a [wiop.Vanishing] pinned to rows, reduced by the
	// LocalVanishing pass.
	KindLocalVanishing
	// KindVanishing is a [wiop.Vanishing] over every row, reduced by the
	// Global pass.
	KindVanishing
	// KindLagrangeEval is a [wiop.LagrangeEval], reduced by the PCS pass.
	KindLagrangeEval
	// NumKinds is the number of kinds.
	NumKinds
)

// String names a kind as the CSV writers do.
func (k Kind) String() string {
	switch k {
	case KindNonNative:
		return "NonNative"
	case KindRangeCheck:
		return "RangeCheck"
	case KindInclusion:
		return "Inclusion"
	case KindMessageBus:
		return "MessageBus"
	case KindPermutation:
		return "Permutation"
	case KindGrandProduct:
		return "GrandProduct"
	case KindLogDerivativeSum:
		return "LogDerivativeSum"
	case KindLocalVanishing:
		return "LocalVanishing"
	case KindVanishing:
		return "Vanishing"
	case KindLagrangeEval:
		return "LagrangeEval"
	default:
		return fmt.Sprintf("Kind(%d)", int(k))
	}
}

// QueryCount counts the queries of one kind in a System.
type QueryCount struct {
	// Total counts every query declared so far, reduced or not.
	Total int
	// Unreduced counts those no pass has reduced yet.
	Unreduced int
}

// Step is the state of the System after one step of the compilation.
type Step struct {
	// Name is [InputStep] or the name of the pass, as [compilers.Pass.String]
	// gives it.
	Name string
	// Duration is the wall time of the pass, without the hooks registered
	// before the recorder's. It is zero for [InputStep].
	Duration time.Duration
	// Rounds is the number of interactive rounds.
	Rounds int
	// Columns is the number of columns. They are the first Columns entries of
	// [Recorder.Columns].
	Columns int
	// Queries counts the queries by [Kind].
	Queries [NumKinds]QueryCount
}

// Column is a column of the System, with the step that added it.
type Column struct {
	*wiop.Column
	// Step is the index, in [Recorder.Steps], of the step that added the
	// column.
	Step int
	// ModuleIndex is the index of the column's module in [wiop.System.Modules].
	ModuleIndex int
}

// Recorder records the snapshots of one System. Its zero value is not usable:
// use [NewRecorder].
type Recorder struct {
	sys     *wiop.System
	steps   []Step
	columns []Column
	seen    map[*wiop.Column]struct{}
	// passStart is when the pass being timed started (see [Recorder.Options]).
	passStart time.Time
}

// NewRecorder returns a Recorder of sys with no snapshot yet.
func NewRecorder(sys *wiop.System) *Recorder {
	return &Recorder{sys: sys, seen: make(map[*wiop.Column]struct{})}
}

// Options returns the hooks that record sys through [compilers.CompileFull]:
// an [InputStep] snapshot before the first pass, and one after every pass that
// runs, with the pass's wall time. Pass them to a single CompileFull of the
// Recorder's System.
//
// What hooks registered before these add to the System is counted in the step
// of the pass they surround, and so is the time of the post-hooks registered
// before these.
func (r *Recorder) Options() []compilers.Option {
	opts := []compilers.Option{
		compilers.WithPreHook(compilers.NonNative, func(sys *wiop.System) error {
			return r.recordHook(sys, InputStep, 0)
		}),
	}
	for pass := compilers.NonNative; pass <= compilers.PCS; pass++ {
		opts = append(opts,
			compilers.WithPreHook(pass, func(*wiop.System) error {
				r.passStart = time.Now()
				return nil
			}),
			compilers.WithPostHook(pass, func(sys *wiop.System) error {
				return r.recordHook(sys, pass.String(), time.Since(r.passStart))
			}),
		)
	}
	return opts
}

// recordHook is [Recorder.Record] for a hook, which is given the System it
// runs on.
func (r *Recorder) recordHook(sys *wiop.System, step string, elapsed time.Duration) error {
	if sys != r.sys {
		return fmt.Errorf("stats: the recorder of %q is run on %q", r.sys.Context.Path(), sys.Context.Path())
	}
	return r.Record(step, elapsed)
}

// Record snapshots the System as the step named step, which took elapsed. It is
// for pipelines that run the passes themselves; [Recorder.Options] calls it
// around [compilers.CompileFull]'s passes.
//
// It fails if a column recorded by an earlier step was removed: the step of a
// column is the first one it is seen in, which assumes columns are never
// removed.
func (r *Recorder) Record(step string, elapsed time.Duration) error {
	stepIdx := len(r.steps)
	present := 0
	for moduleIdx, m := range r.sys.Modules {
		for _, col := range m.Columns {
			present++
			if _, ok := r.seen[col]; ok {
				continue
			}
			r.seen[col] = struct{}{}
			r.columns = append(r.columns, Column{Column: col, Step: stepIdx, ModuleIndex: moduleIdx})
		}
	}
	if present != len(r.columns) {
		return fmt.Errorf("stats: step %s: the system has %d columns but %d were recorded, so one was removed",
			step, present, len(r.columns))
	}
	r.steps = append(r.steps, Step{
		Name:     step,
		Duration: elapsed,
		Rounds:   len(r.sys.Rounds),
		Columns:  present,
		Queries:  countQueries(r.sys),
	})
	return nil
}

// Steps returns the snapshots, in recording order.
func (r *Recorder) Steps() []Step { return r.steps }

// Columns returns every column recorded, ordered by step, then by module and
// declaration order within the module.
func (r *Recorder) Columns() []Column { return r.columns }

// countQueries counts the queries of sys by kind.
func countQueries(sys *wiop.System) [NumKinds]QueryCount {
	var counts [NumKinds]QueryCount
	add := func(k Kind, q wiop.Query) {
		counts[k].Total++
		if !q.IsReduced() {
			counts[k].Unreduced++
		}
	}
	for _, m := range sys.Modules {
		for _, q := range m.NonNatives {
			add(KindNonNative, q)
		}
		for _, q := range m.RangeChecks {
			add(KindRangeCheck, q)
		}
		for _, q := range m.Vanishings {
			if q.Expression.IsMultiValued() {
				add(KindVanishing, q)
			} else {
				add(KindLocalVanishing, q)
			}
		}
	}
	for _, q := range sys.TableRelations {
		if q.Kind == wiop.KindPermutation {
			add(KindPermutation, q)
		} else {
			add(KindInclusion, q)
		}
	}
	for _, q := range sys.MessageBuses {
		add(KindMessageBus, q)
	}
	for _, q := range sys.GrandProducts {
		add(KindGrandProduct, q)
	}
	for _, q := range sys.LogDerivativeSums {
		add(KindLogDerivativeSum, q)
	}
	for _, q := range sys.LagrangeEvals {
		add(KindLagrangeEval, q)
	}
	return counts
}
