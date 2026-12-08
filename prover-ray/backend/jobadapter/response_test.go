package jobadapter

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/backend"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const referenceL2ExecutionResponse = "../../../rollup_spec/src/rollup_spec/prover_io/testdata/10-11-getZkL2ExecutionProofV1.response.json"

func TestNewExecutionResponse_MapsV1Fields(t *testing.T) {
	result := backend.Result{ProofBytes: []byte{0xca, 0xfe}, ProgramVK: filledHash(0xbb)}
	resp := newExecutionResponse(result, 1000501, "test-version")

	assert.Equal(t, "test-version", resp.ProverVersion)
	assert.Equal(t, "0xcafe", resp.ProofHex)
	assert.Equal(t, uint64(1000501), resp.StartBlockNumber)
	assert.Equal(t, repeatHex(0xbb), resp.ProgramVk)
}

func TestNewExecutionResponse_MatchesReferenceResponseShape(t *testing.T) {
	raw, err := jsonMarshalObject(newExecutionResponse(backend.Result{}, 42, "test-version"))
	require.NoError(t, err)

	assertResponseShapeMatchesReference(t, raw)
	assert.NotContains(t, raw, "status")
	assert.NotContains(t, raw, "error")
	assert.NotContains(t, raw, "jobId")
}

// TestNewExecutionResponse_MatchesReferenceResponseValues checks that a result
// holding the values of the spec's reference response gives that response.
func TestNewExecutionResponse_MatchesReferenceResponseValues(t *testing.T) {
	want := readReferenceResponse(t)
	result := backend.Result{
		ProofBytes:  mustHex(t, want[proofKey].(string)),
		ProgramVK:   [32]byte(mustHex(t, want[programVkKey].(string))),
		GuestOutput: mustHex(t, want[guestOutputKey].(string)),
	}
	resp := newExecutionResponse(result, uint64(want[startBlockNumberKey].(float64)), want["proverVersion"].(string))

	got, err := jsonMarshalObject(resp)
	require.NoError(t, err)
	assert.Equal(t, want, got)
}

// TestNewResponses_GuestOutput checks that the l2-execution and rollup
// responses carry the guest output as hex, and 0x when there is none.
func TestNewResponses_GuestOutput(t *testing.T) {
	for name, tc := range map[string]struct {
		output []byte
		want   string
	}{
		"guest output": {[]byte{0xab, 0xcd}, "0xabcd"},
		"none":         {nil, "0x"},
	} {
		t.Run(name, func(t *testing.T) {
			result := backend.Result{GuestOutput: tc.output}
			assert.Equal(t, tc.want, newExecutionResponse(result, 1, "v").GuestOutput)
			assert.Equal(t, tc.want, newRollupResponse(result, 1, "v").GuestOutput)
		})
	}
}

// assertResponseShapeMatchesReference checks that got has exactly the fields of
// the spec's reference response.
func assertResponseShapeMatchesReference(t *testing.T, got map[string]any) {
	t.Helper()
	assertJSONShape(t, readReferenceResponse(t), got, "response")
}

func filledHash(b byte) [32]byte {
	var out [32]byte
	for i := range out {
		out[i] = b
	}
	return out
}

func repeatHex(b byte) string {
	return hexHash(filledHash(b))
}

func jsonMarshalObject(v any) (map[string]any, error) {
	data, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, err
	}
	return raw, nil
}

func readReferenceResponse(t *testing.T) map[string]any {
	t.Helper()
	data, err := os.ReadFile(referenceL2ExecutionResponse)
	require.NoError(t, err)

	var raw map[string]any
	require.NoError(t, json.Unmarshal(data, &raw))
	return raw
}

func assertJSONShape(t *testing.T, want, got map[string]any, path string) {
	t.Helper()
	require.Len(t, got, len(want), "%s field count", path)
	for key, wantValue := range want {
		gotValue, ok := got[key]
		require.True(t, ok, "%s.%s missing", path, key)
		assertJSONValueKind(t, wantValue, gotValue, path+"."+key)
	}
}

func assertJSONValueKind(t *testing.T, want, got any, path string) {
	t.Helper()
	switch wantValue := want.(type) {
	case map[string]any:
		gotValue, ok := got.(map[string]any)
		require.True(t, ok, "%s type: expected object, got %T", path, got)
		assertJSONShape(t, wantValue, gotValue, path)
	case []any:
		_, ok := got.([]any)
		require.True(t, ok, "%s type: expected array, got %T", path, got)
	default:
		assert.Equal(t, reflect.TypeOf(want), reflect.TypeOf(got), "%s JSON type", path)
	}
}
