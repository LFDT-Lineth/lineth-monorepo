package poseidon2

import "github.com/consensys/gnark/constraint/solver"

func init() {
	solver.RegisterHint(GetHints()...)
}

// GetHints returns the hints of this package.
func GetHints() []solver.Hint {
	return []solver.Hint{blsDigestSplitHint, koalaCanonicalSplitHint}
}
