package gnark

import (
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/crypto/koalabear/poseidon2"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/circuit"
	"github.com/consensys/gnark/constraint/solver"
	_ "github.com/consensys/gnark/std" // registers gnark's hints
)

// init registers every hint the wrapper circuit uses, so that a circuit read
// from disk can be solved without the code that defines it.
func init() {
	solver.RegisterHint(hints()...)
}

// hints returns the hints of this repository that the wrapper circuit uses.
func hints() []solver.Hint {
	return append(circuit.GetHints(), poseidon2.GetHints()...)
}
