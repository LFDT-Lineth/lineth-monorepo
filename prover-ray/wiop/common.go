package wiop

import (
	"fmt"
	"sync"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
)

// Annotations is a string-keyed map of arbitrary values. Both compiler passes
// and user code may attach metadata to any annotatable object by setting
// entries in its Annotations map. The label string conventionally uses
// lower-case, dot-separated namespacing (e.g. "compiler.committed").
type Annotations map[string]any

// PaddingDirection specifies how a column's assignment vector is padded to
// match the declared module size when the provided data is shorter than
// expected.
type PaddingDirection int

const (
	// PaddingDirectionNone indicates the column cannot be padded; its
	// assignment must already have exactly the module size, which must be
	// non-zero at assignment time.
	PaddingDirectionNone PaddingDirection = iota
	// PaddingDirectionLeft pads the assignment by prepending a constant value
	// on the left until the module size is reached.
	PaddingDirectionLeft
	// PaddingDirectionRight pads the assignment by appending a constant value
	// on the right until the module size is reached.
	PaddingDirectionRight
)

// String implements [fmt.Stringer].
func (pd PaddingDirection) String() string {
	switch pd {
	case PaddingDirectionNone:
		return "None"
	case PaddingDirectionLeft:
		return "Left"
	case PaddingDirectionRight:
		return "Right"
	default:
		return fmt.Sprintf("PaddingDirection(%d)", int(pd))
	}
}

// ConcreteVector is the evaluated assignment of a [VectorPromise]. Plain holds
// the field elements in their natural order; Padding is the constant value
// prepended or appended when the assignment is shorter than the module size
// (see [PaddingDirection]).
//
// promise back-references the symbolic [VectorPromise] this vector fulfils so
// that consumers can recover size and padding semantics without carrying them
// separately.
type ConcreteVector struct {
	// Plain holds the field elements of the evaluated vector.
	Plain field.Vec
	// Padding is the constant fill value used when the assignment is padded.
	Padding field.Element
	// promise is the symbolic vector-promise this concrete value fulfils.
	// Set once at construction, never mutated.
	promise VectorPromise
	// lazy is set on a device-backed vector, see [NewDeviceBackedVector].
	lazy *lazyFill
}

// NewDeviceBackedVector returns the vector plain whose values are held
// elsewhere, typically by a GPU prover path: plain has its final length but
// holds nothing until fill writes it. [Runtime.GetColumnAssignment] runs fill
// before handing the vector out, so a reader always sees the values;
// [Runtime.PeekColumnAssignment] does not, for the readers that only need the
// vector's length and identity, or read the values from the other copy.
// release frees the other copy: it runs once plain is filled, or when the
// runtime holding the vector is released (see [Runtime.ReleaseDeviceCopies]),
// after which the vector can no longer be filled.
func NewDeviceBackedVector(plain field.Vec, fill, release func()) *ConcreteVector {
	return &ConcreteVector{Plain: plain, lazy: &lazyFill{fill: fill, release: release}}
}

// lazyFill is the pending fill of a device-backed vector.
type lazyFill struct {
	mu       sync.Mutex
	filled   bool
	released bool
	fill     func()
	release  func()
	// at, when set, reads one value of the vector not filled yet.
	at func(i int) field.Ext
}

// SetElementReader gives a device-backed vector (see [NewDeviceBackedVector])
// a reader of its value at index i, used by [ConcreteVector.ElementAtN] while
// the vector is not filled, so that reading a few values downloads only
// those. It must be set before the vector is shared.
func (cv *ConcreteVector) SetElementReader(at func(i int) field.Ext) {
	if cv.lazy == nil {
		panic("wiop: SetElementReader on a vector that is not device-backed")
	}
	cv.lazy.at = at
}

// elementAt reads the value at i with the element reader of a vector not
// filled yet; ok is false otherwise, for the caller to read Plain.
func (l *lazyFill) elementAt(i int) (field.Ext, bool) {
	if l == nil || l.at == nil {
		return field.Ext{}, false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.filled {
		return field.Ext{}, false
	}
	if l.released {
		panic("wiop: a device-backed column is read after its runtime released its device copy")
	}
	return l.at(i), true
}

// Materialize fills a device-backed vector (see [NewDeviceBackedVector]); it
// does nothing on any other vector, or on one already filled.
func (cv *ConcreteVector) Materialize() {
	l := cv.lazy
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.filled {
		return
	}
	if l.released {
		panic("wiop: a device-backed column is read after its runtime released its device copy")
	}
	l.fill()
	l.filled, l.released = true, true
	l.release()
}

// HostReady reports whether Plain holds the vector's values: always, but for
// a device-backed vector not filled yet.
func (cv *ConcreteVector) HostReady() bool {
	l := cv.lazy
	if l == nil {
		return true
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.filled
}

// drop releases the device copy of a vector never filled.
func (l *lazyFill) drop() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.released {
		l.released = true
		l.release()
	}
}

// ElementAt returns the field element at logical row pos within the concrete
// vector, accounting for the owning module's padding direction.
//
// The three cases are:
//   - [PaddingDirectionNone]: Plain[0] is the full-sized vector; pos indexes it directly.
//   - [PaddingDirectionLeft]: the full column is [Padding × gap] + Plain[0];
//     rows 0..gap-1 are the padding value, the rest index Plain[0].
//   - [PaddingDirectionRight]: the full column is Plain[0] + [Padding × gap];
//     rows 0..plainLen-1 index Plain[0], the rest are the padding value.
//
// Panics if pos is out of bounds for the module size, or if m is unsized.
// For dynamic modules use [ConcreteVector.ElementAtN] with the size obtained
// from [Module.RuntimeSize].
func (cv *ConcreteVector) ElementAt(m *Module, pos int) field.Gen {
	return cv.ElementAtN(m.Padding, m.Size(), pos)
}

// ElementAtN is like [ConcreteVector.ElementAt] but takes the domain size and
// padding direction as explicit arguments. Use this when the size has already
// been resolved (e.g. via [Module.RuntimeSize]) so that dynamic modules are
// handled correctly without re-deriving the size from the module.
func (cv *ConcreteVector) ElementAtN(padding PaddingDirection, n, pos int) field.Gen {
	if pos < 0 || pos >= n {
		panic(fmt.Sprintf("wiop: ConcreteVector.ElementAtN: pos %d out of bounds [0, %d)", pos, n))
	}

	vec := cv.Plain
	plainLen := vec.Len()

	idx, inPadding := pos, false
	switch padding {
	case PaddingDirectionNone:
		// plain is full-sized; direct index.
	case PaddingDirectionLeft:
		gap := n - plainLen
		if pos < gap {
			inPadding = true
		} else {
			idx = pos - gap
		}
	case PaddingDirectionRight:
		if pos >= plainLen {
			inPadding = true
		}
	}

	if inPadding {
		return field.ElemFromBase(cv.Padding)
	}
	if v, ok := cv.lazy.elementAt(idx); ok {
		return field.ElemFromExt(v)
	}
	if vec.IsBase() {
		return field.ElemFromBase(vec.AsBase()[idx])
	}
	return field.ElemFromExt(vec.AsExt()[idx])
}

// ConcreteField is the evaluated value of a [FieldPromise]. Value holds the
// single field element produced by the evaluation.
//
// promise back-references the symbolic [FieldPromise] this value fulfils so
// that consumers can recover metadata (e.g. extension-field flag) without
// carrying it separately.
type ConcreteField struct {
	// Value is the evaluated field element.
	Value field.Gen
	// promise is the symbolic field-promise this concrete value fulfils.
	// Set once at construction, never mutated.
	promise FieldPromise
}
