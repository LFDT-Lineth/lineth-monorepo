package zig

import (
	"io"
)

// SharedRandomnessZigOptions configures generated shared_randomness.System data.
type SharedRandomnessZigOptions struct {
	// EmitImport, when true, prepends `const shared_randomness = <import>;`.
	// Leave it false when the file declares the import once in a shared header.
	EmitImport             bool
	SharedRandomnessImport string
}

// WriteSharedRandomnessSystemZig writes the Zig source for a single
// SharedRandomnessSystem, emitting `system_<index>_shared_randomness` (plus
// its backing arrays). It emits data only; the Zig sub-verifier owns the
// sponge-recompute/comparison implementation.
func WriteSharedRandomnessSystemZig(
	w io.Writer, index int, system SharedRandomnessSystem, opts SharedRandomnessZigOptions,
) error {
	data := sharedRandomnessTemplateData{Options: opts, Index: index, System: system}
	return executeZigTemplate(w, "shared_randomness", data)
}

type sharedRandomnessTemplateData struct {
	Options SharedRandomnessZigOptions
	Index   int
	System  SharedRandomnessSystem
}
