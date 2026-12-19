"""Golden vectors for the contract-fixtures tool's Go ports of spec formulas.

Each vector is computed by rollup_spec's own functions; the Go tests compute
the same with the tool's ports and must match byte for byte. CI reruns this
script and fails if the output changes (prover-ray-testing.yml), so a spec
change that the ports miss is caught. Run from the repository root with the
dependencies from rollup_spec/requirements.txt installed:

    python prover-ray/cmd/contract-fixtures/testdata/generate.py
"""

import hashlib
import json
from pathlib import Path
import sys

import ckzg

ROOT = Path(__file__).resolve().parents[4]
sys.path.insert(0, str(ROOT / "rollup_spec/src"))
from ethereum.crypto.hash import keccak256
from ethereum.crypto.kzg import KZGCommitment, kzg_commitment_to_versioned_hash
from rollup_spec import rollup
from rollup_spec.block import ChainConfig, SystemContracts


def payload(size):
    # The payload both sides build for a blob vector: byte i is (31 * i + 7) mod 256.
    return bytes((31 * i + 7) % 256 for i in range(size))


def fold_vectors():
    cases = [(b"\x00" * 32, b"\x11" * 32), (b"\xab" * 32, b"\x22" * 32)]
    return [
        {"parent": p.hex(), "chunkHash": c.hex(),
         "result": rollup.DataRollingHashWitness(p, c).hash().hex()}
        for p, c in cases
    ]


def calldata_vectors():
    # A calldata chunk's hash is keccak256 of its bytes (rollup._verified_chunk_payload).
    return [{"calldata": d.hex(), "chunkHash": keccak256(d).hex()} for d in (b"\xde\xad", payload(1000))]


def blob_vectors():
    setup = rollup.trusted_setup()
    out = []
    # Edge sizes: one byte, one byte short of a 254-bit element boundary, an
    # element boundary, a typical payload, and a full blob.
    for size in (1, 31, 32, 1000, rollup.BLOB_PAYLOAD_CAPACITY):
        blob = rollup.pack_blob_payload(payload(size))
        assert rollup.unpack_blob_payload(blob) == payload(size)
        commitment = ckzg.blob_to_kzg_commitment(blob, setup)
        out.append({
            "payloadSize": size,
            "blobSha256": hashlib.sha256(blob).hexdigest(),
            "kzgCommitment": commitment.hex(),
            "versionedHash": kzg_commitment_to_versioned_hash(KZGCommitment(commitment)).hex(),
        })
    return out


def chain_config_vector():
    a = lambda b: bytes([b]) * 20
    config = ChainConfig(
        l2_message_service_address=a(0x02),
        coinbase=a(0x01),
        chain_id=59144,
        system_contracts=SystemContracts(
            beacon_roots=a(0x0B), history_storage=a(0x0C), deposit=a(0x03),
            withdrawal_request=a(0x04), consolidation_request=a(0x05),
            builder_deposit_request=a(0x06), builder_exit_request=a(0x07),
        ),
    )
    return {
        "chainId": 59144, "baseFee": 7, "coinbase": a(0x01).hex(),
        "l2MessageServiceAddress": a(0x02).hex(), "deposit": a(0x03).hex(),
        "withdrawalRequest": a(0x04).hex(), "consolidationRequest": a(0x05).hex(),
        "builderDepositRequest": a(0x06).hex(), "builderExitRequest": a(0x07).hex(),
        "hash": config.hash(7).hex(),
    }


if __name__ == "__main__":
    vectors = {
        "fold": fold_vectors(),
        "calldata": calldata_vectors(),
        "blobs": blob_vectors(),
        "chainConfig": chain_config_vector(),
    }
    out = Path(__file__).resolve().parent / "spec_vectors.json"
    out.write_text(json.dumps(vectors, indent=2) + "\n")
