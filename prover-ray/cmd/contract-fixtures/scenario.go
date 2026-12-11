package main

import (
	"encoding/json"
	"fmt"
	"os"
)

// Scenario is one ordered sequence of L1 calls to generate fixtures for:
// data submissions, each folded into the data rolling hash, and
// finalizations, each covering everything submitted since the previous one.
// Values the contract checks for continuity are carried from step to step;
// the scenario only gives the starting point and the per-step shape.
type Scenario struct {
	// Seed makes every random value, and so every fixture except the proof
	// bytes, the same on every run.
	Seed        int64       `json:"seed"`
	ChainConfig ChainConfig `json:"chainConfig"`
	// AggregationProgramVK is the VK of the aggregation guest: the second
	// public input of the final SNARK. Each 4-byte big-endian limb must be
	// below the KoalaBear modulus.
	AggregationProgramVK hash32     `json:"aggregationProgramVk"`
	Start                StartState `json:"start"`
	Steps                []Step     `json:"steps"`
}

// ChainConfig is the chain configuration of rollup_spec block.ChainConfig,
// with the base fee. Its hash is the verifier's chain-configuration hash.
type ChainConfig struct {
	ChainID               uint64  `json:"chainId"`
	BaseFee               uint64  `json:"baseFee"`
	Coinbase              address `json:"coinbase"`
	L2MessageService      address `json:"l2MessageServiceAddress"`
	Deposit               address `json:"deposit"`
	WithdrawalRequest     address `json:"withdrawalRequest"`
	ConsolidationRequest  address `json:"consolidationRequest"`
	BuilderDepositRequest address `json:"builderDepositRequest"`
	BuilderExitRequest    address `json:"builderExitRequest"`
}

// StartState is the last finalized state the scenario builds on.
type StartState struct {
	BlockNumber        uint64 `json:"blockNumber"`
	BlockTimestamp     uint64 `json:"blockTimestamp"`
	BlockHash          hash32 `json:"blockHash"`
	DataRollingHash    hash32 `json:"dataRollingHash"`
	CarryOverTailBytes uint64 `json:"carryOverTailBytes"`
	L1L2RollingHash    hash32 `json:"l1L2RollingHash"`
	L1L2MessageNumber  uint64 `json:"l1L2MessageNumber"`
	FtxRollingHash     hash32 `json:"ftxRollingHash"`
	ProcessedFtxNumber uint64 `json:"processedFtxNumber"`
}

// Step is exactly one of a blob submission, a calldata submission or a
// finalization.
type Step struct {
	SubmitBlobs    *SubmitBlobs    `json:"submitBlobs,omitempty"`
	SubmitCalldata *SubmitCalldata `json:"submitCalldata,omitempty"`
	Finalize       *Finalize       `json:"finalize,omitempty"`
}

// SubmitBlobs posts one blob per payload size, in one transaction.
type SubmitBlobs struct {
	// PayloadSizes are the bytes of random payload in each blob, at most
	// 130047; each blob is the payload packed as rollup_spec pack_blob_payload.
	PayloadSizes []int `json:"payloadSizes"`
}

// SubmitCalldata posts one chunk of random data as calldata.
type SubmitCalldata struct {
	PayloadSize int `json:"payloadSize"`
}

// Finalize finalizes everything submitted since the previous finalization.
type Finalize struct {
	Blocks            uint64 `json:"blocks"`
	TimestampDelta    uint64 `json:"timestampDelta"`
	L1L2Messages      uint64 `json:"l1L2Messages"`
	ProcessedFtx      uint64 `json:"processedFtx"`
	L2L1TreeDepth     uint64 `json:"l2L1TreeDepth"`
	L2L1Roots         int    `json:"l2L1Roots"`
	FilteredAddresses int    `json:"filteredAddresses"`
	ProgramVKs        int    `json:"programVks"`
	// MessagingBlocksOffsets are the offsets, from the parent block, of the
	// blocks that sent L2-to-L1 messages.
	MessagingBlocksOffsets []uint16 `json:"l2MessagingBlocksOffsets"`
	// FinalCarryOverTailBytes are the bytes at the tail of the last chunk
	// left for the next finalization: 0 unless that chunk is shared.
	FinalCarryOverTailBytes uint64 `json:"finalCarryOverTailBytes"`
}

func readScenario(path string) (Scenario, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return Scenario{}, err
	}
	var s Scenario
	if err := json.Unmarshal(raw, &s); err != nil {
		return Scenario{}, fmt.Errorf("decoding %s: %w", path, err)
	}
	for i, st := range s.Steps {
		n := 0
		for _, set := range []bool{st.SubmitBlobs != nil, st.SubmitCalldata != nil, st.Finalize != nil} {
			if set {
				n++
			}
		}
		if n != 1 {
			return Scenario{}, fmt.Errorf("%s: step %d must set exactly one of submitBlobs, submitCalldata, finalize", path, i)
		}
	}
	return s, nil
}
