package ssz

import (
	"fmt"
	"slices"
)

// This file encodes the rollup-aggregation guest input (schema 0x0006), as
// rollup_spec/rollup_aggregation_ssz.py::encode_aggregation_input.

// aggregationInputSchemaID is the big-endian schema id of the aggregation input.
var aggregationInputSchemaID = []byte{0x00, 0x06}

// RollupProof is a rollup proof the aggregation guest verifies under
// ProgramVk. PublicInputsSSZ is the SSZ of its public inputs, encoded as is.
type RollupProof struct {
	PublicInputsSSZ  []byte
	StartBlockNumber uint64
	Proof            []byte
	ProgramVk        [32]byte
}

// AggregationInput is the rollup-aggregation guest input.
type AggregationInput struct {
	RollupProofs []RollupProof
}

// EncodeAggregationInput encodes in as
// 0x0006 || SSZ(RollupAggregationProofPrivateInput).
func EncodeAggregationInput(in AggregationInput) ([]byte, error) {
	proofs, err := encodeList(in.RollupProofs, encodeRollupProof)
	if err != nil {
		return nil, fmt.Errorf("aggregation input rollup proofs: %w", err)
	}
	body, err := sszContainer(variable(proofs))
	if err != nil {
		return nil, fmt.Errorf("aggregation input: %w", err)
	}
	return append(slices.Clone(aggregationInputSchemaID), body...), nil
}

func encodeRollupProof(p RollupProof) ([]byte, error) {
	proof, err := sszContainer(
		variable(p.PublicInputsSSZ),
		fixed(sszUint64(p.StartBlockNumber)),
		variable(p.Proof),
	)
	if err != nil {
		return nil, err
	}
	return sszContainer(variable(proof), fixed(p.ProgramVk[:]))
}
