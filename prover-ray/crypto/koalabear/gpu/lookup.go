//go:build gpu

package gpu

/*
#include "kb.h"
#include "kbm.h"
*/
import "C"

import (
	"math/bits"
	"unsafe"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
)

// LookupCol is a base column on the device read by a lookup fragment: row i
// is Buf[(i + Shift) mod N].
type LookupCol struct {
	Buf      Buf
	N, Shift int
}

// Heads of a [LookupFrag]: what a row hash adds to its columns.
const (
	LookupHeadNone     = 0
	LookupHeadOne      = 1
	LookupHeadSelector = 2
)

// LookupFrag is a fragment of a lookup group, see [Multiplicities]: N rows,
// row i hashing to Const + head_i + Σ_k Coefs[k]·Cols[k][i], with head_i
// zero, one or HeadSel[i] as Head says.
type LookupFrag struct {
	Task    int
	N       int
	Cols    []LookupCol
	Coefs   []field.Ext
	Const   field.Ext
	Head    int
	HeadSel LookupCol
	// Filter, on a looked-up fragment, selects the rows counted: those where
	// it is one; any value other than zero and one is an error.
	Filter *LookupCol
	// Offset, on a table fragment, is the union index of its row 0.
	Offset int
}

// Multiplicities counts, for every union index u < total, the rows of the
// looked-up fragments whose hash equals, within their task, the hash of the
// table row u, a hash found in several table rows of a task counting for the
// largest of their indices. It returns the counts as field elements, one word
// per union index; ok is false when a filter is neither zero nor one, or a
// counted row matches no table row of its task.
func Multiplicities(table, lookedUp []LookupFrag, total int) (counts Buf, ok bool) {
	if err := Init(); err != nil {
		panic(err)
	}
	var one, r2 field.Element
	one.SetOne()
	r2.SetUint64(uint64(1<<32) % field.Modulus().Uint64())

	slots := 1 << bits.Len(uint(max(2*total, 1)-1))
	tab := Alloc(C.KB_LK_SLOT_WORDS * slots)
	defer tab.Free()
	tab.Zero()
	mask := C.uint32_t(slots - 1)

	counts = Alloc(max(total, 1))
	counts.Zero()
	errs := Alloc(2)
	defer errs.Free()
	errs.Zero()

	// The columns and coefficients of every fragment go up in one upload.
	colWordsOf := func(f *LookupFrag) int { return int(unsafe.Sizeof(C.KbLkCol{})) / 4 * len(f.Cols) }
	col := func(c LookupCol) C.KbLkCol {
		return C.KbLkCol{ptr: c.Buf.u32(), n: C.uint32_t(c.N), shift: C.uint32_t(c.Shift)}
	}
	frags := make([]*LookupFrag, 0, len(table)+len(lookedUp))
	for i := range table {
		frags = append(frags, &table[i])
	}
	for i := range lookedUp {
		frags = append(frags, &lookedUp[i])
	}
	var blob []uint32
	at := make([]int, len(frags))
	for i, f := range frags {
		for len(blob)%2 != 0 { // 8-byte alignment of the column pointers
			blob = append(blob, 0)
		}
		at[i] = len(blob)
		cols := make([]C.KbLkCol, len(f.Cols))
		for k, c := range f.Cols {
			cols[k] = col(c)
		}
		if len(cols) > 0 {
			blob = append(blob, unsafe.Slice((*uint32)(unsafe.Pointer(&cols[0])), colWordsOf(f))...)
		}
		if len(f.Coefs) > 0 {
			blob = append(blob, unsafe.Slice((*uint32)(unsafe.Pointer(&f.Coefs[0])), 6*len(f.Coefs))...)
		}
	}
	descs := Alloc(max(len(blob), 1))
	defer descs.Free()
	descs.Upload(blob)
	frag := func(i int) C.KbLkFrag {
		f := frags[i]
		d := descs.At(at[i])
		out := C.KbLkFrag{
			cols: (*C.KbLkCol)(d.ptr), coefs: d.At(colWordsOf(f)).u32(),
			ncols: C.uint32_t(len(f.Cols)), n: C.uint32_t(f.N), head: C.uint32_t(f.Head),
			task: C.uint32_t(f.Task), offset: C.uint32_t(f.Offset),
		}
		if f.Head == LookupHeadSelector {
			out.headSel = col(f.HeadSel)
		}
		if f.Filter != nil {
			out.hasFilter, out.filter = 1, col(*f.Filter)
		}
		copy(unsafe.Slice((*uint32)(unsafe.Pointer(&out.konst[0])), 6), unsafe.Slice((*uint32)(unsafe.Pointer(&f.Const)), 6))
		return out
	}
	for i := range table {
		must(C.kb_lk_insert(tab.u32(), mask, frag(i), C.uint32_t(one[0]), streamCompute))
	}
	for i := range lookedUp {
		must(C.kb_lk_probe(tab.u32(), mask, frag(len(table)+i), C.uint32_t(one[0]), counts.u32(), errs.u32(), streamCompute))
	}
	must(C.kb_lk_to_field(counts.u32(), C.uint64_t(total), C.uint32_t(r2[0]), streamCompute))
	e := make([]uint32, 2)
	errs.Download(e)
	if e[0] != 0 || e[1] != 0 {
		counts.Free()
		return Buf{}, false
	}
	return counts, true
}
