package jobadapter

import (
	"encoding/hex"
	"fmt"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/backend"
)

// executionResponse is the success response body for getZkL2ExecutionProofV1.
// It mirrors proof_io_v1.py::encode_response structurally. The adapter maps
// the proof bytes, programVk and guestOutput from backend.Result.
type executionResponse struct {
	ProverVersion    string `json:"proverVersion"`
	ProofHex         string `json:"proof"`
	StartBlockNumber uint64 `json:"startBlockNumber"`
	ProgramVk        string `json:"programVk"`
	// GuestOutput is the guest output (hash || frame) of the result as hex, 0x
	// when the result has none.
	GuestOutput string `json:"guestOutput"`
}

// failureResponseBody is a temporary adapter-owned operational format, not a
// reference-defined coordinator response. Treat it as provisional until the
// coordinator/backend failure semantics are agreed.
type failureResponseBody struct {
	JobID       string      `json:"jobId"`
	Status      RunStatus   `json:"status"`
	FailureCode FailureCode `json:"failureCode,omitempty"`
	Error       string      `json:"error,omitempty"`
}

func newExecutionResponse(result backend.Result, startBlockNumber uint64, proverVersion string) executionResponse {
	return executionResponse{
		ProverVersion:    proverVersion,
		ProofHex:         hexBytes(result.ProofBytes),
		StartBlockNumber: startBlockNumber,
		ProgramVk:        hexHash(result.ProgramVK),
		GuestOutput:      hexBytes(result.GuestOutput),
	}
}

func hexHashList(hs [][32]byte) []string {
	out := make([]string, len(hs))
	for i, h := range hs {
		out[i] = hexHash(h)
	}
	return out
}

func hexAddressList(as [][20]byte) []string {
	out := make([]string, len(as))
	for i, a := range as {
		out[i] = hexBytes(a[:])
	}
	return out
}

func failureResponse(id string, code FailureCode, err error) failureResponseBody {
	msg := ""
	if err != nil {
		msg = err.Error()
	}
	return failureResponseBody{JobID: id, Status: RunStatusFailed, FailureCode: code, Error: msg}
}

func hexHash(v [32]byte) string {
	return hexBytes(v[:])
}

func hexBytes(v []byte) string {
	return fmt.Sprintf("0x%s", hex.EncodeToString(v))
}
