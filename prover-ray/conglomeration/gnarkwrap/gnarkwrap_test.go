package gnarkwrap_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/backend/devmode"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/conglomeration/gnarkwrap"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers/pcs"
	"github.com/stretchr/testify/require"
)

// statementSystem is a system with the statement of a root, the guest output
// and the program VK, that the wrapper circuit supports: the devmode system
// without column elision, at the given query count.
func statementSystem(t *testing.T, queries int) *wiop.System {
	t.Helper()
	sys, err := devmode.NewSystem(compilers.ConfigurePCS(pcs.WithFRINumQueries(queries)))
	require.NoError(t, err)
	return sys
}

// TestWrapper sets the wrapper of a system up, writes its assets, loads them
// and proves with the loaded keys: an honest proof gives a PLONK proof, a
// changed statement does not, and the keys are refused for another circuit.
func TestWrapper(t *testing.T) {
	if testing.Short() {
		t.Skip("PLONK setup and proving")
	}
	sys := statementSystem(t, 1)
	pub := make(wiop.PublicInput, devmode.NumPublicInputs)
	for i := range pub {
		pub[i] = field.ElemFromBase(field.NewElement(uint64(i + 1)))
	}
	proof, pub, err := devmode.Prove(sys, pub)
	require.NoError(t, err)

	w, err := gnarkwrap.Setup(sys, gnarkwrap.UnsafeSRS)
	require.NoError(t, err, "the setup of the wrapper")
	dir := t.TempDir()
	require.NoError(t, w.WriteTo(dir), "writing the assets")
	sol, err := os.ReadFile(filepath.Join(dir, "WrapperVerifier.sol"))
	require.NoError(t, err)
	require.Contains(t, string(sol), "contract", "the assets should hold the Solidity verifier")

	loaded, err := gnarkwrap.Load(sys, dir)
	require.NoError(t, err, "loading the assets")
	out, err := loaded.Prove(proof, pub)
	require.NoError(t, err, "an honest proof should be wrapped")
	require.NotEmpty(t, out)

	bad := slices.Clone(pub)
	bad[0] = bad[0].Add(field.ElemOne())
	_, err = loaded.Prove(proof, bad)
	require.Error(t, err, "a proof of another statement should not be wrapped")

	_, err = gnarkwrap.Load(statementSystem(t, 2), dir)
	require.ErrorContains(t, err, "of another circuit", "the keys should be refused for another circuit")
}
