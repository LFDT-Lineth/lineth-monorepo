package recursion

import (
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/crypto/koalabear/poseidon2"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	gp2 "github.com/consensys/gnark-crypto/field/koalabear/poseidon2"
)

// Poseidon2 parameters of ray's compression function (vortex.CompressPoseidon2,
// behind poseidon2.MDHasher, Fiat–Shamir and the Merkle trees): width 16,
// 6 full rounds, 21 partial rounds, S-box x³. A compression of the state s and
// the block b (8 elements each) is P(s ‖ b)[8..15] + b: the second half of
// the permutation's output, fed forward with the block.
const (
	P2Width          = 16
	P2FullRounds     = 6
	P2PartialRounds  = 21
	p2HalfFullRounds = P2FullRounds / 2
	p2Half           = P2Width / 2 // the state, the block and the digest: an octuplet each
)

// p2Params are the round keys of the permutation (gnark-crypto's default
// seed, as vortex's compression permutation).
var p2Params = gp2.NewParameters(P2Width, P2FullRounds, P2PartialRounds)

// p2Perm is the permutation itself, to compute traces.
var p2Perm = gp2.NewPermutation(P2Width, P2FullRounds, P2PartialRounds)

// compressCell returns the compression of state and block, as
// poseidon2.Compress computes it.
func compressCell(state, block Cell) Cell { return Cell(poseidon2.Compress(state, block)) }

// compression is a compression the execution computed: its state, block and
// digest.
type compression struct {
	state, block, out Cell
}

// compress returns the compression of state and block, and records it in
// r.comps. Execution only: it appends to the run.
func (r *Run) compress(state, block Cell) Cell {
	out := compressCell(state, block)
	r.comps = append(r.comps, compression{state, block, out})
	return out
}

// digest returns the compression of state and block, which is the
// execution's k-th (r.comps[k]) in an honest run: its digest if it is, else
// computed (a run changed after its execution, as the tests' cheats, traces
// as its values say). Safe to call concurrently: it records nothing.
func (r *Run) digest(k int, state, block Cell) Cell {
	if k < len(r.comps) {
		if c := &r.comps[k]; c.state == state && c.block == block {
			return c.out
		}
	}
	return compressCell(state, block)
}

// firstComp returns the slice firsts, of n instances, with every entry -1
// (not executed): the instances' first compressions, set as they execute.
func firstComp(firsts []int, n int) []int {
	if firsts != nil {
		return firsts
	}
	firsts = make([]int, n)
	for i := range firsts {
		firsts[i] = -1
	}
	return firsts
}

// firstOf returns the first compression of instance i in firsts, -1 if it
// did not execute.
func firstOf(firsts []int, i int) int {
	if firsts == nil {
		return -1
	}
	return firsts[i]
}

// compIndex returns the index in r.comps of the k-th compression of an
// instance whose first is first, or len(r.comps) (none) if it did not
// execute.
func (r *Run) compIndex(first, k int) int {
	if first < 0 {
		return len(r.comps)
	}
	return first + k
}

// p2Diag16 is the diagonal of the width-16 internal matrix, M = 1·1ᵀ + diag,
// as used by gnark-crypto's matMulInternalInPlace (which does not export it;
// the AIR needs it as constraint coefficients). TestPoseidon2AIR proves the
// AIR against gnark-crypto's permutation, so a drift would fail it.
//
//	[-2, 1, 2, 1/2, 3, 4, -1/2, -3, -4, 1/2^8, 1/8, 1/2^24, -1/2^8, -1/8, -1/16, -1/2^24]
func p2Diag16() [P2Width]field.Element {
	var d [P2Width]field.Element
	pow2Inv := func(n int, neg bool) field.Element {
		var r field.Element
		r.SetUint64(1 << n)
		r.Inverse(&r)
		if neg {
			r.Neg(&r)
		}
		return r
	}
	for i, v := range []int64{-2, 1, 2} {
		d[i].SetInt64(v)
	}
	d[3] = pow2Inv(1, false)
	d[4].SetInt64(3)
	d[5].SetInt64(4)
	d[6] = pow2Inv(1, true)
	d[7].SetInt64(-3)
	d[8].SetInt64(-4)
	d[9] = pow2Inv(8, false)
	d[10] = pow2Inv(3, false)
	d[11] = pow2Inv(24, false)
	d[12] = pow2Inv(8, true)
	d[13] = pow2Inv(3, true)
	d[14] = pow2Inv(4, true)
	d[15] = pow2Inv(24, true)
	return d
}

// p2Diag is the internal matrix's diagonal, computed once: the AIR's
// coefficients (matInternal applies it without multiplications).
var p2Diag = p2Diag16()

// matExternal applies circ(2·M4, M4, …, M4) in place (gnark-crypto's
// matMulExternalInPlace), M4 = [[2 3 1 1] [1 2 3 1] [1 1 2 3] [3 1 1 2]].
func matExternal(s []field.Element) {
	for c := 0; c < len(s)/4; c++ {
		x := s[4*c : 4*c+4]
		var t01, t23, t0123, t01123, t01233 field.Element
		t01.Add(&x[0], &x[1])
		t23.Add(&x[2], &x[3])
		t0123.Add(&t01, &t23)
		t01123.Add(&t0123, &x[1])
		t01233.Add(&t0123, &x[3])
		x[3].Double(&x[0]).Add(&x[3], &t01233)
		x[1].Double(&x[2]).Add(&x[1], &t01123)
		x[0].Add(&t01, &t01123)
		x[2].Add(&t23, &t01233)
	}
	var sums [4]field.Element
	for c := 0; c < len(s)/4; c++ {
		for j := range sums {
			sums[j].Add(&sums[j], &s[4*c+j])
		}
	}
	for i := range s {
		s[i].Add(&s[i], &sums[i%4])
	}
}

// matInternal applies 1·1ᵀ + diag in place, as gnark-crypto's
// matMulInternalInPlace: the diagonal's entries, ±2^k and ±3 (p2Diag lists
// them), by doublings, halvings and additions rather than multiplications,
// and the sum reduced once (16 canonical Montgomery values fit a uint64).
func matInternal(s []field.Element) {
	var acc uint64
	for i := range s {
		acc += uint64(s[i][0])
	}
	sum := field.Element{uint32(acc % koalaQ)}
	var t field.Element
	s[0].Sub(&sum, t.Double(&s[0]))
	s[1].Add(&sum, &s[1])
	s[2].Add(&sum, t.Double(&s[2]))
	t.Set(&s[3]).Halve()
	s[3].Add(&sum, &t)
	s[4].Add(&sum, t.Double(&s[4]).Add(&t, &s[4]))
	s[5].Add(&sum, t.Double(&s[5]).Double(&t))
	t.Set(&s[6]).Halve()
	s[6].Sub(&sum, &t)
	s[7].Sub(&sum, t.Double(&s[7]).Add(&t, &s[7]))
	s[8].Sub(&sum, t.Double(&s[8]).Double(&t))
	s[9].Add(&sum, t.Mul2ExpNegN(&s[9], 8))
	s[10].Add(&sum, t.Mul2ExpNegN(&s[10], 3))
	s[11].Add(&sum, t.Mul2ExpNegN(&s[11], 24))
	s[12].Sub(&sum, t.Mul2ExpNegN(&s[12], 8))
	s[13].Sub(&sum, t.Mul2ExpNegN(&s[13], 3))
	s[14].Sub(&sum, t.Mul2ExpNegN(&s[14], 4))
	s[15].Sub(&sum, t.Mul2ExpNegN(&s[15], 24))
}

// koalaQ is the KoalaBear modulus, 2^31 − 2^24 + 1.
const koalaQ = 1<<31 - 1<<24 + 1

// p2ME and p2MI are the external and internal matrices, dense: the linear
// layers applied to unit vectors.
var p2ME, p2MI = func() (me, mi [P2Width][P2Width]field.Element) {
	for j := range P2Width {
		var e, i [P2Width]field.Element
		e[j].SetOne()
		i[j].SetOne()
		matExternal(e[:])
		matInternal(i[:])
		for r := range P2Width {
			me[r][j], mi[r][j] = e[r], i[r]
		}
	}
	return me, mi
}()

func isFullRound(r int) bool {
	return r < p2HalfFullRounds || r >= p2HalfFullRounds+P2PartialRounds
}
