package jobadapter

import "github.com/LFDT-Lineth/lineth-monorepo/prover-ray/backend"

// rollupResponse is the getZkRollupProofV1 success body. programVk is the VK
// of the proof, from the result, not the request's guestProgramId.
type rollupResponse struct {
	ProverVersion    string `json:"proverVersion"`
	ProgramVk        string `json:"programVk"`
	ProofHex         string `json:"proof"`
	StartBlockNumber uint64 `json:"startBlockNumber"`
	// GuestOutput is the guest output (hash || frame) of the result as hex, 0x
	// when the result has none.
	GuestOutput string `json:"guestOutput"`
}

func newRollupResponse(result backend.Result, startBlockNumber uint64, proverVersion string) rollupResponse {
	return rollupResponse{
		ProverVersion:    proverVersion,
		ProgramVk:        hexHash(result.ProgramVK),
		ProofHex:         hexBytes(result.ProofBytes),
		StartBlockNumber: startBlockNumber,
		GuestOutput:      hexBytes(result.GuestOutput),
	}
}
