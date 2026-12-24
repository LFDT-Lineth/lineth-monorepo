package zkcdriver

import (
	"fmt"
	"math/rand/v2"
	"reflect"
	"testing"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/LFDT-Lineth/zkc/pkg/util/collection/array"
	"github.com/LFDT-Lineth/zkc/pkg/util/field/koalabear"
)

type zkcArray = array.Array[koalabear.Element]

// columnOf builds a zkc column of n elements, as zkc's array.Alloc stores one
// of the given bit width: values of up to bitwidth bits, drawn from rng.
func columnOf(rng *rand.Rand, bitwidth, n uint) zkcArray {
	col := array.Alloc[koalabear.Element](bitwidth)
	for range n {
		var x uint64
		if bitwidth > 0 {
			x = rng.Uint64() >> (64 - min(bitwidth, 64))
		}
		col = col.Append(koalabear.Element{}.SetUint64(x))
	}
	return col.Build()
}

// staticColumn builds a column of n random field elements, stored as they are.
func staticColumn(rng *rand.Rand, n int) zkcArray {
	elems := make([]koalabear.Element, n)
	for i := range elems {
		elems[i] = koalabear.New(rng.Uint32N(0x7f000001))
	}
	return array.NewStaticArray(128, elems...)
}

// TestCopyColumn checks that copyColumn gives what Get gives on every storage
// layout zkc uses, padded or not, and that it reads each layout's storage
// directly rather than falling back to Get: a zkc release that changes a
// layout fails here, instead of slowing the copy down without a word.
func TestCopyColumn(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	cases := map[string]zkcArray{}
	for _, n := range []uint{0, 1, 7, 8, 9, 1000} {
		for _, bw := range []uint{0, 1, 5, 8, 12, 16, 31, 32, 64} {
			cases[fmt.Sprintf("u%d/%d", bw, n)] = columnOf(rng, bw, n)
		}
		cases[fmt.Sprintf("static/%d", n)] = staticColumn(rng, int(n))
	}
	cases["constant"] = array.NewConstantArray(100, 31, koalabear.New(123456))
	cases["bits-all-ones"] = array.NewBitArray[koalabear.Element](13, true)
	for name, col := range cases {
		if col.Len() == 0 {
			continue
		}
		// zkc pads by wrapping a column, and pads a padded column again.
		pad := koalabear.New(rng.Uint32N(0x7f000001))
		cases[name+"/padded"] = col.Pad(5, pad)
		cases[name+"/padded-twice"] = col.Pad(5, pad).Pad(3, koalabear.New(7))
	}

	for name, col := range cases {
		t.Run(name, func(t *testing.T) {
			want := make([]field.Element, col.Len())
			copyByGet(want, col)
			got := make([]field.Element, col.Len())
			if !copyKnown(got, reflect.ValueOf(col)) {
				t.Fatalf("%T: storage not read directly, copyColumn falls back to Get", col)
			}
			for i := range want {
				if got[i] != want[i] {
					t.Fatalf("%T: element %d is %v, Get gives %v", col, i, got[i], want[i])
				}
			}
			clear(got)
			copyColumn(got, col)
			for i := range want {
				if got[i] != want[i] {
					t.Fatalf("%T: copyColumn: element %d is %v, Get gives %v", col, i, got[i], want[i])
				}
			}
		})
	}
}

// otherArray is a column whose layout copyColumn does not know.
type otherArray struct{ zkcArray }

// TestCopyColumnFallback checks that a layout copyColumn does not know is
// copied through Get.
func TestCopyColumnFallback(t *testing.T) {
	col := otherArray{columnOf(rand.New(rand.NewPCG(3, 4)), 16, 100)}
	if copyKnown(make([]field.Element, col.Len()), reflect.ValueOf(col)) {
		t.Fatal("copyKnown took a layout it does not know")
	}
	want := make([]field.Element, col.Len())
	copyByGet(want, col)
	got := make([]field.Element, col.Len())
	copyColumn(got, col)
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("element %d is %v, Get gives %v", i, got[i], want[i])
		}
	}
}

// BenchmarkCopyColumn compares copyColumn with the copy through Get, on 2^20
// rows of each layout.
func BenchmarkCopyColumn(b *testing.B) {
	const n = 1 << 20
	rng := rand.New(rand.NewPCG(5, 6))
	cols := []struct {
		name string
		col  zkcArray
	}{
		{"bits", columnOf(rng, 1, n)},
		{"u8", columnOf(rng, 8, n)},
		{"u16", columnOf(rng, 16, n)},
		{"u32", columnOf(rng, 32, n)},
		{"static", staticColumn(rng, n)},
		{"u16-padded", columnOf(rng, 16, n).Pad(1<<10, koalabear.New(1))},
	}
	dst := make([]field.Element, n+1<<10)
	for _, c := range cols {
		d := dst[:c.col.Len()]
		b.Run(c.name+"/get", func(b *testing.B) {
			for b.Loop() {
				copyByGet(d, c.col)
			}
		})
		b.Run(c.name+"/fast", func(b *testing.B) {
			for b.Loop() {
				copyColumn(d, c.col)
			}
		})
	}
}
