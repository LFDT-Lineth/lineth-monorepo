package zig

import (
	"io"
)

// GrandProductZigOptions configures generated grandproduct.System data.
type GrandProductZigOptions struct {
	// EmitImport, when true, prepends `const grandproduct = <import>;`. Leave
	// it false when the file declares the import once in a shared header.
	EmitImport         bool
	GrandProductImport string
}

// WriteGrandProductSystemZig writes the Zig source for a single
// GrandProductSystem, emitting `system_<index>_grandproduct` (plus its
// backing arrays). It emits data only; the Zig sub-verifier owns the
// boundary-check implementation.
func WriteGrandProductSystemZig(
	w io.Writer, index int, system GrandProductSystem, opts GrandProductZigOptions,
) error {
	data := grandProductTemplateData{Options: opts, Index: index, System: system}
	return executeZigTemplate(w, "grandproduct", data)
}

type grandProductTemplateData struct {
	Options GrandProductZigOptions
	Index   int
	System  GrandProductSystem
}
