// Package zig emits the verifier-facing description of a compiled wiop.System
// as Zig source for verifier-ray.
//
// Build*System extracts each sub-verifier's data (coin routing, public input,
// vanishing, log-derivative sum, grand product, row limit, shared randomness,
// E6 check, PCS) from the system; BuildCompiledSystem runs them all and refuses
// systems carrying a verifier action that no Zig sub-verifier enforces. The
// Write*Zig functions render the data through the embedded templates/*.zig.tmpl.
// EmitSystemZig ties both together into one standalone system file.
//
// The package is a pure emitter: it knows no particular circuit and does not
// run the zig toolchain, so its output is not `zig fmt`-formatted.
package zig
