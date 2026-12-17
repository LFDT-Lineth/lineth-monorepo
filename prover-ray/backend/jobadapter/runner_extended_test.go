package jobadapter

import (
	"context"
	"testing"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/backend"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/utils/ssz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The tests in this file run for both modes that run the guest on the extended
// input: dev-zkvm and dev-partial.

// guestOutput stands in for the guest output. The runner does not read it.
var guestOutput = []byte("guest output")

// extendedModes maps each mode to the proof bytes its prover returns.
var extendedModes = map[backend.ProverMode][]byte{
	backend.ProverModeDevZkVM:    []byte("dev-zkvm devmode proof"),
	backend.ProverModeDevPartial: []byte("dev-partial devmode proof"),
}

// resultProgramVK stands in for the VK of the prover's proof.
var resultProgramVK = filledHash(0x5a)

// extendedProver returns what the mode's prover returns: the proof and the
// guest output.
func extendedProver(mode backend.ProverMode, output []byte) *mockProver {
	return &mockProver{result: func(job backend.Job) backend.Result {
		return backend.Result{
			JobID:       job.ID,
			Status:      backend.ResultStatusOK,
			ProofBytes:  extendedModes[mode],
			GuestOutput: output,
			ProgramVK:   resultProgramVK,
		}
	}}
}

// The response comes from the prover's result, and the guest runs on the
// extended input built from the request. In the multi-block request the start
// and end blocks differ.
func TestRunner_Extended_ResponseFromResult(t *testing.T) {
	for _, fixture := range []string{"request_single_block.json", "request_multi_block.json"} {
		body := readFixture(t, fixture)
		req, err := DecodeL2ExecutionRequest(body)
		require.NoError(t, err)
		startBlock := req.Payloads[0].BlockNumber
		for mode, proof := range extendedModes {
			t.Run(fixture+"/"+string(mode), func(t *testing.T) {
				mock := extendedProver(mode, guestOutput)
				runner, err := NewRunner(mock, testProverVersion, WithMode(mode))
				require.NoError(t, err)

				result := runner.Run(context.Background(), l2ExecutionRunRequest("e-1", body))

				require.Equal(t, RunStatusSuccess, result.Status, "run err: %v", result.Err)
				require.Len(t, mock.jobs, 1)
				assert.Equal(t, ssz.EncodeExtendedInput(buildExtendedInput(req)), mock.jobs[0].Payload,
					"the guest should run on the extended input")
				assert.Equal(t, requestGuestProgramID(t, body), mock.jobs[0].GuestProgramID)

				resp, ok := result.ResponseBody.(executionResponse)
				require.True(t, ok)
				assert.Equal(t, testProverVersion+"-"+string(mode), resp.ProverVersion)
				assert.Equal(t, hexBytes(proof), resp.ProofHex)
				assert.Equal(t, startBlock, resp.StartBlockNumber, "the start block should be the request's first block")
				assert.Equal(t, hexBytes(guestOutput), resp.GuestOutput,
					"the guest output should come from the prover's result")
				assert.Equal(t, hexHash(resultProgramVK), resp.ProgramVk,
					"programVk should be the VK of the prover's proof, not the guest program ID")
			})
		}
	}
}
