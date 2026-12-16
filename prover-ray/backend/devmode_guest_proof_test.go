package backend

import (
	"bytes"
	"testing"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A made-up inner proof is only useful if the next guest accepts it, so it
// must be exactly what dev-zkvm gives a real job of that guest: the same
// devmode proof and the same Program ID-derived VK.
func TestDevmodeGuestProof(t *testing.T) {
	hash := bytes.Repeat([]byte{0xab}, guestOutputHashSize)
	programID := [32]byte(bytes.Repeat([]byte{0x70}, 32))

	proof, vk, err := DevmodeGuestProof(ProofTypeRollup, hash, programID)
	require.NoError(t, err)
	assert.Equal(t, devmodeImage(t, hash, programID), proof, "the proof dev-zkvm gives a rollup job")
	assert.Equal(t, field.OctupletToBytes(devProgramVK(programID)), vk, "the VK dev-zkvm reports for that guest")

	_, _, err = DevmodeGuestProof(ProofTypeRollup, hash[:31], programID)
	assert.ErrorContains(t, err, "output hash is 31 bytes")
}
