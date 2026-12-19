package main

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The dev verifier must declare the verifier hash prover-ray's dev modes
// report in their responses (PR #4881), the one e2e deploys with: otherwise
// finalizeBlocks, given the response's verifierHash, finds no verifier.
func TestDevVerifierDeclaresDevVerifierHash(t *testing.T) {
	sol, err := devVerifierSolidity("V")
	require.NoError(t, err)
	assert.Equal(t, 1, bytes.Count(sol,
		[]byte(`bytes32 public constant VERIFIER_HASH = keccak256("IntegrationTestTrueVerifier");`)))
}
