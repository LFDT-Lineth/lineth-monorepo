from dataclasses import dataclass, field
from typing import Dict, List, Set

from ethereum.crypto.hash import Hash32, keccak256
from ethereum.state import Address
from ethereum_types.numeric import U64

from .l2_execution import hash_address_list, hash_bytes, hash_digest_list
from .rollup import DataRollingHashWitness

ZERO_HASH32 = Hash32(b"\x00" * 32)

# BN254 scalar-field modulus (matches `MODULO_R` in `ZkEvmV2.sol`): the on-chain
# `_computePublicInput` reduces the packed keccak256 digest modulo this value.
MODULO_R = 21888242871839275222246405745257275088548364400416034343698204186575808495617

# Maximum valid tail byte count within a single EIP-4844 blob chunk (`MAX_DATA_TAIL_BYTES` on-chain:
# the blob's 254-bit-packed usable payload length, minus one). `parent_shared_blob_carry_over_tail_bytes` and
# `final_shared_blob_carry_over_tail_bytes` on finalization must lie in `[0, MAX_DATA_TAIL_BYTES]`.
# Calldata-based submissions are open-ended in length and always carry tail count 0.
MAX_DATA_TAIL_BYTES = 130046


def _u256(value: int) -> bytes:
    """Big-endian 32-byte word, as packed by the contract's assembly `mstore`s."""
    return int(value).to_bytes(32, "big")


def encode_l2_messaging_blocks_offsets(offsets: List[int]) -> bytes:
    """
    Serialize `l2MessagingBlocksOffsets` exactly as the coordinator packs the calldata
    `bytes` field: each block offset as a big-endian `uint16`, concatenated. The contract
    then binds it into `_computePublicInput` as `keccak256(abi.encodePacked(...))`.
    """
    return b"".join(int(o).to_bytes(2, "big") for o in offsets)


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

    The finalized DA stream boundary is tracked DIRECTLY and readably on-chain as the
    plain pair `current_data_rolling_hash` / `current_data_tail_bytes`
    (`currentDataRollingHash` / `currentDataTailBytes` on-chain). There is no opaque
    position commitment to open: the coordinator reads the live boundary off the contract to
    build the next submission/finalization, and finalization asserts the PI's
    `parent_data_rolling_hash` / `parent_shared_blob_carry_over_tail_bytes` equal these stored values
    exactly (the same dataRollingHash can recur at different tail counts, so both must match).

    `current_finalized_shnarf_deprecated` is the retained legacy `currentFinalizedShnarf`
    slot (the pre-upgrade contract's live finalized shnarf). It is consumed exactly once by
    `reinitialize_linea_rollup_v10` (the legacy-shnarf migration) and wiped to `ZERO_HASH32`
    there; `finalize_rollup` never reads or writes it.
    """
    current_data_rolling_hash: Hash32
    current_data_tail_bytes: int
    current_l2_block_number: U64
    current_l2_block_timestamp: U64
    current_finalized_l1_l2_bridge_rolling_hash: Hash32
    current_finalized_l1_l2_bridge_rolling_hash_message_number: U64
    current_finalized_ftx_rolling_hash: Hash32
    current_finalized_processed_ftx_number: U64
    verifier: PlonkVerifier
    current_finalized_shnarf_deprecated: Hash32 = ZERO_HASH32
    block_hashes: Dict[U64, Hash32] = field(default_factory=dict)
    l1_l2_rolling_hashes: Dict[U64, Hash32] = field(default_factory=dict)
    ftx_rolling_hashes: Dict[U64, Hash32] = field(default_factory=dict)
    ftx_deadlines: Dict[U64, U64] = field(default_factory=dict)
    sanctioned_addresses: Set[Address] = field(default_factory=set)
    # Anchor storage (§3.6): a plain set of anchored dataRollingHash values. Execution
    # continuity no longer travels with the DA accumulator (§2.4), so there
    # is no per-dataRollingHash lastBlockHash to track anymore — just membership.
    anchored_data_rolling_hashes: Set[Hash32] = field(default_factory=set)
    l2_merkle_roots_depths: Dict[Hash32, int] = field(default_factory=dict)
    # The single, combined security-council-managed approved-VK list
    # (§ProgramVK anchoring; `verifierKeys` on-chain). Exec and rollup VKs are NOT
    # distinguished on L1 — a finalization's single `public_inputs.program_vks` list is
    # checked against this one set. On-chain this is managed by `setVerifierKeys` /
    # `unsetVerifierKeys`; not modelled as a method here.
    approved_vks: Set[Hash32] = field(default_factory=set)


@dataclass
class FinalizationPublicInput:
    """
    Final aggregation PI. The dynamic lists (`l2_l1_roots`, `filtered_addresses`,
    `program_ids`, `l2_messaging_blocks_offsets`) are the calldata preimages that L1 hashes
    into `_computePublicInput`. `program_ids` is the guest/wire name for the list L1 hashes
    and checks as `verifierKeys` (the VK-to-Program-ID correspondence is WIP, see
    `rollup_aggregation._program_ids_from_verified_vks`).
    """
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
    program_ids: List[Hash32] = field(default_factory=list)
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
    `public_inputs.l2_messaging_blocks_offsets` is a proven value; L1 binds its keccak256
    (each offset serialized big-endian uint16) into the public input
    (see `compute_public_input`) and emits the exact values.

    The single combined list (§ProgramVK anchoring) lives inside
    `public_inputs.program_ids` so its order is bound to the proof; it is NOT a
    separate submission field. `finalize_rollup` checks every entry against the
    L1 `approved_vks` set (`verifierKeys` on-chain).
    """
    public_inputs: FinalizationPublicInput
    proof: bytes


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


def seed_genesis_position(
    state: LinethRollupState,
    initial_block_hash: Hash32,
    initial_l2_block_number: U64,
) -> Hash32:
    """
    Fresh-network genesis seeding (`__LinethRollup_init`, new testnets / local / CI).

    The genesis DA stream position is seeded deterministically from the genesis block
    hash — `current_data_rolling_hash = keccak256(EMPTY_HASH || initialBlockHash)` (the
    `EfficientLeftRightKeccak._efficientKeccak(EMPTY_HASH, initialBlockHash)` fold) — and
    anchored into `_dataRollingHashExists` so the first submission can chain from it.
    `current_data_tail_bytes` stays `0` (fresh-start) and
    `current_finalized_shnarf_deprecated` stays `ZERO_HASH32` (no legacy shnarf to migrate).
    The genesis block hash is also anchored into `block_hashes`.
    """
    if initial_block_hash == ZERO_HASH32:
        raise Exception("initialBlockHash cannot be the zero hash")
    genesis_data_rolling_hash = keccak256(ZERO_HASH32 + initial_block_hash)
    state.current_data_rolling_hash = genesis_data_rolling_hash
    state.current_data_tail_bytes = 0
    state.anchored_data_rolling_hashes.add(genesis_data_rolling_hash)
    state.block_hashes[initial_l2_block_number] = initial_block_hash
    return genesis_data_rolling_hash


def reinitialize_linea_rollup_v10(state: LinethRollupState) -> Hash32:
    """
    Legacy-shnarf migration (`LinethRollup.reinitializeLineaRollupV10()`, in-place upgrades).

    One-way bridge from the legacy shnarf model to the blob-spanning dataRollingHash model.
    It trusts the on-chain `current_finalized_shnarf_deprecated` slot directly (that value was
    itself the proven output of the prior contract version's `finalizeBlocks`) and reinterprets
    it as the live end dataRollingHash: the value becomes `current_data_rolling_hash`, is
    anchored into the dataRollingHash membership set so post-upgrade submissions chain from it,
    and the legacy slot is wiped to `ZERO_HASH32` (never written again). The migration runs
    exactly once per proxy (enforced on-chain by `reinitializer(10)`). On any real in-place
    upgrade the slot is never `ZERO_HASH32` (prior versions seed a genesis shnarf at
    initialization); the zero check mirrors the contract's `ZeroHashNotAllowed` guard against
    running the migration on a proxy that never held a legacy shnarf, which would otherwise
    anchor `ZERO_HASH32` as a valid parent.
    """
    migrated_data_rolling_hash = state.current_finalized_shnarf_deprecated
    if migrated_data_rolling_hash == ZERO_HASH32:
        raise Exception("ZeroHashNotAllowed: legacy finalized shnarf cannot be the zero hash")
    state.current_data_rolling_hash = migrated_data_rolling_hash
    state.anchored_data_rolling_hashes.add(migrated_data_rolling_hash)
    state.current_finalized_shnarf_deprecated = ZERO_HASH32
    return migrated_data_rolling_hash


def compute_public_input(
    submission: FinalizationSubmission,
    state: "LinethRollupState",
) -> int:
    """
    Model the contract's `_computePublicInput` (LinethRollupBase.sol) bit-for-bit: a single
    `keccak256 % MODULO_R` over one contiguous, assembly-packed memory region.

    Field order matches the contract exactly (post `parentStateRootHash` removal). The
    `FinalizationPublicInput` tuple carries a *different* logical field set/order — this
    function maps the relevant fields onto the on-chain layout. The four dynamic arrays are
    bound as keccak hashes of their packed preimages: `l2MerkleRoots` (`l2_l1_roots`),
    `filteredAddresses`, `verifierKeys` (`program_ids`), and `l2MessagingBlocksOffsets`.
    The `lastFinalizedL1RollingHash` / `lastFinalizedL1RollingHashMessageNumber` pair is not
    part of the guest PI tuple (the guest only exposes the end-of-range pair, zero when the
    range anchored nothing); on-chain it arrives in calldata and is validated against
    `currentFinalizedState`, so here it is read straight from `state`. `lastFinalizedTimestamp`
    is likewise not part of `RollupPublicInput`; the L1 contract reads it from its own
    storage, so it is modelled here as 0 (the value is irrelevant to the binding
    relationship under test).
    """
    pi = submission.public_inputs
    verifier_chain_configuration = state.verifier.get_chain_configuration()
    packed = b"".join(
        [
            pi.parent_block_hash,  # parentBlockHash
            pi.end_block_hash,  # finalBlockHash
            _u256(pi.end_block_timestamp),  # finalTimestamp
            _u256(pi.end_block_number),  # endBlockNumber
            state.current_finalized_l1_l2_bridge_rolling_hash,  # lastFinalizedL1RollingHash
            pi.end_l1_l2_bridge_rolling_hash,  # l1RollingHash
            _u256(state.current_finalized_l1_l2_bridge_rolling_hash_message_number),  # lastFinalizedL1RollingHashMessageNumber
            _u256(pi.end_l1_l2_bridge_rolling_hash_message_number),  # l1RollingHashMessageNumber
            pi.parent_ftx_rolling_hash,  # lastFinalizedForcedTransactionRollingHash
            pi.end_ftx_rolling_hash,  # finalForcedTransactionRollingHash
            _u256(pi.parent_ftx_number),  # lastFinalizedForcedTransactionNumber
            _u256(pi.end_processed_ftx_number),  # finalForcedTransactionNumber
            _u256(pi.l2_l1_tree_depth),  # l2MerkleTreesDepth
            pi.parent_data_rolling_hash,  # parentDataRollingHash
            pi.end_data_rolling_hash,  # endDataRollingHash
            _u256(pi.parent_shared_blob_carry_over_tail_bytes),  # parentSharedBlobCarryOverTailBytes
            _u256(pi.final_shared_blob_carry_over_tail_bytes),  # finalSharedBlobCarryOverTailBytes
            hash_digest_list(pi.l2_l1_roots),  # keccak256(l2MerkleRoots)
            verifier_chain_configuration,  # verifierChainConfiguration
            hash_address_list(pi.filtered_addresses),  # keccak256(filteredAddresses)
            hash_digest_list(pi.program_ids),  # keccak256(verifierKeys)
            hash_bytes(encode_l2_messaging_blocks_offsets(pi.l2_messaging_blocks_offsets)),  # keccak256(l2MessagingBlocksOffsets)
        ]
    )
    return int.from_bytes(keccak256(packed), "big") % MODULO_R


def finalize_rollup(
    state: LinethRollupState,
    submission: FinalizationSubmission,
) -> bytes:
    """
    Apply a finalized rollup range after checking the stored DA boundary and block continuity.

    Returns the exact `l2MessagingBlocksOffsets` bytes (big-endian uint16 each) that L1
    emits as `L2MessagingBlockAnchored` anchors.
    """
    pi = submission.public_inputs

    # The SNARK is verified against the public input computed from the coordinator-supplied
    # calldata (the PI tuple plus the revealed preimages). Computing it here binds
    # `l2_messaging_blocks_offsets` (and the other preimages) into the verified statement —
    # a preimage mismatch yields a public input the proof does not attest to.
    public_input = compute_public_input(submission, state)
    if not verify_rollup_aggregation_snark(submission.proof, pi, public_input):
        raise Exception("invalid rollup-aggregation proof")
    # The boundary is checked as a pair: the same dataRollingHash can recur at different
    # tail counts, so both must equal the stored values exactly.
    if pi.parent_data_rolling_hash != state.current_data_rolling_hash:
        raise Exception("parentDataRollingHash does not match the current data rolling hash")
    if pi.parent_shared_blob_carry_over_tail_bytes != state.current_data_tail_bytes:
        raise Exception("parentSharedBlobCarryOverTailBytes does not match the current data tail bytes")
    # Both tail counts must lie within a single blob chunk (`[0, MAX_DATA_TAIL_BYTES]`).
    # Calldata-based submissions are open-ended in length and always carry tail count 0, so
    # they satisfy this trivially; blob submissions are bounded by the blob payload length.
    if not (0 <= pi.parent_shared_blob_carry_over_tail_bytes <= MAX_DATA_TAIL_BYTES):
        raise Exception("parentSharedBlobCarryOverTailBytes out of range")
    if not (0 <= pi.final_shared_blob_carry_over_tail_bytes <= MAX_DATA_TAIL_BYTES):
        raise Exception("finalSharedBlobCarryOverTailBytes out of range")
    # Same-dataRollingHash guard: no new chunk anchored, so this finalization only advances
    # further into an already-shared chunk. Both counts measure bytes from that chunk's tail,
    # so forward progress requires take > discard.
    if pi.parent_data_rolling_hash == pi.end_data_rolling_hash:
        if not pi.parent_shared_blob_carry_over_tail_bytes > pi.final_shared_blob_carry_over_tail_bytes:
            raise Exception("invalid data tail progression")
    if pi.end_data_rolling_hash not in state.anchored_data_rolling_hashes:
        raise Exception("endDataRollingHash was not anchored by a chunk submission")

    # Execution rooting, with the one-time migration path (§5.4):
    # `blockHashes[lastFinalizedBlock]` is the authoritative anchor on the new path.
    # EMPTY_HASH (absent) signals the migration path — the parent was committed under the
    # old state-root-hash model, so there is no parent block hash to soft-check against and
    # the caller supplies `parentBlockHash == EMPTY_HASH`. Every round after relies on the
    # block hash anchored below.
    parent_block_hash = state.block_hashes.get(state.current_l2_block_number, ZERO_HASH32)
    if parent_block_hash == ZERO_HASH32:
        if pi.parent_block_hash != ZERO_HASH32:
            raise Exception("parentBlockHash must be EMPTY_HASH on the migration path")
    else:
        if pi.parent_block_hash != parent_block_hash:
            raise Exception("parentBlockHash does not match the current block hash")

    if pi.end_block_hash == ZERO_HASH32:
        raise Exception("finalBlockHash cannot be the zero hash")
    # L1→L2 rolling hash pair, mirroring `_validateL2ComputedRollingHash`. A zero pair signals
    # "no transition" (the range anchored nothing) and leaves the stored pair untouched below.
    # A non-zero pair must match L1's authoritative `rollingHashes` chain and, like the forced
    # transaction number, may stay equal to the stored message number (the prover carries the
    # parent aggregation's pair forward when no new L1 message was anchored) or advance, but
    # never go backwards. The guest already enforces this; the explicit monotonicity check is an
    # additional on-chain safeguard for finalization paths that do not rely on a zk proof
    # (e.g. signed attestations).
    rolling_hash_number = pi.end_l1_l2_bridge_rolling_hash_message_number
    if rolling_hash_number == 0:
        if pi.end_l1_l2_bridge_rolling_hash != ZERO_HASH32:
            raise Exception("L1-to-L2 rolling hash must be zero when no message number is anchored")
    else:
        if rolling_hash_number < state.current_finalized_l1_l2_bridge_rolling_hash_message_number:
            raise Exception("L1-to-L2 rolling hash message number must not decrease")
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

    for program_id in pi.program_ids:
        if program_id not in state.approved_vks:
            raise Exception("program ID is not an approved verifier key")

    state.current_data_rolling_hash = pi.end_data_rolling_hash
    state.current_data_tail_bytes = pi.final_shared_blob_carry_over_tail_bytes
    state.block_hashes[pi.end_block_number] = pi.end_block_hash
    state.current_l2_block_number = pi.end_block_number
    state.current_l2_block_timestamp = pi.end_block_timestamp
    if rolling_hash_number != 0:
        state.current_finalized_l1_l2_bridge_rolling_hash = pi.end_l1_l2_bridge_rolling_hash
        state.current_finalized_l1_l2_bridge_rolling_hash_message_number = rolling_hash_number
    state.current_finalized_ftx_rolling_hash = pi.end_ftx_rolling_hash
    state.current_finalized_processed_ftx_number = pi.end_processed_ftx_number

    return b"".join(offset.to_bytes(2, "big") for offset in pi.l2_messaging_blocks_offsets)


def verify_rollup_aggregation_snark(
    proof: bytes,
    public_inputs: FinalizationPublicInput,
    public_input: int,
) -> bool:
    """
    PRECOMPILE (production): the SNARK verifier checks `proof` against the single
    `public_input` hash (`_computePublicInput(...) % MODULO_R`). Stubbed here — the point is
    that the verifier consumes the computed aggregate hash, so any divergence in a bound
    preimage (e.g. `l2MessagingBlocksOffsets`) changes `public_input` and fails verification.
    """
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
