package zig

import (
	"io"
)

// RowLimitZigOptions configures WriteRowLimitSystemZig.
type RowLimitZigOptions struct {
	// EmitImport, when true, prepends `const rowlimit = <import>;`. Leave it
	// false when the file declares the import once in a shared header.
	EmitImport bool
	Import     string
}

// WriteRowLimitSystemZig writes the Zig source for a single
// RowLimitSystem, emitting `system_<index>_rowlimit` (plus its backing
// arrays). It emits data only; the Zig sub-verifier owns the
// row-sum/limit-comparison implementation.
func WriteRowLimitSystemZig(w io.Writer, index int, system RowLimitSystem, opts RowLimitZigOptions) error {
	return executeZigTemplate(w, "rowlimit", rowLimitTemplateData{Options: opts, Index: index, System: system})
}

type rowLimitTemplateData struct {
	Options RowLimitZigOptions
	Index   int
	System  RowLimitSystem
}
