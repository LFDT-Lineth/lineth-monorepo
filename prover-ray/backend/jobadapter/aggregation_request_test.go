package jobadapter

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const referenceAggregationRequest = "../../../rollup_spec/src/rollup_spec/prover_io/testdata/10-18-getZkRollupAggregationProofV1.request.json"

// TestDecodeAggregationRequest_Golden decodes the reference fixture and checks
// the envelope and the embedded rollup proofs with their guestOutput.
func TestDecodeAggregationRequest_Golden(t *testing.T) {
	req, err := DecodeAggregationRequest(readSpecFixture(t, referenceAggregationRequest))
	require.NoError(t, err)

	id := filledHash(0x33)
	assert.Equal(t, id[:], req.GuestProgramID)

	require.Len(t, req.RollupProofs, 2)
	p0 := req.RollupProofs[0]
	assert.Equal(t, mustHex(t, "0xabcdef"), p0.Proof)
	assert.Equal(t, uint64(10), p0.StartBlockNumber)
	assert.Equal(t, mustHex(t, "0xbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"), p0.ProgramVk)
	assert.Equal(t, uint64(12), req.RollupProofs[1].StartBlockNumber)

	outputs := embeddedGuestOutputs(t, unmarshalObject(t, readSpecFixture(t, referenceAggregationRequest)), rollupProofsKey)
	for i, p := range req.RollupProofs {
		assert.Equal(t, mustHex(t, outputs[i]), p.GuestOutput, "proof %d", i)
	}
}

// TestDecodeAggregationRequest_GuestOutputOverPublicInputs checks that an
// embedded rollup proof carrying both guestOutput and publicInputs is read from
// guestOutput, and its publicInputs are ignored.
func TestDecodeAggregationRequest_GuestOutputOverPublicInputs(t *testing.T) {
	obj := unmarshalObject(t, readSpecFixture(t, referenceAggregationRequest))
	outputs := embeddedGuestOutputs(t, obj, rollupProofsKey)
	withPublicInputs(t, obj, rollupProofsKey, map[string]any{})
	for i, p := range obj[proofRequestKey].(map[string]any)[rollupProofsKey].([]any) {
		p.(map[string]any)[guestOutputKey] = outputs[i]
	}

	req, err := DecodeAggregationRequest(marshal(t, obj))
	require.NoError(t, err)
	for i, p := range req.RollupProofs {
		assert.Equal(t, mustHex(t, outputs[i]), p.GuestOutput, "proof %d", i)
	}
}

func TestDecodeAggregationRequest_InvalidJSON(t *testing.T) {
	_, err := DecodeAggregationRequest([]byte("not json"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "parsing JSON")
}

// TestDecodeAggregationRequest_InvalidShape sweeps the aggregation envelope error paths.
func TestDecodeAggregationRequest_InvalidShape(t *testing.T) {
	pr := func(o map[string]any) map[string]any { return o[proofRequestKey].(map[string]any) }
	proof0 := func(o map[string]any) map[string]any {
		return pr(o)[rollupProofsKey].([]any)[0].(map[string]any)
	}

	//nolint:goconst
	cases := []struct {
		name    string
		mutate  func(o map[string]any)
		wantErr string
	}{
		{"MissingGuestProgramId", func(o map[string]any) { delete(o, guestProgramIDKey) }, guestProgramIDKey},
		{"GuestProgramIdWrongLength", func(o map[string]any) { o[guestProgramIDKey] = "0x1234" }, guestProgramIDKey},
		{"MissingProofRequest", func(o map[string]any) { delete(o, proofRequestKey) }, proofRequestKey},
		{"MissingRollupProofs", func(o map[string]any) { delete(pr(o), rollupProofsKey) }, rollupProofsKey},
		{"EmptyRollupProofs", func(o map[string]any) { pr(o)[rollupProofsKey] = []any{} }, rollupProofsKey},
		{"ProofMissingProgramVk", func(o map[string]any) { delete(proof0(o), programVkKey) }, programVkKey},
		{"ProofMissingProof", func(o map[string]any) { delete(proof0(o), proofKey) }, proofKey},
		{"ProofMissingGuestOutput", func(o map[string]any) { delete(proof0(o), guestOutputKey) }, guestOutputKey},
		{"ProofGuestOutputNotHex", func(o map[string]any) { proof0(o)[guestOutputKey] = "0xzz" }, guestOutputKey},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			obj := unmarshalObject(t, readSpecFixture(t, referenceAggregationRequest))
			tc.mutate(obj)
			_, err := DecodeAggregationRequest(marshal(t, obj))
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantErr)
		})
	}
}

// TestDecodeAggregationRequest_RequiresGuestOutput checks that an embedded
// proof without guestOutput is rejected, also when it carries publicInputs.
func TestDecodeAggregationRequest_RequiresGuestOutput(t *testing.T) {
	obj := unmarshalObject(t, readSpecFixture(t, referenceAggregationRequest))
	withPublicInputs(t, obj, rollupProofsKey, map[string]any{})

	_, err := DecodeAggregationRequest(marshal(t, obj))
	assert.ErrorContains(t, err, "proofRequest.rollupProofs[0].guestOutput")
}
