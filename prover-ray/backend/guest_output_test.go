package backend

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// referenceL2ExecutionResponse is the spec's reference l2-execution response.
// Its guestOutput is the reference guest output.
const referenceL2ExecutionResponse = "../../rollup_spec/src/rollup_spec/prover_io/testdata/" +
	"10-11-getZkL2ExecutionProofV1.response.json"

// specHex is a 0x-prefixed hex string of the spec's JSON.
type specHex []byte

func (h *specHex) UnmarshalJSON(data []byte) error {
	var s string
	if err := json.Unmarshal(data, &s); err != nil {
		return err
	}
	b, err := hex.DecodeString(strings.TrimPrefix(s, "0x"))
	*h = b
	return err
}

// specGuestOutput returns the guestOutput of the spec response at path.
func specGuestOutput(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path) //nolint:gosec // G304: test-controlled path
	require.NoError(t, err)
	var response struct {
		GuestOutput specHex `json:"guestOutput"`
	}
	require.NoError(t, json.Unmarshal(data, &response))
	require.Greater(t, len(response.GuestOutput), guestOutputHashSize, "the guest output should hold a hash and a frame")
	return response.GuestOutput
}

// referenceOutput returns the guestOutput of the spec's reference l2-execution
// response.
func referenceOutput(t *testing.T) []byte {
	t.Helper()
	return specGuestOutput(t, referenceL2ExecutionResponse)
}

// referenceFrame returns the hash and the frame (schema id || SSZ public
// inputs) of the reference guest output.
func referenceFrame(t *testing.T) (hash, framed []byte) {
	t.Helper()
	out := referenceOutput(t)
	return out[:guestOutputHashSize], out[guestOutputHashSize:]
}

const errOffsetsOutOfOrder = "offsets out of order"

// offsetAt returns the list offset at pos (in the SSZ body) of framed.
func offsetAt(framed []byte, pos int) uint32 {
	return binary.LittleEndian.Uint32(framed[guestOutputSchemaIDSize+pos:])
}

// withOffset returns a copy of framed with the list offset at pos (in the SSZ
// body) set to v.
func withOffset(framed []byte, pos int, v uint32) []byte {
	out := bytes.Clone(framed)
	binary.LittleEndian.PutUint32(out[guestOutputSchemaIDSize+pos:], v)
	return out
}

// TestGuestOutputPublicInputs checks that the public inputs of a guest output
// are returned only when its hash and the schema id of the proof type match.
func TestGuestOutputPublicInputs(t *testing.T) {
	out := referenceOutput(t)

	got, err := GuestOutputPublicInputs(out, ProofTypeL2Execution)
	require.NoError(t, err)
	assert.Equal(t, out[guestOutputHashSize+guestOutputSchemaIDSize:], got)

	badHash := bytes.Clone(out)
	badHash[0] ^= 1
	for name, tc := range map[string]struct {
		out     []byte
		typ     ProofType
		wantErr string
	}{
		"empty":        {nil, ProofTypeL2Execution, "shorter than the hash"},
		"no schema id": {out[:guestOutputHashSize+1], ProofTypeL2Execution, "shorter than the schema id"},
		"wrong hash":   {badHash, ProofTypeL2Execution, "hash does not match"},
		"wrong schema": {out, ProofTypeRollup, "schema id is 0x0003, want 0x0005"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := GuestOutputPublicInputs(tc.out, tc.typ)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantErr)
		})
	}
}
