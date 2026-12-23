"""
Business-oriented tests for L1 finalization (`l1_rollup.finalize_rollup`).

These assert observable finalization behavior — whether a finalization is
accepted or reverted, and the resulting on-chain state — not internal wiring.
The program-VK approval rules under test: L1 keeps a single combined
`approved_program_vks` set, and `finalize_rollup` reverts any finalization
whose committed VKs (the one combined `public_inputs.program_vks` list, order
bound to the proof) are not all approved. The aggregation guest's own VK is the
second public input of the proof, and must be in the same set. The proof is
checked with the verifier mapped under the submitted verifier hash; a hash with
no verifier is rejected. The DA boundary is the plain
`(current_data_rolling_hash, current_data_tail_bytes)` pair and must match the
PI's `(parent_data_rolling_hash, parent_shared_blob_carry_over_tail_bytes)` exactly.

A `_base_state()` / `_base_submission()` pair is built so every pre-existing
finalization check passes trivially, isolating the check under test as the only
variable across tests.

Run from the rollup_spec/ directory:  python -m pytest
"""

import pytest
from ethereum.crypto.hash import Hash32, keccak256
from ethereum_types.numeric import U64

from rollup_spec.l1_rollup import (
    MAX_DATA_TAIL_BYTES,
    FinalizationPublicInput,
    FinalizationSubmission,
    LinethRollupState,
    PlonkVerifier,
    anchor_submission,
    compute_public_input,
    finalize_rollup,
    reinitialize_linea_rollup_v10,
    seed_genesis_position,
    set_verifier_address,
    snark_public_inputs,
    unset_verifier_address,
)
from rollup_spec.l2_execution import ZERO_HASH


# Distinct inner guest program VKs; L1 checks them in one combined list.
_EXEC_VK_A = Hash32(bytes([0xAA]) * 32)
_EXEC_VK_B = Hash32(bytes([0xA1]) * 32)
_ROLLUP_VK = Hash32(bytes([0xBB]) * 32)
# The VK of the aggregation guest that produced the final proof: 8 big-endian 4-byte limbs,
# limb i = 0x7f000000 - i. It is above the scalar field order and reads differently in each byte
# order, so its public input below fixes both the byte order and the reduction.
_AGGREGATION_VK = Hash32(b"".join((0x7F000000 - i).to_bytes(4, "big") for i in range(8)))
_AGGREGATION_VK_PUBLIC_INPUT = 0x1E37631ABC9CBFAC0E5F74917BFD4F432E982F6B8B8D1ED8F73C14D29EFFFFF7
# A public-input hash for the reduction test: the bytes 0xe0, 0xe1, ..., 0xff. It is
# above the scalar field order and reads differently in each byte order.
_PUBLIC_INPUT_HASH = Hash32(bytes(range(0xE0, 0x100)))
_PUBLIC_INPUT_HASH_REDUCED = 0x1F50A918601F664107A8D411E6E88D7B502251D20E1034B2E97224AC3CFDFEFB

_PARENT_DATA_ROLLING_HASH = Hash32(bytes([0x47]) * 32)
_END_DATA_ROLLING_HASH = Hash32(bytes([0x8D]) * 32)
_FINAL_SHARED_BLOB_CARRY_OVER_TAIL_BYTES = 500
_PARENT_BLOCK_HASH = Hash32(bytes([0x46]) * 32)
_END_BLOCK_HASH = Hash32(bytes([0x9A]) * 32)
_FTX_ROLLING_HASH = Hash32(bytes([0x44]) * 32)
_CHAIN_CONFIG_HASH = Hash32(bytes([0xC0]) * 32)
_VERIFIER_HASH = Hash32(bytes([0x5E]) * 32)
_LEGACY_SHNARF = Hash32(bytes([0x71]) * 32)
_ZERO_HASH = Hash32(b"\x00" * 32)


def _base_state(approved_program_vks, current_data_tail_bytes: int = 0) -> LinethRollupState:
    """
    An L1 state whose continuity anchors exactly match `_base_submission()`'s
    public inputs, so all other finalization checks pass. `approved_program_vks` is the
    main knob the tests vary; the aggregation guest's VK is always approved with them.
    """
    return LinethRollupState(
        current_data_rolling_hash=_PARENT_DATA_ROLLING_HASH,
        current_data_tail_bytes=current_data_tail_bytes,
        current_l2_block_number=U64(1000500),
        block_hashes={U64(1000500): _PARENT_BLOCK_HASH},
        current_l2_block_timestamp=U64(1763000000),
        current_finalized_l1_l2_bridge_rolling_hash=ZERO_HASH,
        current_finalized_l1_l2_bridge_rolling_hash_message_number=U64(0),
        current_finalized_ftx_rolling_hash=_FTX_ROLLING_HASH,
        current_finalized_processed_ftx_number=U64(7),
        verifiers={
            _VERIFIER_HASH: PlonkVerifier(chain_configuration_hash=_CHAIN_CONFIG_HASH, verifier_hash=_VERIFIER_HASH)
        },
        anchored_data_rolling_hashes={_END_DATA_ROLLING_HASH},
        approved_program_vks=set(approved_program_vks) | {_AGGREGATION_VK},
    )


def _base_submission(program_vks, parent_shared_blob_carry_over_tail_bytes: int = 0) -> FinalizationSubmission:
    """
    A finalization submission carrying the single combined `program_vks` list
    nested in the PI (order bound to the proof). Empty `l2_l1_roots` /
    `filtered_addresses` are committed directly with the FTX/rolling-hash boundary values
    held constant across parent/end so continuity passes without any FTX deadline
    machinery.
    """
    pi = FinalizationPublicInput(
        end_block_number=U64(1000520),
        end_block_timestamp=U64(1763000457),
        end_l1_l2_bridge_rolling_hash=ZERO_HASH,
        end_l1_l2_bridge_rolling_hash_message_number=U64(0),
        dynamic_chain_config_hash=_CHAIN_CONFIG_HASH,
        parent_ftx_rolling_hash=_FTX_ROLLING_HASH,
        parent_ftx_number=U64(7),
        end_ftx_rolling_hash=_FTX_ROLLING_HASH,
        end_processed_ftx_number=U64(7),
        parent_data_rolling_hash=_PARENT_DATA_ROLLING_HASH,
        end_data_rolling_hash=_END_DATA_ROLLING_HASH,
        parent_block_hash=_PARENT_BLOCK_HASH,
        end_block_hash=_END_BLOCK_HASH,
        parent_shared_blob_carry_over_tail_bytes=parent_shared_blob_carry_over_tail_bytes,
        final_shared_blob_carry_over_tail_bytes=_FINAL_SHARED_BLOB_CARRY_OVER_TAIL_BYTES,
        l2_l1_tree_depth=5,
        l2_l1_roots=[],
        filtered_addresses=[],
        program_vks=list(program_vks),
    )
    return FinalizationSubmission(
        public_inputs=pi,
        proof=b"",
    )


def _finalize(state: LinethRollupState, submission: FinalizationSubmission) -> None:
    finalize_rollup(state, submission, _VERIFIER_HASH, _AGGREGATION_VK)


def test_finalization_emits_exact_proven_messaging_offsets() -> None:
    state = _base_state(approved_program_vks=set())
    submission = _base_submission(program_vks=[])
    submission.public_inputs.l2_messaging_blocks_offsets = [1, 7, 20]
    assert finalize_rollup(state, submission, _VERIFIER_HASH, _AGGREGATION_VK) == b"\x00\x01\x00\x07\x00\x14"


def test_finalization_rejects_out_of_range_or_repeated_messaging_offsets() -> None:
    for offsets in ([0], [21], [7, 7], [65536]):
        state = _base_state(approved_program_vks=set())
        submission = _base_submission(program_vks=[])
        submission.public_inputs.l2_messaging_blocks_offsets = offsets
        with pytest.raises(Exception, match="messaging block offset"):
            _finalize(state, submission)


def test_finalize_rollup_rejects_unapproved_aggregation_program_vk() -> None:
    # The final proof must come from an approved aggregation guest. The allowlist is shared with the
    # inner guests, so only a VK outside it is rejected here: an approved inner guest's VK passes
    # this check, and such a proof is rejected by the verifier, which this reference stubs.
    state = _base_state(approved_program_vks={_EXEC_VK_A, _ROLLUP_VK})
    initial_data_rolling_hash = state.current_data_rolling_hash
    submission = _base_submission(program_vks=[_EXEC_VK_A, _ROLLUP_VK])
    with pytest.raises(Exception, match="aggregation program VK is not approved"):
        finalize_rollup(state, submission, _VERIFIER_HASH, Hash32(bytes([0xCD]) * 32))
    assert state.current_data_rolling_hash == initial_data_rolling_hash


def test_finalize_rollup_rejects_a_verifier_hash_with_no_verifier() -> None:
    # Both a hash that was never set and one that was unset select no verifier.
    state = _base_state(approved_program_vks={_EXEC_VK_A, _ROLLUP_VK})
    initial_data_rolling_hash = state.current_data_rolling_hash
    submission = _base_submission(program_vks=[_EXEC_VK_A, _ROLLUP_VK])
    with pytest.raises(Exception, match="InvalidVerifierHash"):
        finalize_rollup(state, submission, Hash32(bytes([0x5F]) * 32), _AGGREGATION_VK)
    unset_verifier_address(state, _VERIFIER_HASH)
    with pytest.raises(Exception, match="InvalidVerifierHash"):
        _finalize(state, submission)
    assert state.current_data_rolling_hash == initial_data_rolling_hash


def test_set_verifier_address_rejects_a_hash_that_is_not_the_verifiers_own() -> None:
    state = _base_state(approved_program_vks=set())
    other_hash = Hash32(bytes([0x5F]) * 32)
    verifier = PlonkVerifier(chain_configuration_hash=_CHAIN_CONFIG_HASH, verifier_hash=other_hash)
    with pytest.raises(Exception, match="VerifierHashMismatch"):
        set_verifier_address(state, verifier, _VERIFIER_HASH)
    assert state.verifiers[_VERIFIER_HASH].verifier_hash == _VERIFIER_HASH
    set_verifier_address(state, verifier, other_hash)
    assert state.verifiers[other_hash] is verifier


def test_set_verifier_address_rejects_the_zero_hash() -> None:
    # Rejected even when it is the verifier's own hash.
    state = _base_state(approved_program_vks=set())
    verifier = PlonkVerifier(chain_configuration_hash=_CHAIN_CONFIG_HASH, verifier_hash=_ZERO_HASH)
    with pytest.raises(Exception, match="ZeroHashNotAllowed"):
        set_verifier_address(state, verifier, _ZERO_HASH)
    assert _ZERO_HASH not in state.verifiers


def test_finalize_rollup_checks_the_chain_configuration_of_the_selected_verifier() -> None:
    # Two verifiers are set. The proof's chain configuration matches only the first, so the same
    # submission finalizes with the first verifier's hash and is rejected with the second's.
    other_hash = Hash32(bytes([0x5F]) * 32)
    state = _base_state(approved_program_vks={_EXEC_VK_A, _ROLLUP_VK})
    set_verifier_address(
        state,
        PlonkVerifier(chain_configuration_hash=Hash32(bytes([0xC1]) * 32), verifier_hash=other_hash),
        other_hash,
    )
    submission = _base_submission(program_vks=[_EXEC_VK_A, _ROLLUP_VK])
    with pytest.raises(Exception, match="dynamic chain config hash mismatch"):
        finalize_rollup(state, submission, other_hash, _AGGREGATION_VK)
    _finalize(state, submission)  # must not raise


def test_snark_public_inputs_are_the_hash_then_the_aggregation_program_vk_reduced() -> None:
    # Tests the reduction only: each 32-byte value is read as a big-endian number and reduced modulo
    # the scalar field order, the hash first and the VK second. The expected numbers are fixed and
    # were computed outside the spec.
    assert snark_public_inputs(_PUBLIC_INPUT_HASH, _AGGREGATION_VK) == [
        _PUBLIC_INPUT_HASH_REDUCED,
        _AGGREGATION_VK_PUBLIC_INPUT,
    ]


def test_finalize_rollup_rejects_unapproved_program_vk() -> None:
    # One committed VK (0xbb, rollup-origin) is NOT on the approved list — the
    # "operator swapped in an unapproved guest" case. L1 does not distinguish
    # exec vs rollup, so the single generic check rejects it.
    state = _base_state(approved_program_vks={_EXEC_VK_A})
    initial_data_rolling_hash = state.current_data_rolling_hash
    initial_tail_bytes = state.current_data_tail_bytes
    submission = _base_submission(program_vks=[_EXEC_VK_A, _ROLLUP_VK])
    with pytest.raises(Exception, match="program VK is not approved"):
        _finalize(state, submission)
    # Finalization reverted: state is unchanged.
    assert state.current_data_rolling_hash == initial_data_rolling_hash
    assert state.current_data_tail_bytes == initial_tail_bytes


def test_finalize_rollup_accepts_multiple_approved_program_vks() -> None:
    # Multiple approved guest programs can finalize together. The VKs are sorted
    # by byte value: 0xA1 (_EXEC_VK_B) < 0xAA (_EXEC_VK_A) < 0xBB (_ROLLUP_VK).
    state = _base_state(approved_program_vks={_EXEC_VK_A, _EXEC_VK_B, _ROLLUP_VK})
    submission = _base_submission(program_vks=[_EXEC_VK_B, _EXEC_VK_A, _ROLLUP_VK])
    _finalize(state, submission)  # must not raise
    # Finalization applied: DA and execution continuity advanced to the
    # submission's end-of-range values.
    assert state.current_data_rolling_hash == _END_DATA_ROLLING_HASH
    assert state.current_data_tail_bytes == _FINAL_SHARED_BLOB_CARRY_OVER_TAIL_BYTES
    assert state.block_hashes[U64(1000520)] == _END_BLOCK_HASH
    assert int(state.current_l2_block_number) == 1000520


def test_finalize_rollup_succeeds_when_all_program_vks_approved() -> None:
    state = _base_state(approved_program_vks={_EXEC_VK_A, _ROLLUP_VK})
    submission = _base_submission(program_vks=[_EXEC_VK_A, _ROLLUP_VK])
    _finalize(state, submission)  # must not raise
    assert state.current_data_rolling_hash == _END_DATA_ROLLING_HASH
    assert state.current_data_tail_bytes == _FINAL_SHARED_BLOB_CARRY_OVER_TAIL_BYTES
    assert state.block_hashes[U64(1000520)] == _END_BLOCK_HASH
    assert int(state.current_l2_block_number) == 1000520


def test_finalize_rollup_rejects_chunk_boundary_start_inside_finalized_blob() -> None:
    # The stored boundary is mid-blob (9 tail bytes pending) but the PI claims a chunk-boundary
    # start (take 0): the pair must match exactly, so this reverts.
    state = _base_state(approved_program_vks=set(), current_data_tail_bytes=9)
    submission = _base_submission(program_vks=[], parent_shared_blob_carry_over_tail_bytes=0)
    with pytest.raises(Exception, match="parentSharedBlobCarryOverTailBytes does not match"):
        _finalize(state, submission)


def test_finalize_rollup_rejects_nonmatching_parent_data_rolling_hash() -> None:
    state = _base_state(approved_program_vks=set())
    state.current_data_rolling_hash = Hash32(bytes([0x01]) * 32)
    with pytest.raises(Exception, match="parentDataRollingHash"):
        _finalize(state, _base_submission(program_vks=[]))


def test_finalize_rollup_migration_path_accepts_calldata_parent_block_hash() -> None:
    # State-root → block-hash migration path: the legacy finalized state hash is still stored
    # and `block_hashes` has no entry for the last finalized block, so the continuity check is
    # skipped and the non-zero calldata `parent_block_hash` is accepted.
    state = _base_state(approved_program_vks={_EXEC_VK_A, _ROLLUP_VK})
    state.block_hashes.clear()
    state.legacy_finalized_state_hash_pending = True
    submission = _base_submission(program_vks=[_EXEC_VK_A, _ROLLUP_VK])
    assert submission.public_inputs.parent_block_hash != _ZERO_HASH
    _finalize(state, submission)
    # The migration anchors the new block hash and clears the legacy marker, moving the next
    # round onto the new path.
    assert state.block_hashes[U64(1000520)] == _END_BLOCK_HASH
    assert not state.legacy_finalized_state_hash_pending


def test_finalize_rollup_rejects_nonzero_parent_block_hash_without_legacy_state() -> None:
    # No block hash stored but no legacy state either: not the migration path, so the
    # calldata parent must equal the absent (EMPTY_HASH) entry.
    state = _base_state(approved_program_vks={_EXEC_VK_A, _ROLLUP_VK})
    state.block_hashes.clear()
    submission = _base_submission(program_vks=[_EXEC_VK_A, _ROLLUP_VK])
    with pytest.raises(Exception, match="parentBlockHash does not match"):
        _finalize(state, submission)


def test_finalize_rollup_rejects_nonmatching_parent_block_hash() -> None:
    # Block hash stored for the last finalized block: the calldata parent must match it
    # (`StartingBlockHashDoesNotMatch` on-chain).
    state = _base_state(approved_program_vks={_EXEC_VK_A, _ROLLUP_VK})
    submission = _base_submission(program_vks=[_EXEC_VK_A, _ROLLUP_VK])
    submission.public_inputs.parent_block_hash = Hash32(bytes([0x01]) * 32)
    with pytest.raises(Exception, match="parentBlockHash does not match"):
        _finalize(state, submission)


def test_finalize_rollup_rejects_out_of_range_final_tail_discard() -> None:
    # `final_shared_blob_carry_over_tail_bytes` beyond a single blob chunk (`MAX_DATA_TAIL_BYTES`) must
    # revert (`DataTailBytesOutOfRange` on-chain). The parent tail stays continuous (= 0) so only
    # the final-tail bound is the failing check.
    state = _base_state(approved_program_vks=set())
    submission = _base_submission(program_vks=[])
    submission.public_inputs.final_shared_blob_carry_over_tail_bytes = MAX_DATA_TAIL_BYTES + 1
    with pytest.raises(Exception, match="finalSharedBlobCarryOverTailBytes out of range"):
        _finalize(state, submission)


def test_finalize_rollup_accepts_max_tail_boundary() -> None:
    # The inclusive upper bound `final_shared_blob_carry_over_tail_bytes == MAX_DATA_TAIL_BYTES` is accepted.
    state = _base_state(approved_program_vks=set())
    submission = _base_submission(program_vks=[])
    submission.public_inputs.final_shared_blob_carry_over_tail_bytes = MAX_DATA_TAIL_BYTES
    _finalize(state, submission)  # must not raise
    assert state.current_data_tail_bytes == MAX_DATA_TAIL_BYTES


def test_finalize_rollup_rejects_out_of_range_parent_tail_take() -> None:
    # `parent_shared_blob_carry_over_tail_bytes` beyond `MAX_DATA_TAIL_BYTES` must revert even if it happened
    # to match the stored `current_data_tail_bytes` (here both are forced past the bound).
    state = _base_state(approved_program_vks=set(), current_data_tail_bytes=MAX_DATA_TAIL_BYTES + 1)
    submission = _base_submission(program_vks=[], parent_shared_blob_carry_over_tail_bytes=MAX_DATA_TAIL_BYTES + 1)
    with pytest.raises(Exception, match="parentSharedBlobCarryOverTailBytes out of range"):
        _finalize(state, submission)


def test_finalize_rollup_same_data_rolling_hash_requires_tail_progress() -> None:
    # Same-dataRollingHash guard: no new chunk is anchored, so the finalization only advances
    # inside an already-shared chunk. Take (100) must exceed discard (500) to make progress.
    state = _base_state(approved_program_vks=set(), current_data_tail_bytes=100)
    state.current_data_rolling_hash = _END_DATA_ROLLING_HASH
    submission = _base_submission(program_vks=[], parent_shared_blob_carry_over_tail_bytes=100)
    submission.public_inputs.parent_data_rolling_hash = _END_DATA_ROLLING_HASH
    with pytest.raises(Exception, match="invalid data tail progression"):
        _finalize(state, submission)


def test_finalize_rollup_same_data_rolling_hash_accepts_tail_progress() -> None:
    state = _base_state(approved_program_vks=set(), current_data_tail_bytes=800)
    state.current_data_rolling_hash = _END_DATA_ROLLING_HASH
    submission = _base_submission(program_vks=[], parent_shared_blob_carry_over_tail_bytes=800)
    submission.public_inputs.parent_data_rolling_hash = _END_DATA_ROLLING_HASH
    _finalize(state, submission)  # must not raise
    assert state.current_data_tail_bytes == _FINAL_SHARED_BLOB_CARRY_OVER_TAIL_BYTES


def test_anchor_submission_anchors_only_the_final_data_rolling_hash() -> None:
    # A three-blob transaction folds every blob but anchors only the last fold, so a
    # finalization ending in the middle blob reverts and one ending in the last blob passes.
    blob_x, blob_y, blob_z = (Hash32(bytes([b]) * 32) for b in (0x01, 0x02, 0x03))
    state = _base_state(approved_program_vks=set())
    state.anchored_data_rolling_hashes = {_PARENT_DATA_ROLLING_HASH}
    r_x = keccak256(_PARENT_DATA_ROLLING_HASH + blob_x)
    r_y = keccak256(r_x + blob_y)
    r_z = anchor_submission(state, _PARENT_DATA_ROLLING_HASH, [blob_x, blob_y, blob_z])
    assert r_z == keccak256(r_y + blob_z)
    assert state.anchored_data_rolling_hashes == {_PARENT_DATA_ROLLING_HASH, r_z}

    submission = _base_submission(program_vks=[])
    submission.public_inputs.end_data_rolling_hash = r_y
    with pytest.raises(Exception, match="not anchored"):
        _finalize(state, submission)

    submission.public_inputs.end_data_rolling_hash = r_z
    _finalize(state, submission)  # must not raise


def test_anchor_submission_rejects_invalid_submissions() -> None:
    blob = Hash32(bytes([0x01]) * 32)
    state = _base_state(approved_program_vks=set())
    state.anchored_data_rolling_hashes = {_PARENT_DATA_ROLLING_HASH}
    with pytest.raises(Exception, match="BlobSubmissionDataIsMissing"):
        anchor_submission(state, _PARENT_DATA_ROLLING_HASH, [])
    with pytest.raises(Exception, match="ParentDataRollingHashNotAnchored"):
        anchor_submission(state, _END_DATA_ROLLING_HASH, [blob])
    anchor_submission(state, _PARENT_DATA_ROLLING_HASH, [blob])
    with pytest.raises(Exception, match="DataRollingHashAlreadyAnchored"):
        anchor_submission(state, _PARENT_DATA_ROLLING_HASH, [blob])


def test_seed_genesis_position_anchors_genesis() -> None:
    # Fresh-network genesis: the dataRollingHash starts at EMPTY_HASH, which is anchored so the
    # first submission has a parent, and the block hash is stored. Tail bytes stay 0 and there
    # is no legacy shnarf to migrate.
    state = _base_state(approved_program_vks=set())
    state.current_data_rolling_hash = _PARENT_DATA_ROLLING_HASH
    state.block_hashes.clear()
    genesis_hash = seed_genesis_position(state, _PARENT_BLOCK_HASH, U64(1000500))
    assert genesis_hash == _ZERO_HASH
    assert state.current_data_rolling_hash == genesis_hash
    assert state.current_data_tail_bytes == 0
    assert genesis_hash in state.anchored_data_rolling_hashes
    assert state.block_hashes[U64(1000500)] == _PARENT_BLOCK_HASH
    assert state.current_finalized_shnarf_deprecated == _ZERO_HASH


def test_reinitialize_linea_rollup_v10_migrates_legacy_shnarf() -> None:
    # In-place upgrade: the legacy `currentFinalizedShnarf` slot is reinterpreted as the live
    # currentDataRollingHash, anchored so post-upgrade submissions chain from it, and the
    # legacy slot is wiped. The next finalization then chains from the migrated value.
    state = _base_state(approved_program_vks={_EXEC_VK_A, _ROLLUP_VK})
    state.current_finalized_shnarf_deprecated = _LEGACY_SHNARF
    migrated = reinitialize_linea_rollup_v10(state)
    assert migrated == _LEGACY_SHNARF
    assert state.current_data_rolling_hash == _LEGACY_SHNARF
    assert _LEGACY_SHNARF in state.anchored_data_rolling_hashes
    assert state.current_finalized_shnarf_deprecated == _ZERO_HASH


def test_reinitialize_linea_rollup_v10_rejects_zero_legacy_shnarf() -> None:
    # Mirrors the contract's `ZeroHashNotAllowed` guard in `_migrateLegacyShnarf`: a proxy that
    # never held a legacy shnarf must not anchor the zero hash as a valid parent dataRollingHash.
    state = _base_state(approved_program_vks={_EXEC_VK_A, _ROLLUP_VK})
    state.current_finalized_shnarf_deprecated = _ZERO_HASH
    with pytest.raises(Exception, match="ZeroHashNotAllowed"):
        reinitialize_linea_rollup_v10(state)
    assert _ZERO_HASH not in state.anchored_data_rolling_hashes


def test_compute_public_input_binds_l2_messaging_blocks_offsets() -> None:
    # `l2MessagingBlocksOffsets` is hashed into the on-chain public input like the other
    # preimages: tampering with the offsets changes the computed `public_input`, so a proof
    # attesting to the original would no longer verify.
    original = _base_submission(program_vks=[_EXEC_VK_A, _ROLLUP_VK]).public_inputs
    tampered = _base_submission(program_vks=[_EXEC_VK_A, _ROLLUP_VK]).public_inputs
    tampered.l2_messaging_blocks_offsets = [7, 9]
    assert compute_public_input(original) != compute_public_input(tampered)
    assert compute_public_input(original) == compute_public_input(original)


def test_compute_public_input_binds_data_tail_bytes() -> None:
    # The tail byte counts are part of the packed public input (replacing the old offsets).
    original = _base_submission(program_vks=[]).public_inputs
    tampered = _base_submission(program_vks=[], parent_shared_blob_carry_over_tail_bytes=9).public_inputs
    assert compute_public_input(original) != compute_public_input(tampered)


_FINALIZED_ROLLING_HASH = Hash32(bytes([0x22]) * 32)
_ANCHORED_ROLLING_HASH = Hash32(bytes([0x55]) * 32)


def _state_with_l1_l2_rolling_hashes() -> LinethRollupState:
    """A state that finalized L1->L2 message 3 and holds L1's authoritative rolling hashes for messages 3 and 5."""
    state = _base_state(approved_program_vks=set())
    state.current_finalized_l1_l2_bridge_rolling_hash = _FINALIZED_ROLLING_HASH
    state.current_finalized_l1_l2_bridge_rolling_hash_message_number = U64(3)
    state.l1_l2_rolling_hashes = {U64(3): _FINALIZED_ROLLING_HASH, U64(5): _ANCHORED_ROLLING_HASH}
    return state


def _submission_ending_at(rolling_hash: Hash32, message_number: int) -> FinalizationSubmission:
    submission = _base_submission(program_vks=[])
    submission.public_inputs.end_l1_l2_bridge_rolling_hash = rolling_hash
    submission.public_inputs.end_l1_l2_bridge_rolling_hash_message_number = U64(message_number)
    return submission


def test_finalization_that_anchored_no_messages_keeps_the_stored_rolling_hash_pair() -> None:
    state = _state_with_l1_l2_rolling_hashes()

    _finalize(state, _submission_ending_at(ZERO_HASH, 0))

    assert state.current_finalized_l1_l2_bridge_rolling_hash == _FINALIZED_ROLLING_HASH
    assert int(state.current_finalized_l1_l2_bridge_rolling_hash_message_number) == 3


def test_finalization_with_an_authentic_advancing_rolling_hash_updates_the_stored_pair() -> None:
    state = _state_with_l1_l2_rolling_hashes()

    _finalize(state, _submission_ending_at(_ANCHORED_ROLLING_HASH, 5))

    assert state.current_finalized_l1_l2_bridge_rolling_hash == _ANCHORED_ROLLING_HASH
    assert int(state.current_finalized_l1_l2_bridge_rolling_hash_message_number) == 5


def test_finalization_rejects_a_rolling_hash_without_a_message_number() -> None:
    state = _state_with_l1_l2_rolling_hashes()

    with pytest.raises(Exception, match="must be zero"):
        _finalize(state, _submission_ending_at(_ANCHORED_ROLLING_HASH, 0))

    assert state.current_finalized_l1_l2_bridge_rolling_hash == _FINALIZED_ROLLING_HASH


def test_finalization_rejects_a_rolling_hash_that_differs_from_l1_storage() -> None:
    state = _state_with_l1_l2_rolling_hashes()

    with pytest.raises(Exception, match="does not match L1 storage"):
        _finalize(state, _submission_ending_at(Hash32(bytes([0x66]) * 32), 5))

    assert int(state.current_finalized_l1_l2_bridge_rolling_hash_message_number) == 3


def test_finalization_rejects_a_message_number_l1_never_anchored() -> None:
    state = _state_with_l1_l2_rolling_hashes()

    with pytest.raises(Exception, match="does not match L1 storage"):
        _finalize(state, _submission_ending_at(_ANCHORED_ROLLING_HASH, 6))


def test_finalization_rejects_a_message_number_below_the_stored_one() -> None:
    state = _state_with_l1_l2_rolling_hashes()
    state.l1_l2_rolling_hashes[U64(2)] = Hash32(bytes([0x11]) * 32)
    submission = _submission_ending_at(state.l1_l2_rolling_hashes[U64(2)], 2)

    with pytest.raises(Exception, match="must not decrease"):
        _finalize(state, submission)

    assert int(state.current_finalized_l1_l2_bridge_rolling_hash_message_number) == 3


def test_finalization_accepts_the_stored_pair_carried_forward_explicitly() -> None:
    # Equal is fine: the prover re-emits the parent aggregation's pair when no new L1 message
    # was anchored in the range, and the stored pair is left unchanged.
    state = _state_with_l1_l2_rolling_hashes()

    _finalize(state, _submission_ending_at(_FINALIZED_ROLLING_HASH, 3))

    assert state.current_finalized_l1_l2_bridge_rolling_hash == _FINALIZED_ROLLING_HASH
    assert int(state.current_finalized_l1_l2_bridge_rolling_hash_message_number) == 3
