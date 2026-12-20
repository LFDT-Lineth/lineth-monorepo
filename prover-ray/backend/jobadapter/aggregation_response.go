package jobadapter

import "github.com/LFDT-Lineth/lineth-monorepo/prover-ray/backend"

// aggregationResponse is the getZkRollupAggregationProofV1 success body.
// programVk is the VK of the aggregation guest, from the result: the L1
// verifier takes it as its second public input, after the public-input hash.
// It is not one of publicInputs.programVks, the VKs of the proofs verified
// beneath this one. verifierHash is the VERIFIER_HASH() of the L1 verifier
// that checks the proof, from the result.
type aggregationResponse struct {
	ProverVersion    string                          `json:"proverVersion"`
	ProgramVk        string                          `json:"programVk"`
	VerifierHash     string                          `json:"verifierHash"`
	ProofHex         string                          `json:"proof"`
	StartBlockNumber uint64                          `json:"startBlockNumber"`
	PublicInputs     aggregationResponsePublicInputs `json:"publicInputs"`
}

// aggregationResponsePublicInputs is the aggregation PI tuple.
type aggregationResponsePublicInputs struct {
	EndBlockNumber                        uint64   `json:"endBlockNumber"`
	EndBlockTimestamp                     uint64   `json:"endBlockTimestamp"`
	EndL1L2BridgeRollingHash              string   `json:"endL1L2BridgeRollingHash"`
	EndL1L2BridgeRollingHashMessageNumber uint64   `json:"endL1L2BridgeRollingHashMessageNumber"`
	DynamicChainConfigHash                string   `json:"dynamicChainConfigHash"`
	ParentFtxRollingHash                  string   `json:"parentFtxRollingHash"`
	ParentFtxNumber                       uint64   `json:"parentFtxNumber"`
	EndFtxRollingHash                     string   `json:"endFtxRollingHash"`
	EndProcessedFtxNumber                 uint64   `json:"endProcessedFtxNumber"`
	ParentDataRollingHash                 string   `json:"parentDataRollingHash"`
	EndDataRollingHash                    string   `json:"endDataRollingHash"`
	ParentBlockHash                       string   `json:"parentBlockHash"`
	EndBlockHash                          string   `json:"endBlockHash"`
	ParentSharedBlobCarryOverTailBytes    uint64   `json:"parentSharedBlobCarryOverTailBytes"`
	FinalSharedBlobCarryOverTailBytes     uint64   `json:"finalSharedBlobCarryOverTailBytes"`
	L2L1TreeDepth                         uint64   `json:"l2L1TreeDepth"`
	L2L1Roots                             []string `json:"l2L1Roots"`
	FilteredAddresses                     []string `json:"filteredAddresses"`
	ProgramVKs                            []string `json:"programVks"`
	L2MessagingBlocksOffsets              []uint16 `json:"l2MessagingBlocksOffsets"`
}

func newAggregationResponse(
	result backend.Result, startBlockNumber uint64, proverVersion string,
) aggregationResponse {
	return aggregationResponse{
		ProverVersion:    proverVersion,
		ProgramVk:        hexHash(result.ProgramVK),
		VerifierHash:     hexHash(result.VerifierHash),
		ProofHex:         hexBytes(result.ProofBytes),
		StartBlockNumber: startBlockNumber,
		PublicInputs:     aggregationPublicInputs(result.AggregationPublicInputs),
	}
}

func aggregationPublicInputs(pi backend.AggregationPublicInputs) aggregationResponsePublicInputs {
	return aggregationResponsePublicInputs{
		EndBlockNumber:                        pi.EndBlockNumber,
		EndBlockTimestamp:                     pi.EndBlockTimestamp,
		EndL1L2BridgeRollingHash:              hexHash(pi.EndL1L2BridgeRollingHash),
		EndL1L2BridgeRollingHashMessageNumber: pi.EndL1L2BridgeRollingHashMessageNumber,
		DynamicChainConfigHash:                hexHash(pi.DynamicChainConfigHash),
		ParentFtxRollingHash:                  hexHash(pi.ParentFtxRollingHash),
		ParentFtxNumber:                       pi.ParentFtxNumber,
		EndFtxRollingHash:                     hexHash(pi.EndFtxRollingHash),
		EndProcessedFtxNumber:                 pi.EndProcessedFtxNumber,
		ParentDataRollingHash:                 hexHash(pi.ParentDataRollingHash),
		EndDataRollingHash:                    hexHash(pi.EndDataRollingHash),
		ParentBlockHash:                       hexHash(pi.ParentBlockHash),
		EndBlockHash:                          hexHash(pi.EndBlockHash),
		ParentSharedBlobCarryOverTailBytes:    pi.ParentSharedBlobCarryOverTailBytes,
		FinalSharedBlobCarryOverTailBytes:     pi.FinalSharedBlobCarryOverTailBytes,
		L2L1TreeDepth:                         pi.L2L1TreeDepth,
		L2L1Roots:                             hexHashList(pi.L2L1Roots),
		FilteredAddresses:                     hexAddressList(pi.FilteredAddresses),
		ProgramVKs:                            hexHashList(pi.ProgramVKs),
		// non-nil so an empty list marshals to [] not null.
		L2MessagingBlocksOffsets: append([]uint16{}, pi.L2MessagingBlocksOffsets...),
	}
}

// AggregationResponse returns the getZkRollupAggregationProofV1 success body
// for result, exactly as the prover sends it to the coordinator.
// prover-ray/cmd/contract-fixtures writes it as the finalization fixture, so
// the contract tests read the real wire format.
func AggregationResponse(result backend.Result, startBlockNumber uint64, proverVersion string) any {
	return newAggregationResponse(result, startBlockNumber, proverVersion)
}
