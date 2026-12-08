"""
Business-oriented tests for L1 finalization program-VK approval
(`l1_rollup.finalize_rollup`).

These assert observable finalization behavior — whether a finalization is
accepted or reverted, and the resulting on-chain state — not internal wiring.
The program-VK approval rules under test: L1 keeps a single combined
`approved_program_vks` set for the inner guests, and `finalize_rollup` reverts
any finalization whose committed VKs (the one combined
`public_inputs.program_vks` list, order bound to the proof) are not all
approved. The aggregation guest's own VK is the second public input of the
proof, and must be in the separate `approved_aggregation_program_vks` set.

A `_base_state()` / `_base_submission()` pair is built so every pre-existing
finalization check passes trivially, isolating the VK-approval checks as the only
variable across tests.

Run from the rollup_spec/ directory:  python -m pytest
"""

import pytest
from ethereum.crypto.hash import Hash32, keccak256
from ethereum_types.numeric import U64

from rollup_spec.l1_rollup import (
    FinalizationPublicInput,
    FinalizationSubmission,
    LinethRollupState,
    PlonkVerifier,
    SNARK_SCALAR_FIELD,
    compute_public_input,
    finalize_rollup,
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

_PARENT_DATA_ROLLING_HASH = Hash32(bytes([0x47]) * 32)
_END_DATA_ROLLING_HASH = Hash32(bytes([0x8D]) * 32)
_FINAL_SHARED_BLOB_CARRY_OVER_TAIL_BYTES = 500
_PARENT_BLOCK_HASH = Hash32(bytes([0x46]) * 32)
_END_BLOCK_HASH = Hash32(bytes([0x9A]) * 32)
_FTX_ROLLING_HASH = Hash32(bytes([0x44]) * 32)
_CHAIN_CONFIG_HASH = Hash32(bytes([0xC0]) * 32)


def _position_commitment(data_rolling_hash: Hash32, carry_over_tail_bytes: int) -> Hash32:
    """The `current_finalized_position_commitment` value sealing a given
    (dataRollingHash, tail count) end position (§3.6)."""
    return keccak256(data_rolling_hash + carry_over_tail_bytes.to_bytes(32, "big"))


def _base_state(approved_program_vks, parent_shared_blob_carry_over_tail_bytes: int = 0) -> LinethRollupState:
    """
    An L1 state whose continuity anchors exactly match `_base_submission()`'s
    public inputs, so all other finalization checks pass. `approved_program_vks` is the
    only knob the tests vary.
    """
    return LinethRollupState(
        current_finalized_position_commitment=_position_commitment(_PARENT_DATA_ROLLING_HASH, parent_shared_blob_carry_over_tail_bytes),
        current_finalized_last_block_hash=_PARENT_BLOCK_HASH,
        current_l2_block_number=U64(1000500),
        current_l2_block_timestamp=U64(1763000000),
        current_finalized_l1_l2_bridge_rolling_hash=ZERO_HASH,
        current_finalized_l1_l2_bridge_rolling_hash_message_number=U64(0),
        current_finalized_ftx_rolling_hash=_FTX_ROLLING_HASH,
        current_finalized_processed_ftx_number=U64(7),
        verifier=PlonkVerifier(chain_configuration_hash=_CHAIN_CONFIG_HASH),
        anchored_data_rolling_hashes={_END_DATA_ROLLING_HASH},
        approved_program_vks=set(approved_program_vks),
        approved_aggregation_program_vks={_AGGREGATION_VK},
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


def test_finalization_emits_exact_proven_messaging_offsets() -> None:
    state = _base_state(approved_program_vks=set())
    submission = _base_submission(program_vks=[])
    submission.public_inputs.l2_messaging_blocks_offsets = [1, 7, 20]
    assert finalize_rollup(state, submission, _AGGREGATION_VK, _PARENT_DATA_ROLLING_HASH, 0) == b"\x00\x01\x00\x07\x00\x14"


def test_finalization_rejects_out_of_range_or_repeated_messaging_offsets() -> None:
    for offsets in ([0], [21], [7, 7], [65536]):
        state = _base_state(approved_program_vks=set())
        submission = _base_submission(program_vks=[])
        submission.public_inputs.l2_messaging_blocks_offsets = offsets
        with pytest.raises(Exception, match="messaging block offset"):
            finalize_rollup(state, submission, _AGGREGATION_VK, _PARENT_DATA_ROLLING_HASH, 0)


def _finalize(state: LinethRollupState, submission: FinalizationSubmission) -> None:
    """`finalize_rollup`, supplying the (dataRollingHash, tail count) pair that opens
    `_base_state()`'s position commitment."""
    finalize_rollup(state, submission, _AGGREGATION_VK, _PARENT_DATA_ROLLING_HASH, 0)


def test_finalize_rollup_rejects_unapproved_aggregation_program_vk() -> None:
    # The final proof must come from an approved aggregation guest. An inner guest's VK does not
    # qualify, even though it is approved for its own role.
    for aggregation_vk in (Hash32(bytes([0xCD]) * 32), _ROLLUP_VK):
        state = _base_state(approved_program_vks={_EXEC_VK_A, _ROLLUP_VK})
        initial_commitment = state.current_finalized_position_commitment
        submission = _base_submission(program_vks=[_EXEC_VK_A, _ROLLUP_VK])
        with pytest.raises(Exception, match="aggregation program VK is not approved"):
            finalize_rollup(state, submission, aggregation_vk, _PARENT_DATA_ROLLING_HASH, 0)
        assert state.current_finalized_position_commitment == initial_commitment


def test_finalization_verifies_the_proof_against_the_hash_and_the_aggregation_program_vk(monkeypatch) -> None:
    # L1 hands the verifier two public inputs: the public-input hash, then the aggregation program VK.
    seen = []
    monkeypatch.setattr(
        "rollup_spec.l1_rollup.verify_rollup_aggregation_snark",
        lambda proof, public_inputs: seen.append(public_inputs) or True,
    )
    state = _base_state(approved_program_vks=set())
    submission = _base_submission(program_vks=[])
    _finalize(state, submission)
    assert seen == [[
        int.from_bytes(compute_public_input(submission.public_inputs), "big") % SNARK_SCALAR_FIELD,
        _AGGREGATION_VK_PUBLIC_INPUT,
    ]]


def test_finalize_rollup_rejects_a_proof_the_verifier_rejects(monkeypatch) -> None:
    monkeypatch.setattr("rollup_spec.l1_rollup.verify_rollup_aggregation_snark", lambda proof, public_inputs: False)
    state = _base_state(approved_program_vks=set())
    initial_commitment = state.current_finalized_position_commitment
    with pytest.raises(Exception, match="invalid rollup-aggregation proof"):
        _finalize(state, _base_submission(program_vks=[]))
    assert state.current_finalized_position_commitment == initial_commitment


def test_finalize_rollup_rejects_unapproved_program_vk() -> None:
    # A finalization containing an unapproved guest program VK is rejected.
    state = _base_state(approved_program_vks={_EXEC_VK_A})
    initial_commitment = state.current_finalized_position_commitment
    submission = _base_submission(program_vks=[_EXEC_VK_A, _ROLLUP_VK])
    with pytest.raises(Exception, match="program VK is not approved"):
        _finalize(state, submission)
    # Finalization reverted: state is unchanged.
    assert state.current_finalized_position_commitment == initial_commitment


def test_finalize_rollup_accepts_multiple_approved_program_vks() -> None:
    # Multiple approved guest programs can finalize together. The VKs are sorted
    # by byte value: 0xA1 (_EXEC_VK_B) < 0xAA (_EXEC_VK_A) < 0xBB (_ROLLUP_VK).
    state = _base_state(approved_program_vks={_EXEC_VK_A, _EXEC_VK_B, _ROLLUP_VK})
    submission = _base_submission(program_vks=[_EXEC_VK_B, _EXEC_VK_A, _ROLLUP_VK])
    _finalize(state, submission)  # must not raise
    # Finalization applied: block hash, block number, and position commitment
    # all advanced to the submission's end-of-range values.
    assert state.current_finalized_last_block_hash == _END_BLOCK_HASH
    assert int(state.current_l2_block_number) == 1000520
    assert state.current_finalized_position_commitment == _position_commitment(_END_DATA_ROLLING_HASH, _FINAL_SHARED_BLOB_CARRY_OVER_TAIL_BYTES)


def test_finalize_rollup_succeeds_when_all_program_vks_approved() -> None:
    # A finalization succeeds when every committed VK is approved.
    state = _base_state(approved_program_vks={_EXEC_VK_A, _ROLLUP_VK})
    submission = _base_submission(program_vks=[_EXEC_VK_A, _ROLLUP_VK])
    _finalize(state, submission)  # must not raise
    assert state.current_finalized_position_commitment == _position_commitment(_END_DATA_ROLLING_HASH, _FINAL_SHARED_BLOB_CARRY_OVER_TAIL_BYTES)
    assert int(state.current_l2_block_number) == 1000520


def test_finalize_rollup_rejects_chunk_boundary_start_inside_finalized_blob() -> None:
    parent_shared_blob_carry_over_tail_bytes = 9
    state = _base_state(approved_program_vks=set(), parent_shared_blob_carry_over_tail_bytes=parent_shared_blob_carry_over_tail_bytes)
    submission = _base_submission(program_vks=[], parent_shared_blob_carry_over_tail_bytes=0)

    with pytest.raises(Exception, match="parentSharedBlobCarryOverTailBytes does not match the finalized position"):
        finalize_rollup(state, submission, _AGGREGATION_VK, _PARENT_DATA_ROLLING_HASH, parent_shared_blob_carry_over_tail_bytes)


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


@pytest.mark.parametrize("message_number", [2, 3])
def test_finalization_rejects_a_message_number_not_above_the_stored_one(message_number: int) -> None:
    state = _state_with_l1_l2_rolling_hashes()
    state.l1_l2_rolling_hashes[U64(2)] = Hash32(bytes([0x11]) * 32)
    submission = _submission_ending_at(state.l1_l2_rolling_hashes[U64(message_number)], message_number)

    with pytest.raises(Exception, match="must increase"):
        _finalize(state, submission)

    assert int(state.current_finalized_l1_l2_bridge_rolling_hash_message_number) == 3
