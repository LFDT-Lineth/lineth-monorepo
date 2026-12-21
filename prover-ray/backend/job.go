package backend

import (
	"fmt"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/conglomeration"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/targets"
)

// ProofType identifies which guest program to use for a proof request.
type ProofType string

const (
	// ProofTypeL2Execution proves a range of L2 blocks using the
	// l2-execution guest ELF (riscv-guests/l2_execution/).
	ProofTypeL2Execution ProofType = "l2-execution"

	// ProofTypeRollup proves the compression / data-availability stage
	// (getZkRollupProofV1). "rollup" matches rollup_spec.
	ProofTypeRollup ProofType = "rollup"

	// ProofTypeRollupAggregation proves the aggregation stage
	// (getZkRollupAggregationProofV1).
	ProofTypeRollupAggregation ProofType = "rollup-aggregation"
)

// Target returns the external verifier target for proofs of type t.
func (t ProofType) Target() (targets.Target, error) {
	switch t {
	case ProofTypeL2Execution, ProofTypeRollup:
		return targets.Zig, nil
	case ProofTypeRollupAggregation:
		return targets.Gnark, nil
	default:
		return "", fmt.Errorf("no verifier target for proof type %q", t)
	}
}

// Job is the normalized input to [Core.Prove], after request delivery and
// protocol-specific translation have already happened.
type Job struct {
	// ID is an opaque identifier used to correlate the Result.
	ID string

	// Type selects any proof-type-specific processing.
	Type ProofType

	// GuestProgramID is the Program ID (keccak256 of the guest ELF) of the guest
	// to run, from the request's guestProgramId.
	GuestProgramID [32]byte

	// StartBlock and EndBlock identify the block range covered by Payload.
	// Single-block jobs set both to the same block number. Rollup and
	// aggregation jobs set only StartBlock, except a dev-mock aggregation job,
	// whose EndBlock comes from the request metadata.
	StartBlock uint64
	EndBlock   uint64

	// Payload is the raw guest input carried into the RISC-V guest data section.
	// [Core.Prove] passes these bytes through [decodePayload], and the guest
	// data-section builder prepends the [u64 LE len] prefix the guest reads at
	// _in_start. Callers supply the guest bytes only and must not add the length
	// prefix themselves.
	//
	// For L2 execution jobs, Payload is the framed StatelessInput in full: the
	// 0x0001 schema id followed by the SSZ StatelessInput, exactly the output of
	// utils/ssz.EncodeStatelessInput. full rejects jobs spanning more than one
	// block. dev-zkvm and dev-partial take the whole extended (0x0002) input of
	// utils/ssz.EncodeExtendedInput, and the guest runs the block range.
	Payload []byte

	// ShardIndexes lists the trace shards this prover proves, in any order;
	// empty proves them all. Without sharding only
	// shard 0 exists. The shard count depends on the guest input and is only
	// known after the job's fast-mode pass, so an index past the end fails the
	// job. A strict subset of the shards yields [ResultStatusNode], not a final
	// proof.
	ShardIndexes []uint
}

// ResultStatus indicates whether a prove attempt succeeded.
type ResultStatus string

const (
	ResultStatusOK     ResultStatus = "ok"
	ResultStatusFailed ResultStatus = "failed"
	// ResultStatusNode is a proof of a strict subset of the trace's shards: a
	// conglomeration node to be merged elsewhere, not a final proof.
	// ProofBytes is empty; Node and NumShards are set.
	ResultStatusNode ResultStatus = "node"
)

// AggregationPublicInputs are the rollup-aggregation guest's public inputs
// (0x0007 output), named as in the getZkRollupAggregationProofV1 response, in
// SSZ order. ProgramVKs are the program VKs of the proofs verified beneath the
// aggregation proof; the VK of the aggregation guest itself is
// [Result.ProgramVK].
type AggregationPublicInputs struct {
	EndBlockNumber                        uint64
	EndBlockTimestamp                     uint64
	EndL1L2BridgeRollingHash              [32]byte
	EndL1L2BridgeRollingHashMessageNumber uint64
	DynamicChainConfigHash                [32]byte
	ParentFtxRollingHash                  [32]byte
	ParentFtxNumber                       uint64
	EndFtxRollingHash                     [32]byte
	EndProcessedFtxNumber                 uint64
	ParentDataRollingHash                 [32]byte
	EndDataRollingHash                    [32]byte
	ParentBlockHash                       [32]byte
	EndBlockHash                          [32]byte
	ParentSharedBlobCarryOverTailBytes    uint64
	FinalSharedBlobCarryOverTailBytes     uint64
	L2L1TreeDepth                         uint64
	L2L1Roots                             [][32]byte
	FilteredAddresses                     [][20]byte
	ProgramVKs                            [][32]byte
	L2MessagingBlocksOffsets              []uint16
}

// Result is the backend's response for a completed [Job].
type Result struct {
	JobID  string
	Status ResultStatus

	// ProofBytes is the proof output for the mode. For full it is the serialized
	// wiop.Proof (wire format not yet decided); for dev-zkvm and dev-partial it
	// is a devmode proof of the guest output hash: a gnark PLONK proof in the
	// Solidity layout for an aggregation job, the image of a wiop devmode proof
	// otherwise; for dev-mock it is the mode's marker. nil when Status is not
	// ResultStatusOK.
	ProofBytes []byte

	// AggregationPublicInputs are the public inputs of an aggregation job. The
	// other jobs carry theirs in GuestOutput only.
	AggregationPublicInputs AggregationPublicInputs

	// GuestOutput is the guest's output (hash || frame) in dev-zkvm and
	// dev-partial, for the response. nil in the other modes.
	GuestOutput []byte

	// ProgramVK is the program VK in the statement of the proof, the response's
	// programVk: 8 KoalaBear limbs, 4 big-endian canonical bytes each. The
	// devmode proofs of dev-zkvm and dev-partial commit nothing, so they carry
	// a VK derived from the Program ID ([devProgramVK]); it is zero in dev-mock,
	// which has no proof. For an aggregation job these
	// bytes, read as one big-endian number mod r, are the second public input
	// of the proof on L1 ([wiop.WrapperCircuit]).
	ProgramVK [32]byte

	// VerifierHash is the VERIFIER_HASH() of the L1 verifier that checks the
	// proof of an aggregation job, the response's verifierHash. The dev modes
	// report [devVerifierHash]; full reports zero. It is zero for the other
	// jobs, whose proofs are not verified on L1.
	VerifierHash [32]byte

	// Node is the non-root conglomeration node when Status is
	// ResultStatusNode: the shard proof itself for a single requested shard,
	// a merged node otherwise. NumShards is the trace's shard count, so that
	// the party merging the nodes can tell when their coverage is complete.
	Node      *conglomeration.Node
	NumShards uint

	// Err is non-nil when Status is ResultStatusFailed.
	Err error
}
