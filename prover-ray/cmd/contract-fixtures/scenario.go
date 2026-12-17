package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
)

// Limits of the blob encoding (rollup_spec rollup.py): a payload and its 0xff
// terminal fill 4096 elements of 254 bits, so a blob carries at most
// blobPayloadCapacity payload bytes, and at most one byte fewer can be left
// over for the next finalization.
const (
	blobPayloadCapacity = 4096*254/8 - 1
	maxCarryOverTail    = blobPayloadCapacity - 1
)

// Scenario is an ordered list of L1 calls to write fixtures for: data
// submissions, each folded into the data rolling hash, and finalizations, each
// covering what was submitted since the previous one. Every value the contract
// checks for continuity is carried from step to step; a scenario gives only
// the start and the shape of each step.
type Scenario struct {
	// Description says what the scenario tests and which contract rule. It is
	// printed when the tool runs.
	Description string `json:"description"`
	// Seed makes every made-up value, so every fixture byte except the proof,
	// the same on every run.
	Seed        int64       `json:"seed"`
	ChainConfig ChainConfig `json:"chainConfig"`
	Start       Start       `json:"start"`
	Steps       []Step      `json:"steps"`
}

// ChainConfig is rollup_spec block.ChainConfig, whose hash the verifier and
// the guests bind to.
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

// Start is the last finalized state the scenario builds on. The data position
// is always genesis: rolling hash 0x0, anchored, no tail (as the contract's
// initializer sets it).
type Start struct {
	BlockNumber    uint64 `json:"blockNumber"`
	BlockTimestamp uint64 `json:"blockTimestamp"`
	// BlockHash must be non-zero: the contract's initializer rejects zero.
	BlockHash          hash32 `json:"blockHash"`
	L1L2RollingHash    hash32 `json:"l1L2RollingHash"`
	L1L2MessageNumber  uint64 `json:"l1L2MessageNumber"`
	FtxRollingHash     hash32 `json:"ftxRollingHash"`
	ProcessedFtxNumber uint64 `json:"processedFtxNumber"`
}

// Step is exactly one of a blob submission, a calldata submission or a
// finalization, with why it is in the scenario.
type Step struct {
	Why            string          `json:"why"`
	SubmitBlobs    *SubmitBlobs    `json:"submitBlobs,omitempty"`
	SubmitCalldata *SubmitCalldata `json:"submitCalldata,omitempty"`
	Finalize       *Finalize       `json:"finalize,omitempty"`
}

// SubmitBlobs is one transaction posting one blob per payload size.
type SubmitBlobs struct {
	// PayloadSizes are how many random payload bytes each blob carries, one entry per blob.
	// All but the last must be full: a rollup reads a blob's stream into the next blob only
	// after a full payload (rollup_spec verify_da_chunks).
	PayloadSizes []int `json:"payloadSizes"`
}

// SubmitCalldata is one transaction posting random data as calldata.
type SubmitCalldata struct {
	PayloadSize int `json:"payloadSize"`
}

// Finalize finalizes the blocks of its rollups, ending in the last chunk of a
// submission transaction: the latest one, or the one at EndsAtStep.
type Finalize struct {
	// EndsAtStep is the index of the submission step whose transaction the
	// finalization ends in. Unset: the latest submission so far.
	EndsAtStep *int `json:"endsAtStep,omitempty"`
	// FinalCarryOverTailBytes are the payload bytes of that transaction's last
	// chunk left for the next finalization: 0 unless that chunk is a shared
	// blob.
	FinalCarryOverTailBytes uint64 `json:"finalCarryOverTailBytes"`
	// L1L2Messages is how many L1→L2 messages this finalization anchors.
	L1L2Messages uint64 `json:"l1L2Messages"`
	// ProcessedFtx is how many forced transactions it processes, at most
	// one per block: each gets the deadline of a distinct block in its range.
	ProcessedFtx uint64 `json:"processedFtx"`
	// Rollups are the rollup proofs the aggregation guest verifies, in order.
	Rollups []Rollup `json:"rollups"`
}

// Rollup is one made-up rollup proof the aggregation guest verifies.
type Rollup struct {
	Blocks uint64 `json:"blocks"`
	// L2L1Messages is how many L2→L1 messages its blocks send.
	L2L1Messages int `json:"l2L1Messages"`
	// MessagingBlocks are the blocks that send them, counted from 1 within
	// the rollup, strictly increasing.
	MessagingBlocks   []uint16 `json:"messagingBlocks"`
	FilteredAddresses int      `json:"filteredAddresses"`
}

func readScenario(path string) (Scenario, error) {
	raw, err := os.ReadFile(path) //nolint:gosec // G304: the scenario path is the tool's input
	if err != nil {
		return Scenario{}, err
	}
	var s Scenario
	if err := json.Unmarshal(raw, &s); err != nil {
		return Scenario{}, fmt.Errorf("decoding %s: %w", path, err)
	}
	if err := s.check(); err != nil {
		return Scenario{}, fmt.Errorf("%s: %w", path, err)
	}
	return s, nil
}

// Errors for scenarios the tool refuses: every fixture it writes must be one
// the contract has to accept, so a failing contract test means a real bug.
var (
	errNoDescription   = errors.New("a scenario and each of its steps need a description")
	errStepKind        = errors.New("a step sets exactly one of submitBlobs, submitCalldata, finalize")
	errStartBlockHash  = errors.New("the start block hash must be non-zero: the contract's initializer rejects zero")
	errPayloadSize     = fmt.Errorf("a payload size must be in [1, %d]", blobPayloadCapacity)
	errBlobNotFull     = errors.New("every blob but the last of a transaction must carry a full payload")
	errNoRollup        = errors.New("a finalization needs at least one rollup")
	errNoBlocks        = errors.New("a rollup covers at least one block")
	errMessagingBlocks = errors.New("messaging blocks must be strictly increasing within [1, blocks]")
	errMessageCount    = errors.New("each messaging block sends at least one message, and messages need a messaging block")
	errTailTooLarge    = fmt.Errorf("a carry-over tail must be in [0, %d]", maxCarryOverTail)
	errEndsAtStep      = errors.New("endsAtStep must name an earlier submission step")
	errFtxCount        = errors.New("a finalization processes at most one forced transaction per block")
)

// check refuses the scenarios whose fixtures the contract could reject. The
// rules that depend on generated data (the end of a finalization, tail
// progression) are checked while generating.
func (s Scenario) check() error {
	if s.Description == "" {
		return errNoDescription
	}
	if s.Start.BlockHash == (hash32{}) {
		return errStartBlockHash
	}
	for i, st := range s.Steps {
		if err := st.check(s.Steps[:i]); err != nil {
			return fmt.Errorf("step %d: %w", i, err)
		}
	}
	return nil
}

func (st Step) check(before []Step) error {
	if st.Why == "" {
		return errNoDescription
	}
	kinds := 0
	for _, set := range []bool{st.SubmitBlobs != nil, st.SubmitCalldata != nil, st.Finalize != nil} {
		if set {
			kinds++
		}
	}
	if kinds != 1 {
		return errStepKind
	}
	switch {
	case st.SubmitBlobs != nil:
		sizes := st.SubmitBlobs.PayloadSizes
		if len(sizes) == 0 {
			return errPayloadSize
		}
		for i, n := range sizes {
			if n < 1 || n > blobPayloadCapacity {
				return errPayloadSize
			}
			if i < len(sizes)-1 && n != blobPayloadCapacity {
				return errBlobNotFull
			}
		}
	case st.SubmitCalldata != nil:
		if st.SubmitCalldata.PayloadSize < 1 {
			return errPayloadSize
		}
	default:
		return st.Finalize.check(before)
	}
	return nil
}

// check refuses a finalization step that no rollup proof could cover, using
// only the scenario file; before is the steps ahead of it. It needs at least
// one rollup, each of at least one block; messaging blocks strictly
// increasing within the rollup, and messages only in messaging blocks; a
// carry-over tail within maxCarryOverTail; at most one forced transaction per
// block; and an endsAtStep, if set, naming an earlier submission step. Whether
// the tail fits the blob it ends in is checked while generating (endPosition).
func (f Finalize) check(before []Step) error {
	if len(f.Rollups) == 0 {
		return errNoRollup
	}
	for _, r := range f.Rollups {
		if r.Blocks == 0 {
			return errNoBlocks
		}
		prev := uint16(0)
		for _, b := range r.MessagingBlocks {
			if b <= prev || uint64(b) > r.Blocks {
				return errMessagingBlocks
			}
			prev = b
		}
		if r.L2L1Messages < len(r.MessagingBlocks) || (r.L2L1Messages > 0) != (len(r.MessagingBlocks) > 0) {
			return errMessageCount
		}
	}
	if f.FinalCarryOverTailBytes > maxCarryOverTail {
		return errTailTooLarge
	}
	var blocks uint64
	for _, r := range f.Rollups {
		blocks += r.Blocks
	}
	if f.ProcessedFtx > blocks {
		return errFtxCount
	}
	if f.EndsAtStep != nil {
		i := *f.EndsAtStep
		if i < 0 || i >= len(before) || before[i].Finalize != nil {
			return errEndsAtStep
		}
	}
	return nil
}
