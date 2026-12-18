"""
Round-trip tests for the V1 JSON <-> guest-dataclass codec (`proof_io_v1.py`).

These load the fully-valid fixtures under `prover_io/testdata/` (mutually
consistent request/response pairs) and assert the codec round-trip against them.
The fixtures are the language-neutral golden vectors: any implementation (Go
prover, Kotlin coordinator, …) can load them and assert its own serializer
round-trips them byte-for-byte. The codec here is the wire authority; the guest
dataclasses are the logical model.

Run from the rollup_spec/ directory:  python -m pytest
"""

import json
from pathlib import Path

import ckzg
import pytest

import rollup_spec
from ethereum.crypto.hash import Hash32, keccak256
from ethereum.crypto.kzg import KZGCommitment, kzg_commitment_to_versioned_hash
from ethereum.state import Address
from ethereum_types.numeric import U64

from rollup_spec.block import ForcedTransactionAcceptance
from rollup_spec.l1_rollup import FinalizationPublicInput, FinalizationSubmission
from rollup_spec.l2_execution import (
    L2ExecutionProof,
    L2ExecutionProofPublicInput,
)
from rollup_spec.l2_execution_ssz import decode_l2_execution_output_ssz, encode_l2_execution_output
from rollup_spec.rollup import RollupProof, RollupPublicInput, trusted_setup
from rollup_spec.rollup_ssz import decode_rollup_output_ssz, encode_rollup_output
from rollup_spec.proof_io_v1 import (
    ProofIoError,
    decode_aggregation_request,
    decode_aggregation_request_json,
    decode_request,
    decode_request_json,
    decode_rollup_request,
    decode_rollup_request_json,
    encode_aggregation_response,
    encode_response,
    encode_rollup_response,
)
from rollup_spec.rollup_aggregation import run_rollup_aggregation_guest
from rollup_spec.stateless_input import decode_stateless_input_ssz

# Locate the golden-vector fixtures via the installed package, so the test does
# not depend on its own location relative to the data.
_TESTDATA_DIR = Path(rollup_spec.__file__).resolve().parent / "prover_io" / "testdata"
_PROVER_VERSION = "4.0.0-riscv"


def _fixture(name: str) -> Path:
    """Resolve `<name>.json`, allowing an optional `<startBlock>-<endBlock>-` prefix."""
    matches = sorted(_TESTDATA_DIR.glob(f"*{name}"))
    assert matches, f"no fixture matching *{name} in {_TESTDATA_DIR}"
    assert len(matches) == 1, f"multiple fixtures matching *{name}: {matches}"
    return matches[0]

# ProgramVK anchoring test vectors (match the byte-patterns in the fixtures).
# Origins are noted for tracing only — on the wire/L1 they form one combined
# `programVks` set.
_EXEC_VK = Hash32(bytes([0xAA]) * 32)
_ROLLUP_VK = Hash32(bytes([0xBB]) * 32)
_AGGREGATION_VK = Hash32(bytes([0xCC]) * 32)
_VERIFIER_HASH = Hash32(bytes([0x5E]) * 32)


def _load(path: Path) -> dict:
    return json.loads(path.read_text())


def _valid_request() -> dict:
    return _load(_fixture("getZkL2ExecutionProofV1.request.json"))


@pytest.mark.parametrize("name, decoder", [
    ("getZkL2ExecutionProofV1.request.json", decode_request),
    ("getZkRollupProofV1.request.json", decode_rollup_request),
    ("getZkRollupAggregationProofV1.request.json", decode_aggregation_request),
])
def test_request_envelope_validates_guest_id_and_proving_system(name, decoder) -> None:
    request = _load(_fixture(name))
    assert len(bytes.fromhex(request["guestProgramId"][2:])) == 32
    assert request["provingSystem"]
    assert "programVk" not in request
    decoder(request)


@pytest.mark.parametrize("name, decoder", [
    ("getZkL2ExecutionProofV1.request.json", decode_request),
    ("getZkRollupProofV1.request.json", decode_rollup_request),
    ("getZkRollupAggregationProofV1.request.json", decode_aggregation_request),
])
def test_request_envelope_rejects_invalid_guest_identity(name, decoder) -> None:
    request = _load(_fixture(name))
    with pytest.raises(ProofIoError, match="programVk"):
        decoder({**request, "programVk": request["guestProgramId"]})
    with pytest.raises(ProofIoError, match="guestProgramId"):
        decoder({**request, "guestProgramId": "0x00"})
    with pytest.raises(ProofIoError, match="provingSystem"):
        decoder({**request, "provingSystem": ""})


def _expected_response() -> dict:
    return _load(_fixture("getZkL2ExecutionProofV1.response.json"))


def _sample_proof() -> L2ExecutionProof:
    pi = L2ExecutionProofPublicInput(
        parent_block_hash=Hash32(bytes([0x0A]) * 32),
        end_block_hash=Hash32(bytes([0x0B]) * 32),
        end_block_number=U64(1000503),
        end_block_timestamp=U64(1763000123),
        l2_l1_messages=[Hash32(bytes([0x08]) * 32)],
        end_l1_l2_bridge_rolling_hash=Hash32(bytes([0x03]) * 32),
        end_l1_l2_bridge_rolling_hash_message_number=U64(5),
        dynamic_chain_config_hash=Hash32(bytes([0xC0]) * 32),
        parent_ftx_rolling_hash=Hash32(bytes([0x04]) * 32),
        parent_ftx_number=U64(15),
        end_ftx_rolling_hash=Hash32(bytes([0x05]) * 32),
        end_processed_ftx_number=U64(18),
        filtered_addresses=[Address(bytes([0x09]) * 20)],
        tx_froms_hash=Hash32(bytes([0x07]) * 32),
        block_count=3,
    )
    return L2ExecutionProof(
        public_inputs=pi,
        start_block_number=U64(1000501),
        proof=b"\xde\xad\xbe\xef",
    )


# ── request decode ─────────────────────────────────────────────────────────────


def test_decode_request_maps_all_fields_and_renames() -> None:
    req = decode_request(_valid_request())

    assert bytes(req.parent_ftx_rolling_hash) == bytes([0x0A]) * 32
    assert int(req.parent_last_processed_ftx_number) == 15

    assert bytes(req.chain_config.l2_message_service_address) == bytes([0x11]) * 20
    assert bytes(req.chain_config.coinbase) == bytes([0x00]) * 20
    assert int(req.chain_config.chain_id) == 59144

    assert len(req.payloads) == 2
    # The readable statelessInput object was SSZ-encoded into stateless_input_ssz
    # (the prover's encode step); decoding it back recovers the payload.
    si0 = decode_stateless_input_ssz(req.payloads[0].stateless_input_ssz)
    assert int(si0.new_payload_request.execution_payload.block_number) == 10
    assert int(si0.chain_config.chain_id) == 59144
    assert si0.chain_config.active_fork.value == "Amsterdam"
    assert len(si0.new_payload_request.execution_payload.transactions) == 1
    ftxs = req.payloads[0].rollup_extension.forced_transactions
    assert len(ftxs) == 1
    assert int(ftxs[0].number) == 16
    assert int(ftxs[0].deadline) == 1000599
    assert bytes(ftxs[0].signed_tx_rlp) == bytes.fromhex("02f86b")
    assert ftxs[0].acceptance == ForcedTransactionAcceptance.INCLUDED

    ftxs = req.payloads[1].rollup_extension.forced_transactions
    assert int(
        decode_stateless_input_ssz(req.payloads[1].stateless_input_ssz)
        .new_payload_request.execution_payload.block_number
    ) == 11
    assert len(ftxs) == 2
    assert int(ftxs[0].number) == 17
    assert int(ftxs[0].deadline) == 1000600
    assert bytes(ftxs[0].signed_tx_rlp) == bytes.fromhex("02f86b")
    assert ftxs[0].acceptance == ForcedTransactionAcceptance.INCLUDED
    assert ftxs[1].acceptance == ForcedTransactionAcceptance.FILTERED_ADDRESS_TO
    assert bytes(ftxs[1].signed_tx_rlp) == b""


def test_stateless_input_of_osaka_is_decoded() -> None:
    req = _valid_request()
    req["proofRequest"]["chainConfig"]["forkName"] = "Osaka"
    si = decode_stateless_input_ssz(decode_request(req).payloads[0].stateless_input_ssz)
    assert si.chain_config.active_fork.value == "Osaka"


def test_stateless_input_of_a_fork_no_guest_is_built_for_is_rejected() -> None:
    req = _valid_request()
    req["proofRequest"]["chainConfig"]["forkName"] = "Prague"
    with pytest.raises(ProofIoError, match=r"fork index \d+ \(Prague\)"):
        decode_request(req)


def test_unknown_payload_field_is_ignored() -> None:
    req = _valid_request()
    # The codec reads only the keys it needs, so an unknown payload field is
    # ignored (matching the coordinator's lenient Jackson config).
    req["proofRequest"]["payloads"][0]["_debugStatelessInput"] = {"garbage": [1, 2, 3]}
    decoded = decode_request(req)
    assert int(
        decode_stateless_input_ssz(decoded.payloads[0].stateless_input_ssz)
        .new_payload_request.execution_payload.block_number
    ) == 10


def test_missing_required_field_is_rejected() -> None:
    req = _valid_request()
    del req["proofRequest"]["chainConfig"]["l2MessageServiceAddress"]
    with pytest.raises(ProofIoError, match="l2MessageServiceAddress"):
        decode_request(req)


def test_system_contracts_are_decoded() -> None:
    sc = decode_request(_valid_request()).chain_config.system_contracts
    assert bytes(sc.deposit) == bytes.fromhex("94d4a7449B968b839dcbc64A61F195CA300986ae")
    assert bytes(sc.withdrawal_request) == bytes.fromhex("66355689a9f067eeb9dc9d899E4192676988279C")
    assert bytes(sc.consolidation_request) == bytes.fromhex("F0e003F0dE2d583Ae28FA8cBF66aa096CdAce3ff")
    assert bytes(sc.beacon_roots) == bytes.fromhex("000F3df6D732807Ef1319fB7B8bB8522d0Beac02")
    assert bytes(sc.history_storage) == bytes.fromhex("0000F90827F1C53a10cb7A02335B175320002935")
    assert bytes(sc.builder_deposit_request) == bytes.fromhex("0000BFF46984E3725691FA540A8C7589300D8282")
    assert bytes(sc.builder_exit_request) == bytes.fromhex("000064D678505AD48F8CCB093BC65613800E8282")


def test_missing_system_contracts_is_rejected() -> None:
    req = _valid_request()
    del req["proofRequest"]["chainConfig"]["systemContracts"]
    with pytest.raises(ProofIoError, match="systemContracts"):
        decode_request(req)


def test_missing_system_contract_address_is_rejected() -> None:
    req = _valid_request()
    del req["proofRequest"]["chainConfig"]["systemContracts"]["builderExitRequest"]
    with pytest.raises(ProofIoError, match="builderExitRequest"):
        decode_request(req)


def test_short_system_contract_address_is_rejected() -> None:
    req = _valid_request()
    req["proofRequest"]["chainConfig"]["systemContracts"]["deposit"] = "0x1234"
    with pytest.raises(ProofIoError, match="deposit.*20-byte"):
        decode_request(req)


def test_unknown_acceptance_is_rejected() -> None:
    req = _valid_request()
    req["proofRequest"]["payloads"][1]["rollupExtension"]["forcedTransactions"][0]["acceptance"] = "MAYBE"
    with pytest.raises(ProofIoError, match="acceptance"):
        decode_request(req)


def test_malformed_hex_is_rejected() -> None:
    req = _valid_request()
    req["proofRequest"]["parentFtxRollingHash"] = "0xnothex"
    with pytest.raises(ProofIoError, match="parentFtxRollingHash"):
        decode_request(req)


def test_non_hex_quantity_is_rejected() -> None:
    req = _valid_request()
    req["proofRequest"]["parentFtxNumber"] = "100"  # decimal string, not int / 0x-hex
    with pytest.raises(ProofIoError, match="parentFtxNumber"):
        decode_request(req)


def test_u64_accepts_hex_quantity() -> None:
    req = _valid_request()
    req["proofRequest"]["chainConfig"]["chainId"] = "0xe708"  # 59144
    decoded = decode_request(req)
    assert int(decoded.chain_config.chain_id) == 59144


def test_decode_request_json_round_trips() -> None:
    decoded = decode_request_json(json.dumps(_valid_request()))
    assert int(decoded.chain_config.chain_id) == 59144


def test_decode_request_json_ignores_unknown_field() -> None:
    # The codec reads only the keys it needs (matching the coordinator's lenient
    # Jackson config, FAIL_ON_UNKNOWN_PROPERTIES=false), so unknown fields are
    # ignored rather than rejected.
    obj = _valid_request()
    obj["unexpectedField"] = 123
    decoded = decode_request_json(json.dumps(obj))
    assert int(decoded.chain_config.chain_id) == 59144


# ── response encode ──────────────────────────────────────────────────────────


def test_encode_response_matches_fixture_exactly() -> None:
    # The testdata request/response pair is mutually consistent: _sample_proof()
    # is the L2ExecutionProof a guest run over the request fixture would yield,
    # so its encoding must equal the response fixture (dict equality).
    out = encode_response(_sample_proof(), prover_version=_PROVER_VERSION, program_vk=_EXEC_VK)
    assert out == _expected_response()


def test_encode_response_shape_and_values() -> None:
    out = encode_response(_sample_proof(), prover_version="4.0.0-riscv", program_vk=_EXEC_VK)

    assert out["proverVersion"] == "4.0.0-riscv"
    assert out["proof"] == "0xdeadbeef"
    assert out["startBlockNumber"] == 1000501
    # endBlockNumber is not duplicated at top level; it is in the guest output.
    assert "endBlockNumber" not in out
    # guestOutput is the guest output as the guest wrote it: keccak256(frame) || frame.
    assert out["guestOutput"] == "0x" + encode_l2_execution_output(_sample_proof()).hex()
    assert decode_l2_execution_output_ssz(bytes.fromhex(out["guestOutput"][2:])) == _sample_proof().public_inputs
    # §ProgramVK anchoring: the exec guest's own VK, carried on the proof
    # (host-attached, not part of the guest output: a guest cannot attest its own VK).
    assert out["programVk"] == "0x" + ("aa" * 32)
    assert set(out.keys()) == {
        "proverVersion", "proof", "startBlockNumber", "guestOutput", "programVk",
    }


def test_empty_proof_bytes_encode_as_0x() -> None:
    proof = _sample_proof()
    proof.proof = b""
    out = encode_response(proof, prover_version="v", program_vk=_EXEC_VK)
    assert out["proof"] == "0x"


# ══════════════════════════════════════════════════════════════════════════════
# Rollup proof (V1)
# ══════════════════════════════════════════════════════════════════════════════


def _valid_rollup_request() -> dict:
    return _load(_fixture("getZkRollupProofV1.request.json"))


def _expected_rollup_response() -> dict:
    return _load(_fixture("getZkRollupProofV1.response.json"))


def _sample_rollup_public_input() -> RollupPublicInput:
    return RollupPublicInput(
        end_block_number=U64(1000520),
        end_block_timestamp=U64(1763000457),
        end_l1_l2_bridge_rolling_hash=Hash32(bytes([0x33]) * 32),
        end_l1_l2_bridge_rolling_hash_message_number=U64(7),
        dynamic_chain_config_hash=Hash32(bytes([0xC0]) * 32),
        parent_ftx_rolling_hash=Hash32(bytes([0x44]) * 32),
        parent_ftx_number=U64(7),
        end_ftx_rolling_hash=Hash32(bytes([0x55]) * 32),
        end_processed_ftx_number=U64(9),
        parent_data_rolling_hash=Hash32(bytes([0x47]) * 32),
        end_data_rolling_hash=Hash32(bytes([0x8D]) * 32),
        parent_block_hash=Hash32(bytes([0x0A]) * 32),
        end_block_hash=Hash32(bytes([0x0B]) * 32),
        parent_shared_blob_carry_over_tail_bytes=4,
        final_shared_blob_carry_over_tail_bytes=0,
        l2_l1_messages=[Hash32(bytes([0x08]) * 32)] * 2,
        filtered_addresses=[Address(bytes([0x03]) * 20), Address(bytes([0x04]) * 20)],
        program_vks=[_EXEC_VK],
        block_count=20,
    )


def _sample_rollup_proof() -> RollupProof:
    return RollupProof(
        public_inputs=_sample_rollup_public_input(),
        start_block_number=U64(1000501),
        proof=b"\xde\xad\xbe\xef",
    )


# ── rollup request decode ──────────────────────────────────────────────────────


def test_decode_rollup_request_maps_all_fields() -> None:
    req = decode_rollup_request(_valid_rollup_request())

    assert int(req.chain_id) == 59144
    # parentDataRollingHash (top-level) -> parent_data_rolling_hash; the outbound endDataRollingHash/finalSharedBlobCarryOverTailBytes are
    # recomputed by the guest and not echoed in the request.
    assert bytes(req.parent_data_rolling_hash) == bytes([0x47]) * 32
    assert req.parent_shared_blob_carry_over_tail_bytes == 68
    assert bytes(req.parent_blob_data_rolling_hash) == bytes([0x39]) * 32

    assert len(req.conflations) == 2
    assert req.conflations[0].block_rlps == [bytes.fromhex("f90215a0"), bytes.fromhex("f90216b1")]
    assert req.conflations[1].block_rlps == [bytes.fromhex("f90215aa"), bytes.fromhex("f90216bb")]

    assert len(req.chunks) == 1
    assert req.chunks[0].is_calldata is False
    assert req.chunks[0].calldata_bytes == b""
    assert len(req.chunks[0].blob_bytes) == 131072
    assert len(req.chunks[0].kzg_commitment) == 48
    assert len(req.chunks[0].kzg_proof) == 48

    assert len(req.l2_execution_proofs) == 2
    verifiable = req.l2_execution_proofs[0]
    proof = verifiable.proof
    assert bytes(proof.proof) == bytes.fromhex("abcdef")
    assert int(proof.start_block_number) == 10
    # endBlockNumber is read from the public inputs, not a wrapper field.
    assert int(proof.public_inputs.end_block_number) == 11
    assert bytes(proof.public_inputs.parent_block_hash) == bytes([0x0A]) * 32
    assert proof.public_inputs.l2_l1_messages == [Hash32(bytes([0x08]) * 32)]
    assert int(proof.public_inputs.parent_ftx_number) == 15
    assert int(proof.public_inputs.end_processed_ftx_number) == 18
    assert proof.public_inputs.filtered_addresses == [Address(bytes([0x03]) * 20), Address(bytes([0x04]) * 20)]
    # §ProgramVK anchoring: the exec proof's VK is read from the request, onto
    # the coordinator-populated wrapper, not the guest-emitted proof itself.
    assert verifiable.program_vk == _EXEC_VK

    verifiable2 = req.l2_execution_proofs[1]
    proof2 = verifiable2.proof
    assert bytes(proof2.proof) == bytes.fromhex("abcdff")
    assert int(proof2.start_block_number) == 12
    assert int(proof2.public_inputs.end_block_number) == 14
    assert int(proof2.public_inputs.parent_ftx_number) == 18


@pytest.mark.parametrize(
    "corrupt",
    [
        pytest.param(lambda out: out[:33], id="shorter than the hash and the schema id"),
        pytest.param(lambda out: bytes([out[0] ^ 1]) + out[1:], id="wrong hash"),
        pytest.param(lambda out: keccak256(b"\x00\x05" + out[34:]) + b"\x00\x05" + out[34:], id="wrong schema id"),
    ],
)
def test_decode_rollup_request_rejects_invalid_embedded_guest_output(corrupt) -> None:
    req = _valid_rollup_request()
    embedded = req["proofRequest"]["l2ExecutionProofs"][0]
    embedded["guestOutput"] = "0x" + corrupt(bytes.fromhex(embedded["guestOutput"][2:])).hex()
    with pytest.raises(ProofIoError, match=r"l2ExecutionProofs\[0\]\.guestOutput"):
        decode_rollup_request(req)


def test_decode_rollup_request_requires_embedded_guest_output() -> None:
    req = _valid_rollup_request()
    del req["proofRequest"]["l2ExecutionProofs"][0]["guestOutput"]
    with pytest.raises(ProofIoError, match="guestOutput"):
        decode_rollup_request(req)


def test_decode_rollup_request_missing_field_is_rejected() -> None:
    req = _valid_rollup_request()
    del req["proofRequest"]["parentDataRollingHash"]
    with pytest.raises(ProofIoError, match="parentDataRollingHash"):
        decode_rollup_request(req)


def test_decode_rollup_request_empty_conflations_is_rejected() -> None:
    req = _valid_rollup_request()
    req["proofRequest"]["conflations"] = []
    with pytest.raises(ProofIoError, match="conflations"):
        decode_rollup_request(req)


def test_decode_rollup_request_empty_chunks_is_rejected() -> None:
    req = _valid_rollup_request()
    req["proofRequest"]["chunks"] = []
    with pytest.raises(ProofIoError, match="chunks"):
        decode_rollup_request(req)


def test_decode_rollup_request_empty_l2_execution_proofs_is_rejected() -> None:
    req = _valid_rollup_request()
    req["proofRequest"]["l2ExecutionProofs"] = []
    with pytest.raises(ProofIoError, match="l2ExecutionProofs"):
        decode_rollup_request(req)


def test_decode_rollup_request_non_array_conflations_is_rejected() -> None:
    req = _valid_rollup_request()
    req["proofRequest"]["conflations"] = {"not": "an array"}
    with pytest.raises(ProofIoError, match="conflations"):
        decode_rollup_request(req)


def test_decode_rollup_request_malformed_chunk_hash_is_rejected() -> None:
    req = _valid_rollup_request()
    req["proofRequest"]["chunks"][0] = "0xnothex"
    with pytest.raises(ProofIoError, match="chunks"):
        decode_rollup_request(req)


def test_rollup_request_fixture_blob_chunk_carries_a_valid_blob_kzg_proof() -> None:
    chunk = decode_rollup_request(_valid_rollup_request()).chunks[0]

    assert kzg_commitment_to_versioned_hash(KZGCommitment(chunk.kzg_commitment)) == chunk.chunk_hash
    assert ckzg.verify_blob_kzg_proof(chunk.blob_bytes, chunk.kzg_commitment, chunk.kzg_proof, trusted_setup())


def test_decode_rollup_request_is_calldata_true_decodes() -> None:
    req = _valid_rollup_request()
    req["proofRequest"]["chunks"][0].update(
        isCalldata=True, calldataBytes="0x" + "01" * 131073, blobBytes="0x", kzgCommitment="0x", kzgProof="0x",
    )
    out = decode_rollup_request(req)
    assert out.chunks[0].is_calldata is True
    assert out.chunks[0].calldata_bytes == bytes([1]) * 131073
    assert out.chunks[0].blob_bytes == b""
    assert out.chunks[0].kzg_commitment == b""
    assert out.chunks[0].kzg_proof == b""


@pytest.mark.parametrize("blob_hex", [None, "0x", "0x00"])
def test_blob_chunk_requires_full_physical_blob(blob_hex) -> None:
    req = _valid_rollup_request()
    if blob_hex is None:
        del req["proofRequest"]["chunks"][0]["blobBytes"]
    else:
        req["proofRequest"]["chunks"][0]["blobBytes"] = blob_hex
    with pytest.raises(ProofIoError, match="blobBytes"):
        decode_rollup_request(req)


def test_calldata_chunk_requires_empty_physical_blob() -> None:
    req = _valid_rollup_request()
    req["proofRequest"]["chunks"][0].update(isCalldata=True, calldataBytes="0x01")
    with pytest.raises(ProofIoError, match="blobBytes"):
        decode_rollup_request(req)


@pytest.mark.parametrize("field", ["kzgCommitment", "kzgProof"])
@pytest.mark.parametrize("hex_value", ["0x", "0x00", "0x" + "00" * 47, "0x" + "00" * 49])
def test_blob_chunk_requires_48_byte_kzg_fields(field, hex_value) -> None:
    req = _valid_rollup_request()
    req["proofRequest"]["chunks"][0][field] = hex_value
    with pytest.raises(ProofIoError, match=f"{field}.*48 bytes"):
        decode_rollup_request(req)


@pytest.mark.parametrize("field", ["kzgCommitment", "kzgProof"])
def test_calldata_chunk_requires_empty_kzg_fields(field) -> None:
    req = _valid_rollup_request()
    req["proofRequest"]["chunks"][0].update(
        isCalldata=True, calldataBytes="0x01", blobBytes="0x", kzgCommitment="0x", kzgProof="0x",
    )
    req["proofRequest"]["chunks"][0][field] = "0x" + "00" * 48
    with pytest.raises(ProofIoError, match=f"{field}.*empty for calldata"):
        decode_rollup_request(req)


@pytest.mark.parametrize("field", ["isCalldata", "calldataBytes", "kzgCommitment", "kzgProof"])
def test_decode_rollup_request_missing_chunk_field_is_rejected(field) -> None:
    req = _valid_rollup_request()
    del req["proofRequest"]["chunks"][0][field]
    with pytest.raises(ProofIoError, match=field):
        decode_rollup_request(req)


@pytest.mark.parametrize("bad", [-1, True, "one", 2**64])
def test_decode_rollup_request_invalid_calldata_bytes_is_rejected(bad) -> None:
    req = _valid_rollup_request()
    req["proofRequest"]["chunks"][0]["calldataBytes"] = bad
    with pytest.raises(ProofIoError, match="calldataBytes"):
        decode_rollup_request(req)


def test_decode_rollup_request_rejects_nonempty_blob_calldata_bytes() -> None:
    req = _valid_rollup_request()
    req["proofRequest"]["chunks"][0]["calldataBytes"] = "0x01"
    with pytest.raises(ProofIoError, match="empty for a blob"):
        decode_rollup_request(req)


def test_decode_rollup_request_rejects_empty_calldata_bytes() -> None:
    req = _valid_rollup_request()
    req["proofRequest"]["chunks"][0]["isCalldata"] = True
    req["proofRequest"]["chunks"][0]["blobBytes"] = "0x"
    with pytest.raises(ProofIoError, match="nonempty for calldata"):
        decode_rollup_request(req)


@pytest.mark.parametrize("bad", ["true", 1, 0, "false"])
def test_decode_rollup_request_non_boolean_is_calldata_is_rejected(bad) -> None:
    req = _valid_rollup_request()
    req["proofRequest"]["chunks"][0]["isCalldata"] = bad
    with pytest.raises(ProofIoError, match="isCalldata"):
        decode_rollup_request(req)


def test_decode_rollup_request_json_round_trips() -> None:
    decoded = decode_rollup_request_json(json.dumps(_valid_rollup_request()))
    assert int(decoded.chain_id) == 59144


# ── rollup response encode ─────────────────────────────────────────────────────


def test_encode_rollup_response_matches_fixture_exactly() -> None:
    out = encode_rollup_response(_sample_rollup_proof(), prover_version=_PROVER_VERSION, program_vk=_ROLLUP_VK)
    assert out == _expected_rollup_response()


def test_encode_rollup_response_shape_and_values() -> None:
    out = encode_rollup_response(_sample_rollup_proof(), prover_version="4.0.0-riscv", program_vk=_ROLLUP_VK)

    assert out["proverVersion"] == "4.0.0-riscv"
    assert out["proof"] == "0xdeadbeef"
    assert out["startBlockNumber"] == 1000501
    # endBlockNumber is not duplicated at top level; it is in the guest output.
    assert "endBlockNumber" not in out
    # guestOutput is the guest output as the guest wrote it: keccak256(frame) || frame.
    assert out["guestOutput"] == "0x" + encode_rollup_output(_sample_rollup_proof()).hex()
    assert decode_rollup_output_ssz(bytes.fromhex(out["guestOutput"][2:])) == _sample_rollup_proof().public_inputs
    assert out["programVk"] == "0x" + ("bb" * 32)
    assert set(out.keys()) == {
        "proverVersion", "programVk", "proof", "startBlockNumber", "guestOutput",
    }


# ══════════════════════════════════════════════════════════════════════════════
# Rollup-aggregation proof (V1)
# ══════════════════════════════════════════════════════════════════════════════


def _valid_aggregation_request() -> dict:
    return _load(_fixture("getZkRollupAggregationProofV1.request.json"))


def _expected_aggregation_response() -> dict:
    return _load(_fixture("getZkRollupAggregationProofV1.response.json"))


def _sample_finalization_submission() -> FinalizationSubmission:
    # Independently constructed finalization public inputs for serialization.
    # `proof` is a placeholder the prover would fill; here it stands in as
    # 0xdeadbeef to exercise serialization.
    rollup_pi = _sample_rollup_public_input()
    return FinalizationSubmission(
        public_inputs=FinalizationPublicInput(
            **{name: getattr(rollup_pi, name) for name in FinalizationPublicInput.__dataclass_fields__
               if name not in ("program_vks", "parent_shared_blob_carry_over_tail_bytes", "l2_l1_roots", "l2_l1_tree_depth", "filtered_addresses")},
            parent_shared_blob_carry_over_tail_bytes=0,
            l2_l1_tree_depth=5,
            l2_l1_roots=[Hash32(bytes.fromhex(root[2:])) for root in _expected_aggregation_response()["publicInputs"]["l2L1Roots"]],
            filtered_addresses=[Address(bytes([0x01]) * 20)],
            program_vks=[_EXEC_VK, _ROLLUP_VK],
        ),
        proof=b"\xde\xad\xbe\xef",
    )


# ── aggregation request decode ──────────────────────────────────────────────────


def test_decode_aggregation_request_maps_all_fields() -> None:
    req = decode_aggregation_request(_valid_aggregation_request())

    assert len(req.rollup_proofs) == 2
    verifiable = req.rollup_proofs[0]
    proof = verifiable.proof
    assert bytes(proof.proof) == bytes.fromhex("abcdef")
    assert int(proof.start_block_number) == 10
    # endBlockNumber is read from the public inputs, not a wrapper field.
    assert int(proof.public_inputs.end_block_number) == 11
    assert proof.public_inputs.l2_l1_messages == [Hash32(bytes([0x77]) * 32), Hash32(bytes([0x88]) * 32)]
    assert proof.public_inputs.filtered_addresses == [Address(bytes([0x01]) * 20)]
    # §ProgramVK anchoring: the rollup proof's own VK, on the coordinator-
    # populated wrapper, plus its single combined program_vks list (here the
    # exec VK it verified).
    assert verifiable.program_vk == _ROLLUP_VK
    assert proof.public_inputs.program_vks == [_EXEC_VK]

    pi = proof.public_inputs
    assert int(pi.end_block_timestamp) == 1763000457
    assert int(pi.end_l1_l2_bridge_rolling_hash_message_number) == 7
    assert int(pi.parent_ftx_number) == 15
    assert int(pi.end_processed_ftx_number) == 18
    assert bytes(pi.parent_data_rolling_hash) == bytes([0x47]) * 32
    assert bytes(pi.end_data_rolling_hash) == bytes([0x8D]) * 32

    verifiable2 = req.rollup_proofs[1]
    proof2 = verifiable2.proof
    assert bytes(proof2.proof) == bytes.fromhex("abcdff")
    assert int(proof2.start_block_number) == 12
    assert int(proof2.public_inputs.end_block_number) == 18
    assert int(proof2.public_inputs.parent_ftx_number) == 18


def test_decode_aggregation_request_empty_rollup_proofs_is_rejected() -> None:
    req = _valid_aggregation_request()
    req["proofRequest"]["rollupProofs"] = []
    with pytest.raises(ProofIoError, match="rollupProofs"):
        decode_aggregation_request(req)


def test_decode_aggregation_request_non_array_rollup_proofs_is_rejected() -> None:
    req = _valid_aggregation_request()
    req["proofRequest"]["rollupProofs"] = {"not": "an array"}
    with pytest.raises(ProofIoError, match="rollupProofs"):
        decode_aggregation_request(req)


@pytest.mark.parametrize(
    "corrupt",
    [
        pytest.param(lambda out: out[:33], id="shorter than the hash and the schema id"),
        pytest.param(lambda out: bytes([out[0] ^ 1]) + out[1:], id="wrong hash"),
        pytest.param(lambda out: keccak256(b"\x00\x03" + out[34:]) + b"\x00\x03" + out[34:], id="wrong schema id"),
    ],
)
def test_decode_aggregation_request_rejects_invalid_embedded_guest_output(corrupt) -> None:
    req = _valid_aggregation_request()
    embedded = req["proofRequest"]["rollupProofs"][0]
    embedded["guestOutput"] = "0x" + corrupt(bytes.fromhex(embedded["guestOutput"][2:])).hex()
    with pytest.raises(ProofIoError, match=r"rollupProofs\[0\]\.guestOutput"):
        decode_aggregation_request(req)


def test_decode_aggregation_request_requires_embedded_guest_output() -> None:
    req = _valid_aggregation_request()
    del req["proofRequest"]["rollupProofs"][0]["guestOutput"]
    with pytest.raises(ProofIoError, match="guestOutput"):
        decode_aggregation_request(req)


def test_decode_aggregation_request_json_round_trips() -> None:
    decoded = decode_aggregation_request_json(json.dumps(_valid_aggregation_request()))
    assert len(decoded.rollup_proofs) == 2


def test_aggregation_request_fixture_tiles_finalization_range() -> None:
    request = _valid_aggregation_request()
    assert request["proofRequest"]["rollupProofs"][0]["startBlockNumber"] == request["metadata"]["startBlockNumber"]
    decoded = decode_aggregation_request(request)
    assert decoded.rollup_proofs[-1].proof.public_inputs.end_block_number == request["metadata"]["endBlockNumber"]
    # The final PI commits the program VKs verified beneath it: the rollup VK and the exec VK.
    assert run_rollup_aggregation_guest(decoded).public_inputs.program_vks == [_EXEC_VK, _ROLLUP_VK]


# ── aggregation response encode ─────────────────────────────────────────────────


def test_encode_aggregation_response_matches_fixture_exactly() -> None:
    out = encode_aggregation_response(
        _sample_finalization_submission(),
        prover_version=_PROVER_VERSION,
        program_vk=_AGGREGATION_VK,
        verifier_hash=_VERIFIER_HASH,
        start_block_number=1000501,
    )
    assert out == _expected_aggregation_response()


def test_encode_aggregation_response_is_l1_sufficient() -> None:
    out = encode_aggregation_response(
        _sample_finalization_submission(),
        prover_version="4.0.0-riscv",
        program_vk=_AGGREGATION_VK,
        verifier_hash=_VERIFIER_HASH,
        start_block_number=1000501,
    )

    assert out["proverVersion"] == "4.0.0-riscv"
    assert out["proof"] == "0xdeadbeef"
    assert out["startBlockNumber"] == 1000501
    # endBlockNumber lives in publicInputs, not at the top level.
    assert "endBlockNumber" not in out
    # The response carries the preimages L1 finalization needs as calldata, so
    # it is sufficient for the L1 verification step.
    assert out["publicInputs"]["l2L1Roots"] == _expected_aggregation_response()["publicInputs"]["l2L1Roots"]
    assert out["publicInputs"]["filteredAddresses"] == ["0x" + ("01" * 20)]
    # The aggregation guest's own VK is at the top level: it is the second public
    # input on L1, not one of the VKs the proof commits in publicInputs.
    assert out["programVk"] == "0x" + ("cc" * 32)
    assert "programVks" not in out
    # The verifier hash is at the top level too: L1 selects its verifier by it.
    assert out["verifierHash"] == "0x" + ("5e" * 32)
    assert out["publicInputs"]["l2MessagingBlocksOffsets"] == []
    assert set(out.keys()) == {
        "proverVersion", "programVk", "verifierHash", "proof", "startBlockNumber", "publicInputs",
    }

    pi = out["publicInputs"]
    assert pi["endBlockNumber"] == 1000520
    assert pi["parentDataRollingHash"] == "0x" + ("47" * 32)
    assert pi["endDataRollingHash"] == "0x" + ("8d" * 32)
    assert pi["parentFtxNumber"] == 7
    assert pi["endProcessedFtxNumber"] == 9
    assert pi["programVks"] == ["0x" + ("aa" * 32), "0x" + ("bb" * 32)]
    assert set(pi.keys()) == {
        "endBlockNumber", "endBlockTimestamp",
        "endL1L2BridgeRollingHash", "endL1L2BridgeRollingHashMessageNumber",
        "dynamicChainConfigHash", "parentFtxRollingHash", "parentFtxNumber",
        "endFtxRollingHash", "endProcessedFtxNumber",
        "parentDataRollingHash", "endDataRollingHash", "parentBlockHash", "endBlockHash",
        "parentSharedBlobCarryOverTailBytes", "finalSharedBlobCarryOverTailBytes", "l2L1Roots", "l2L1TreeDepth", "filteredAddresses", "programVks",
        "l2MessagingBlocksOffsets",
    }


def test_encode_aggregation_response_empty_proof_bytes_encode_as_0x() -> None:
    submission = _sample_finalization_submission()
    submission.proof = b""
    out = encode_aggregation_response(
        submission, prover_version="v", program_vk=_AGGREGATION_VK, verifier_hash=_VERIFIER_HASH, start_block_number=1
    )
    assert out["proof"] == "0x"
