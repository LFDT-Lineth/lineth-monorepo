from dataclasses import dataclass, field
from typing import Dict, List, Set

from ethereum.crypto.hash import Hash32, keccak256
from ethereum.state import Address
from ethereum_types.numeric import U64
from py_ecc.optimized_bn128 import curve_order

from .rollup import DataRollingHashWitness

ZERO_HASH32 = Hash32(b"\x00" * 32)

# Order of the BN254 scalar field, defined in EIP-196 and EIP-197. The L1 verifier checks the final SNARK with the precompiles of EIP-196
# and EIP-197. A public input of the final SNARK is an element of this field, so a 32-byte value is
# read as a big-endian number and reduced modulo it.
SNARK_SCALAR_FIELD = curve_order

# Maximum valid tail byte count within a single EIP-4844 blob chunk (`MAX_DATA_TAIL_BYTES` on-chain:
# the blob's 254-bit-packed usable payload length, minus one). `parent_shared_blob_carry_over_tail_bytes` and
# `final_shared_blob_carry_over_tail_bytes` on finalization must lie in `[0, MAX_DATA_TAIL_BYTES]`.
# Calldata-based submissions are open-ended in length and always carry tail count 0.
MAX_DATA_TAIL_BYTES = 130046


def encode_l2_messaging_blocks_offsets(offsets: List[int]) -> bytes:
    """
    Serialize `l2MessagingBlocksOffsets` exactly as the coordinator packs the calldata
    `bytes` field: each block offset as a big-endian `uint16`, concatenated. The contract
    then binds it into `_computePublicInputs` as `keccak256(abi.encodePacked(...))`.
    """
    return b"".join(int(o).to_bytes(2, "big") for o in offsets)


@dataclass
class PlonkVerifier:
    """
    Model of the on-chain `IPlonkVerifierRiscV` interface (see
    `contracts/src/verifiers/interfaces/IPlonkVerifierRiscV.sol`).

    The chain-configuration preimage (the `ChainConfig.hash` words, §2.1)
    is passed to the verifier at deploy time as a
    `ChainConfigurationParameter[]` array of named bytes32 values; the
    constructor hashes those values and stores ONLY the digest in
    `bytes32 immutable CHAIN_CONFIGURATION`, then emits the full preimage in the
    `ChainConfigurationSet` event. The L1 `LinethRollupBase` reads the
    digest at finalization time via `getChainConfiguration()`; changing
    the chain configuration requires deploying a new verifier and registering
    it in the rollup via `setVerifierAddress`. The preimage is therefore
    auditable on-chain (via the deploy event + the verifier's constructor
    args) but is not held in any contract's runtime storage.

    `verifier_hash` is the verifier's `VERIFIER_HASH`: the SHA-256 of its PLONK
    verifying key in gnark's canonical v1 encoding (`VerifyingKey.Hash()`, see
    Readme §5.6). `set_verifier_address` maps a verifier
    under this hash only, and a finalization selects its verifier by it.
    Initialization maps the default verifier under the hash it is given, without
    this check.
    """
    chain_configuration_hash: Hash32
    verifier_hash: Hash32

    def get_chain_configuration(self) -> Hash32:
        return self.chain_configuration_hash


@dataclass
class LinethRollupState:
    """
    L1 `LinethRollup` storage relevant to proof finalization.

    Note that `dynamicChainConfigHash` is NOT a field of this state — it
    lives in the verifier as an immutable bytes32, and is read via
    `get_chain_configuration()` on the verifier the finalization selects from
    `verifiers` (the on-chain `verifiers` mapping, keyed by verifier hash).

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

    `legacy_finalized_state_hash_pending` models a non-zero `_legacyFinalizedStateHashUpperBits`:
    an in-place upgraded proxy still holds the legacy finalized state hash until its first
    finalization, which clears it. Fresh networks start with it `False`.
    """
    current_data_rolling_hash: Hash32
    current_data_tail_bytes: int
    current_l2_block_number: U64
    current_l2_block_timestamp: U64
    current_finalized_l1_l2_bridge_rolling_hash: Hash32
    current_finalized_l1_l2_bridge_rolling_hash_message_number: U64
    current_finalized_ftx_rolling_hash: Hash32
    current_finalized_processed_ftx_number: U64
    verifiers: Dict[Hash32, PlonkVerifier] = field(default_factory=dict)
    current_finalized_shnarf_deprecated: Hash32 = ZERO_HASH32
    legacy_finalized_state_hash_pending: bool = False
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
    # Security-council-managed program VKs approved for finalization (§2.6): the on-chain
    # `programKeys` allowlist. It is one set for both roles: the inner guests (l2-execution and
    # rollup), whose VKs the proof commits in `program_vks`, and the rollup-aggregation guest,
    # whose VK is the second public input of the final SNARK.
    approved_program_vks: Set[Hash32] = field(default_factory=set)


@dataclass
class FinalizationPublicInput:
    """Final aggregation PI. `program_vks` are the VKs of the inner guest programs verified beneath
    the proof (l2-execution and rollup); L1 checks them against `approved_program_vks`. The
    aggregation guest's own VK is the second public input of the final SNARK, checked against the
    same set."""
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
    `public_inputs.l2_messaging_blocks_offsets` is a proven value; L1 binds its keccak256
    (each offset serialized big-endian uint16) into the public input
    (see `compute_public_input`) and emits the exact values.

    The combined program-VK list lives inside `public_inputs.program_vks`, binding
    its order to the proof. L1 checks every VK against `approved_program_vks`.
    """
    public_inputs: FinalizationPublicInput
    proof: bytes


def compute_public_input(pi: FinalizationPublicInput) -> Hash32:
    """The hash the L1 contract computes in `_computePublicInputs` before reducing it modulo the
    field: keccak256 of 20 ABI words, each 32 bytes (a `uint` is big-endian, a hash is itself, a list
    is the keccak256 of its elements; filtered addresses are left-padded to a word and offsets are
    2 bytes big-endian), in the order of the code below.

    This is only `publicInputs[0]` of `_computePublicInputs`, before its reduction: the contract
    function also returns the aggregation program VK as `publicInputs[1]`. `snark_public_inputs`
    builds that pair."""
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


def set_verifier_address(state: LinethRollupState, verifier: PlonkVerifier, verifier_hash: Hash32) -> None:
    """
    `setVerifierAddress`: map `verifier` under `verifier_hash`, replacing any verifier already
    mapped there. `verifier_hash` must equal the verifier's own `VERIFIER_HASH`, so a verifier set
    here is only reachable under its hash. Two verifiers with the same verifying key have the same
    hash, so setting one with another chain configuration replaces the other. A zero `verifier_hash`
    is rejected.
    """
    if verifier_hash == ZERO_HASH32:
        raise Exception("ZeroHashNotAllowed")
    if verifier.verifier_hash != verifier_hash:
        raise Exception("VerifierHashMismatch")
    state.verifiers[verifier_hash] = verifier


def unset_verifier_address(state: LinethRollupState, verifier_hash: Hash32) -> None:
    """`unsetVerifierAddress`: remove the verifier mapped under `verifier_hash`, if any."""
    state.verifiers.pop(verifier_hash, None)


def anchor_submission(
    state: LinethRollupState,
    parent_data_rolling_hash: Hash32,
    chunk_hashes: List[Hash32],
) -> Hash32:
    """
    Anchor one submission transaction (§5.1, §5.2): fold every chunk hash in order into the
    dataRollingHash chain and anchor only the final value (`_submitBlobs` folds `blobhash(i)`
    for every blob of the transaction; `_submitDataAsCalldata` submits a single chunk). The
    intermediate folds are never anchored, so a finalization can only end in the last chunk of
    a submission transaction (§5).
    """
    if not chunk_hashes:
        raise Exception("BlobSubmissionDataIsMissing")
    if parent_data_rolling_hash not in state.anchored_data_rolling_hashes:
        raise Exception("ParentDataRollingHashNotAnchored")
    end_data_rolling_hash = parent_data_rolling_hash
    for chunk_hash in chunk_hashes:
        end_data_rolling_hash = DataRollingHashWitness(end_data_rolling_hash, chunk_hash).hash()
    if end_data_rolling_hash in state.anchored_data_rolling_hashes:
        raise Exception("DataRollingHashAlreadyAnchored")
    state.anchored_data_rolling_hashes.add(end_data_rolling_hash)
    return end_data_rolling_hash


def seed_genesis_position(
    state: LinethRollupState,
    initial_block_hash: Hash32,
    initial_l2_block_number: U64,
) -> Hash32:
    """
    Fresh-network genesis seeding (`__LinethRollup_init`, new testnets / local / CI).

    The genesis DA stream position is `current_data_rolling_hash = EMPTY_HASH` (no chunks
    folded yet), and `EMPTY_HASH` is anchored into `_dataRollingHashExists` so the first
    submission can chain from it. `current_data_tail_bytes` stays `0` (fresh-start) and
    `current_finalized_shnarf_deprecated` stays `ZERO_HASH32` (no legacy shnarf to migrate).
    The genesis block hash is anchored into `block_hashes`.
    """
    if initial_block_hash == ZERO_HASH32:
        raise Exception("initialBlockHash cannot be the zero hash")
    genesis_data_rolling_hash = ZERO_HASH32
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


def finalize_rollup(
    state: LinethRollupState,
    submission: FinalizationSubmission,
    verifier_hash: Hash32,
    aggregation_program_vk: Hash32,
) -> bytes:
    """
    Apply a finalized rollup range after checking the stored DA boundary and block continuity.

    `verifier_hash` selects the verifier the proof is checked with, the `verifierHash` of the
    aggregation response, supplied as calldata (`_verifierHash`). A hash with no verifier mapped is
    rejected.

    `aggregation_program_vk` is the program VK of the aggregation guest that produced the proof, the
    `programVk` of the aggregation response, supplied as calldata (`aggregationProgramKey`). L1
    accepts it only from `approved_program_vks` and passes it to the verifier as the second public
    input.

    Returns the exact `l2MessagingBlocksOffsets` bytes (big-endian uint16 each) that L1
    emits as `L2MessagingBlockAnchored` anchors.
    """
    pi = submission.public_inputs

    verifier = state.verifiers.get(verifier_hash)
    if verifier is None:
        raise Exception("InvalidVerifierHash: no verifier is set for the verifier hash")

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
    if aggregation_program_vk not in state.approved_program_vks:
        raise Exception("aggregation program VK is not approved")
    for program_vk in pi.program_vks:
        if program_vk not in state.approved_program_vks:
            raise Exception("program VK is not approved")
    # The SNARK is verified against the public input computed from the coordinator-supplied
    # calldata (the PI tuple plus the revealed preimages), so a preimage mismatch yields a
    # public input the proof does not attest to.
    if not verify_rollup_aggregation_snark(submission.proof, snark_public_inputs(compute_public_input(pi), aggregation_program_vk)):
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
        raise Exception("endDataRollingHash was not anchored by a submission")

    # Execution rooting, with the one-time migration path (§5.4):
    # `blockHashes[lastFinalizedBlock]` is the authoritative anchor on the new path.
    # While the legacy finalized state hash is still stored, the parent was committed under the
    # old state-root-hash model, so there is no parent block hash to soft-check against and
    # the calldata `parentBlockHash` is taken unchecked (the proof binds it). Every round after
    # relies on the block hash anchored below.
    parent_block_hash = state.block_hashes.get(state.current_l2_block_number, ZERO_HASH32)
    if not state.legacy_finalized_state_hash_pending and pi.parent_block_hash != parent_block_hash:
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
    if pi.dynamic_chain_config_hash != verifier.get_chain_configuration():
        # The selected verifier holds the chain-configuration hash as an immutable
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
    state.legacy_finalized_state_hash_pending = False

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
