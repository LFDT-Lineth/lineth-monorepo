package zig

import (
	"io"
)

// GrandProductOptions configures generated grandproduct.System data.
type GrandProductOptions struct {
	// EmitImport, when true, prepends `const grandproduct = <import>;`. Leave
	// it false when the file declares the import once in a shared header.
	EmitImport         bool
	GrandProductImport string
}

// WriteGrandProductSystem writes the Zig source for a single
// GrandProductSystem, emitting `system_<index>_grandproduct` (plus its
// backing arrays). It emits data only; the Zig sub-verifier owns the
// boundary-check implementation.
func WriteGrandProductSystem(
	w io.Writer, index int, system GrandProductSystem, opts GrandProductOptions,
) error {
	data := grandProductTemplateData{Options: opts, Index: index, System: system}
	return executeZigTemplate(w, "grandproduct", data)
}

type grandProductTemplateData struct {
	Options GrandProductOptions
	Index   int
	System  GrandProductSystem
}
