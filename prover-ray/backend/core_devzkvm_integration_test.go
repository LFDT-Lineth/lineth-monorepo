package backend

import (
	"context"
	"encoding/hex"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// statelessInputFrame returns the guest output frame (schema id || SSZ public
// inputs) of the guest's stateless_input.ssz block file, as the native runner
// writes it; capture it again when the block file or the guest's output
// changes.
func statelessInputFrame(t *testing.T) []byte {
	t.Helper()
	frame, err := hex.DecodeString(
		"0003ee93f90395f9384466a618018575f933dca8fa630afbcc6c048b2381a7d72af9e6ddab97174c84ac56992b929bce" +
			"65f87e040f3d53b7d0b3c1d0604b1064756701000000000000000c000000000000001c01000000000000000000000000" +
			"0000000000000000000000000000000000000000000000000000000000002367565d6bb58aa35343cb6bd4d51b7a2a61" +
			"123d59cdaf4680b6e30c02ce3fe700000000000000000000000000000000000000000000000000000000000000000000" +
			"000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000001c01" +
			"0000c5d2460186f7233c927e7db2dcc703c0e500b653ca82273b7bfad8045d85a47001000000000000001c010000")
	require.NoError(t, err)
	return frame
}

// TestDevZkVM_Integration runs dev-zkvm on the real l2-execution guest and the
// guest's stateless_input.ssz block file. The guest output frame must be the
// block's.
//
// Gated on REAL_GUEST_TESTS=1, like TestDevPartial_Integration. GUEST_ELF
// overrides the guest ELF:
//
//	make -C riscv-guests/l2_execution compile
//	REAL_GUEST_TESTS=1 go test ./backend -run TestDevZkVM_Integration -v
func TestDevZkVM_Integration(t *testing.T) {
	dir, id := realGuest(t)
	core, err := New(Config{Mode: ProverModeDevZkVM, GuestsDir: dir})
	require.NoError(t, err, "building dev-zkvm core")

	extended, err := os.ReadFile(blockPath("stateless_input.ssz")) //nolint:gosec // G703: test-controlled path
	require.NoError(t, err, "reading block file")
	result := core.Prove(context.Background(), Job{ID: "it-1", Type: ProofTypeL2Execution, GuestProgramID: id, Payload: extended})
	require.Equal(t, ResultStatusOK, result.Status, "prove err: %v", result.Err)

	assert.Equal(t, statelessInputFrame(t), result.GuestOutput[guestOutputHashSize:],
		"the guest output frame should be the block's")
	assert.Equal(t, devmodeImage(t, result.GuestOutput[:guestOutputHashSize], id), result.ProofBytes,
		"the proof should be a devmode proof of the output hash")
}
