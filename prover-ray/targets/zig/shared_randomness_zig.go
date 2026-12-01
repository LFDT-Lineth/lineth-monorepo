package zig

import (
	"io"
)

// SharedRandomnessOptions configures generated shared_randomness.System data.
type SharedRandomnessOptions struct {
	// EmitImport, when true, prepends `const shared_randomness = <import>;`.
	// Leave it false when the file declares the import once in a shared header.
	EmitImport             bool
	SharedRandomnessImport string
}

// WriteSharedRandomnessSystem writes the Zig source for a single
// SharedRandomnessSystem, emitting `system_<index>_shared_randomness` (plus
// its backing arrays). It emits data only; the Zig sub-verifier owns the
// sponge-recompute/comparison implementation.
func WriteSharedRandomnessSystem(
	w io.Writer, index int, system SharedRandomnessSystem, opts SharedRandomnessOptions,
) error {
	data := sharedRandomnessTemplateData{Options: opts, Index: index, System: system}
	return executeZigTemplate(w, "shared_randomness", data)
}

type sharedRandomnessTemplateData struct {
	Options SharedRandomnessOptions
	Index   int
	System  SharedRandomnessSystem
}
