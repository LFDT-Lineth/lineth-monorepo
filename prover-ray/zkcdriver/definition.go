package zkcdriver

import (
	"fmt"
	"sort"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop"
	"github.com/sirupsen/logrus"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/utils"
	"github.com/LFDT-Lineth/zkc/pkg/ir/air"
	"github.com/LFDT-Lineth/zkc/pkg/schema"
	"github.com/LFDT-Lineth/zkc/pkg/schema/constraint"
	"github.com/LFDT-Lineth/zkc/pkg/schema/register"
	"github.com/LFDT-Lineth/zkc/pkg/util/field/koalabear"
)

const (
	// corsetColumnMap is an annotation to help seeking column from their corset
	// name.
	corsetColumnMapAnnotationKey = "corset-column-map"
	// publicOutputsAnnotationKey is an annotation holding the arithmetization's
	// [PublicOutput].
	publicOutputsAnnotationKey = "corset-public-outputs"
	// guestOutputModule is the one public output the prover binds: the memory
	// holding the guest program's output, one byte per address.
	guestOutputModule = "guest_output"
	// programModule is the module committed in [ProgramRound]: the memory
	// holding the pre-decoded instruction table of the guest program.
	programModule = "decoded"
)

// ProgramRound is the round holding the columns of [programModule], which
// depend only on the guest program. The rest of the trace is in
// [Settings.TraceRound].
const ProgramRound = 0

// roundOf returns the round in which the columns of the given corset module
// are committed.
func (s *schemaScanner) roundOf(moduleName string) int {
	if moduleName == programModule {
		return ProgramRound
	}
	return s.TraceRound
}

// PublicOutput locates the columns of the arithmetization's public output memory
// — the memory named [guestOutputModule], declared with `pub output` and
// flagged by the schema via IsPublicOutput see [schemaScanner.collectPublicOutputs].
type PublicOutput struct {
	// Name is the corset name of the memory. It is empty when the
	// arithmetization exposes no public output of the described shape.
	Name string
	// Address is the memory's address column. The address is a u16, so it fits
	// in a single register.
	// The memory's own constraints make it vanish on padding rows, be zero on the
	// first row carrying an element and increment from there, so the elements
	// are laid out in address order on the last rows of the module.
	Address wiop.ObjectID
	// Data is the memory's data column, holding one byte per address.
	Data wiop.ObjectID
}

// PublicOutputs returns the public output memory [Define] found in the
// arithmetization. Its Name is empty when there is none, or when the one found
// had a shape [schemaScanner.collectPublicOutputs] cannot describe.
func PublicOutputs(sys *wiop.System) PublicOutput {
	outputs, _ := sys.Annotations[publicOutputsAnnotationKey].(PublicOutput)
	return outputs
}

// ZkcColumnNames returns the zkc name, "module.register", of every column
// [Define] declared in sys, by column ID: the registers of the zkc modules,
// of the native ones and of the static ones. The columns the compilers add
// have no zkc name and are absent.
func ZkcColumnNames(sys *wiop.System) map[wiop.ObjectID]string {
	ids, _ := sys.Annotations[corsetColumnMapAnnotationKey].(map[string]wiop.ObjectID)
	names := make(map[wiop.ObjectID]string, len(ids))
	for name, id := range ids {
		names[id] = name
	}
	return names
}

// schemaScanner is a transient scanner structure whose goal is to port the
// content of an [air.Schema] inside of a pre-initialized [wiop.System]
type schemaScanner struct {
	Sys     *wiop.System
	Schema  *air.Schema[koalabear.Element]
	Modules []schema.Module[koalabear.Element]
	// ModulesIDsWiop maps corset-module names to their wiop module IDs
	ModulesIDsWiop map[string]int
	// ColumnIds maps the concatenation of the module name and the column name to the ObjectID of the corresponding
	// wizard column name.
	ColumnIDs map[string]wiop.ObjectID
	// TraceRound is the round of every column outside of [programModule].
	TraceRound int
	// TraceFixups are prover actions of [TraceRound] that rewrite trace columns
	// once they are assigned. [Define] registers them right after the trace
	// assignment, before any compiler pass.
	TraceFixups []wiop.ProverAction
}

// Define registers the arithmetization from a corset air.Schema and trace limits
// from config. The columns of [programModule] are put in [ProgramRound] and
// all the others in traceRound, where the sizes of all dynamic modules are also
// fed into the Fiat-Shamir transcript.
func Define(sys *wiop.System, schema *air.Schema[koalabear.Element], traceRound int) {

	for len(sys.Rounds) <= traceRound {
		sys.NewRound()
	}
	sys.DynamicSizeRound = traceRound

	// Collect modules and sort them by name to ensure deterministic processing order
	modules := schema.Modules().Collect()
	sort.Slice(modules, func(i, j int) bool {
		return modules[i].Name() < modules[j].Name()
	})

	scanner := &schemaScanner{
		Sys:            sys,
		Schema:         schema,
		Modules:        modules,
		ModulesIDsWiop: map[string]int{},
		ColumnIDs:      map[string]wiop.ObjectID{},
		TraceRound:     traceRound,
	}

	scanner.scanColumns()
	scanner.scanConstraints()

	if traceRound != ProgramRound {
		if _, ok := scanner.ModulesIDsWiop[programModule]; !ok {
			logrus.Warnf("zkcdriver: Define: no module %q found, round %d is empty", programModule, ProgramRound)
		}

		// Registered before any compiler pass, so that it runs first in the round.
		sys.Rounds[traceRound].RegisterAction(&assignTraceRoundAction{Schema: *schema, Round: traceRound})
	}
	for _, a := range scanner.TraceFixups {
		sys.Rounds[traceRound].RegisterAction(a)
	}

	sys.Annotations[corsetColumnMapAnnotationKey] = scanner.ColumnIDs
	sys.Annotations[publicOutputsAnnotationKey] = scanner.collectPublicOutputs()
}

// collectPublicOutputs resolves the address and data columns of the schema's
// public output memory. It runs after scanColumns so that it can map the declared
// registers onto the wiop columns that were actually created; a memory whose
// columns were all dropped as unreferenced is skipped, as there is nothing left to
// point at.
func (s *schemaScanner) collectPublicOutputs() PublicOutput {

	var output PublicOutput

	for _, modDecl := range s.Modules {

		if !modDecl.IsPublicOutput() {
			continue
		}

		moduleName := modDecl.Name()

		// Only one public output is supported, so a slot already claimed by an
		// earlier module is refused rather than silently resolved.
		if output.Name != "" {
			utils.Panic(
				"zkcdriver: collectPublicOutputs: expected a single public output, found %q and %q",
				output.Name, moduleName,
			)
		}

		var address, data []wiop.ObjectID

		for _, reg := range modDecl.Registers() {

			id, ok := s.ColumnIDs[qualifiedCorsetName(moduleName, reg.Name())]
			if !ok {
				continue
			}

			// A memory's address lines are exactly its input registers and its data
			// lines exactly its output registers, so the two are told apart by
			// register kind rather than by name.
			//
			// Only [guestOutputModule] is collected. Any other public output leaves
			// the lists empty and is skipped.
			switch {
			case moduleName != guestOutputModule:
			case reg.IsInput():
				address = append(address, id)
			case reg.IsOutput():
				data = append(data, id)
			}
		}

		// A memory holding anything other than a single address and a single
		// byte column is not describable by [PublicOutput], so it is reported and
		// skipped rather than half-described.
		if len(address) != 1 || len(data) != 1 {
			logrus.Warnf(
				"zkcdriver: collectPublicOutputs: skipping public output %q: "+
					"has %d address and %d data columns, expected one of each",
				moduleName, len(address), len(data),
			)
			continue
		}

		output = PublicOutput{Name: moduleName, Address: address[0], Data: data[0]}
	}

	return output
}

// scanColumns scans the column declaration of the corset [air.Schema] into the
// [wiop.System] object. Only columns referenced by at least one constraint are
// registered; dangling columns (present in the schema but absent from every
// constraint) are silently skipped. Constant registers are skipped too: their
// value is in the schema, and the constraints reading them get a
// [wiop.Constant].
func (s *schemaScanner) scanColumns() {

	referenced := s.collectReferencedColumns()

	// Use the pre-sorted modules from the scanner to ensure deterministic ordering
	// Iterate each declared module
	for _, modDecl := range s.Modules {
		moduleName := modDecl.Name()

		// Skip non-native modules whose every column is dangling to avoid creating empty
		// wiop modules whose dynamic size would never be set.
		if !modDecl.IsNative() && !s.moduleHasReferencedColumn(modDecl, moduleName, referenced) {
			logrus.Warnf("zkcdriver: scanColumns: skipping module %q (no referenced columns)", moduleName)
			continue
		}

		// Check for special cases
		if modDecl.IsStatic() {

			content := modDecl.StaticContents()
			moduleWIOP := s.Sys.NewSizedModule(
				s.Sys.Context.Childf("module-%v", moduleName),
				len(content),
				wiop.PaddingDirectionLeft,
			)

			// This works assuming the [System] appends-only to the list of modules.
			s.ModulesIDsWiop[moduleName] = len(s.Sys.Modules) - 1

			for i, colDecl := range modDecl.Registers() {
				colQualifiedName := qualifiedCorsetName(moduleName, colDecl.Name())
				if _, ok := referenced[colQualifiedName]; !ok {
					logrus.Warnf("zkcdriver: scanColumns: skipping dangling column %q", colQualifiedName)
					continue
				}

				vec := make([]field.Element, len(content))
				for j := range content {
					vec[j] = field.Element(content[j][i])
				}

				col := moduleWIOP.NewPrecomputedColumn(
					moduleWIOP.Context.Childf("column-%v", colDecl.Name()),
					&wiop.ConcreteVector{Plain: field.VecFromBase(vec)},
				)

				s.ColumnIDs[colQualifiedName] = col.Context.ID
			}

			continue
		}

		if modDecl.IsNative() {
			// @david: need to add support for native modules.  These correspond
			// to ZkC functions declared with the "native" attribute".  The
			// expectation is that the prover will maintain a list of supported
			// native modules.  Each of these will have an expected number of
			// columns (which the prover may wish to check matches the
			// declaration here).  These columns correspond to the input/output
			// registers of the corresponding ZkC function.
			//
			// A key aspect of native modules is that ZkC will not generate any
			// constraints for them.  Instead, the expectation is that whatever
			// constraints are required will be added somehow / somewhere by the
			// prover.  Since forgetting to do this is a critical soundness
			// issue, care must be taken to ensure it really happens (e.g.
			// through testing negative cases which should cause constraint
			// failures).

			if err := s.defineNativeModule(modDecl); err != nil {
				logrus.Panicf("zkcdriver: failed to define native module %s: %v", modDecl.Name(), err)
			}
			continue
		}

		moduleWIOP := s.Sys.NewDynamicModule(
			s.Sys.Context.Childf("module-%v", moduleName),
			wiop.PaddingDirectionLeft)

		// This works assuming the [System] appends-only to the list of modules.
		s.ModulesIDsWiop[moduleName] = len(s.Sys.Modules) - 1

		// Iterate each register (i.e. column) in that module
		for _, colDecl := range modDecl.Registers() {
			// A constant register is a [wiop.Constant] wherever it is read (see
			// [schemaScanner.constantOf]).
			if colDecl.IsConstant() {
				continue
			}

			colQualifiedName := qualifiedCorsetName(moduleName, colDecl.Name())
			if _, ok := referenced[colQualifiedName]; !ok {
				logrus.Warnf("zkcdriver: scanColumns: skipping dangling column %q", colQualifiedName)
				continue
			}

			col := moduleWIOP.NewColumn(
				moduleWIOP.Context.Childf("column-%v", colDecl.Name()),
				s.Sys.Rounds[s.roundOf(moduleName)],
			)

			s.ColumnIDs[colQualifiedName] = col.Context.ID
		}
	}
}

// collectReferencedColumns does a read-only pass over every constraint and
// returns the set of qualified column names (module.column) that appear in at
// least one constraint expression. Columns absent from this set are dangling
// and can be safely omitted from the wiop System.
func (s *schemaScanner) collectReferencedColumns() map[string]struct{} {
	referenced := make(map[string]struct{})

	for _, cs := range s.Schema.Constraints().Collect() {
		switch cs := cs.(type) {

		case *air.VanishingConstraint[koalabear.Element]:
			s.collectFromTerm(cs.Context, cs.Constraint.Term, referenced)

		case *air.LookupConstraint[koalabear.Element]:
			for _, frag := range cs.Sources {
				for _, reg := range frag.Registers {
					s.addColRef(frag.Module, reg, referenced)
				}
				if frag.HasSelector() {
					s.addColRef(frag.Module, frag.Selector.Unwrap(), referenced)
				}
			}
			for _, frag := range cs.Targets {
				for _, reg := range frag.Registers {
					s.addColRef(frag.Module, reg, referenced)
				}
				if frag.HasSelector() {
					s.addColRef(frag.Module, frag.Selector.Unwrap(), referenced)
				}
			}
		case *air.PermutationConstraint[koalabear.Element]:
			for _, frag := range cs.Left {
				for _, reg := range frag.Registers {
					s.addColRef(frag.Module, reg, referenced)
				}
				if frag.HasSelector() {
					s.addColRef(frag.Module, frag.Selector.Unwrap(), referenced)
				}
			}
			for _, frag := range cs.Right {
				for _, reg := range frag.Registers {
					s.addColRef(frag.Module, reg, referenced)
				}
				if frag.HasSelector() {
					s.addColRef(frag.Module, frag.Selector.Unwrap(), referenced)
				}
			}
		}
	}

	return referenced
}

// collectFromTerm recursively walks a constraint term and adds every column
// access it finds to out. It mirrors the structure of castExpression.
//
// It does not memoise visited terms, so a shared [air.Term] is re-walked at
// every occurrence. That is fine for the tree-shaped terms zkc emits today;
// see [schemaScanner.castExpression] for what native zkc interning requires.
func (s *schemaScanner) collectFromTerm(
	modID schema.ModuleId,
	term air.Term[koalabear.Element],
	out map[string]struct{}) {

	switch e := term.(type) {
	case *air.Add[koalabear.Element]:
		for _, arg := range e.Args {
			s.collectFromTerm(modID, arg, out)
		}
	case *air.Sub[koalabear.Element]:
		for _, arg := range e.Args {
			s.collectFromTerm(modID, arg, out)
		}
	case *air.Mul[koalabear.Element]:
		for _, arg := range e.Args {
			s.collectFromTerm(modID, arg, out)
		}
	case *air.Constant[koalabear.Element]:
		// no column reference
	case *air.ColumnAccess[koalabear.Element]:
		s.addColRef(modID, e.Register(), out)
	default:
		utils.Panic("zkcdriver: collectFromTerm: unsupported term type %T", term)
	}
}

// addColRef resolves a (moduleID, registerID) pair to its qualified column name
// and records it in out.
func (s *schemaScanner) addColRef(modID schema.ModuleId, regID register.Id, out map[string]struct{}) {
	ref := register.NewRef(modID, regID)
	cCol := s.Schema.Register(ref)
	moduleName := s.Schema.Module(modID).Name()
	out[qualifiedCorsetName(moduleName, cCol.Name())] = struct{}{}
}

// moduleHasReferencedColumn reports whether any column in modDecl appears in
// the referenced set.
func (s *schemaScanner) moduleHasReferencedColumn(
	modDecl schema.Module[koalabear.Element],
	moduleName string,
	referenced map[string]struct{},
) bool {

	for _, colDecl := range modDecl.Registers() {
		if _, ok := referenced[qualifiedCorsetName(moduleName, colDecl.Name())]; ok {
			return true
		}
	}
	return false
}

// scanConstraints scans the constraint declaration from a corset schema into
// the [wiop.System] object.
func (s *schemaScanner) scanConstraints() {

	corsetCSS := s.Schema.Constraints().Collect()

	// Create a stable ordering based on constraint names to ensure deterministic processing
	// We use a slice of indices and sort those instead of the constraints themselves
	// to preserve any internal dependency ordering within constraint types
	indices := make([]int, len(corsetCSS))
	for i := range indices {
		indices[i] = i
	}

	// Pre-compute Lisp names to avoid O(n²) serialisation inside the comparator.
	// The rendering expands shared subterms, so it would blow up on a native
	// zkc DAG; see [schemaScanner.castExpression].
	names := make([]string, len(corsetCSS))
	for i, cs := range corsetCSS {
		names[i] = cs.Lisp(s.Schema).String(false)
	}

	sort.Slice(indices, func(i, j int) bool {
		return names[indices[i]] < names[indices[j]]
	})

	// Process constraints in the sorted order
	for _, idx := range indices {
		s.addConstraintInComp(names[idx], corsetCSS[idx])
	}
}

// addCsInComp adds a corset constraint into the [wiop.System]
func (s *schemaScanner) addConstraintInComp(name string, corsetCS schema.Constraint[koalabear.Element]) {

	switch cs := corsetCS.(type) {

	case *air.BusConstraint[koalabear.Element]:
		// Iterate receive ports, each of which identifies a set of columns in a
		// given module (including a selector) which determine the message being
		// received.
		for _, recvPort := range cs.Receives {
			s.Sys.NewMessageBusReceive(s.Sys.Context.Childf("bus-%v", name), "0", name, s.tableFromVector(recvPort))
		}

		// Iterate send ports, each of which identifies a set of columns in a
		// given module (including a selector) which determine the message being
		// sent.
		for _, sendPort := range cs.Sends {
			s.Sys.NewMessageBusSend(s.Sys.Context.Childf("bus-%v", name), "0", name, s.tableFromVector(sendPort))
		}

	case *air.LookupConstraint[koalabear.Element]:

		var (
			tableSources = s.tablesFromVectors(cs.Sources)
			tableTargets = s.tablesFromVectors(cs.Targets)
		)
		// Sanity check for fragment lookup
		if len(cs.Sources) != 1 {
			utils.Panic("lookup %q has %d source fragments; only single-fragment lookups are supported", name, len(cs.Sources))
		}
		//
		_ = s.Sys.NewInclusion(
			s.Sys.Context.Childf("lookup-%v", name), tableSources, tableTargets,
		)

	case *air.PermutationConstraint[koalabear.Element]:
		var (
			tablesLeft  = s.tablesFromVectors(cs.Left)
			tablesRight = s.tablesFromVectors(cs.Right)
		)
		//
		_ = s.Sys.NewPermutation(
			s.Sys.Context.Childf("permutation-%v", name), tablesLeft, tablesRight,
		)
	case *air.VanishingConstraint[koalabear.Element]:

		var (
			wExpr  = s.castExpression(cs.Context, cs.Constraint.Term)
			module = wExpr.Module()
		)

		// An expression without a module reads constant registers only, as
		// zkc's own `reg - c` constraint on a constant register does. It is a
		// fixed value: zero holds on every row and needs no query.
		if module == nil {
			if v := wExpr.EvaluateSingle(nil).Value; !v.IsZero() {
				utils.Panic("zkcdriver: VanishingConstraint %v is the non-zero constant %v", name, v.String())
			}
			return
		}

		if cs.Domain.IsEmpty() {
			if !wExpr.IsMultiValued() {
				utils.Panic("wiop: VanishingConstraint has no domain and no multi-valued expression : %v", name)
			}
			module.NewVanishing(module.Context.Childf("global-%v", name), wExpr)
			return
		}

		// If the domain is not empty, then the constraint is a local constraint
		// and the domain is the position of the vanishing vector.
		position := cs.Domain.Unwrap()

		// The rewrite allocates fresh nodes; registering interns them.
		wExpr = wiop.EditExpression(wExpr,
			func(e wiop.Expression, children []wiop.Expression) wiop.Expression {
				switch e := e.(type) {
				case *wiop.ColumnView:
					return e.Column.At(position + e.ShiftingOffset)
				default:
					return wiop.DefaultConstruct(e, children)
				}
			})

		module.NewVanishing(module.Context.Childf("local-%v", name), wExpr)

	default:
		utils.Panic("unexpected constraint type: %s", cs.Lisp(s.Schema).String(false))
	}
}

// Translate one or more AIR constraint vectors into one or more tables
func (s *schemaScanner) tablesFromVectors(vectors []constraint.Vector) (tables []wiop.Table) {
	for _, v := range vectors {
		tables = append(tables, s.tableFromVector(v))
	}
	//
	return tables
}

// Translate an AIR constraint vector into a table. A constant register is a
// constant entry of the table, and every other register a view of its column.
func (s *schemaScanner) tableFromVector(vec constraint.Vector) wiop.Table {
	var (
		module  = s.Sys.Modules[s.ModulesIDsWiop[s.Schema.Module(vec.Module).Name()]]
		entries = make([]wiop.TableEntry, len(vec.Registers))
		// A nil selector is an unfiltered table.
		selector wiop.TableEntry
	)
	for i, rid := range vec.Registers {
		entries[i] = s.constantOrColumn(module, vec.Module, rid)
	}
	if vec.HasSelector() {
		selector = s.constantOrColumn(module, vec.Module, vec.Selector.Unwrap())
	}
	return wiop.NewTableEntries(module, selector, entries...)
}

// constantOrColumn returns the table entry reading the given register: a
// constant over module for a constant register, a view of its column for any
// other.
func (s *schemaScanner) constantOrColumn(
	module *wiop.Module,
	modID schema.ModuleId,
	regID register.Id,
) wiop.TableEntry {
	if c, ok := s.constantOf(modID, regID); ok {
		return wiop.NewConstantVector(module, c)
	}
	return s.compColumnByCorsetID(modID, regID).View()
}

// constantOf returns the value of a constant register, and false for any other
// register. A constant register holds the same value on every row; the value is
// part of the schema, and the trace has no column for it.
func (s *schemaScanner) constantOf(modID schema.ModuleId, regID register.Id) (field.Element, bool) {
	reg := s.Schema.Register(register.NewRef(modID, regID))
	if !reg.IsConstant() {
		return field.Element{}, false
	}
	// Same layout as in [schemaScanner.castExpression].
	return field.Element(reg.Constant()), true
}

// castExpression turns a corset expression into a [symbolic.Expression] whose
// variables are [wiop.System] components.
//
// The result is a tree, as zkc's input is; [wiop.Module.NewVanishing]
// interns it when it is registered.
//
// The recursion descends into every occurrence of an input term, which is
// exponential in depth on a shared [air.Term] DAG. If zkc starts sharing terms
// (LFDT-Lineth/lineth-monorepo#4038), castExpression and
// [schemaScanner.collectFromTerm] need a per-module memo keyed on the n-ary
// air.Term, and [schemaScanner.scanConstraints] an ordering key that does not
// expand shared subterms.
func (s *schemaScanner) castExpression(context schema.ModuleId, expr air.Term[koalabear.Element]) wiop.Expression {

	switch e := expr.(type) {

	case *air.Add[koalabear.Element]:

		args := make([]wiop.Expression, len(e.Args))
		for i := range args {
			args[i] = s.castExpression(context, e.Args[i])
		}
		return wiop.Sum(args...)

	case *air.Sub[koalabear.Element]:

		res := s.castExpression(context, e.Args[0])
		for i := 1; i < len(e.Args); i++ {
			res = wiop.Sub(res, s.castExpression(context, e.Args[i]))
		}
		return res

	case *air.Mul[koalabear.Element]:

		args := make([]wiop.Expression, len(e.Args))
		for i := range args {
			args[i] = s.castExpression(context, e.Args[i])
		}
		return wiop.Product(args...)

	case *air.Constant[koalabear.Element]:
		// @alex: this bit is a bit hacky, because corset's koalabear.Element
		// implementation is a copy-paste from gnark and thus have the same
		// layout. Ideally, both dependencies should converge toward using the
		// exact same implementation. This would remove this kind of hacky
		// conversions.
		return wiop.NewConstantField(field.Element(e.Value))

	case *air.ColumnAccess[koalabear.Element]:

		return s.compColumnByCorsetColumnAccess(context, e)

	default:
		eStr := fmt.Sprintf("%v", e)
		panic(fmt.Sprintf("unsupported type: %T for %v", e, eStr))
	}
}

// qualifiedCorsetName formats a name to be used in the scanner side as an identifier for
// either constraints or columns
func qualifiedCorsetName(moduleName, objectName string) string {
	return moduleName + "." + objectName
}

// compColumnByCorsetID returns an [*wiop.Column] that has already been
// registered inside of the [wiop.System] from its index in the corset
// [air.Schema].
func (s *schemaScanner) compColumnByCorsetColumnAccess(
	modID schema.ModuleId,
	colAccess *air.ColumnAccess[koalabear.Element],
) wiop.Expression {

	regID := colAccess.Register()

	// A constant register reads the same value at every shift.
	if c, ok := s.constantOf(modID, regID); ok {
		return wiop.NewConstantField(c)
	}

	columnView := s.compColumnByCorsetID(modID, regID).View()

	if colAccess.RelativeShift() != 0 {
		columnView = columnView.Shift(colAccess.RelativeShift())
	}

	return columnView
}

// compColumnByCorsetID returns an [*wiop.Column] that has already been
// registered inside of the [wiop.System] from its index in the corset
// [air.Schema].
func (s *schemaScanner) compColumnByCorsetID(
	modID schema.ModuleId,
	regID register.Id,
) *wiop.Column {

	var (
		// construct register reference which uniquely identifies the column
		ref        = register.NewRef(modID, regID)
		cCol       = s.Schema.Register(ref)
		moduleName = s.Schema.Module(modID).Name()
		columnName = qualifiedCorsetName(moduleName, cCol.Name())
	)

	return s.Sys.LookupColumn(s.ColumnIDs[columnName])
}
