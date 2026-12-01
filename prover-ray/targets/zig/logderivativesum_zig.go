package zig

import (
	"io"
)

// LogDerivZigOptions configures generated logderivativesum.System data.
type LogDerivZigOptions struct {
	// EmitImport, when true, prepends `const logderivativesum = <import>;`.
	// Leave it false when the file declares the import once in a shared header.
	EmitImport     bool
	LogDerivImport string
}

// WriteLogDerivSystemZig writes the Zig source for a single
// LogDerivSystem, emitting `system_<index>_logderiv` (plus its backing arrays).
// It emits data only; the Zig sub-verifier owns the boundary-check
// implementation.
func WriteLogDerivSystemZig(w io.Writer, index int, system LogDerivSystem, opts LogDerivZigOptions) error {
	return executeZigTemplate(w, "logderivativesum", logDerivTemplateData{Options: opts, Index: index, System: system})
}

type logDerivTemplateData struct {
	Options LogDerivZigOptions
	Index   int
	System  LogDerivSystem
}
