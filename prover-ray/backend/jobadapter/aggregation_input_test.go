package jobadapter

import (
	"encoding/hex"
	"os"
	"testing"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/utils/ssz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The golden comes from rollup_spec, see utils/ssz/testdata/generate.py.
func TestBuildAggregationInput_MatchesSpec(t *testing.T) {
	req, err := DecodeAggregationRequest(readSpecFixture(t, referenceAggregationRequest))
	require.NoError(t, err)
	want, err := os.ReadFile("../../utils/ssz/testdata/aggregation_input.ssz")
	require.NoError(t, err)

	in, err := buildAggregationInput(req)
	require.NoError(t, err)
	got, err := ssz.EncodeAggregationInput(in)
	require.NoError(t, err)
	assert.Equal(t, want, got, "the input should equal the spec's encoding of the request")
}

// TestBuildAggregationInput_GuestOutput checks that an embedded guestOutput
// that is not a rollup guest output is rejected.
func TestBuildAggregationInput_GuestOutput(t *testing.T) {
	l2ExecutionOutput, err := os.ReadFile("../../utils/ssz/testdata/l2_execution_output.ssz")
	require.NoError(t, err)
	obj := unmarshalObject(t, readSpecFixture(t, referenceAggregationRequest))
	proof := obj[proofRequestKey].(map[string]any)[rollupProofsKey].([]any)[0].(map[string]any)
	proof[guestOutputKey] = "0x" + hex.EncodeToString(l2ExecutionOutput)
	req, err := DecodeAggregationRequest(marshal(t, obj))
	require.NoError(t, err)

	_, err = buildAggregationInput(req)
	assert.ErrorContains(t, err, "rollupProofs[0].guestOutput", "an l2-execution guest output should be rejected")
}
