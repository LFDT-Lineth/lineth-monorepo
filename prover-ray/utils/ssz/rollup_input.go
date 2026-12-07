package ssz

import (
	"fmt"
	"slices"
)

// This file encodes the rollup guest input (schema 0x0004), as
// rollup_spec/rollup_ssz.py::encode_rollup_input.

// rollupInputSchemaID is the big-endian schema id of the rollup input.
var rollupInputSchemaID = []byte{0x00, 0x04}

// ConflationWitness is one conflation: the RLP blocks its paired proof attests.
type ConflationWitness struct {
	BlockRlps [][]byte
}

// ChunkWitness is one touched chunk: its L1-anchored binding hash, kind, and
// serialized bytes. For a calldata chunk CalldataBytes is set and BlobBytes,
// KZGCommitment and KZGProof are empty; for a blob chunk BlobBytes is set,
// CalldataBytes is empty, and KZGCommitment and KZGProof are the 48-byte
// commitment of BlobBytes and its EIP-4844 blob proof.
type ChunkWitness struct {
	ChunkHash     [32]byte
	IsCalldata    bool
	BlobBytes     []byte
	CalldataBytes []byte
	KZGCommitment []byte
	KZGProof      []byte
}

// L2ExecutionProof is an l2-execution proof the rollup guest verifies under
// ProgramVk. PublicInputsSSZ is the SSZ of its public inputs, encoded as is.
type L2ExecutionProof struct {
	PublicInputsSSZ  []byte
	StartBlockNumber uint64
	Proof            []byte
	ProgramVk        [32]byte
}

// RollupInput is the rollup guest input. ParentBlobDataRollingHash is optional.
type RollupInput struct {
	ParentDataRollingHash              [32]byte
	ParentSharedBlobCarryOverTailBytes uint64
	ChainID                            uint64
	Conflations                        []ConflationWitness
	Chunks                             []ChunkWitness
	L2ExecutionProofs                  []L2ExecutionProof
	ParentBlobDataRollingHash          *[32]byte
}

// EncodeRollupInput encodes in as 0x0004 || SSZ(RollupProofPrivateInput).
func EncodeRollupInput(in RollupInput) ([]byte, error) {
	conflations, err := encodeList(in.Conflations, encodeConflationWitness)
	if err != nil {
		return nil, fmt.Errorf("rollup input conflations: %w", err)
	}
	chunks, err := encodeList(in.Chunks, encodeChunkWitness)
	if err != nil {
		return nil, fmt.Errorf("rollup input chunks: %w", err)
	}
	proofs, err := encodeList(in.L2ExecutionProofs, encodeL2ExecutionProof)
	if err != nil {
		return nil, fmt.Errorf("rollup input l2-execution proofs: %w", err)
	}
	// An optional hash is a list of at most one hash.
	var parentBlob []byte
	if in.ParentBlobDataRollingHash != nil {
		parentBlob = in.ParentBlobDataRollingHash[:]
	}
	body, err := sszContainer(
		fixed(in.ParentDataRollingHash[:]),
		fixed(sszUint64(in.ParentSharedBlobCarryOverTailBytes)),
		fixed(sszUint64(in.ChainID)),
		variable(conflations),
		variable(chunks),
		variable(proofs),
		variable(parentBlob),
	)
	if err != nil {
		return nil, fmt.Errorf("rollup input: %w", err)
	}
	return append(slices.Clone(rollupInputSchemaID), body...), nil
}

// encodeList encodes an SSZ list of variable-size elements.
func encodeList[T any](elems []T, encode func(T) ([]byte, error)) ([]byte, error) {
	encoded := make([][]byte, len(elems))
	for i, e := range elems {
		var err error
		if encoded[i], err = encode(e); err != nil {
			return nil, fmt.Errorf("element %d: %w", i, err)
		}
	}
	return sszListVariable(encoded)
}

func encodeConflationWitness(c ConflationWitness) ([]byte, error) {
	blockRlps, err := sszListVariable(c.BlockRlps)
	if err != nil {
		return nil, err
	}
	return sszContainer(variable(blockRlps))
}

func encodeChunkWitness(c ChunkWitness) ([]byte, error) {
	isCalldata := []byte{0}
	if c.IsCalldata {
		isCalldata[0] = 1
	}
	return sszContainer(
		fixed(c.ChunkHash[:]),
		fixed(isCalldata),
		variable(c.BlobBytes),
		variable(c.CalldataBytes),
		variable(c.KZGCommitment),
		variable(c.KZGProof),
	)
}

func encodeL2ExecutionProof(p L2ExecutionProof) ([]byte, error) {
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
