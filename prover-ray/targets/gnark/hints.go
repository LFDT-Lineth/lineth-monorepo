package gnark

import (
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/crypto/koalabear/poseidon2"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/circuit"
	"github.com/consensys/gnark/constraint/solver"
	"github.com/consensys/gnark/std/math/bits"
	"github.com/consensys/gnark/std/math/cmp"
	"github.com/consensys/gnark/std/math/emulated"
	"github.com/consensys/gnark/std/rangecheck"
	"github.com/consensys/gnark/std/selector"
)

// init registers every hint the wrapper circuit uses, so that a circuit read
// from disk can be solved without the code that defines it.
//
// We register only hints not already registered (and avoid blank-importing
// github.com/consensys/gnark/std, whose init re-registers every std hint)
// because gnark logs duplicate registrations to os.Stdout during init,
// before main() can redirect stdout.
func init() {
	for _, h := range allHints() {
		if solver.GetRegisteredHint(solver.GetHintID(h)) == nil {
			solver.RegisterHint(h)
		}
	}
}

// hints returns the hints of this repository that the wrapper circuit uses.
func hints() []solver.Hint {
	return append(circuit.GetHints(), poseidon2.GetHints()...)
}

func allHints() []solver.Hint {
	groups := [][]solver.Hint{
		hints(),
		bits.GetHints(),
		cmp.GetHints(),
		emulated.GetHints(),
		rangecheck.GetHints(),
		selector.GetHints(),
	}
	n := 0
	for _, g := range groups {
		n += len(g)
	}
	all := make([]solver.Hint, 0, n)
	for _, g := range groups {
		all = append(all, g...)
	}
	return all
}
