# Prover I/O Drafts — Type-1 RISC-V Rollup

This directory documents the prover request/response I/O for the new RISC-V proving stack and holds example fixtures under `testdata/`. Schemas define the JSON contract; the execution PI carries `txFromsHash` without a sender list, and the rollup PI and the final aggregation PI each carry `programVks`.

The JSON Schemas under `schemas/` are the versioned wire contract; `../proof_io_v1.py` is the codec that converts schema-valid JSON to/from the guest dataclasses (the logical model), and the `testdata/` fixtures are the language-neutral golden vectors that validate against those schemas (see `schemas/README.md`). **Guest output vs prover output:** a guest emits its public-input tuple; the `proof` bytes are attached by the zkVM/prover layer, not the guest, and are placeholders (`0x`) in the fixtures. The next proving step (or L1) consumes the prover output (guest output + `proof`). The l2-execution and rollup responses carry the guest output as `guestOutput` (`keccak256(frame) || frame`), and the proofs embedded in the next request carry it unchanged; the aggregation response carries its public inputs as JSON for L1.

> **JSON ≠ on-wire format.** These files describe *what* the coordinator hands to the prover at each layer (which fields exist, what they mean, how they relate). For l2-execution, `payloads[].statelessInput` is a readable JSON object mirroring the SSZ `StatelessInput` (`newPayloadRequest` + `executionWitness` + `chainConfig`). The codec (`../proof_io_v1.py`, via `stateless_input.py::encode_stateless_input_ssz`) SSZ-encodes it into the length-delimited bytes the guest reads — the prover's encode step — and the guest decodes them back with `decode_stateless_input_ssz` (backed by `remerkleable`). The readable `chainConfig` carries `{chainId, forkName}` only (the encoder reconstructs the full SSZ fork config). Lineth rollup-extension metadata wraps the stateless input at the proof-range layer. See §3.3 of the spec README (`../../../README.md`) for the transport details.

## Proving flow

```
l2-execution proofs -> rollup proof -> rollup-aggregation proof + emulation
```

The rollup-aggregation response is the final SNARK-wrapped proof verified by L1. The verifier takes two public inputs: the public-input hash, and the response's `programVk`, the program VK of the aggregation guest (spec §2.6).

These files are scoped to prover/guest inputs. L1 continuity anchors from the
currently finalized rollup state are checked by the contract-facing logic in
`../l1_rollup.py`; they are not rollup-aggregation guest inputs.

One request/response pair per guest layer (fully-valid fixtures in `testdata/`):

| Fixture (`testdata/`) | Layer | What it proves |
|---|---|---|
| `getZkL2ExecutionProofV1.{request,response}.json` | l2-execution proof (per block range, M ≥ 1 conflated payloads) | EVM state transition for a contiguous range of Engine API `NewPayloadRequest`s; emits the 16-field l2-execution PI tuple. |
| `getZkRollupProofV1.{request,response}.json` | rollup proof over N ≥ 1 conflations and their touched chunks | Verifies the DA chunks, segments and recursively verified execution proofs, concatenates recursively verified execution PI message lists, merges their filtered-address lists, and emits stream positions. |
| `getZkRollupAggregationProofV1.{request,response}.json` | rollup-aggregation proof + emulation (the final proof, SNARK-wrapped for L1) | Recursively verifies all M rollup proofs, concatenates verified rollup PI message lists and builds 32-leaf message trees over the complete finalization with zero-padding only the last tree, merges FTX filtered-address lists and rebased messaging-block offsets, and performs the STARK→SNARK emulation wrap. |


## Rollup-Proof Generalization: T ≥ 1 chunks in one proof

A single rollup proof can fold `T ≥ 1` mixed blob or calldata chunks. `chunks[]` carries the ordered chunks, each an anchored hash with either a physical blob plus its KZG commitment and blob proof or exact calldata bytes, `conflations[]` carries the block RLPs, and `l2ExecutionProofs[]` carries the proofs that tile the combined block range, including their ordered PI message lists. The guest unpacks blobs and reads each segment's 4-byte big-endian length from the resulting stream. The public-input tuple covers the entire fold regardless of the number or kinds of chunks touched.

## Common conventions

- `guestProgramId` — the guest Program ID, `keccak256` of the guest ELF, in each request envelope. It does not depend on the proving system. The host selects the guest ELF with this field and it is used nowhere else: no proof and no L1 check refers to it. The fixture guest IDs are synthetic placeholders.
- `programVk` — the program VK, the 32-byte key the proving system derives from a guest ELF. A proof is verified against it, so it is the identity of a guest wherever a proof is checked: on every proof response (the VK of the guest that produced the proof), on nested proofs, in the `programVks` public-input sets, and on L1 (spec §2.6).
- `provingSystem` — request-only non-empty string selecting the arithmetization/prover-ray combination.
- `proverVersion` — same string the existing prover responds with (e.g. `"4.0.0-riscv"`); carried on each response and forwarded to L1.
- `chainConfig` — the static chain configuration supplied at the l2-execution range layer. See the rollup spec §2.1 for the `dynamicChainConfigHash` preimage and which `systemContracts` it covers. `baseFee` is not a `chainConfig` field: it is read from the first `NewPayloadRequest.executionPayload.baseFeePerGas` and asserted equal across the range. The range-level `chainID` intentionally duplicates the chain id decoded from each vanilla `StatelessInput`; the guest rejects the proof if any inner value differs. Rollup and rollup-aggregation proofs do not carry `chainConfig` — they inherit the hash from inner-proof PIs.
- `statelessInput` — the decoded stateless guest input as a readable JSON object (mirroring SSZ `StatelessInput`). The codec SSZ-encodes it into the length-delimited bytes `run_l2_execution_guest` reads (the prover's encode step), which the Python reference decodes with `remerkleable`, accepting the same raw/Ere-prefixed shape the underlying engine's decoder accepts. Lineth extension bytes are parsed outside this slice and must not be appended to it.
- `newPayloadRequest` — the decoded Engine API request consumed by the l2-execution guest instead of an RLP-encoded block. It contains `executionPayload`, `versionedHashes`, `parentBeaconBlockRoot`, and typed `executionRequests`.
- `executionWitness` — decoded witness byte lists (`state`, `codes`, `headers`, and optional `keys`). `headers` are RLP-encoded parent/ancestor headers ordered by block number and ending at the payload parent; the parent header hash must equal `newPayloadRequest.executionPayload.parentHash`. The canonical EIP-8025 `SszExecutionWitness` contains `state`, `codes`, and `headers`; `keys` appears only in decoded JSON/debug mirrors unless a future Lineth schema id explicitly adds it. The `state` MPT node pool must additionally include the proof path for the sender account of any Invalid FTX (§6.5).
- Transaction public keys are not part of the stateless input: the guest derives transaction senders with `recover_sender(chainID, tx)` from the signed transactions.
- `signedTxRlp` remains the canonical bytes for forced-transaction hashing. Normal block transactions come from `newPayloadRequest.executionPayload.transactions` as canonical signed transaction byte lists; DA `blockRlps` are rollup-proof inputs only. `fromAddress` for a forced transaction is recovered from `signedTxRlp` and is not a separate witness field.
- `rollupExtension.forcedTransactions` — per-block witness array mirroring `block.py::ForcedTransactionWitness`. Empty for blocks without FTXs.
- All byte fields are `0x`-prefixed hex in these JSON fixtures, including physical `blobBytes`. In the Python reference, semantic hashes use `Hash32`, fixed-width non-hash values use `Bytes32`/`BytesN`, and plain `bytes` is reserved for variable-length encodings or payloads.
- Cross-proof references use the `<startBlock>-<endBlock>-getZk<Type>.json` filename convention already used by `prover/backend`.

The `testdata/` fixtures use complete hex values (no ellipses) so the codec round-trip is byte-exact; final production test-vectors will be generated by `prover/backend/execution/testcase_gen` once the new circuits land.

Blob tail counts refer to the actual unpacked 254-bit-packed payload and range from 0 to 130046; positive counts must be less than that payload's length. Each physical KZG blob consists of 4096 field elements (131072 bytes) including terminal and padding. Shared boundary bytes are included in the physical blob witness.
