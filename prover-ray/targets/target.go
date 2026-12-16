// Package targets defines the external verifier targets that verify root
// proofs produced by prover-ray. Concrete target implementations live in
// subpackages (targets/zig, targets/gnark).
package targets

import "fmt"

// Target identifies an external verifier that verifies a root proof.
type Target string

const (
	// Zig is the Zig verifier embedded in the rollup and aggregation guests.
	Zig Target = "zig"
	// Gnark is the BN254 PLONK wrapper verifier used for L1 settlement.
	Gnark Target = "gnark"
)

// Valid reports whether t is a known verifier target.
func (t Target) Valid() bool {
	switch t {
	case Zig, Gnark:
		return true
	default:
		return false
	}
}

// Parse converts s into a known [Target] or returns an error.
func Parse(s string) (Target, error) {
	t := Target(s)
	if !t.Valid() {
		return "", fmt.Errorf("targets: unknown target %q (want %q or %q)", s, Zig, Gnark)
	}
	return t, nil
}
