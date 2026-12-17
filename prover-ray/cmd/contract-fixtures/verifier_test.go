package main

import (
	"bytes"
	"regexp"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// VERIFIER_HASH is what L1 registers a verifier under, so it must be the
// contracts' definition: keccak256 of the VK_* constants as 32-byte words, in
// declaration order, whatever the line breaks; and any VK change must change it.
func TestVerifierHash(t *testing.T) {
	sol := []byte(`
  uint256 private constant R_MOD = 7;
  uint256 private constant VK_NB_PUBLIC_INPUTS = 2;
  uint256 private constant VK_INV_DOMAIN_SIZE =
    258;
`)
	word := func(v byte, hi byte) []byte { w := make([]byte, 32); w[30], w[31] = hi, v; return w }
	want := keccak256(word(2, 0), word(2, 1)) // 258 = 0x0102

	got, err := verifierHash(sol)
	require.NoError(t, err)
	assert.Equal(t, want, got, "only VK_ constants, in order, each one 32-byte word")

	changed, err := verifierHash(bytes.Replace(sol, []byte("258"), []byte("259"), 1))
	require.NoError(t, err)
	assert.NotEqual(t, got, changed, "a changed VK must change the hash")

	_, err = verifierHash([]byte("contract C {}"))
	assert.Error(t, err, "no VK_ constants: nothing to identify the verifier by")
}

// The generated verifier declares the hash of its own VK_ constants, so L1
// accepts it under that hash (setVerifierAddress checks VERIFIER_HASH()).
func TestDevVerifierDeclaresItsHash(t *testing.T) {
	sol, err := devVerifierSolidity("V")
	require.NoError(t, err)
	want, err := verifierHash(sol)
	require.NoError(t, err)

	m := regexp.MustCompile(`bytes32 public constant VERIFIER_HASH = (0x[0-9a-f]{64});`).FindSubmatch(sol)
	require.NotNil(t, m, "the verifier must declare VERIFIER_HASH")
	assert.Equal(t, hexOf(want[:]), string(m[1]))
}
