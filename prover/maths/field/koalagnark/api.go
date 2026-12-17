package koalagnark

import (
	"math/big"

	"github.com/consensys/gnark/constraint/solver"
	"github.com/consensys/gnark/frontend"
	"github.com/consensys/gnark/std/math/emulated"
)

// VType indicates whether the API is operating in native or emulated mode.
type VType uint

const (
	// Native indicates the circuit's native field is KoalaBear.
	Native VType = iota
	// Emulated indicates KoalaBear is being emulated in another field.
	Emulated
)

// API provides arithmetic operations for KoalaBear circuit variables.
// It automatically detects whether to use native or emulated arithmetic
// based on the circuit's field.
type API struct {
	nativeAPI   frontend.API
	emulatedAPI *emulated.Field[emulated.KoalaBear]
	// lazy holds the state of the lazy native arithmetic used in emulated
	// mode (see lazy.go).
	lazy *lazyState
}

// NewAPI creates an API for the given gnark frontend.
// It automatically detects whether to use native or emulated arithmetic.
func NewAPI(api frontend.API) *API {
	ff := api.Compiler().Field()
	if ff.Cmp(koalabearModulus) == 0 {
		return &API{nativeAPI: api}
	}
	f, err := emulated.NewField[emulated.KoalaBear](api)
	if err != nil {
		panic(err)
	}
	return &API{nativeAPI: api, emulatedAPI: f, lazy: newLazyState(api)}
}

// Type returns whether the API is operating in native or emulated mode.
func (a *API) Type() VType {
	if a.emulatedAPI == nil {
		return Native
	}
	return Emulated
}

// IsNative returns true if the API is operating in native mode.
func (a *API) IsNative() bool {
	return a.emulatedAPI == nil
}

// GetFrontendVariable extracts a frontend.Variable from an Element.
func (a *API) GetFrontendVariable(v Element) frontend.Variable {
	if a.emulatedAPI == nil {
		return v.V
	}
	return v.Native()
}

// --- Constants ---

// Const creates a circuit constant from an int64.
// Use this for compile-time known values. More efficient than using NewVar
// for constants as gnark can optimize constant operations.
func (a *API) Const(c int64) Element {
	if a.IsNative() {
		return Element{V: c}
	}
	return a.lzElem(a.lzConst(big.NewInt(c)))
}

// ConstBig creates a circuit constant from a big.Int.
func (a *API) ConstBig(c *big.Int) Element {
	if a.IsNative() {
		return Element{V: c}
	}
	return a.lzElem(a.lzConst(c))
}

// Zero returns the additive identity (0).
func (a *API) Zero() Element {
	return a.Const(0)
}

// One returns the multiplicative identity (1).
func (a *API) One() Element {
	return a.Const(1)
}

// FromFrontendVar wraps an existing frontend.Variable as a Var.
func (a *API) FromFrontendVar(v frontend.Variable) Element {
	if a.IsNative() {
		return Element{V: v}
	}
	return Element{EV: emulated.Element[emulated.KoalaBear]{Limbs: []frontend.Variable{v}}}
}

// --- Arithmetic Operations ---

// Add returns a + b.
func (a *API) Add(x, y Element) Element {
	if a.IsNative() {
		return Element{V: a.nativeAPI.Add(x.Native(), y.Native())}
	}
	return a.lzElem(a.lzAdd(a.lzOf(x), a.lzOf(y)))
}

// Sum returns a + b + c + d + ...
func (a *API) Sum(xs ...Element) Element {
	if a.IsNative() {
		res := frontend.Variable(0)
		for _, x := range xs {
			res = a.nativeAPI.Add(res, x.Native())
		}
		return Element{V: res}
	}

	if len(xs) == 0 {
		return a.Zero()
	}
	acc := a.lzOf(xs[0])
	for i := 1; i < len(xs); i++ {
		acc = a.lzAdd(acc, a.lzOf(xs[i]))
	}
	return a.lzElem(acc)
}

// Sub returns x - y.
func (a *API) Sub(x, y Element) Element {
	if a.IsNative() {
		return Element{V: a.nativeAPI.Sub(x.Native(), y.Native())}
	}
	return a.lzElem(a.lzSub(a.lzOf(x), a.lzOf(y)))
}

// Neg returns -x.
func (a *API) Neg(x Element) Element {
	if a.IsNative() {
		return Element{V: a.nativeAPI.Neg(x.Native())}
	}
	return a.lzElem(a.lzNeg(a.lzOf(x)))
}

// Mul returns x * y.
func (a *API) Mul(x, y Element) Element {
	if a.IsNative() {
		return Element{V: a.nativeAPI.Mul(x.Native(), y.Native())}
	}
	return a.lzElem(a.lzMul(a.lzOf(x), a.lzOf(y)))
}

// ModReduce reduces x modulo the KoalaBear field modulus.
func (a *API) ModReduce(x Element) Element {
	if a.IsNative() {
		// in native mode, no reduction is necessary
		return x
	}
	return a.lzElem(a.lzReduce(a.lzOf(x)))
}

// MulConst returns x * c where c is a compile-time constant.
// More efficient than Mul(x, Const(c)) as it avoids range checks in emulated mode.
func (a *API) MulConst(x Element, c *big.Int) Element {
	if a.IsNative() {
		return Element{V: a.nativeAPI.Mul(x.Native(), c)}
	}
	return a.lzElem(a.lzMulConst(a.lzOf(x), c))
}

// Inverse returns 1/x.
func (a *API) Inverse(x Element) Element {
	if a.IsNative() {
		return Element{V: a.nativeAPI.Inverse(x.Native())}
	}
	lx := a.lzOf(x)
	res, err := a.nativeAPI.Compiler().NewHint(lazyInverseHint, 1, lx.v)
	if err != nil {
		panic(err)
	}
	inv := a.lzHintOut(res[0])
	a.lzAssertEq(a.lzMul(lx, inv), a.lzConst(big.NewInt(1)))
	return a.lzElem(inv)
}

// Div returns x / y.
func (a *API) Div(x, y Element) Element {
	if a.IsNative() {
		return Element{V: a.nativeAPI.Div(x.Native(), y.Native())}
	}
	lx, ly := a.lzOf(x), a.lzOf(y)
	res, err := a.nativeAPI.Compiler().NewHint(lazyDivHint, 1, lx.v, ly.v)
	if err != nil {
		panic(err)
	}
	q := a.lzHintOut(res[0])
	a.lzAssertEq(a.lzMul(ly, q), lx)
	return a.lzElem(q)
}

// --- Comparison and Selection ---

// Select returns x if sel=1, y otherwise.
func (a *API) Select(sel frontend.Variable, x, y Element) Element {
	if a.IsNative() {
		return Element{V: a.nativeAPI.Select(sel, x.Native(), y.Native())}
	}
	return a.lzElem(a.lzSelect(sel, a.lzOf(x), a.lzOf(y)))
}

// --- Assertions ---

// AssertIsEqual constrains x == y.
func (a *API) AssertIsEqual(x, y Element) {
	if a.IsNative() {
		a.nativeAPI.AssertIsEqual(x.Native(), y.Native())
	} else {
		a.lzAssertEq(a.lzOf(x), a.lzOf(y))
	}
}

// AssertIsBoolean constrains x == 0 or x == 1.
func (a *API) AssertIsBoolean(x Element) {
	if a.IsNative() {
		a.nativeAPI.AssertIsBoolean(x.Native())
	} else {
		lx := a.lzOf(x)
		a.lzAssertEq(a.lzMul(lx, lx), lx)
	}
}

// --- Binary Operations ---

// ToBinary returns the binary decomposition of x.
func (a *API) ToBinary(x Element, n ...int) []frontend.Variable {
	if a.IsNative() {
		return a.nativeAPI.ToBinary(x.Native(), n...)
	}
	return a.nativeAPI.ToBinary(a.lzStrict(a.lzOf(x)).v, kbBits)
}

// FromBinary constructs a Var from binary bits.
func (a *API) FromBinary(bits ...frontend.Variable) Element {
	if a.IsNative() {
		return Element{V: a.nativeAPI.FromBinary(bits...)}
	}
	v := a.nativeAPI.FromBinary(bits...)
	if len(bits) > a.lazy.maxBits {
		panic("koalagnark: FromBinary: too many bits")
	}
	return a.lzElem(lz{v: v, b: maxInt(len(bits), 1)})
}

// --- Hints ---

// NewHint calls a hint function with Var inputs and outputs.
func (a *API) NewHint(f solver.Hint, nbOutputs int, inputs ...Element) ([]Element, error) {
	if a.IsNative() {
		nativeInputs := make([]frontend.Variable, len(inputs))
		for i, r := range inputs {
			nativeInputs[i] = r.Native()
		}
		nativeRes, err := a.nativeAPI.NewHint(f, nbOutputs, nativeInputs...)
		if err != nil {
			return nil, err
		}
		res := make([]Element, nbOutputs)
		for i, r := range nativeRes {
			res[i] = Element{V: r}
		}
		return res, nil
	}

	emulatedInputs := make([]*emulated.Element[emulated.KoalaBear], len(inputs))
	for i, r := range inputs {
		if r.bnd > redBits {
			r = a.lzElem(a.lzReduce(a.lzOf(r)))
		}
		emulatedInputs[i] = r.Emulated()
	}
	emulatedRes, err := a.emulatedAPI.NewHint(f, nbOutputs, emulatedInputs...)
	if err != nil {
		return nil, err
	}
	res := make([]Element, nbOutputs)
	for i, r := range emulatedRes {
		res[i] = Element{EV: *r}
	}
	return res, nil
}

// --- Debug ---

// AssertOctupletEqual constrains two octuplets to be equal element-wise.
func (a *API) AssertOctupletEqual(x, y Octuplet) {
	for i := 0; i < len(x); i++ {
		a.AssertIsEqual(x[i], y[i])
	}
}

// AssertOctupletEqualIf constrains x == y element-wise, conditioned on cond.
// When cond == 0, the constraint is trivially satisfied.
func (a *API) AssertOctupletEqualIf(cond Element, x, y Octuplet) {
	for i := 0; i < len(x); i++ {
		a.AssertIsEqual(a.Mul(cond, x[i]), a.Mul(cond, y[i]))
	}
}

// AssertOctupletIsLess constrains x < y via lexicographic comparison,
// mirroring KoalaOctuplet.Cmp used in the accumulator's ReadZero.
// The first differing element determines the result.
func (a *API) AssertOctupletIsLess(x, y Octuplet) {
	a.assertOctupletIsLessInternal(nil, x, y)
}

// AssertOctupletIsLessIf constrains x < y when cond == 1.
// When cond == 0, the constraint is trivially satisfied.
func (a *API) AssertOctupletIsLessIf(cond frontend.Variable, x, y Octuplet) {

	a.assertOctupletIsLessInternal(&cond, x, y)
}

// assertOctupletIsLessInternal implements lexicographic x < y.
// If condFV is non-nil the assertion is conditional on *condFV == 1.
//
// Uses a hint to get per-element isLess booleans, verifies each with a
// range check, and tracks equality across elements. The first differing
// element determines the result.
func (a *API) assertOctupletIsLessInternal(cond *frontend.Variable, x, y Octuplet) {
	api := a.nativeAPI

	hintInputs := make([]frontend.Variable, 16)
	for i := 0; i < 8; i++ {
		hintInputs[2*i] = a.GetFrontendVariable(x[i])
		hintInputs[2*i+1] = a.GetFrontendVariable(y[i])
	}
	isLtHint, err := api.NewHint(octupletElementIsLessHint, 8, hintInputs...)
	if err != nil {
		panic(err)
	}

	isLess := frontend.Variable(0)
	allEq := frontend.Variable(1)

	for i := 0; i < 8; i++ {
		xi, yi := a.GetFrontendVariable(x[i]), a.GetFrontendVariable(y[i])
		diff := api.Sub(yi, xi)
		isEq := api.IsZero(diff)

		api.AssertIsBoolean(isLtHint[i])
		// If isLt=1: posDiff = y-x > 0; if isLt=0: posDiff = x-y >= 0.
		// Range check proves the hint is consistent with the actual values.
		posDiff := api.Select(isLtHint[i], diff, api.Neg(diff))
		api.ToBinary(posDiff, 31)

		isLess = api.Add(isLess, api.Mul(allEq, isLtHint[i]))
		allEq = api.Mul(allEq, isEq)
	}

	if cond != nil {
		api.AssertIsEqual(api.Mul(*cond, api.Sub(1, isLess)), 0)
	} else {
		api.AssertIsEqual(isLess, 1)
	}
}

func octupletElementIsLessHint(_ *big.Int, inputs []*big.Int, outputs []*big.Int) error {
	for i := 0; i < 8; i++ {
		if inputs[2*i].Cmp(inputs[2*i+1]) < 0 {
			outputs[i].SetInt64(1)
		} else {
			outputs[i].SetInt64(0)
		}
	}
	return nil
}

func (a *API) AssetOctupletEqual(x, y Octuplet) {
	for i := 0; i < 8; i++ {
		a.AssertIsEqual(x[i], y[i])
	}
}
