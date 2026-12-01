package zig

import (
	"io"
)

// SpecOptions configures the import and wrapping for generated protocol.Spec
// data.
type SpecOptions struct {
	ProtocolImport string
	ConstName      string
	EmitHeader     bool
}

// WriteSpec writes generated Zig source containing the
// protocol.Spec value for the supplied coin routing. It emits data only; Zig
// owns replay().
func WriteSpec(w io.Writer, routing CoinRouting, opts SpecOptions) error {
	return executeZigTemplate(w, "spec", specZigData{
		Options: opts,
		Routing: routing,
	})
}

type specZigData struct {
	Options SpecOptions
	Routing CoinRouting
}
