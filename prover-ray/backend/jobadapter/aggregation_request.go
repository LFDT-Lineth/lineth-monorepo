package jobadapter

import (
	"encoding/json"
	"fmt"
)

const (
	decodeAggregationOp = "DecodeAggregationRequest"

	rollupProofsKey                      = "rollupProofs"
	programVksKey                        = "programVks"
	finalSharedBlobCarryOverTailBytesKey = "finalSharedBlobCarryOverTailBytes"
)

// EmbeddedRollupProof is one rollupProof an aggregation request carries for the
// guest to verify. ProgramVk is the rollup proof's own verifying-key hash.
// GuestOutput is the rollup guest output (hash || frame).
type EmbeddedRollupProof struct {
	Proof            []byte
	StartBlockNumber uint64
	GuestOutput      []byte
	ProgramVk        []byte
}

// AggregationRequest is a decoded getZkRollupAggregationProofV1 request: the
// flat list of rollup proofs the guest verifies. There is no chainId.
type AggregationRequest struct {
	ProgramVk    []byte
	RollupProofs []EmbeddedRollupProof
}

// DecodeAggregationRequest parses a getZkRollupAggregationProofV1 request and
// validates its shape. Like the rollup decoder, it builds no guest input bytes.
func DecodeAggregationRequest(data []byte) (*AggregationRequest, error) {
	const op = decodeAggregationOp

	var env map[string]json.RawMessage
	if err := json.Unmarshal(data, &env); err != nil {
		return nil, decErrf(op, "parsing JSON: %w", err)
	}

	guestProgramID, err := getFixedHex(env, guestProgramIDKey, op, "", programVkByteSize)
	if err != nil {
		return nil, err
	}

	proofRequest, err := getObject(env, proofRequestKey, op, "")
	if err != nil {
		return nil, err
	}

	rollupProofsRaw, err := getArray(proofRequest, rollupProofsKey, op, "proofRequest.")
	if err != nil {
		return nil, err
	}
	if len(rollupProofsRaw) == 0 {
		return nil, decErrf(op, "proofRequest.%s must be a non-empty array", rollupProofsKey)
	}

	proofs := make([]EmbeddedRollupProof, len(rollupProofsRaw))
	for i, raw := range rollupProofsRaw {
		p, err := decodeEmbeddedRollupProof(raw, op, fmt.Sprintf("proofRequest.rollupProofs[%d].", i))
		if err != nil {
			return nil, err
		}
		proofs[i] = p
	}

	return &AggregationRequest{ProgramVk: guestProgramID, RollupProofs: proofs}, nil
}

func decodeEmbeddedRollupProof(raw json.RawMessage, op, ctx string) (EmbeddedRollupProof, error) {
	obj, err := objectOf(raw, op, trimDot(ctx))
	if err != nil {
		return EmbeddedRollupProof{}, err
	}
	proof, err := getHexBytes(obj, proofKey, op, ctx)
	if err != nil {
		return EmbeddedRollupProof{}, err
	}
	startBlockNumber, err := getU64(obj, startBlockNumberKey, op, ctx)
	if err != nil {
		return EmbeddedRollupProof{}, err
	}
	guestOutput, err := getHexBytes(obj, guestOutputKey, op, ctx)
	if err != nil {
		return EmbeddedRollupProof{}, err
	}
	programVk, err := getFixedHex(obj, programVkKey, op, ctx, programVkByteSize)
	if err != nil {
		return EmbeddedRollupProof{}, err
	}
	return EmbeddedRollupProof{
		Proof:            proof,
		StartBlockNumber: startBlockNumber,
		GuestOutput:      guestOutput,
		ProgramVk:        programVk,
	}, nil
}
