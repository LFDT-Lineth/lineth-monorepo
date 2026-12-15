package backend

// The trace profile of TestFieldOp_EndToEnd: for every shard, the rows of
// every module of the shard system, the zkc trace's and the committed ones,
// and what the columns of each module are, the zkc columns and those the
// prover-ray compilers add, so that a proof's committed cells and opened
// width can be split by module and by kind of column.

import (
	"bufio"
	"cmp"
	"encoding/csv"
	"fmt"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/utils"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/zkcdriver"
)

// e2eShardsEnv selects the shards a trace-only run traces, e.g. "0-9,40"
// (default every shard). A proving run proves every shard: the root covers
// them all.
const e2eShardsEnv = "FIELDOP_E2E_SHARDS"

// The kinds of the columns of the shard system, by where they come from (see
// [e2eColumnOrigin]).
const (
	e2eOriginPrecomputed = "precomputed"          // a static table, committed once with the key
	e2eOriginProgram     = "zkc-program"          // the decoded program (round 0), the same in every shard
	e2eOriginZkc         = "zkc"                  // a register of a zkc module: the trace
	e2eOriginNative      = "zkc-native"           // a register of a native module (hint, mulmod)
	e2eOriginNonNative   = "nonnative"            // the digits and carries the nonnative compiler checks a mulmod with
	e2eOriginMultiplic   = "lookup-multiplicity"  // the multiplicity of a lookup table's rows
	e2eOriginLogDeriv    = "logderiv-accumulator" // the log-derivative sums of the lookups and the bus, extension
	e2eOriginBus         = "bus-grand-product"    // the message bus' grand product, extension
	e2eOriginQuotient    = "quotient"             // the quotient of the module's vanishing constraints, extension
	e2eOriginRangeCheck  = "rangecheck"           // the range-check compiler's tables
	e2eOriginOther       = "other"
)

// e2eOrigins are the kinds of column, in report order.
var e2eOrigins = []string{
	e2eOriginPrecomputed, e2eOriginProgram, e2eOriginZkc, e2eOriginNative, e2eOriginNonNative, e2eOriginMultiplic,
	e2eOriginLogDeriv, e2eOriginBus, e2eOriginQuotient, e2eOriginRangeCheck, e2eOriginOther,
}

// e2eColumnOrigin returns the kind of a column of the shard system sys, from
// its path, its round and whether it is precomputed.
func e2eColumnOrigin(sys *wiop.System, col *wiop.Column, precomputed map[*wiop.Column]bool) string {
	if precomputed[col] {
		return e2eOriginPrecomputed
	}
	path := strings.TrimPrefix(col.Context.Path(), sys.Context.Path()+"/")
	switch {
	case strings.HasPrefix(path, "module-") && strings.Contains(path, "/column-"):
		if col.Round().ID == zkcdriver.ProgramRound {
			return e2eOriginProgram
		}
		return e2eOriginZkc
	case strings.HasPrefix(path, "col-native-"):
		return e2eOriginNative
	case strings.HasPrefix(path, "nonnative-"):
		return e2eOriginNonNative
	case strings.HasPrefix(path, "lookuptologderiv/group-"):
		return e2eOriginMultiplic
	case strings.HasPrefix(path, "lookuptologderiv/"):
		return e2eOriginLogDeriv
	case strings.HasPrefix(path, "message-bus/"):
		return e2eOriginBus
	case strings.HasPrefix(path, "global-quotient/"):
		return e2eOriginQuotient
	case strings.HasPrefix(path, "rangecheck/"):
		return e2eOriginRangeCheck
	}
	return e2eOriginOther
}

// e2eModuleName is the name of a module of the shard system: its path without
// the system's, e.g. module-ram or module-native-mulmod_384.
func e2eModuleName(sys *wiop.System, m *wiop.Module) string {
	return strings.TrimPrefix(m.Context.Path(), sys.Context.Path()+"/")
}

// e2eShardModule is one module of the shard system in one shard.
type e2eShardModule struct {
	Module string `json:"module"`
	// ZkcRows is the height of the module in the zkc trace of the shard, and
	// ZkcCols its registers: zero for a module that is not in the trace.
	ZkcRows uint `json:"zkcRows,omitempty"`
	ZkcCols uint `json:"zkcCols,omitempty"`
	// Rows is the module's size in the shard's proof: the zkc rows padded to a
	// power of two (at least the module's minimum), or the fixed size of a
	// static module. Every committed column of the module has this many rows.
	Rows int `json:"rows"`
}

// e2eZkcModules returns the height and width of each module of the zkc trace
// of a shard, by the name of its module in the shard system.
func e2eZkcModules(shard zkcdriver.Shard) map[string][2]uint {
	zkc := make(map[string][2]uint, 2*shard.Width())
	for k := range shard.Width() {
		m := shard.Module(k)
		zkc["module-"+m.Name()] = [2]uint{m.Height(), m.Width()}
		zkc["module-native-"+m.Name()] = [2]uint{m.Height(), m.Width()}
	}
	return zkc
}

// e2eModuleSizes returns the module of the shard system in a shard: rt is a
// runtime of the shard's proof, past [wiop.System.DynamicSizeRound], whose
// dynamic modules have their sizes, and shard the zkc trace it was assigned.
func e2eModuleSizes(sys *wiop.System, rt *wiop.Runtime, shard zkcdriver.Shard) []e2eShardModule {
	zkc := e2eZkcModules(shard)
	res := make([]e2eShardModule, len(sys.Modules))
	for i, m := range sys.Modules {
		name := e2eModuleName(sys, m)
		res[i] = e2eShardModule{Module: name, ZkcRows: zkc[name][0], ZkcCols: zkc[name][1]}
		if m.IsDynamic() {
			res[i].Rows = m.RuntimeSize(rt)
		} else {
			res[i].Rows = m.Size()
		}
	}
	return res
}

// e2eCommittedCells returns the cells a proof of the shard commits: the rows of
// every committed column but the precomputed ones, which the key commits once,
// an extension column counting 6. modules are the shard's, by module index.
func e2eCommittedCells(sys *wiop.System, modules []e2eShardModule) uint64 {
	index := make(map[*wiop.Module]int, len(sys.Modules))
	for i, m := range sys.Modules {
		index[m] = i
	}
	var cells uint64
	for _, r := range sys.Rounds {
		for _, col := range r.Columns {
			cells += uint64(modules[index[col.Module]].Rows) * uint64(e2eFelts(col)) //nolint:gosec // G115: a size is positive
		}
	}
	return cells
}

// e2eFelts is the felts of a row of col: 1 for a base column, 6 for an
// extension one.
func e2eFelts(col *wiop.Column) int {
	if col.IsExtension {
		return 6
	}
	return 1
}

// e2eSizeShard returns the modules of the shard system in a proof of shard,
// without proving it: it assigns the shard to a runtime of sys, a system
// compiled without the PCS (whose columns are those of the PCS-compiled
// system: the PCS adds none), and runs its prover actions up to
// [wiop.System.DynamicSizeRound], where every dynamic module has its size.
func e2eSizeShard(sys *wiop.System, driver *zkcdriver.ZkCDriver, shard zkcdriver.Shard) ([]e2eShardModule, error) {
	if sys.PCSMode() != 0 {
		return nil, fmt.Errorf("sizing a shard: the system is compiled with a PCS, whose commitments the sizing skips")
	}
	rt := wiop.NewRuntime(sys)
	driver.AssignTraceShard(rt, shard, field.Octuplet{})
	for {
		r := rt.CurrentRound()
		for _, a := range r.ProverActions {
			a.Run(rt)
		}
		if r.ID >= sys.DynamicSizeRound || r.ID == len(sys.Rounds)-1 {
			break
		}
		rt.AdvanceRound()
	}
	return e2eModuleSizes(sys, rt, shard), nil
}

// e2eModelSizes returns the modules of the shard system in a proof of shard
// from the zkc trace alone: a dynamic module is the trace's module, padded to
// a power of two at least its minimum, as [wiop.Runtime.AssignColumn] sizes it
// (every column of the module, the compilers' included, is as long as the
// trace's); a static module has its size. It is [e2eSizeShard] without its
// cost, which a trace-only run checks on its first shard.
func e2eModelSizes(sys *wiop.System, shard zkcdriver.Shard) ([]e2eShardModule, error) {
	zkc := e2eZkcModules(shard)
	minSizes := sys.MinRuntimeSizes()
	res := make([]e2eShardModule, len(sys.Modules))
	for i, m := range sys.Modules {
		name := e2eModuleName(sys, m)
		res[i] = e2eShardModule{Module: name, ZkcRows: zkc[name][0], ZkcCols: zkc[name][1]}
		if !m.IsDynamic() {
			res[i].Rows = m.Size()
			continue
		}
		if _, ok := zkc[name]; !ok {
			return nil, fmt.Errorf("the dynamic module %s is not in the zkc trace", name)
		}
		res[i].Rows = max(utils.NextPowerOfTwo(int(res[i].ZkcRows)), minSizes[i], 1) //nolint:gosec // G115: a height fits
	}
	return res, nil
}

// e2eCheckModelSizes checks that [e2eModelSizes] gives the sizes a runtime of
// the shard gives ([e2eSizeShard]).
func e2eCheckModelSizes(sys *wiop.System, driver *zkcdriver.ZkCDriver, shard zkcdriver.Shard) error {
	model, err := e2eModelSizes(sys, shard)
	if err != nil {
		return err
	}
	exact, err := e2eSizeShard(sys, driver, shard)
	if err != nil {
		return err
	}
	for i := range exact {
		if model[i] != exact[i] {
			return fmt.Errorf("the size model of module %s is %+v, a runtime's %+v", exact[i].Module, model[i], exact[i])
		}
	}
	return nil
}

// e2eProveShard proves shard as [Core.proveShard] does, and returns the
// modules of the shard system in its proof, read from the proof's runtime
// before the verification, so that the runtime is not kept alive through it.
func e2eProveShard(c *Core, shard zkcdriver.Shard) (wiop.Proof, wiop.PublicInput, []e2eShardModule, error) {
	var rt *wiop.Runtime
	assign := func(r *wiop.Runtime) {
		rt = r
		c.driver.AssignTraceShard(r, shard, field.Octuplet{})
	}
	if c.mode == ProverModeDevPartial {
		// The check proves and verifies.
		proof, pub, err := c.checkAssignment(assign)
		if rt == nil {
			return proof, pub, nil, err
		}
		return proof, pub, e2eModuleSizes(c.sys, rt, shard), err
	}
	proof, pub := c.sys.Prove(assign)
	modules := e2eModuleSizes(c.sys, rt, shard)
	rt = nil
	if err := c.sys.Verify(proof, pub); err != nil {
		return wiop.Proof{}, nil, modules, fmt.Errorf("proof verification: %w", err)
	}
	return proof, pub, modules, nil
}

// e2eSelectedShards parses FIELDOP_E2E_SHARDS, a comma list of shard indices
// and ranges "a-b", into the sorted shards of n it selects; every shard if
// empty. Indices past n are dropped.
func e2eSelectedShards(spec string, n uint) ([]uint, error) {
	if strings.TrimSpace(spec) == "" {
		res := make([]uint, n)
		for i := range res {
			res[i] = uint(i)
		}
		return res, nil
	}
	set := make(map[uint]bool)
	for part := range strings.SplitSeq(spec, ",") {
		lo, hi, isRange := strings.Cut(strings.TrimSpace(part), "-")
		a, err := strconv.ParseUint(lo, 10, 32)
		if err != nil {
			return nil, fmt.Errorf("%s=%q: %w", e2eShardsEnv, spec, err)
		}
		b := a
		if isRange {
			if b, err = strconv.ParseUint(hi, 10, 32); err != nil {
				return nil, fmt.Errorf("%s=%q: %w", e2eShardsEnv, spec, err)
			}
		}
		for i := a; i <= b && i < uint64(n); i++ {
			set[uint(i)] = true
		}
	}
	return slices.Sorted(maps.Keys(set)), nil
}

// e2eWriteColumnsCSV writes a row per column of the shard system to path: its
// module, kind, round, felts per row (1, or 6 for an extension column),
// whether a proof commits it (every column but the precomputed ones, which
// the key commits once) and the evaluations the verifier opens it at (one per
// shift of a LagrangeEval: each is an extension felt in the proof). Each of
// the PCS's queries opens a row of every column, precomputed ones included:
// the opened width W is the felts column's sum.
func e2eWriteColumnsCSV(path string, sys *wiop.System) error {
	precomputed := e2ePrecomputed(sys)
	evals := make(map[*wiop.Column]int)
	for _, eval := range sys.LagrangeEvals {
		for _, view := range eval.Polynomials {
			evals[view.Column]++
		}
	}
	var rows [][]string
	for _, m := range sys.Modules {
		for _, col := range m.Columns {
			origin := e2eColumnOrigin(sys, col, precomputed)
			rows = append(rows, []string{
				e2eModuleName(sys, m),
				strings.TrimPrefix(col.Context.Path(), sys.Context.Path()+"/"),
				origin,
				strconv.Itoa(col.Round().ID),
				strconv.FormatBool(col.IsExtension),
				strconv.Itoa(e2eFelts(col)),
				strconv.FormatBool(origin != e2eOriginPrecomputed),
				strconv.Itoa(evals[col]),
			})
		}
	}
	return e2eWriteCSV(path, []string{
		"module", "column", "origin", "round", "extension", "felts", "committed_per_proof", "evals",
	}, rows)
}

// e2ePrecomputed returns the precomputed columns of sys.
func e2ePrecomputed(sys *wiop.System) map[*wiop.Column]bool {
	res := make(map[*wiop.Column]bool, len(sys.PrecomputedRound.Columns))
	for _, col := range sys.PrecomputedRound.Columns {
		res[col] = true
	}
	return res
}

// e2eWriteModulesCSV writes the profile of every shard of rec to path: a row
// per shard, module and kind of column, with the module's zkc rows (the zkc
// trace's height: padded to a power of two, or the logical rows for an
// unpadded run, as zkc_padding says), its rows in the proof (the size every column of the module
// is committed at), the columns of that kind, their felts per row and the
// cells a proof commits for them (rows times felts; zero for the precomputed
// columns, committed once with the key).
func e2eWriteModulesCSV(path string, sys *wiop.System, rec e2eRecord) error {
	precomputed := e2ePrecomputed(sys)
	type kind struct{ cols, felts int }
	byModule := make(map[string]map[string]*kind, len(sys.Modules))
	for _, m := range sys.Modules {
		kinds := make(map[string]*kind)
		for _, col := range m.Columns {
			origin := e2eColumnOrigin(sys, col, precomputed)
			if kinds[origin] == nil {
				kinds[origin] = &kind{}
			}
			kinds[origin].cols++
			kinds[origin].felts += e2eFelts(col)
		}
		byModule[e2eModuleName(sys, m)] = kinds
	}
	zkcPadding := "next-power-of-two"
	if rec.Unpadded {
		zkcPadding = "none"
	}
	var rows [][]string
	for _, sh := range rec.Shards {
		calls := sh.FieldOps.byOp()
		for _, m := range sh.Modules {
			kinds := byModule[m.Module]
			for _, origin := range e2eOrigins {
				k := kinds[origin]
				if k == nil {
					continue
				}
				cells := uint64(m.Rows) * uint64(k.felts) //nolint:gosec // G115: a size is positive
				if origin == e2eOriginPrecomputed {
					cells = 0
				}
				rows = append(rows, []string{
					rec.Mode, rec.Block, strconv.FormatUint(uint64(sh.Index), 10),
					strconv.FormatUint(calls[0]+calls[1]+calls[2], 10),
					m.Module, zkcPadding, strconv.FormatUint(uint64(m.ZkcRows), 10), strconv.FormatUint(uint64(m.ZkcCols), 10),
					strconv.Itoa(m.Rows), origin, strconv.Itoa(k.cols), strconv.Itoa(k.felts),
					strconv.FormatUint(cells, 10),
				})
			}
		}
	}
	return e2eWriteCSV(path, []string{
		"mode", "block", "shard", "field_op_calls", "module", "zkc_padding", "zkc_rows", "zkc_cols", "rows", "origin", "columns",
		"felts", "committed_cells",
	}, rows)
}

// e2eWriteCSV writes header and rows to a new file at path.
func e2eWriteCSV(path string, header []string, rows [][]string) (err error) {
	f, err := os.Create(path) //nolint:gosec // G304: test-controlled path
	if err != nil {
		return err
	}
	defer func() { err = cmp.Or(err, f.Close()) }()
	buf := bufio.NewWriter(f)
	w := csv.NewWriter(buf)
	if err := w.Write(header); err != nil {
		return err
	}
	if err := w.WriteAll(rows); err != nil {
		return err
	}
	return buf.Flush()
}
