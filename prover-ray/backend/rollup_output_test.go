package backend

import "testing"

// referenceRollupResponse is the spec's reference rollup response. Its
// guestOutput is the reference rollup guest output.
const referenceRollupResponse = "../../rollup_spec/src/rollup_spec/prover_io/testdata/" +
	"10-14-getZkRollupProofV1.response.json"

// referenceRollupFrame returns the hash and the frame of the reference output.
func referenceRollupFrame(t *testing.T) (hash, framed []byte) {
	t.Helper()
	out := specGuestOutput(t, referenceRollupResponse)
	return out[:guestOutputHashSize], out[guestOutputHashSize:]
}
