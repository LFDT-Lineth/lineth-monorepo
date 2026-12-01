package zig

import (
	"io"
)

// LogDerivOptions configures generated logderivativesum.System data.
type LogDerivOptions struct {
	// EmitImport, when true, prepends `const logderivativesum = <import>;`.
	// Leave it false when the file declares the import once in a shared header.
	EmitImport     bool
	LogDerivImport string
}

// WriteLogDerivSystem writes the Zig source for a single
// LogDerivSystem, emitting `system_<index>_logderiv` (plus its backing arrays).
// It emits data only; the Zig sub-verifier owns the boundary-check
// implementation.
func WriteLogDerivSystem(w io.Writer, index int, system LogDerivSystem, opts LogDerivOptions) error {
	return executeZigTemplate(w, "logderivativesum", logDerivTemplateData{Options: opts, Index: index, System: system})
}

type logDerivTemplateData struct {
	Options LogDerivOptions
	Index   int
	System  LogDerivSystem
}
