package emulation

import (
	"testing"

	"github.com/consensys/gnark-crypto/ecc"
	fr381 "github.com/consensys/gnark-crypto/ecc/bls12-381/fr"
	frbw6 "github.com/consensys/gnark-crypto/ecc/bw6-761/fr"
	"github.com/consensys/gnark/backend/plonk"
	emPlonk "github.com/consensys/gnark/std/recursion/plonk"
	"github.com/consensys/gnark/test"
	"github.com/consensys/linea-monorepo/prover/circuits"
	"github.com/consensys/linea-monorepo/prover/circuits/dummy"
	"github.com/stretchr/testify/require"
)

// Checks that the BLS12-381 wrapper accepts a BW6 proof made with the matching
// native options, and rejects a mismatching public input.
func TestWrapperVerifiesBW6Proof(t *testing.T) {
	setup, err := dummy.MakeUnsafeSetup(circuits.NewUnsafeSRSProvider(), 0, ecc.BW6_761.ScalarField())
	require.NoError(t, err)

	var pi fr381.Element
	pi.SetString("12345678901234567890123456789")
	var piBW6 frbw6.Element
	b := pi.Bytes()
	piBW6.SetBytes(b[:])

	proof, err := circuits.ProveCheck(&setup, dummy.Assign(0, piBW6),
		emPlonk.GetNativeProverOptions(ecc.BLS12_381.ScalarField(), setup.Circuit.Field()),
		emPlonk.GetNativeVerifierOptions(ecc.BLS12_381.ScalarField(), setup.Circuit.Field()))
	require.NoError(t, err)

	circuit, err := allocateOuterCircuit([]plonk.VerifyingKey{setup.VerifyingKey})
	require.NoError(t, err)
	assignment, err := assignOuterCircuit(0, proof, pi)
	require.NoError(t, err)
	require.NoError(t, test.IsSolved(circuit, assignment, ecc.BLS12_381.ScalarField()))

	// a wrong public input must be rejected
	var bad fr381.Element
	bad.SetUint64(42)
	badAssignment, err := assignOuterCircuit(0, proof, bad)
	require.NoError(t, err)
	badAssignment.Witness = assignment.Witness
	require.Error(t, test.IsSolved(circuit, badAssignment, ecc.BLS12_381.ScalarField()))
}
