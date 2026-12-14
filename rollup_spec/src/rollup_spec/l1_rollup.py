from dataclasses import dataclass, field
from typing import Dict, List, Set

from ethereum.crypto.hash import Hash32, keccak256
from ethereum.state import Address
from ethereum_types.numeric import U64
from py_ecc.optimized_bn128 import curve_order

from .l2_execution import ZERO_HASH
from .rollup import DataRollingHashWitness


# Order of the BN254 scalar field, defined in EIP-196 and EIP-197. The L1 verifier checks the final SNARK with the precompiles of EIP-196
# and EIP-197. A public input of the final SNARK is an element of this field, so a 32-byte value is
# read as a big-endian number and reduced modulo it.
SNARK_SCALAR_FIELD = curve_order


def _encode_carry_over_tail_bytes(carry_over_tail_bytes: int) -> bytes:
    """32-byte big-endian encoding of a blob tail byte count, matching how the
    L1 contract ABI-packs a `uint256` into a keccak256 preimage."""
    return carry_over_tail_bytes.to_bytes(32, "big")


@dataclass
class PlonkVerifier:
    """
    Model of the on-chain `IPlonkVerifier` interface (see
    `contracts/src/verifiers/interfaces/IPlonkVerifier.sol`).

    The chain-configuration preimage (the `ChainConfig.hash` words, §2.1)
    is passed to the verifier at deploy time as a
    `ChainConfigurationParameter[]` array of named bytes32 values; the
    constructor hashes those values and stores ONLY the digest in
    `bytes32 immutable CHAIN_CONFIGURATION`, then emits the full preimage in the
    `ChainConfigurationSet` event. The L1 `LinethRollupBase` reads the
    digest at finalization time via `getChainConfiguration()`; changing
    the chain configuration requires deploying a new verifier and pointing
    the rollup at it via `setVerifierAddress`. The preimage is therefore
    auditable on-chain (via the deploy event + the verifier's constructor
    args) but is not held in any contract's runtime storage.
    """
    chain_configuration_hash: Hash32

    def get_chain_configuration(self) -> Hash32:
        return self.chain_configuration_hash


@dataclass
class LinethRollupState:
    """
    L1 `LinethRollup` storage relevant to proof finalization.

    Note that `dynamicChainConfigHash` is NOT a field of this state — it
    lives in the verifier as an immutable bytes32, and is read via
    `verifier.get_chain_configuration()` (modelled by the `PlonkVerifier`
    field below).

    `current_finalized_position_commitment` is the enforced-boundary variant
    (§3.6, §8 Q2): `keccak256(endDataRollingHash || _encode_carry_over_tail_bytes(finalSharedBlobCarryOverTailBytes))`, sealed
    into the same slot that used to hold a plain shnarf — zero additional
    storage. The next finalization supplies the parent `(data_rolling_hash, carry_over_tail_bytes)` pair
    as calldata (`finalize_rollup`'s `parent_data_rolling_hash`/`parent_shared_blob_carry_over_tail_bytes` params); the
    contract verifies the preimage against this commitment before checking
    exact continuity.
    """
    current_finalized_position_commitment: Hash32
    current_finalized_last_block_hash: Hash32
    current_l2_block_number: U64
    current_l2_block_timestamp: U64
    current_finalized_l1_l2_bridge_rolling_hash: Hash32
    current_finalized_l1_l2_bridge_rolling_hash_message_number: U64
    current_finalized_ftx_rolling_hash: Hash32
    current_finalized_processed_ftx_number: U64
    verifier: PlonkVerifier
    l1_l2_rolling_hashes: Dict[U64, Hash32] = field(default_factory=dict)
    ftx_rolling_hashes: Dict[U64, Hash32] = field(default_factory=dict)
    ftx_deadlines: Dict[U64, U64] = field(default_factory=dict)
    sanctioned_addresses: Set[Address] = field(default_factory=set)
    # Anchor storage (§3.6): a plain set of anchored dataRollingHash values. Execution
    # continuity no longer travels with the DA accumulator (§2.4), so there
    # is no per-dataRollingHash lastBlockHash to track anymore — just membership.
    anchored_data_rolling_hashes: Set[Hash32] = field(default_factory=set)
    l2_merkle_roots_depths: Dict[Hash32, int] = field(default_factory=dict)
    # Security-council-managed program VKs approved for finalization, one set per role (§2.6).
    # Inner guests (l2-execution and rollup): the proof commits their VKs in `program_vks`.
    approved_program_vks: Set[Hash32] = field(default_factory=set)
    # The rollup-aggregation guest: its VK is the second public input of the final SNARK.
    approved_aggregation_program_vks: Set[Hash32] = field(default_factory=set)


@dataclass
class FinalizationPublicInput:
    """Final aggregation PI. `program_vks` are the VKs of the inner guest programs verified beneath
    the proof (l2-execution and rollup); L1 checks them against `approved_program_vks`. The
    aggregation guest's own VK is the second public input of the final SNARK."""
    end_block_number: U64
    end_block_timestamp: U64
    end_l1_l2_bridge_rolling_hash: Hash32
    end_l1_l2_bridge_rolling_hash_message_number: U64
    dynamic_chain_config_hash: Hash32
    parent_ftx_rolling_hash: Hash32
    parent_ftx_number: U64
    end_ftx_rolling_hash: Hash32
    end_processed_ftx_number: U64
    parent_data_rolling_hash: Hash32
    end_data_rolling_hash: Hash32
    parent_block_hash: Hash32
    end_block_hash: Hash32
    parent_shared_blob_carry_over_tail_bytes: int
    final_shared_blob_carry_over_tail_bytes: int
    l2_l1_tree_depth: int
    l2_l1_roots: List[Hash32] = field(default_factory=list)
    filtered_addresses: List[Address] = field(default_factory=list)
    program_vks: List[Hash32] = field(default_factory=list)
    l2_messaging_blocks_offsets: List[int] = field(default_factory=list)


@dataclass
class FinalizationSubmission:
    """
    The rollup-aggregation guest output as submitted to the L1 finalization
    call. It is the guest output plus the `proof` bytes: the
    `public_inputs` tuple. L2-to-L1 roots and filtered addresses are bound
    directly in the public inputs.

    Guest/prover boundary: the aggregation guest emits `public_inputs`; `proof`
    is attached by the zkVM/prover layer above and is a placeholder (`b""`) in
    this reference (see `run_rollup_aggregation_guest`).
    `public_inputs.l2_messaging_blocks_offsets` is bound inside the PI and emitted by L1.

    The combined program-VK list lives inside `public_inputs.program_vks`, binding
    its order to the proof. L1 checks every VK against `approved_program_vks`.
    """
    public_inputs: FinalizationPublicInput
    proof: bytes


def compute_public_input(pi: FinalizationPublicInput) -> Hash32:
    """The hash the L1 contract computes in `_computePublicInput` before reducing it modulo the
    field: keccak256 of 20 ABI words, each 32 bytes (a `uint` is big-endian, a hash is itself, a list
    is the keccak256 of its elements; filtered addresses are left-padded to a word and offsets are
    2 bytes big-endian), in the order of the code below."""
    def word(value: int) -> bytes:
        return int(value).to_bytes(32, "big")

    words = [
        pi.parent_block_hash,
        pi.end_block_hash,
        word(pi.end_block_timestamp),
        word(pi.end_block_number),
        pi.end_l1_l2_bridge_rolling_hash,
        word(pi.end_l1_l2_bridge_rolling_hash_message_number),
        pi.parent_ftx_rolling_hash,
        pi.end_ftx_rolling_hash,
        word(pi.parent_ftx_number),
        word(pi.end_processed_ftx_number),
        word(pi.l2_l1_tree_depth),
        pi.parent_data_rolling_hash,
        pi.end_data_rolling_hash,
        word(pi.parent_shared_blob_carry_over_tail_bytes),
        word(pi.final_shared_blob_carry_over_tail_bytes),
        keccak256(b"".join(pi.l2_l1_roots)),
        pi.dynamic_chain_config_hash,
        keccak256(b"".join(bytes(12) + bytes(address) for address in pi.filtered_addresses)),
        keccak256(b"".join(pi.program_vks)),
        keccak256(b"".join(offset.to_bytes(2, "big") for offset in pi.l2_messaging_blocks_offsets)),
    ]
    return keccak256(b"".join(bytes(w) for w in words))


def snark_public_inputs(public_input_hash: Hash32, aggregation_program_vk: Hash32) -> List[int]:
    """The two public inputs L1 passes to the final SNARK verifier, each 32 bytes read as a
    big-endian number and reduced modulo the scalar field:

    0. the public-input hash of `compute_public_input`, which the aggregation guest outputs;
    1. the program VK of the aggregation guest that produced the proof.

    The proof binds both: it verifies only for the guest output and the program VK it was made with."""
    return [
        int.from_bytes(public_input_hash, "big") % SNARK_SCALAR_FIELD,
        int.from_bytes(aggregation_program_vk, "big") % SNARK_SCALAR_FIELD,
    ]


def anchor_chunk_submission(
    state: LinethRollupState,
    parent_data_rolling_hash: Hash32,
    chunk_hash: Hash32,
) -> Hash32:
    """
    Anchor one submitted chunk (§3.6): fold `chunk_hash` into the dataRollingHash chain
    and record the result as anchored. Called once per chunk in a submission
    transaction (`submitBlobs(bytes32 _parentDataRollingHash, bytes32 _finalDataRollingHash)` folds
    `blobhash(i)` for each `i` this same way on-chain; the caller loops over
    multiple chunks in one submission itself).
    """
    end_data_rolling_hash = DataRollingHashWitness(parent_data_rolling_hash, chunk_hash).hash()
    state.anchored_data_rolling_hashes.add(end_data_rolling_hash)
    return end_data_rolling_hash


def finalize_rollup(
    state: LinethRollupState,
    submission: FinalizationSubmission,
    aggregation_program_vk: Hash32,
    parent_data_rolling_hash: Hash32,
    parent_shared_blob_carry_over_tail_bytes: int,
) -> bytes:
    """
    `aggregation_program_vk` is the program VK of the aggregation guest that produced the proof, the
    `programVk` of the aggregation response, supplied as calldata. L1 accepts it only from
    `approved_aggregation_program_vks` and passes it to the verifier as the second public input.

    `parent_data_rolling_hash` / `parent_shared_blob_carry_over_tail_bytes` are the previously-finalized end boundary,
    supplied as calldata so the contract can open the stored position
    commitment (§3.6, enforced variant) — the caller reads them from the
    prior finalization's event/return value rather than the contract storing
    them in the clear.
    """
    pi = submission.public_inputs

    # Checked before the proof: the public-input hash packs each offset into 2 bytes.
    previous_messaging_offset = 0
    finalized_block_count = int(pi.end_block_number) - int(state.current_l2_block_number)
    for offset in pi.l2_messaging_blocks_offsets:
        if (
            type(offset) is not int
            or not previous_messaging_offset < offset <= finalized_block_count
            or offset > 0xFFFF
        ):
            raise Exception("invalid finalized messaging block offset")
        previous_messaging_offset = offset
    if aggregation_program_vk not in state.approved_aggregation_program_vks:
        raise Exception("aggregation program VK is not approved")
    for program_vk in pi.program_vks:
        if program_vk not in state.approved_program_vks:
            raise Exception("program VK is not approved")
    if not verify_rollup_aggregation_snark(submission.proof, snark_public_inputs(compute_public_input(pi), aggregation_program_vk)):
        raise Exception("invalid rollup-aggregation proof")
    if keccak256(parent_data_rolling_hash + _encode_carry_over_tail_bytes(parent_shared_blob_carry_over_tail_bytes)) != state.current_finalized_position_commitment:
        raise Exception("parentDataRollingHash/parentSharedBlobCarryOverTailBytes do not match the finalized position commitment")
    if pi.parent_data_rolling_hash != parent_data_rolling_hash:
        raise Exception("parentDataRollingHash does not match the finalized position")
    if pi.parent_shared_blob_carry_over_tail_bytes != parent_shared_blob_carry_over_tail_bytes:
        raise Exception("parentSharedBlobCarryOverTailBytes does not match the finalized position")
    if pi.end_data_rolling_hash not in state.anchored_data_rolling_hashes:
        raise Exception("endDataRollingHash was not anchored by a chunk submission")
    if pi.parent_block_hash != state.current_finalized_last_block_hash:
        raise Exception("parentBlockHash does not match the currently finalized block hash")
    rolling_hash_number = pi.end_l1_l2_bridge_rolling_hash_message_number
    if rolling_hash_number == 0:
        if pi.end_l1_l2_bridge_rolling_hash != ZERO_HASH:
            raise Exception("L1-to-L2 rolling hash must be zero when no message number is anchored")
    else:
        if rolling_hash_number <= state.current_finalized_l1_l2_bridge_rolling_hash_message_number:
            raise Exception("L1-to-L2 rolling hash message number must increase")
        if state.l1_l2_rolling_hashes.get(rolling_hash_number) != pi.end_l1_l2_bridge_rolling_hash:
            raise Exception("L1-to-L2 rolling hash does not match L1 storage")
    if pi.dynamic_chain_config_hash != state.verifier.get_chain_configuration():
        # The verifier holds the chain-configuration hash as an immutable
        # bytes32 set at its deploy time; the full preimage (§2.1) is
        # auditable via the `ChainConfigurationSet` event the verifier
        # emitted at deploy.
        raise Exception("dynamic chain config hash mismatch")
    if pi.parent_ftx_rolling_hash != state.current_finalized_ftx_rolling_hash:
        raise Exception("FTX rolling hash continuity mismatch")
    if pi.parent_ftx_number != state.current_finalized_processed_ftx_number:
        raise Exception("processed FTX number continuity mismatch")
    if pi.end_processed_ftx_number < state.current_finalized_processed_ftx_number:
        raise Exception("endProcessedFtxNumber cannot decrease")
    if _ftx_rolling_hash_at(state, pi.end_processed_ftx_number) != pi.end_ftx_rolling_hash:
        raise Exception("FTX rolling hash does not match L1 storage")

    _check_forced_transaction_deadlines(
        state,
        pi.end_block_number,
        pi.end_processed_ftx_number,
    )

    for root in pi.l2_l1_roots:
        state.l2_merkle_roots_depths[root] = pi.l2_l1_tree_depth

    for address in pi.filtered_addresses:
        if address not in state.sanctioned_addresses:
            raise Exception("filtered address is not sanctioned")

    state.current_finalized_position_commitment = keccak256(
        pi.end_data_rolling_hash + _encode_carry_over_tail_bytes(pi.final_shared_blob_carry_over_tail_bytes)
    )
    state.current_finalized_last_block_hash = pi.end_block_hash
    state.current_l2_block_number = pi.end_block_number
    state.current_l2_block_timestamp = pi.end_block_timestamp
    if rolling_hash_number != 0:
        state.current_finalized_l1_l2_bridge_rolling_hash = pi.end_l1_l2_bridge_rolling_hash
        state.current_finalized_l1_l2_bridge_rolling_hash_message_number = rolling_hash_number
    state.current_finalized_ftx_rolling_hash = pi.end_ftx_rolling_hash
    state.current_finalized_processed_ftx_number = pi.end_processed_ftx_number

    return b"".join(offset.to_bytes(2, "big") for offset in pi.l2_messaging_blocks_offsets)


def verify_rollup_aggregation_snark(proof: bytes, public_inputs: List[int]) -> bool:
    """Stand-in for the generated verifier contract: `public_inputs` are the two field elements of
    `snark_public_inputs`."""
    return True


verify_aggregation_snark = verify_rollup_aggregation_snark


def _ftx_rolling_hash_at(state: LinethRollupState, ftx_number: U64) -> Hash32:
    if ftx_number == state.current_finalized_processed_ftx_number:
        return state.current_finalized_ftx_rolling_hash
    if ftx_number not in state.ftx_rolling_hashes:
        raise Exception("missing FTX rolling hash for forced transaction number")
    return state.ftx_rolling_hashes[ftx_number]


def _check_forced_transaction_deadlines(
    state: LinethRollupState,
    end_block_number: U64,
    last_processed_ftx_number: U64,
) -> None:
    for ftx_number, deadline in state.ftx_deadlines.items():
        if deadline <= end_block_number and ftx_number > last_processed_ftx_number:
            raise Exception("cannot finalize past an unprocessed forced transaction deadline")
