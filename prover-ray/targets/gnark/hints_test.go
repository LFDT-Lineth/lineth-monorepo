package gnark

import (
	"strings"
	"testing"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/backend/devmode"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers/pcs"
	cs "github.com/consensys/gnark/constraint/bls12-381"
	"github.com/consensys/gnark/constraint/solver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestHints checks that hints lists every hint of this repository that the
// wrapper circuit uses.
func TestHints(t *testing.T) {
	sys, err := devmode.NewSystem(compilers.ConfigurePCS(
		pcs.WithFRINumQueries(devmode.FRINumQueries),
		pcs.WithOptimalMerkleCap(),
	))
	require.NoError(t, err)
	ccs, err := Compile(sys)
	require.NoError(t, err)

	listed := map[solver.HintID]bool{}
	for _, h := range hints() {
		listed[solver.GetHintID(h)] = true
	}
	for id, name := range ccs.(*cs.SparseR1CS).MHintsDependencies {
		if strings.HasPrefix(name, "github.com/LFDT-Lineth/lineth-monorepo/") {
			assert.True(t, listed[id], "hint %s is not in hints()", name)
		} else {
			// Always passes in this test: compiling the circuit above ran the init
			// functions that register these hints. It does not check that a process
			// loading the circuit from disk has them registered.
			assert.NotNil(t, solver.GetRegisteredHint(id), "hint %s is not registered", name)
		}
	}
}
