package zkcdriver

import (
	"reflect"
	"strings"
	"sync"
	"unsafe"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/LFDT-Lineth/zkc/pkg/util/collection/array"
	"github.com/LFDT-Lineth/zkc/pkg/util/field/koalabear"
)

// Compile-time check: unsafe cast between koalabear.Element and field.Element
// assumes identical layout ([1]uint32).
var _ [1]uint32 = koalabear.Element{}
var _ [1]uint32 = field.Element{}

// copyColumn writes the field elements of a zkc column to dst, which holds
// col.Len() elements. It gives what col.Get gives at every index, but reads
// the column's storage directly where it knows it:
//
//   - columns of field elements by copying them;
//   - 8- and 16-bit columns through a table of their values in Montgomery form;
//   - bit columns by unpacking them;
//   - constant columns and front padding by filling.
//
// zkc keeps that storage in unexported fields, which copyColumn reads by
// reflection: any other layout, or a zkc change it does not know, falls back
// to col.Get one element at a time.
func copyColumn(dst []field.Element, col array.Array[koalabear.Element]) {
	if !copyKnown(dst, reflect.ValueOf(col)) {
		copyByGet(dst, col)
	}
}

func copyByGet(dst []field.Element, col array.Array[koalabear.Element]) {
	for i := range dst {
		v := col.Get(uint(i))
		dst[i] = *(*field.Element)(unsafe.Pointer(&v))
	}
}

// copyKnown copies v, a zkc array value or pointer, into dst if it knows its
// layout, and reports whether it did.
func copyKnown(dst []field.Element, v reflect.Value) bool {
	v, ok := addressableStruct(v)
	if !ok || v.Type().PkgPath() != arrayPkg {
		return false
	}
	name := v.Type().Name()
	switch {
	case strings.HasPrefix(name, "SmallArray["):
		data, ok := fieldOf(v, "data")
		if !ok || data.Kind() != reflect.Slice || data.Len() != len(dst) {
			return false
		}
		n, p := data.Len(), data.UnsafePointer()
		if n == 0 {
			return true
		}
		switch data.Type().Elem().Kind() {
		case reflect.Uint8:
			t := smallTable8()
			for i, x := range unsafe.Slice((*uint8)(p), n) {
				dst[i] = t[x]
			}
		case reflect.Uint16:
			t := smallTable16()
			for i, x := range unsafe.Slice((*uint16)(p), n) {
				dst[i] = t[x]
			}
		case reflect.Uint32:
			for i, x := range unsafe.Slice((*uint32)(p), n) {
				dst[i] = toField(uint64(x))
			}
		case reflect.Uint64:
			for i, x := range unsafe.Slice((*uint64)(p), n) {
				dst[i] = toField(x)
			}
		default:
			return false
		}
		return true
	case strings.HasPrefix(name, "StaticArray["):
		data, ok := fieldOf(v, "data")
		if !ok || data.Kind() != reflect.Slice || data.Type().Elem() != elementType || data.Len() != len(dst) {
			return false
		}
		if len(dst) > 0 {
			copy(dst, unsafe.Slice((*field.Element)(data.UnsafePointer()), len(dst)))
		}
		return true
	case strings.HasPrefix(name, "BitArray["):
		data, ok1 := fieldOf(v, "data")
		height, ok2 := fieldOf(v, "height")
		if !ok1 || !ok2 || data.Kind() != reflect.Slice || data.Type().Elem().Kind() != reflect.Uint8 ||
			height.Kind() != reflect.Uint || height.Uint() != uint64(len(dst)) || data.Len()*8 < len(dst) {
			return false
		}
		if len(dst) == 0 {
			return true
		}
		bits := unsafe.Slice((*uint8)(data.UnsafePointer()), data.Len())
		t := bitTable()
		full := len(dst) / 8
		for j := range full {
			copy(dst[8*j:8*j+8], t[bits[j]][:])
		}
		if rest := len(dst) - 8*full; rest > 0 {
			copy(dst[8*full:], t[bits[full]][:rest])
		}
		return true
	case strings.HasPrefix(name, "ConstantArray["):
		value, ok := fieldOf(v, "value")
		if !ok || value.Type() != elementType {
			return false
		}
		c := elementAt(value)
		for i := range dst {
			dst[i] = c
		}
		return true
	case strings.HasPrefix(name, "PaddedArray["):
		data, ok1 := fieldOf(v, "data")
		start, ok2 := fieldOf(v, "start")
		padding, ok3 := fieldOf(v, "padding")
		if !ok1 || !ok2 || !ok3 || start.Kind() != reflect.Uint || padding.Type() != elementType {
			return false
		}
		s := start.Uint()
		if s > uint64(len(dst)) {
			return false
		}
		pad := elementAt(padding)
		for i := range s {
			dst[i] = pad
		}
		return copyKnown(dst[s:], data)
	}
	return false
}

// addressableStruct follows interfaces and pointers in v down to a struct, and
// returns it addressable, copying it if it is not, so that its unexported
// fields can be read through [fieldOf].
func addressableStruct(v reflect.Value) (reflect.Value, bool) {
	for v.IsValid() && (v.Kind() == reflect.Interface || v.Kind() == reflect.Pointer) {
		if v.IsNil() {
			return reflect.Value{}, false
		}
		v = v.Elem()
	}
	if !v.IsValid() || v.Kind() != reflect.Struct {
		return reflect.Value{}, false
	}
	if !v.CanAddr() {
		c := reflect.New(v.Type()).Elem()
		c.Set(v)
		v = c
	}
	return v, true
}

// fieldOf returns the named field of the addressable struct v, unexported
// included, as a value that may be read like an exported one.
func fieldOf(v reflect.Value, name string) (reflect.Value, bool) {
	f := v.FieldByName(name)
	if !f.IsValid() {
		return reflect.Value{}, false
	}
	return reflect.NewAt(f.Type(), unsafe.Pointer(f.UnsafeAddr())).Elem(), true
}

// elementAt reads a koalabear.Element from v.
func elementAt(v reflect.Value) field.Element {
	return *(*field.Element)(v.Addr().UnsafePointer())
}

var (
	arrayPkg    = reflect.TypeFor[array.ConstantArray[koalabear.Element]]().PkgPath()
	elementType = reflect.TypeFor[koalabear.Element]()
)

// toField converts x as zkc's SetUint64 does, to Montgomery form.
func toField(x uint64) field.Element {
	var e koalabear.Element
	e = e.SetUint64(x)
	return *(*field.Element)(unsafe.Pointer(&e))
}

var (
	smallTable8  = sync.OnceValue(func() *[1 << 8]field.Element { return smallTable[[1 << 8]field.Element]() })
	smallTable16 = sync.OnceValue(func() *[1 << 16]field.Element { return smallTable[[1 << 16]field.Element]() })
)

// bitTable gives, for each byte of a bit column, its eight bits as field
// elements, least significant bit first.
var bitTable = sync.OnceValue(func() *[1 << 8][8]field.Element {
	var t [1 << 8][8]field.Element
	one := toField(1)
	for b := range len(t) {
		for i := range 8 {
			if b&(1<<i) != 0 {
				t[b][i] = one
			}
		}
	}
	return &t
})

func smallTable[T [1 << 8]field.Element | [1 << 16]field.Element]() *T {
	var t T
	for i := range len(t) {
		t[i] = toField(uint64(i))
	}
	return &t
}
