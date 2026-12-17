package plonkinternal

import (
	"fmt"
	"math/big"
	"sort"

	"github.com/consensys/gnark/constraint"
	"github.com/consensys/gnark/frontend"
	"github.com/consensys/gnark/frontend/cs/scs"
	"github.com/consensys/linea-monorepo/prover/maths/common/smartvectors"
	"github.com/consensys/linea-monorepo/prover/maths/field"
	"github.com/consensys/linea-monorepo/prover/maths/field/koalagnark"
	"github.com/consensys/linea-monorepo/prover/protocol/ifaces"
	"github.com/consensys/linea-monorepo/prover/protocol/plonkinternal/plonkbuilder"
	"github.com/consensys/linea-monorepo/prover/utils"
)

// Compile-time sanity check the satisfaction of the interface RangeChecker by
// externalRangeChecker
var _ frontend.Rangechecker = &externalRangeChecker{}

// externalRangeChecker wraps the frontend.Builder. We require that the builder
// also implements [frontend.Committer].
//
// The range checking gadget in gnark works by checking the capabilities of the
// builder and if it provides `native` range checking capabilities (by
// implementing [frontend.Rangechecker]), uses it instead of doing range checks
// using a lookup table. By default the builder doesn't implement the interface
// and thus uses the fallback (using lookup tables). But within Wizard IOP we
// can defer range checking to the Wizard IOP instead of doing in PLONK circuit
// in gnark. For that, the [externalRangeChecker] implements
// [frontend.Rangechecker] by providing [externalRangeChecker.Check] method.
//
// Currently, the implementation is dummy as this wrapped builder doesn't
// actually pass the variables to range check on to Wizard IOP, but ideally it
// should. But this most probably requires that we tag the variables internally
// and then reorder them in the PLONK solver. There, we should probably mark
// these variables using a custom gate which allows later to map these variables
// into Wizard column which can be range checked.
type externalRangeChecker struct {
	plonkbuilder.Builder
	// checked lists the wires to range-check, grouped by the number of bits
	// requested by the caller of [externalRangeChecker.Check].
	checked              map[int][]frontend.Variable
	rcCols               chan ExternalChecks
	addGateForRangeCheck bool
	// evals lists the evaluations of emulated limb polynomials delegated by
	// gnark (see [externalRangeChecker.EvalAtChallenge]).
	evals []externalEval
	// challengePower is m such that the challenge of the current wide
	// commitment callback is the m-th power of the commitment.
	challengePower int
	// challenges maps each power to the challenge variables seen for it.
	challenges map[int][]frontend.Variable
}

// RangeCheckedWire locates a range-checked wire in the PLONK trace and gives
// the number of bits it must fit on.
type RangeCheckedWire struct {
	// Row is the position of the wire in the PLONK columns.
	Row int
	// Col is 0, 1 or 2 for the L, R and O columns.
	Col int
	// NbBits is the requested bound: the wire must be in [0, 2^NbBits).
	NbBits int
}

// maxRangeCheckBits is the largest width supported by the external range
// checker. The lookup table built for the range checks has 2^b rows for each
// width b in use, so wider checks would require very large tables. gnark's
// emulated arithmetic over KoalaBear requests at most 20 bits.
const maxRangeCheckBits = 24

// NewExternalRangeCheckerBuilder takes compiled IOP and returns [frontend.NewBuilder].
// The returned constructor can be passed to [frontend.Compile] to instantiate a
// new builder of constraint system.
//
// The function also returns an rcGetter which is in substance a function to be
// called after the compilation to return the position of the wires that are
// range-checked in the circuit.
//
// Example usage:
//
//	```
//	builder, rcGetter := NewExternalRangeCheckerBuilder(comp)
//	ccs, err := frontend.Compile(ecc.BLS12_377.ScalarField, circuit, builder)
//	if err != nil {
//		return fmt.Errorf("could not compile because: %w", err)
//	}
//
//	// This returns the position of the wires to range-check.
//	checkedWires := rcGetter()
//	```
func NewExternalRangeCheckerBuilder(addGateForRangeCheck bool) (frontend.NewBuilderU32, func() ExternalChecks) {
	// The channel is buffered so that compiling does not leak a blocked
	// goroutine when the caller never reads the range-checked wires.
	rcCols := make(chan ExternalChecks, 1)
	return func(field *big.Int, config frontend.CompileConfig) (frontend.Builder[constraint.U32], error) {
			b, err := plonkbuilder.From(scs.NewBuilder[constraint.U32])(field, config)
			if err != nil {
				return nil, fmt.Errorf("could not create new native builder: %w", err)
			}
			scb, ok := b.(plonkbuilder.Builder)
			if !ok {
				return nil, fmt.Errorf("native builder doesn't implement committer or kvstore")
			}
			return &externalRangeChecker{
				Builder:              scb,
				checked:              map[int][]frontend.Variable{},
				rcCols:               rcCols,
				addGateForRangeCheck: addGateForRangeCheck,
			}, nil
		}, func() ExternalChecks {
			return <-rcCols
		}
}

// Check implements [frontend.RangeChecker]
func (builder *externalRangeChecker) Check(v frontend.Variable, bits int) {

	// Sanity-check that we are not passing a koalagnark.Element or extension
	switch v.(type) {
	case koalagnark.Element:
		panic("cannot range check koalagnark.Element")
	case koalagnark.Ext:
		panic("cannot range check koalagnark.Ext")
	}

	// This applies specifically for the Sha2 circuit which generates range-
	// checks for constants integers. When that happens, we skip the range-check:
	if checkIfConst(v, bits) {
		return
	}

	if bits < 0 || bits > maxRangeCheckBits {
		utils.Panic("range-check on %v bits is not supported, the maximum is %v", bits, maxRangeCheckBits)
	}

	// we store the ID of the wire we want to range check along with the
	// requested width. Later, when calling [Compile], we pass the wires to the
	// [GetWireGates] function of the underlying builder to get the locations
	// of the constraints.
	builder.checked[bits] = append(builder.checked[bits], v)
}

// Compile processes range checked variables and then calls Compile method of
// the underlying builder.
func (builder *externalRangeChecker) Compile() (constraint.ConstraintSystemU32, error) {
	// GetWireGates may add gates if [addGateForRangeCheck] is true. Call it
	// synchronously before calling compile on the circuit.
	//
	// GetWireConstraints deduplicates the wires it is given, so it is called
	// once per width. The widths are processed in increasing order so that the
	// gates added for missing wires are deterministic. When a position is
	// requested with several widths, the smallest (strictest) one is kept.
	widths := make([]int, 0, len(builder.checked))
	for bits := range builder.checked {
		widths = append(widths, bits)
	}
	sort.Ints(widths)

	widthOf := map[[2]int]int{}
	for _, bits := range widths {
		cols, err := builder.Builder.GetWireConstraints(builder.checked[bits], builder.addGateForRangeCheck)
		if err != nil {
			return nil, fmt.Errorf("get wire gates: %w", err)
		}
		for _, pos := range cols {
			if prev, ok := widthOf[pos]; !ok || bits < prev {
				widthOf[pos] = bits
			}
		}
	}

	res := make([]RangeCheckedWire, 0, len(widthOf))
	for pos, bits := range widthOf {
		res = append(res, RangeCheckedWire{Row: pos[0], Col: pos[1], NbBits: bits})
	}
	sort.Slice(res, func(i, j int) bool {
		if res[i].Row != res[j].Row {
			return res[i].Row < res[j].Row
		}
		return res[i].Col < res[j].Col
	})

	evalRows, err := builder.appendEvalRows()
	if err != nil {
		return nil, fmt.Errorf("append evaluation rows: %w", err)
	}

	builder.rcCols <- ExternalChecks{RangeChecks: res, EvalRows: evalRows}
	return builder.Builder.Compile()
}

// Compiler returns the compiler of the underlying builder.
func (builder *externalRangeChecker) Compiler() frontend.Compiler {
	return builder.Builder.Compiler()
}

// addRangeCheckConstraint adds the wizard constraints implementing the
// range-checks requested by the gnark circuit.
//
// Each range-checked position of the L, R and O columns carries the width
// requested by gnark, stored in the precomputed columns WL, WR and WO. For
// every instance, the pairs (width, value) at the range-checked positions are
// looked up in a precomputed table listing all the pairs (b, x) with
// 0 <= x < 2^b, for the widths b used by the circuit. This enforces the exact
// bound requested by gnark, whether it is smaller or larger than 16 bits.
func (ctx *CompilationCtx) addRangeCheckConstraint() {

	if len(ctx.RangeCheckOption.widths) == 0 {
		// nothing to range-check. Note: we still declared rcL, rcR, rcO which
		// should be skipped also.
		ctx.RangeCheckOption.wasCancelled = true
		return
	}

	var (
		round            = ctx.Columns.L[0].Round()
		opt              = &ctx.RangeCheckOption
		tableW, tableVal = ctx.rangeCheckTable()
		table            = [][]ifaces.Column{{tableW, tableVal}}
	)

	for i := range ctx.Columns.L {
		for _, side := range []struct {
			name      string
			col       ifaces.Column
			sel, widt ifaces.Column
		}{
			{"L", ctx.Columns.L[i], opt.RcL, opt.WL},
			{"R", ctx.Columns.R[i], opt.RcR, opt.WR},
			{"O", ctx.Columns.O[i], opt.RcO, opt.WO},
		} {
			ctx.comp.GenericFragmentedConditionalInclusion(
				round,
				ctx.queryIDf("RANGE_CHECKED_%v_%v", side.name, i),
				table,
				[]ifaces.Column{side.widt, side.col},
				nil,
				side.sel,
			)
		}
	}
}

// rangeCheckTable returns the two columns of the lookup table used for the
// range-checks: the rows are the pairs (b, x) for every width b used by the
// circuit and every 0 <= x < 2^b, padded with (0, 0) to a power of two. The
// table depends only on the set of widths, so circuits using the same widths
// share it.
func (ctx *CompilationCtx) rangeCheckTable() (ifaces.Column, ifaces.Column) {

	var (
		widths = ctx.RangeCheckOption.widths
		size   = 0
		name   = "PLONK_RANGECHECK_TABLE"
	)

	for _, b := range widths {
		size += 1 << b
		name += fmt.Sprintf("_%v", b)
	}

	var (
		padded = utils.NextPowerOfTwo(size)
		w      = make([]field.Element, padded)
		x      = make([]field.Element, padded)
		pos    = 0
	)

	// The padding rows are left at (0, 0), which is a valid entry of the
	// table for b = 0 and therefore does not allow any extra value.
	for _, b := range widths {
		for v := 0; v < 1<<b; v++ {
			w[pos].SetInt64(int64(b))
			x[pos].SetInt64(int64(v))
			pos++
		}
	}

	return ctx.comp.InsertPrecomputed(ifaces.ColID(name+"_WIDTH"), smartvectors.NewRegular(w)),
		ctx.comp.InsertPrecomputed(ifaces.ColID(name+"_VALUE"), smartvectors.NewRegular(x))
}

// Returns true if v is a constant in bound, panics if it is a constant but not
// in bound. Return false if not a constant.
func checkIfConst(v frontend.Variable, bits int) (isConst bool) {

	switch vv := v.(type) {
	default:
		return false
	case int:
		checkConstInt64(int64(vv), bits)
	case int8:
		checkConstInt64(int64(vv), bits)
	case int16:
		checkConstInt64(int64(vv), bits)
	case int32:
		checkConstInt64(int64(vv), bits)
	case int64:
		checkConstInt64(int64(vv), bits)
	case uint:
		checkConstUint64(uint64(vv), bits)
	case uint8:
		checkConstUint64(uint64(vv), bits)
	case uint16:
		checkConstUint64(uint64(vv), bits)
	case uint32:
		checkConstUint64(uint64(vv), bits)
	case uint64:
		checkConstUint64(uint64(vv), bits)
	case *big.Int:
		if vv.BitLen() > bits {
			utils.Panic("OOB constant: %v has more than %v bits", vv.String(), bits)
		}
	case field.Element:
		if vv.BitLen() > bits {
			utils.Panic("OOB constant: %v has more than %v bits", vv.String(), bits)
		}
	}

	return true
}

func checkConstInt64(vv int64, bits int) {
	if vv>>bits > 0 {
		utils.Panic("range-check on OOB constant: %v does not fit on %v bits", vv, bits)
	}
}

func checkConstUint64(vv uint64, bits int) {
	if vv>>bits > 0 {
		utils.Panic("range-check on OOB constant: %v does not fit on %v bits", vv, bits)
	}
}
