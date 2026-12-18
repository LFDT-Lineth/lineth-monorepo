package main

import (
	"crypto/sha256"
	"encoding/hex"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestPackBlobPayloadMatchesSpec pins the packing to rollup_spec
// pack_blob_payload. The guest reads a blob back with unpack_blob_payload, and
// tail byte counts are counted in payload bytes, so a blob packed any other way
// would carry data no prover could read. The digests come from the spec:
// sha256(pack_blob_payload(payload)) for payload[i] = (a*i + b) mod 256.
func TestPackBlobPayloadMatchesSpec(t *testing.T) {
	cases := []struct {
		size, a, b int
		digest     string
	}{
		// Short payload: the terminal lands inside the fourth element.
		{100, 7, 3,
			"8df5e848ce2b0fec1097b3abacce8ce724a4c971f550452645fcbf2e019e411e"},
		// Full capacity: the terminal fills the last byte of the last element.
		{blobPayloadCapacity, 13, 1,
			"13470daf578ca771cca8228b26818e17317ec279fa9c9f39042e18dcdf8f6f8b"},
	}
	for _, c := range cases {
		payload := make([]byte, c.size)
		for i := range payload {
			payload[i] = byte((c.a*i + c.b) % 256)
		}
		blob, err := packBlobPayload(payload)
		require.NoError(t, err)
		digest := sha256.Sum256(blob[:])
		require.Equal(t, c.digest, hex.EncodeToString(digest[:]), "size %d", c.size)
	}

	_, err := packBlobPayload(make([]byte, blobPayloadCapacity+1))
	require.Error(t, err, "a payload past capacity has no room for the terminal")
}
