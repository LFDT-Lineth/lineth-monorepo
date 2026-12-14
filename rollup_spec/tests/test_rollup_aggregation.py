"""
Unit tests for `assert_rollup_proof_continuity` (rollup_aggregation.py).

Each test isolates one continuity check: `left`/`right` are built seam-
consistent by default (`_left_pi()`/`_right_pi()` share matching parent/end
values at every checked field), then a single test overrides exactly the
field under test.

Run from the rollup_spec/ directory:  python -m pytest
"""

from dataclasses import replace

import pytest

from ethereum.crypto.hash import Hash32
from ethereum_types.numeric import U64

from rollup_spec.rollup import RollupProof, RollupPublicInput, VerifiableRollupProof, merkle_root_fixed_depth
from rollup_spec.rollup_aggregation import (
    RollupAggregationProofPrivateInput,
    assert_rollup_proof_continuity,
    pack_l2_l1_messages,
    run_rollup_aggregation_guest,
)


def _base_public_input(**overrides) -> RollupPublicInput:
    base = RollupPublicInput(
        end_block_number=U64(1000510),
        end_block_timestamp=U64(1763000200),
        end_l1_l2_bridge_rolling_hash=Hash32(bytes([0x33]) * 32),
        end_l1_l2_bridge_rolling_hash_message_number=U64(4),
        dynamic_chain_config_hash=Hash32(bytes([0xC0]) * 32),
        parent_ftx_rolling_hash=Hash32(bytes([0x44]) * 32),
        parent_ftx_number=U64(10),
        end_ftx_rolling_hash=Hash32(bytes([0x55]) * 32),
        end_processed_ftx_number=U64(12),
        parent_data_rolling_hash=Hash32(bytes([0x47]) * 32),
        end_data_rolling_hash=Hash32(bytes([0x8D]) * 32),
        parent_block_hash=Hash32(bytes([0x0A]) * 32),
        end_block_hash=Hash32(bytes([0x0B]) * 32),
        parent_shared_blob_carry_over_tail_bytes=0,
        final_shared_blob_carry_over_tail_bytes=0,
        l2_l1_messages=[],
        filtered_addresses=[],
        program_vks=[],
    )
    return replace(base, **overrides)


def _left_pi(**overrides) -> RollupPublicInput:
    # This proof's end-of-range values, which `_right_pi()` mirrors at its
    # start-of-range fields by default.
    defaults = dict(
        end_data_rolling_hash=Hash32(bytes([0x8D]) * 32),
        final_shared_blob_carry_over_tail_bytes=500,
        end_block_hash=Hash32(bytes([0x0B]) * 32),
        end_ftx_rolling_hash=Hash32(bytes([0x55]) * 32),
        end_processed_ftx_number=U64(12),
        block_count=10,
    )
    defaults.update(overrides)
    return _base_public_input(**defaults)


def _right_pi(**overrides) -> RollupPublicInput:
    defaults = dict(
        parent_data_rolling_hash=Hash32(bytes([0x8D]) * 32),
        parent_shared_blob_carry_over_tail_bytes=500,
        parent_block_hash=Hash32(bytes([0x0B]) * 32),
        parent_ftx_rolling_hash=Hash32(bytes([0x55]) * 32),
        parent_ftx_number=U64(12),
        block_count=10,
    )
    defaults.update(overrides)
    return _base_public_input(**defaults)


def _proof(public_inputs: RollupPublicInput) -> RollupProof:
    return RollupProof(public_inputs=public_inputs, start_block_number=U64(1000501))


def test_fully_continuous_proofs_pass() -> None:
    assert_rollup_proof_continuity(_proof(_left_pi()), _proof(_right_pi()))


@pytest.mark.parametrize("counts", [(0, 0), (20, 20), (32, 0), (0, 32), (32, 32)])
def test_pack_l2_l1_messages_across_rollup_boundaries(counts) -> None:
    lists = [
        [Hash32(i.to_bytes(32, "big")) for i in range(1, counts[0] + 1)],
        [Hash32(i.to_bytes(32, "big")) for i in range(101, counts[1] + 101)],
    ]
    combined = lists[0] + lists[1]
    expected = [merkle_root_fixed_depth(combined[start:start + 32], 5) for start in range(0, len(combined), 32)]
    assert pack_l2_l1_messages(lists) == expected


def test_pack_l2_l1_messages_matches_finalization_fixture_root() -> None:
    messages = [Hash32(bytes([0x77]) * 32), Hash32(bytes([0x88]) * 32)]
    assert pack_l2_l1_messages([messages, messages]) == [
        Hash32(bytes.fromhex("653b4727bb7c5a399279c43baa435a3f9eaf400982d6206e569662ea02666ab2")),
    ]


def test_aggregation_rebases_messaging_block_offsets() -> None:
    left = RollupProof(_left_pi(l2_messaging_blocks_offsets=[1, 10]), U64(1000501))
    right = RollupProof(_right_pi(end_block_number=U64(1000520), l2_messaging_blocks_offsets=[2]), U64(1000511))
    result = run_rollup_aggregation_guest(RollupAggregationProofPrivateInput(rollup_proofs=[
        VerifiableRollupProof(left, Hash32(bytes(32))),
        VerifiableRollupProof(right, Hash32(bytes(32))),
    ]))
    assert result.public_inputs.l2_messaging_blocks_offsets == [1, 10, 12]


def test_aggregation_commits_every_program_vk_verified_beneath_it() -> None:
    # The set holds the VK each rollup proof was verified against and the VKs that proof reports
    # for its l2-execution proofs, distinct and sorted by byte value.
    exec_a, exec_b = Hash32(bytes([0xAA]) * 32), Hash32(bytes([0xA1]) * 32)
    rollup_a, rollup_b = Hash32(bytes([0xBB]) * 32), Hash32(bytes([0xB1]) * 32)
    result = run_rollup_aggregation_guest(RollupAggregationProofPrivateInput(rollup_proofs=[
        VerifiableRollupProof(RollupProof(_left_pi(program_vks=[exec_b, exec_a]), U64(1000501)), rollup_a),
        VerifiableRollupProof(RollupProof(_right_pi(end_block_number=U64(1000520), program_vks=[exec_a]), U64(1000511)), rollup_b),
    ]))
    assert result.public_inputs.program_vks == [exec_b, exec_a, rollup_b, rollup_a]


def test_aggregation_rejects_offset_past_proven_block_range() -> None:
    proof = RollupProof(_left_pi(l2_messaging_blocks_offsets=[11]), U64(1000501))
    with pytest.raises(Exception, match="messaging block offset"):
        run_rollup_aggregation_guest(RollupAggregationProofPrivateInput(rollup_proofs=[
            VerifiableRollupProof(proof, Hash32(bytes(32))),
        ]))


def test_data_rolling_hash_mismatch_is_rejected() -> None:
    right = _proof(_right_pi(parent_data_rolling_hash=Hash32(bytes([0x99]) * 32)))
    with pytest.raises(Exception, match="dataRollingHash continuity"):
        assert_rollup_proof_continuity(_proof(_left_pi()), right)


def test_carry_over_tail_bytes_mismatch_is_rejected() -> None:
    right = _proof(_right_pi(parent_shared_blob_carry_over_tail_bytes=501))
    with pytest.raises(Exception, match="tail-count continuity"):
        assert_rollup_proof_continuity(_proof(_left_pi()), right)


def test_canonical_chunk_boundary_handoff_is_accepted() -> None:
    left = _proof(_left_pi(final_shared_blob_carry_over_tail_bytes=0))
    right = _proof(_right_pi(parent_shared_blob_carry_over_tail_bytes=0))
    assert_rollup_proof_continuity(left, right)


def test_noncanonical_full_blob_carry_over_tail_bytes_handoff_is_rejected() -> None:
    left = _proof(_left_pi(final_shared_blob_carry_over_tail_bytes=131072))
    right = _proof(_right_pi(parent_shared_blob_carry_over_tail_bytes=0))
    with pytest.raises(Exception, match="tail-count continuity"):
        assert_rollup_proof_continuity(left, right)


def test_adjacent_proofs_need_not_agree_on_the_l1_l2_rolling_hash_pair() -> None:
    left = _proof(_left_pi(
        end_l1_l2_bridge_rolling_hash=Hash32(bytes([0x33]) * 32),
        end_l1_l2_bridge_rolling_hash_message_number=U64(4),
    ))
    right = _proof(_right_pi(
        end_l1_l2_bridge_rolling_hash=Hash32(bytes(32)),
        end_l1_l2_bridge_rolling_hash_message_number=U64(0),
    ))
    assert_rollup_proof_continuity(left, right)


def test_block_hash_mismatch_is_rejected() -> None:
    right = _proof(_right_pi(parent_block_hash=Hash32(bytes([0x99]) * 32)))
    with pytest.raises(Exception, match="block-hash continuity"):
        assert_rollup_proof_continuity(_proof(_left_pi()), right)


def test_dynamic_chain_config_mismatch_is_rejected() -> None:
    right = _proof(_right_pi(dynamic_chain_config_hash=Hash32(bytes([0x99]) * 32)))
    with pytest.raises(Exception, match="dynamic chain configuration continuity"):
        assert_rollup_proof_continuity(_proof(_left_pi()), right)


def test_ftx_rolling_hash_mismatch_is_rejected() -> None:
    right = _proof(_right_pi(parent_ftx_rolling_hash=Hash32(bytes([0x99]) * 32)))
    with pytest.raises(Exception, match="FTX rolling-hash continuity"):
        assert_rollup_proof_continuity(_proof(_left_pi()), right)


def test_ftx_processed_number_mismatch_is_rejected() -> None:
    right = _proof(_right_pi(parent_ftx_number=U64(999)))
    with pytest.raises(Exception, match="processed-FTX-number continuity"):
        assert_rollup_proof_continuity(_proof(_left_pi()), right)
