package jobadapter

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/backend"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/utils/ssz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The tests in this file run for both modes that run the guest on the extended
// input: dev-zkvm and dev-partial.

// guestOutput stands in for the guest output. The runner does not read it; it
// only compares it byte for byte with the native runner's output.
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

// fakeNativeRunner builds a native runner stub that answers --ssz with the
// given raw bytes and fails on any other call.
func fakeNativeRunner(t *testing.T, sszBytes []byte) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fake shell runner is POSIX-only")
	}
	var octal strings.Builder
	for _, b := range sszBytes {
		fmt.Fprintf(&octal, "\\%03o", b)
	}
	script := "#!/bin/sh\n" +
		"if [ \"$2\" = \"--ssz\" ]; then\n" +
		"  printf '" + octal.String() + "'\n" +
		"else\n" +
		"  echo \"unexpected call: $*\" >&2\n" +
		"  exit 1\n" +
		"fi\n"
	bin := filepath.Join(t.TempDir(), "fake-runner")
	require.NoError(t, os.WriteFile(bin, []byte(script), 0o700)) //nolint:gosec // G306: test stub must be executable
	return bin
}

// The response comes from the prover's result, and the guest runs on the same
// extended input as the native runner. In the multi-block request the start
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
				runner, err := NewRunner(mock, testProverVersion,
					WithMode(mode), WithNativeRunnerBin(fakeNativeRunner(t, guestOutput)))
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

// A guest output that differs from the native runner's is refused.
func TestRunner_Extended_NativeCheckFails(t *testing.T) {
	wrong := append([]byte(nil), guestOutput...)
	wrong[2] ^= 0xff
	for mode := range extendedModes {
		t.Run(string(mode), func(t *testing.T) {
			runner, err := NewRunner(extendedProver(mode, wrong), testProverVersion,
				WithMode(mode), WithNativeRunnerBin(fakeNativeRunner(t, guestOutput)))
			require.NoError(t, err)

			result := runner.Run(context.Background(),
				l2ExecutionRunRequest("e-2", readFixture(t, "request_single_block.json")))

			assert.Equal(t, RunStatusFailed, result.Status)
			assert.ErrorContains(t, result.Err, "native runner check failed")
		})
	}
}

// A native runner that cannot run fails the job before the guest runs.
func TestRunner_Extended_NativeRunnerFailsFirst(t *testing.T) {
	for mode := range extendedModes {
		t.Run(string(mode), func(t *testing.T) {
			mock := extendedProver(mode, guestOutput)
			runner, err := NewRunner(mock, testProverVersion, WithMode(mode),
				WithNativeRunnerBin(filepath.Join(t.TempDir(), "missing-runner")))
			require.NoError(t, err)

			result := runner.Run(context.Background(),
				l2ExecutionRunRequest("e-4", readFixture(t, "request_single_block.json")))

			assert.Equal(t, RunStatusFailed, result.Status)
			require.ErrorContains(t, result.Err, "running native runner")
			assert.Empty(t, mock.jobs, "the guest should not run")
		})
	}
}
