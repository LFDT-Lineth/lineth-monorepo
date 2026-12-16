package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A written proof is kept only for the same public inputs: a proof kept for
// changed inputs would make the contract test fail for no fault of the code.
func TestWrittenProof(t *testing.T) {
	dir := t.TempDir()
	inputs := [2]string{"1", "2"}
	require.NoError(t, writeJSON(filepath.Join(dir, "01-finalization.json"), map[string]any{
		"snarkPublicInputs": inputs,
		"response":          map[string]any{"proof": "0xabcd"},
	}))

	assert.Equal(t, []byte{0xab, 0xcd}, writtenProof(dir, "01-finalization", inputs))
	assert.Nil(t, writtenProof(dir, "01-finalization", [2]string{"1", "3"}), "changed public inputs")
	assert.Nil(t, writtenProof(dir, "03-finalization", inputs), "no fixture written yet")

	require.NoError(t, os.WriteFile(filepath.Join(dir, "05-finalization.json"), []byte("{"), 0o600))
	assert.Nil(t, writtenProof(dir, "05-finalization", inputs), "unreadable fixture")
}
