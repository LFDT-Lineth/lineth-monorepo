package koalagnark

// Lazy native KoalaBear arithmetic for the emulated (non-KoalaBear native
// field) case.
//
// When the circuit field is larger than KoalaBear (e.g. BLS12-377), a
// KoalaBear element always fits in a single native variable. Instead of going
// through emulated.Field (whose every reduction range-checks a quotient sized
// from the accumulated overflow), an Element holds a single native variable
// (stored in EV.Limbs[0]) together with a compile-time upper bound on its
// integer value: 0 <= v < 2^bnd. Add/Sub/Mul/MulConst are native operations
// that only update the bound. A value is reduced (hint q, r; q*p + r == v
// natively; r < 2^31 and q < 2^(bnd-30) range-checked) when the next
// operation could overflow the native field, when a multiplicative public op
// returns (Mul, MulExt, ...), or explicitly via ModReduce. Equality is checked
// modulo p without reducing the operands (d = x - y + k*p, d == q*p).
// Canonical form (r < p) is only enforced where bits are exported.
//
// Soundness invariant: every lazy value's true integer is < 2^bnd and
// bnd <= maxBits < log2(native modulus) - 2, so no native relation used here
// can wrap around the native modulus.

import (
	"math/big"

	"github.com/consensys/gnark/constraint/solver"
	"github.com/consensys/gnark/frontend"
	"github.com/consensys/gnark/std/math/emulated"
	"github.com/consensys/gnark/std/rangecheck"
)

// kbBits is the bit-size of KoalaBear canonical values.
const kbBits = 31

// redBits is the bound of a reduced (non-canonical) lazy value. 32 rather than
// 31 because the commit-based range checker uses 16-bit limbs and checking 32
// bits is cheaper than checking 31 (9 vs 12 constraints).
const redBits = 32

func init() {
	solver.RegisterHint(lazyDivModHint, lazyExactQuoHint, lazyInverseHint, lazyDivHint)
}

// lz is a lazily reduced KoalaBear value: a native variable with 0 <= v < 2^b.
type lz struct {
	v frontend.Variable
	b int
}

type lazyState struct {
	rc      frontend.Rangechecker
	maxBits int
	// checked records native variables already range-checked to 31 bits.
	checked map[[16]byte]struct{}
	pads    map[int]*big.Int
	// reduced memoizes reductions of native variables.
	reduced map[[16]byte]lz
	// maxQBits caps the width of range-checked quotients so that
	// q*p + r < 2^(maxQBits+31) + 2^32 < native modulus.
	maxQBits int
}

func newLazyState(api frontend.API) *lazyState {
	return &lazyState{
		rc:       rangecheck.New(api),
		maxBits:  api.Compiler().Field().BitLen() - 4,
		maxQBits: api.Compiler().Field().BitLen() - 34,
		checked:  make(map[[16]byte]struct{}),
		pads:     make(map[int]*big.Int),
		reduced:  make(map[[16]byte]lz),
	}
}

func bitLenMin1(c *big.Int) int {
	if c.BitLen() == 0 {
		return 1
	}
	return c.BitLen()
}

// lzOf converts an Element into a lazy value. Elements of unknown bound
// (witnesses, wrapped foreign variables, hint outputs) are range-checked to
// 31 bits once per native variable.
func (a *API) lzOf(x Element) lz {
	var v frontend.Variable
	switch {
	case len(x.EV.Limbs) == 1:
		v = x.EV.Limbs[0]
	case len(x.EV.Limbs) == 0 && x.V != nil:
		v = x.V
	default:
		panic("koalagnark: unexpected emulated element shape")
	}
	if c, ok := a.nativeAPI.Compiler().ConstantValue(v); ok {
		c = new(big.Int).Mod(c, koalabearModulus)
		return lz{v: c, b: bitLenMin1(c)}
	}
	if x.bnd > 0 {
		return lz{v: v, b: x.bnd}
	}
	a.checkRed(v)
	return lz{v: v, b: redBits}
}

// qWidth returns a range-check width >= n for a quotient, rounded up to the
// range checker limb size when this stays below maxQBits.
func (a *API) qWidth(n int) int {
	if n < 1 {
		n = 1
	}
	w := (n + 15) / 16 * 16
	if w > a.lazy.maxQBits {
		w = a.lazy.maxQBits
	}
	if w < n {
		panic("koalagnark: quotient too wide")
	}
	return w
}

func (a *API) checkRed(v frontend.Variable) {
	if h, ok := v.(interface{ HashCode() [16]byte }); ok && frontend.IsCanonical(v) {
		k := h.HashCode()
		if _, done := a.lazy.checked[k]; done {
			return
		}
		a.lazy.checked[k] = struct{}{}
	}
	a.lazy.rc.Check(v, redBits)
}

func (a *API) lzElem(x lz) Element {
	return Element{EV: emulated.Element[emulated.KoalaBear]{Limbs: []frontend.Variable{x.v}}, bnd: x.b, lzapi: a}
}

func (a *API) lzConst(c *big.Int) lz {
	c = new(big.Int).Mod(c, koalabearModulus)
	return lz{v: c, b: bitLenMin1(c)}
}

// lzReduce returns r < 2^32 with r == x mod p.
func (a *API) lzReduce(x lz) lz {
	if x.b <= redBits {
		return x
	}
	if c, ok := a.nativeAPI.Compiler().ConstantValue(x.v); ok {
		return a.lzConst(c)
	}
	var key [16]byte
	h, hashable := x.v.(interface{ HashCode() [16]byte })
	hashable = hashable && frontend.IsCanonical(x.v)
	if hashable {
		key = h.HashCode()
		if r, ok := a.lazy.reduced[key]; ok {
			return r
		}
	}
	api := a.nativeAPI
	res, err := api.Compiler().NewHint(lazyDivModHint, 2, x.v)
	if err != nil {
		panic(err)
	}
	q, r := res[0], res[1]
	a.lazy.rc.Check(r, redBits)
	a.lazy.rc.Check(q, a.qWidth(x.b-30))
	api.AssertIsEqual(x.v, api.MulAcc(r, q, koalabearModulus))
	if hashable {
		a.lazy.reduced[key] = lz{v: r, b: redBits}
	}
	return lz{v: r, b: redBits}
}

// lzStrict returns the canonical representative (< p) of x.
func (a *API) lzStrict(x lz) lz {
	r := a.lzReduce(x)
	if c, ok := a.nativeAPI.Compiler().ConstantValue(r.v); ok {
		return a.lzConst(c)
	}
	pm1 := new(big.Int).Sub(koalabearModulus, big.NewInt(1))
	a.lazy.rc.Check(a.nativeAPI.Sub(pm1, r.v), redBits)
	return lz{v: r.v, b: kbBits}
}

func maxInt(x, y int) int {
	if x > y {
		return x
	}
	return y
}

func (a *API) lzAdd(x, y lz) lz {
	for maxInt(x.b, y.b)+1 > a.lazy.maxBits {
		if x.b >= y.b {
			x = a.lzReduce(x)
		} else {
			y = a.lzReduce(y)
		}
	}
	return lz{v: a.nativeAPI.Add(x.v, y.v), b: maxInt(x.b, y.b) + 1}
}

// pad returns the smallest multiple of p which is >= 2^b.
func (a *API) pad(b int) *big.Int {
	if p, ok := a.lazy.pads[b]; ok {
		return p
	}
	t := new(big.Int).Lsh(big.NewInt(1), uint(b))
	t.Add(t, new(big.Int).Sub(koalabearModulus, big.NewInt(1)))
	t.Div(t, koalabearModulus)
	t.Mul(t, koalabearModulus)
	a.lazy.pads[b] = t
	return t
}

func (a *API) lzSub(x, y lz) lz {
	for {
		pb := y.b + 1
		rb := maxInt(x.b, pb) + 1
		if rb <= a.lazy.maxBits {
			return lz{v: a.nativeAPI.Sub(a.nativeAPI.Add(x.v, a.pad(y.b)), y.v), b: rb}
		}
		if x.b >= y.b {
			x = a.lzReduce(x)
		} else {
			y = a.lzReduce(y)
		}
	}
}

func (a *API) lzNeg(x lz) lz {
	return lz{v: a.nativeAPI.Sub(a.pad(x.b), x.v), b: x.b + 1}
}

func (a *API) lzMul(x, y lz) lz {
	for x.b+y.b > a.lazy.maxBits {
		if x.b >= y.b {
			x = a.lzReduce(x)
		} else {
			y = a.lzReduce(y)
		}
	}
	return lz{v: a.nativeAPI.Mul(x.v, y.v), b: x.b + y.b}
}

func (a *API) lzMulConst(x lz, c *big.Int) lz {
	c = new(big.Int).Mod(c, koalabearModulus)
	cb := bitLenMin1(c)
	if x.b+cb > a.lazy.maxBits {
		x = a.lzReduce(x)
	}
	return lz{v: a.nativeAPI.Mul(x.v, c), b: x.b + cb}
}

// lzAssertEq constrains x == y mod p.
func (a *API) lzAssertEq(x, y lz) {
	d := a.lzSub(x, y)
	if c, ok := a.nativeAPI.Compiler().ConstantValue(d.v); ok {
		if new(big.Int).Mod(c, koalabearModulus).Sign() != 0 {
			panic("koalagnark: constant assertion failed")
		}
		return
	}
	api := a.nativeAPI
	q, err := api.Compiler().NewHint(lazyExactQuoHint, 1, d.v)
	if err != nil {
		panic(err)
	}
	a.lazy.rc.Check(q[0], a.qWidth(d.b-30))
	api.AssertIsEqual(d.v, api.Mul(q[0], koalabearModulus))
}

func (a *API) lzSelect(sel frontend.Variable, x, y lz) lz {
	return lz{v: a.nativeAPI.Select(sel, x.v, y.v), b: maxInt(x.b, y.b)}
}

// lzHintOut wraps a hint output as a range-checked lazy value.
func (a *API) lzHintOut(v frontend.Variable) lz {
	a.checkRed(v)
	return lz{v: v, b: redBits}
}

// --- Ext helpers (basis order B0.A0, B0.A1, B1.A0, B1.A1 = w^0, w^2, w^1, w^3, w^4 = 3) ---

type lzExt [4]lz

func (a *API) lzExtOf(x Ext) lzExt {
	return lzExt{a.lzOf(x.B0.A0), a.lzOf(x.B0.A1), a.lzOf(x.B1.A0), a.lzOf(x.B1.A1)}
}

func (a *API) lzExtElem(x lzExt) Ext {
	return Ext{
		B0: E2{A0: a.lzElem(x[0]), A1: a.lzElem(x[1])},
		B1: E2{A0: a.lzElem(x[2]), A1: a.lzElem(x[3])},
	}
}

type extTerm struct{ i, j, c int }

var extMulTable, extSquareTable = func() ([4][]extTerm, [4][]extTerm) {
	pw := []int{0, 2, 1, 3}
	idx := map[int]int{0: 0, 2: 1, 1: 2, 3: 3}
	var t, s [4][]extTerm
	for i := 0; i < 4; i++ {
		for j := 0; j < 4; j++ {
			p, c := pw[i]+pw[j], 1
			if p >= 4 {
				p, c = p-4, 3
			}
			k := idx[p]
			t[k] = append(t[k], extTerm{i, j, c})
			if i == j {
				s[k] = append(s[k], extTerm{i, j, c})
			} else if i < j {
				s[k] = append(s[k], extTerm{i, j, 2 * c})
			}
		}
	}
	return t, s
}()

// lzExtMulTable computes the unreduced product coordinates using
// one Mul + MulAcc chain per coordinate.
func (a *API) lzExtMulTable(x, y lzExt, tab *[4][]extTerm) lzExt {
	// make sure every coordinate product fits
	for {
		mx, my := 0, 0
		for k := 0; k < 4; k++ {
			mx, my = maxInt(mx, x[k].b), maxInt(my, y[k].b)
		}
		if mx+my+5 <= a.lazy.maxBits {
			break
		}
		for k := 0; k < 4; k++ {
			if mx >= my || tab == &extSquareTable {
				x[k] = a.lzReduce(x[k])
			}
			if mx < my || tab == &extSquareTable {
				y[k] = a.lzReduce(y[k])
			}
		}
	}
	api := a.nativeAPI
	var res lzExt
	for k := 0; k < 4; k++ {
		var acc frontend.Variable
		mb := 0
		for _, t := range tab[k] {
			xi := x[t.i].v
			if t.c != 1 {
				xi = api.Mul(xi, t.c)
			}
			if acc == nil {
				acc = api.Mul(xi, y[t.j].v)
			} else {
				acc = api.MulAcc(acc, xi, y[t.j].v)
			}
			mb = maxInt(mb, x[t.i].b+y[t.j].b)
		}
		// coefficients <= 6, at most 4 terms: sum < 24 * 2^mb < 2^(mb+5)
		res[k] = lz{v: acc, b: mb + 5}
	}
	return res
}

func (a *API) lzExtReduce(x lzExt) lzExt {
	for k := range x {
		x[k] = a.lzReduce(x[k])
	}
	return x
}

func (a *API) lzExtAssertEq(x, y lzExt) {
	for k := range x {
		a.lzAssertEq(x[k], y[k])
	}
}

// --- hints ---

func lazyDivModHint(_ *big.Int, in, out []*big.Int) error {
	out[0].QuoRem(in[0], koalabearModulus, out[1])
	return nil
}

func lazyExactQuoHint(_ *big.Int, in, out []*big.Int) error {
	out[0].Quo(in[0], koalabearModulus)
	return nil
}

func lazyInverseHint(_ *big.Int, in, out []*big.Int) error {
	x := new(big.Int).Mod(in[0], koalabearModulus)
	if x.Sign() == 0 {
		out[0].SetUint64(0)
		return nil
	}
	out[0].ModInverse(x, koalabearModulus)
	return nil
}

func lazyDivHint(_ *big.Int, in, out []*big.Int) error {
	y := new(big.Int).Mod(in[1], koalabearModulus)
	if y.Sign() == 0 {
		out[0].SetUint64(0)
		return nil
	}
	y.ModInverse(y, koalabearModulus)
	out[0].Mul(in[0], y)
	out[0].Mod(out[0], koalabearModulus)
	return nil
}
