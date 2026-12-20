# Lineth Type-1 RISC-V Migration
The rollup guest emits the ordered L2-to-L1 message list. Aggregation builds
the finalization's L2-to-L1 message roots once, at fixed depth 5 (32 leaves),
and emits that depth for L1 to store with each root.
## The Path to a Type-1 RISC-V Architecture

---

## Repository layout & tests

This directory is a self-contained Python project (src/ layout):

```
rollup_spec/
├── pyproject.toml            # build + pytest config (pythonpath = src, testpaths = tests)
├── requirements.txt          # the single source of truth for all dependencies
├── README.md                 # this spec
├── src/
│   └── rollup_spec/          # the package (guest reference model + JSON codec)
│       ├── l2_execution.py, rollup.py, rollup_aggregation.py, l1_rollup.py, …
│       ├── proof_io_v1.py    # host-side JSON <-> guest-dataclass codec
│       └── prover_io/
│           ├── schemas/      # versioned JSON Schemas (the wire contract)
│           └── testdata/     # language-neutral golden-vector fixtures
└── tests/
    ├── test_proof_io_v1.py
    └── test_fixture_schema_conformance.py
```

All dependencies (including `pytest` and `jsonschema`) are declared in
`requirements.txt`. From this directory:

```bash
python -m pip install -r requirements.txt
python -m pytest          # runs both suites (equivalently: python -m tests)
```

The native deps (`coincurve`/`ckzg` via `ethereum-execution`) build from source,
so use Python 3.11 or 3.12 with a C toolchain (`xcode-select --install` on macOS).

---

## 1. Introduction

### 1.1 Motivation

Lineth currently relies on a multi-layered proving system optimized for a Type-2 zkEVM environment: bespoke arithmetic circuits for EVM execution, a custom SNARK-friendly LZSS compressor, and a dedicated pi-interconnection circuit to wire them together. While functional, this architecture accumulates significant complexity at every layer — from the proving system down to the L1 smart contracts.

The migration to a Type-1 RISC-V zkEVM, targeting the Fusaka/Glamsterdam Ethereum fork, is an opportunity to fundamentally simplify this stack. A general-purpose RISC-V virtual machine can execute standard software directly as a provable program, eliminating the need for most bespoke circuits.

### 1.2 Design Principles

The architecture is driven by four principles:

1. **Move intelligence from circuits to software.** Logic that today lives in custom Gnark/Vortex circuits moves into standard RISC-V guest programs written in Rust or C. This trades circuit complexity for software simplicity.
2. **Use industry-standard primitives.** SNARK-friendly workarounds (MiMC hashing, custom LZSS) are replaced with standard algorithms (Keccak256, zstd, BLS12-381) that can be compiled directly into the guest.
3. **Leverage recursive proof composition for continuity.** Instead of a bespoke interconnection circuit that manually checks array mappings at the gate level, adjacent proofs are composed via recursive STARK verification with software `assert_eq!` continuity checks.
4. **Minimize the L1 footprint.** The L1 `LinethRollup` contract should verify as little as possible — a single proof and a small set of public values. All cryptographic complexity belongs inside the proof.

### 1.3 System Overview

The system is organized around three concurrent, independent streams that converge at finalization time.

**Stream 1 — Data Availability.** The DA layer is a continuous byte stream: each conflation's truncated-block payload is compressed independently as one zstd frame, prefixed by its compressed byte length as a 4-byte big-endian unsigned integer; the resulting segments are concatenated in block order. Fixed-size blob chunks or variable-size calldata chunks transport windows of that stream — chunk boundaries carry no block or conflation semantics, so a block or a conflation may span chunks and several small conflations may share one chunk. Only a blob chunk may be shared between adjacent rollup proofs; calldata chunks are range-aligned. For each submitted chunk, the L1 contract anchors a new dataRollingHash — a cumulative hash that chains the chunk's content to the preceding history. The dataRollingHash chain is the canonical on-chain record of submitted DA data; execution continuity (which blocks the data corresponds to) is carried separately, as explicit public-input fields.


**Stream 2 — Proving (l2-execution & rollup).** Two leaf-level proof types are produced independently and in parallel:

- **l2-execution proofs** — for each contiguous range of L2 blocks (a *conflation*), a prover generates an l2-execution proof attesting to the EVM state transition, the ordered L2→L1 message list, and forced-transaction handling. Multiple l2-execution proofs can be produced in parallel across different block ranges.
- **rollup proofs** — for `N ≥ 1` consecutive whole conflations, a single rollup proof attests to: (a) for each conflation, parsing segments from verified chunk bytes and validating them against canonical truncated-block RLP derived from the full block RLPs; (b) for every chunk that stream touches — including shared boundary blobs containing neighbouring proof bytes — checking the L1-committed `chunkHash` with the chunk-kind-specific binding and batch-verifying the touched blobs' EIP-4844 KZG proofs, folding the dataRollingHash chain across the touched chunks; and (c) recursive verification of the N l2-execution proofs whose ranges tile the conflations' combined block range. The rollup proof folds multiple l2-execution proofs into one and exposes an ordered message list and the canonical filtered-address list.


**Stream 3 — rollup-aggregation.** Once all rollup proofs for a target finalization range are available, they are assembled, aggregated, and wrapped for L1 by one rollup-aggregation prover request:

- **rollup-aggregation + emulation** — a single rollup-aggregation prover request runs one guest invocation that recursively verifies all `M` rollup proofs, asserts inter-rollup-proof continuity in software, builds message roots over the full range, concatenates filtered-address lists, and then performs the STARK-to-SNARK emulation wrap (Groth16/Plonk) for L1 submission. The rollup-aggregation topology is flat across the `M` rollup proofs; hierarchical / k-ary aggregation is a future option. There is no separate emulation prover invocation.

```
l2-exec₁ ┐
l2-exec₂ ┤
l2-exec₃ ┤─→ Rollup Proof₁ ─┐
(conflations 1–3)           │
                            ├─→ rollup-aggregation Proof + Emulation ─→ L1 Finalization
l2-exec₄ ┐                  │
l2-exec₅ ┤                  │
l2-exec₆ ┤─→ Rollup Proof₂ ─┘
(conflations 4–6)
```

Each rollup proof here covers `N ≥ 1` consecutive conflations (`N = 3` in both, illustratively). Chunks transporting the underlying byte stream are a separate, independently-sized partition: a rollup proof's conflations may span multiple chunks, and several rollup proofs' conflations may share a blob chunk, with no fixed alignment between the two (§3.1). The rollup-aggregation step is flat across the `M` rollup proofs; hierarchical (k-ary tree) aggregation is a future option, not part of this iteration.

---

## 2. Proving System

The Python reference mirrors the three guest programs, with the L1 contract
checks modeled separately in `l1_rollup.py`:

| Guest program | Reference entry point | Scope |
|---|---|---|
| l2-execution | `l2_execution.py::run_l2_execution_guest` | Replays a contiguous range of Engine API `NewPayloadRequest`s from vanilla stateless inputs plus Lineth rollup-extension fields, validates the EVM state transition, extracts bridge events, processes Lineth forced transactions, and emits the l2-execution PI with message-bearing block offsets. It does not read blobs, verify KZG, or recursively verify other proofs. |
| rollup | `rollup.py::run_rollup_guest` | For each of `N >= 1` consecutive whole conflations, validates each parsed zstd frame against canonical truncated-block RLP derived from the full block RLPs (§3.1), and concatenates the segments into this proof's own byte stream. For every chunk that stream touches — including shared boundary blobs containing neighbouring proof bytes — checks the versioned hash of the blob's `kzgCommitment` (or `keccak256` for calldata) against the L1-committed `chunkHash` and verifies all touched blobs' KZG proofs as one EIP-4844 batch, folding the dataRollingHash chain across the touched chunks. Recursively verifies the `N` l2-execution proofs, concatenates proven execution PI message lists, and emits the combined ordered message list, the canonical refused-address list and `programVks`. It does not run the EVM or perform L1 finalization checks. |
| rollup-aggregation | `rollup_aggregation.py::run_rollup_aggregation_guest` | Recursively verifies the `M` rollup proofs for a finalization range against their supplied `programVk`s, checks proof-to-proof continuity, concatenates proven rollup PI message lists and builds the final roots and merges filtered-address lists, and commits the verified VKs as `programVks` in the final PI consumed by L1. It does not inspect raw blocks, raw chunks, or L1 storage. |


`l1_rollup.py` models the contract-facing DA chunk anchoring and finalization checks
against L1 storage. It is intentionally not one of the RISC-V guest programs.

**Guest output vs prover output.** Each guest emits its public inputs. The zkVM/prover layer attaches
`proof` and verifies the guest output commitment before consuming the public inputs: `keccak256(schemaId ‖ canonical SSZ(PI))` for l2-execution and rollup, the public-input hash of §5.3 for rollup-aggregation. A prover response retains the guest output
for the next proving step or for the Coordinator to submit to L1. L1 hashes
submitted lists in `_computePublicInputs` (§5). The reference leaves `proof` as
a placeholder (`b""`); see §2.4 and §3.3.

The l2-execution guest emits `txFromsHash` in its public inputs, rather than
emitting the potentially large `txFroms` sender list. The arithmetization's
SSZ-encoded guest-output limit is 2^16 bytes; excluding sender preimages keeps
them from consuming this budget. The rollup guest reconstructs the list from
its private block inputs and checks the hash (§2.2). The Python reference's
hash-only guest-output frame remains 34 bytes including its schema ID; the
embedded execution proof and JSON prover response likewise omit `txFroms`.

**Reference environment.** The Python reference targets **Python 3.11+** (it uses
`enum.StrEnum`) and pins its dependencies in `rollup_spec/requirements.txt`
(`remerkleable`, a commit-pinned `ethereum-execution`, `ckzg`, `zstandard`).


### 2.1 l2-execution Proof
The l2-execution proof covers a contiguous range of L2 blocks and proves the EVM state transition, deposit processing, and withdrawal emission.
The sequencer's forced-transaction handling decision is supplied per forced
transaction as `acceptance` in the private witness; the guest proves that the
declared outcome is one of the allowed outcomes in §6.5.

**Public Inputs**

| Field | Description |
|---|---|
| `parentBlockHash` | Block hash at the start of this range |
| `endBlockHash` | Block hash at the end of this range |
| `endBlockNumber` | Block number at the end of this range; required for the L1 contract to update `currentL2BlockNumber` and support liveness checks |
| `endBlockTimestamp` | UNIX timestamp of the last block in this range. Bubbled up unchanged through the rollup and rollup-aggregation proofs (§2.2, §2.3) and stored on L1 in `currentFinalizedState` at finalization, so L1 consumers can read the finalized L2 "wall clock". |
| `l2L1Messages` | Ordered 32-byte L2→L1 withdrawal message hashes emitted in this range; empty if none |
| `endL1L2BridgeRollingHash` | Accumulated L1→L2 deposit rolling hash of the last `RollingHashUpdated` log the L2MessageService emitted in this range; zero when the range anchored nothing |
| `endL1L2BridgeRollingHashMessageNumber` | Message number of that same log; zero when the range anchored nothing |
| `dynamicChainConfigHash` | `keccak256(chainID ‖ baseFee ‖ coinBase ‖ L2MessageServiceContract ‖ depositContract ‖ withdrawalRequestContract ‖ consolidationRequestContract ‖ builderDepositRequestContract ‖ builderExitRequestContract)`, where every field is one 32-byte big-endian word (addresses left-padded, i.e. Solidity `abi.encode`), in the order of the L1 verifier's chain-configuration parameters (§5). `baseFee` is part of the dynamic chain configuration; a base-fee update is therefore a configuration update and a proof-range boundary. |
| `parentFtxRollingHash` | Forced-transaction rolling hash at the start of this range |
| `parentFtxNumber` | Sequence number of the last forced transaction handled before this range; enables L1 continuity verification at finalization (§6.7) |
| `endFtxRollingHash` | Forced-transaction rolling hash at the end of this range |
| `endProcessedFtxNumber` | Sequence number of the last forced transaction handled in this range |
| `filteredAddresses` | Addresses named by the forced transactions refused in this range (§6.5) — the recovered sender (`fromAddress = recover_sender(signedTxRlp, chainID)`) for `FILTERED_ADDRESS_FROM`, the decoded recipient (`toAddress`) for `FILTERED_ADDRESS_TO` — encoded as a plain list in block-then-refusal order (duplicates allowed); empty if none |
| `txFromsHash` | `keccak256(abi.encodePacked(address[]))` of the sender addresses for all transactions in this range, in block-then-transaction order |
| `blockCount` | Number of execution-validated blocks covered by this proof |
| `l2MessagingBlocksOffsets` | Strictly increasing uint16 offsets of blocks with matching validated L2MessageService receipt logs, relative to the parent block (first = 1) |

**Private Inputs (Witness)**

- The complete set of L2 payloads as length-delimited vanilla stateless-input SSZ `StatelessInput` byte slices, one per block in the conflation. The guest decodes each slice into a `NewPayloadRequest`, execution witness, and stateless chain config before reading Lineth's rollup-extension fields. Each request carries `executionPayload`, `versionedHashes`, `parentBeaconBlockRoot`, and typed `executionRequests`. The Lineth wrapper consumes normal transactions from `executionPayload.transactions` as canonical signed transaction bytes, derives each sender with execution-specs `recover_sender(chainID, tx)`, then commits to the ordered list via `txFromsHash`.
- The stateless execution witness per payload after stateless-input SSZ decode (`state`, `codes`, `headers`, and optional JSON/debug `keys`). `headers` are RLP-encoded parent/ancestor headers ordered by block number and ending at the payload parent; the final header hash must equal `newPayloadRequest.executionPayload.parentHash`, and that parent header carries the state root that anchors `parentBlockHash`. The canonical `SszExecutionWitness` contains `state`, `codes`, and `headers`; an engine's JSON/debug path (e.g. Zesu's `StateWitness`) also carries `keys`, so the logical schema preserves `keys` for decoded debug fixtures. SSZ-encoded `keys` would require a distinct Lineth schema id rather than changing the vanilla stateless-input slice. The `state` MPT node pool must additionally include the proof path for the sender account of any FTX whose declared outcome is *Invalid* (§6.5), at the parent state root of the block where that FTX would have been included.
- The static Lineth proof-range chain config: `L2MessageServiceContract`, `coinBase`, `chainID`, `systemContracts`. `systemContracts` holds the seven system-contract addresses from the chain's genesis config (EIP-4788, EIP-2935, EIP-6110, EIP-7002, EIP-7251, EIP-8282 builder deposit and exit; the coordinator reads them from the node's `eth_config`); the guest hands them to the execution engine for its pre-/post-block system calls and deposit-log collection instead of using built-in per-chain defaults. The five Lineth-configurable addresses (EIP-6110, EIP-7002, EIP-7251, EIP-8282) are hashed into `dynamicChainConfigHash`, so L1 anchors them. The EIP-4788 and EIP-2935 contracts are the same as on Ethereum mainnet and are NOT hashed; the guest rejects the range if either differs from the mainnet address. `baseFee` — also an input to `dynamicChainConfigHash` — is NOT part of this struct; the guest reads it from the first `NewPayloadRequest.executionPayload.baseFeePerGas` and asserts every subsequent payload in the range carries the same value. `chainID` deliberately duplicates the chain id inside each vanilla `StatelessInput`: the inner copy preserves the unmodified stateless-input boundary, while the outer copy is the Lineth range-level preimage for `dynamicChainConfigHash`. The guest rejects the range if any decoded stateless-input `chainID` differs from this range-level value.
- The Lineth rollup-extension forced-transaction witnesses for FTXs in the range — see §6

**What it proves:**

* **Validates the EVM state transition**: validating the state-root hash transition from each `NewPayloadRequest.executionPayload`.

* **Validates Engine API payload commitments**: checks the payload block hash and `parentBeaconBlockRoot` as part of the `NewPayloadRequest` validation path rather than trusting a full block RLP. Typed `executionRequests` are required to be empty — this rollup does not support EIP-7685 requests, so they are rejected if present rather than validated as a commitment. The rollup carries no EIP-4844 blob transactions either: a payload with a type-3 transaction or a blob versioned hash is rejected before execution.

* **Enforce sequencer consensus rules**: strictly monotonic timestamps across the range, constant `baseFee` (sourced from the first payload and asserted equal in every subsequent payload), `coinbase` matching the chain configuration, and a contiguous parent-hash chain anchored at `parentBlockHash`. Standard Engine API payload validation is delegated to the state-transition primitive.

* **Extract the canonical L2L1Message** hashes from the block receipt and emit them in receipt order.

* **Read the L1L2RollingHash from the `RollingHashUpdated` log.** The L2MessageService contract emits `RollingHashUpdated(uint256 indexed messageNumber, bytes32 indexed rollingHash)` whenever anchoring advances its last anchored message number, as a side effect of normal EVM execution. The guest scans each block's receipt logs emitted by the configured L2MessageService address for topic0 `keccak256("RollingHashUpdated(uint256,bytes32)")` (`topics[1]` = `messageNumber` as a big-endian `uint256`, `topics[2]` = `rollingHash`) and takes the last such log in the range as `(endL1L2BridgeRollingHash, endL1L2BridgeRollingHashMessageNumber)`; a range with no such log yields `(0, 0)`. A matching log with fewer than three topics, or a `messageNumber` that does not fit `uint64`, is rejected. Message-number monotonicity is enforced by the contract inside the proven EVM execution, and the L1→L2 message list itself stays off the witness. A zero L2MessageService address (no bridge configured) skips this scan together with the L2→L1 message scan. The L1 contract cross-checks the resulting `endL1L2BridgeRollingHash` against its authoritative `l1RollingHash[messageNumber]` chain at finalization (§5).

* **Inspect the forced transactions**: See the corresponding section.

* **Output**: the public-input tuple above (including `txFromsHash`, `l2L1Messages` and `filteredAddresses`), without a `txFroms` list. The `proof` bytes are attached by the prover (§2).

### 2.2 rollup Proof

The rollup proof covers `N ≥ 1` consecutive whole conflations and recursively verifies their l2-execution proofs. It binds physical blob or exact calldata bytes to the L1-anchored chunks, then checks that each zstd frame parsed from the verified DA stream decompresses to the canonical truncated-block RLP (§3.1–§3.2). Its public inputs include the proven `blockCount` for aggregation range checks; the final aggregation PI carries rebased messaging offsets without that count (§2.4).


Chunk boundaries carry no conflation semantics: this proof's own byte range may begin or end mid-blob, sharing that blob with a neighbouring rollup proof or finalization range. `N = 1` is the simplest case (one conflation per rollup proof). `N > 1` lets the coordinator amortize recursion overhead by folding several conflations into a single proof — directly analogous to the existing M-block conflation inside an l2-execution proof.

> *Notation used below:* a subscript `_c` indexes conflations `1..N` (each paired with l2-execution proof `Eᵢ`); a subscript `_k` indexes the chunks this proof touches, `1..T`; `blockCount_c` is the block count of conflation `c`.

**Public Inputs**

The rollup public-input tuple carries `blockCount` alongside the values forwarded to the final rollup-aggregation PI (§2.4). `(parentDataRollingHash, parentSharedBlobCarryOverTailBytes)` identifies this proof's parent boundary; `(endDataRollingHash, finalSharedBlobCarryOverTailBytes)` identifies its final boundary (§3.1) — `parentSharedBlobCarryOverTailBytes` is a request input, `finalSharedBlobCarryOverTailBytes` is derived (the stream is self-describing, so it follows from parsed segment boundaries).


The **l2-execution proof's PI** (§2.1) is *input* to this guest (private witness, step 4 recursive verification), not output. Each rollup PI field and its source:

| Rollup PI field | Source |
|---|---|
| `endBlockNumber` | From `PI_Eₙ` |
| `endBlockTimestamp` | From `PI_Eₙ` |
| `l2L1Messages` | Concatenation of the recursively verified `PI_E_c.l2L1Messages` lists in proof order (step 6) |
| `endL1L2BridgeRollingHash` | From the last `PI_E_c` whose `endL1L2BridgeRollingHashMessageNumber` is non-zero; zero if every `PI_E_c` carries zero |
| `endL1L2BridgeRollingHashMessageNumber` | From that same `PI_E_c`; zero if every `PI_E_c` carries zero |
| `dynamicChainConfigHash` | Shared value; step 7 asserts equality across all N |
| `parentFtxRollingHash` | From `PI_E₁` |
| `parentFtxNumber` | From `PI_E₁` |
| `endFtxRollingHash` | From `PI_Eₙ` |
| `endProcessedFtxNumber` | From `PI_Eₙ` |
| `filteredAddresses` | Plain concatenation of `PI_E_c.filteredAddresses` in conflation order (step 8) |
| `parentDataRollingHash` | Public input (`R₀`) |
| `endDataRollingHash` | Computed in step 2 (dataRollingHash chain fold) |
| `parentBlockHash` | From `PI_E₁` |
| `endBlockHash` | From `PI_Eₙ` |
| `parentSharedBlobCarryOverTailBytes` | Public input |
| `finalSharedBlobCarryOverTailBytes` | Computed in step 2: zero at a fully consumed chunk boundary, otherwise the unconsumed suffix byte count of the shared terminal blob |
| `programVks` | Set of guest VKs recursively verified (step 9) |
| `blockCount` | Sum of proven execution proof block counts, checked against the rollup range |
| `l2MessagingBlocksOffsets` | Proven execution messaging-block offsets rebased into the rollup range |

`parentBlockHash`/`endBlockHash` are explicit fields here — execution continuity no longer folds into the DA accumulator (that was the old 3-input shnarf's `lastBlockHash`), since under shared chunks "the last block completing in chunk k" can depend on two adjacent proofs' witnesses. The verified execution PI message lists are concatenated into the rollup PI. `txFromsHash` (step 3) is consumed and dropped.

**Private Inputs (Witness)**

| Field | Description |
|---|---|
| `blockRlps_c` | The ordered list of canonical full block RLPs published through the DA path for conflation `c` (`blockCount_c` entries: header + tx list [+ withdrawals], EIP-2718 typed transactions in full signed form). The l2-execution proof receives `NewPayloadRequest` inputs; the rollup proof cross-checks these DA blocks against l2-execution public block hashes and `txFromsHash`. The guest derives their truncated form using §3.2 and checks it against each zstd frame decompressed from the verified DA stream. |
| `chunks` | One `{chunkHash, isCalldata, blobBytes, calldataBytes, kzgCommitment, kzgProof}` entry per touched chunk. Blob chunks carry exactly 131072 physical bytes (including any foreign boundary payload bytes), the 48-byte compressed G1 commitment `kzgCommitment`, the 48-byte EIP-4844 blob proof `kzgProof` (`compute_blob_kzg_proof(blob, kzgCommitment)`), and empty calldata bytes. Calldata chunks carry exact submitted bytes and empty blob bytes, `kzgCommitment` and `kzgProof`. The guest verifies the versioned hash of `kzgCommitment` or `keccak256` against `chunkHash`, respectively. |
| `parentBlobDataRollingHash` | Required only when `parentSharedBlobCarryOverTailBytes > 0` (§3.1): the dataRollingHash value before the first touched chunk, used to open its preimage |
| `E₁ … Eₙ` | The l2-execution proofs, ordered by block range, one per conflation, tiling the combined range. Each `Eₑ` is the structure below. |

Each l2-execution proof `Eₑ` (`e ∈ [1, N]`) has:

| `Eₑ` field | Description |
|---|---|
| `proof` | The recursive STARK proof artifact, verified against `Eₑ.programVk` (step 4). |
| `publicInputs` (`PI_Eₑ`) | The l2-execution PI (§2.1). |
| `programVk` (`programVk_e`) | The 32-byte verifying key of the exec guest that produced `Eₑ` — the key the recursive verifier checks `Eₑ` against (step 4), emitted into `programVks` (step 9). A guest cannot attest its own VK, so it is carried on the proof, not in `Eₑ`'s own PI. |
| `startBlockNumber` | First block number of `Eₑ`'s range — used to verify proof tiling. |

The proven statement binds each chunk's physical bytes to its L1-anchored hash — a blob by its canonical packing, the versioned hash of its `kzgCommitment` and a batched EIP-4844 blob KZG proof, a calldata chunk by `keccak256` — then parses exactly one segment per conflation from the concatenated chunk payloads, fully decompressing each against the canonical truncated-block RLP derived from `blockRlps_c`. Four layout rules govern the stream: (1) a blob followed by another blob holds a full payload; (2) a positive `parentSharedBlobCarryOverTailBytes` requires the first chunk to be a blob with a strictly longer payload, and the stream starts at the last `parentSharedBlobCarryOverTailBytes` bytes of that payload; (3) every chunk owns at least one byte, meaning a byte inside the parsed segments; (4) every calldata chunk ends at a segment boundary. Segments may cross blob-to-blob and blob-to-calldata boundaries. `finalSharedBlobCarryOverTailBytes` is the number of unconsumed bytes after the last segment. Consequently, a calldata chunk starts mid-segment only right after a blob, terminal calldata leaves no trailing bytes, and each positive tail count is below its blob's payload length (hence at most 130046). The existing block-hash and sender checks bind canonical blocks to the recursively verified execution proofs.

**Statement (RISC-V Guest)**

For each conflation `c ∈ [1, N]`, derive its canonical truncated-block RLP (step 1), then parse exactly one segment from the chunk-bound DA stream (step 2) before performing cross-conflation recursion (steps 3–8).

1. **Derive canonical payloads.** Decode each conflation's ordered `blockRlps_c` as accepted blocks (§3.2), apply §3.2 truncation, and RLP-encode the truncated blocks. Check its block count against the paired execution proof range and retain block hashes and sender addresses recovered from the full signed transactions for subsequent checks.

2. **Verify and parse chunks.** Bind every chunk to its `chunkHash` using its exact physical bytes: a blob has empty `calldataBytes`, 48-byte `kzgCommitment` and `kzgProof`, canonical packing over its 131072 physical bytes, and `kzg_commitment_to_versioned_hash(kzgCommitment) == chunkHash`; a calldata chunk has empty `blobBytes`, `kzgCommitment` and `kzgProof`, and `keccak256(calldataBytes) == chunkHash`. Assert the EIP-4844 `verify_blob_kzg_proof_batch` over the `(blobBytes, kzgCommitment, kzgProof)` of all blob chunks, in chunk order; with no blob chunk the check is skipped. Concatenate the chunk payloads — for a positive `parentSharedBlobCarryOverTailBytes = N`, the first blob contributes only the last `N` bytes of its unpacked payload — parse exactly one four-byte big-endian nonzero length and complete zstd frame per conflation, and fully decompress each, with the zstd dictionary fixed by the rollup guest program (§3.2), against its canonical payload. Enforce the four layout rules: (1) a blob followed by another blob holds a full payload; (2) a positive `parentSharedBlobCarryOverTailBytes = N` requires the first chunk to be a blob with `N < len(payload)`; (3) every chunk owns at least one byte, meaning a byte inside the parsed segments; (4) every calldata chunk ends at a segment boundary. `finalSharedBlobCarryOverTailBytes` is the number of unconsumed bytes after the last segment. Consequently, a calldata chunk starts mid-segment only right after a blob, terminal calldata leaves no trailing bytes, and each positive tail count is below its blob's payload length (hence at most 130046). Fold the dataRollingHash:

   ```
   R_k = Hash(R_{k-1}, chunks[k])
   ```
   where `R_0 = parentDataRollingHash` (public input) **if** `parentSharedBlobCarryOverTailBytes = 0` (a canonical chunk boundary — the guest folds chunk 1 forward normally); if `parentSharedBlobCarryOverTailBytes > 0` (a mid-blob start), `parentDataRollingHash` is already `R_1` — the guest instead opens its preimage, asserting `Hash(parentBlobDataRollingHash, chunks[1]) == parentDataRollingHash`, and continues folding forward from `R_1` for `k ≥ 2`. After all `T` chunks, the outbound `endDataRollingHash = R_T` is emitted in the PI tuple together with the canonical `finalSharedBlobCarryOverTailBytes`; neither is echoed back as a request input (the coordinator compares the returned values against its own expectation).

3. **Verify sender addresses.** From the canonical full signed transactions in `blockRlps_c`, recover each sender using `recover_sender(chainID, tx)` and group the addresses by the block range of the paired l2-execution proof `Eᵢ`, preserving block-then-transaction order. For each `Eᵢ`, assert:
   ```
   keccak256(abi.encodePacked(froms_e)) == PI_Eᵢ.txFromsHash
   ```
   where `froms_e` is an `address[]` and the empty list hashes as `keccak256(b"")`. The same full block RLPs supply the canonical truncated blocks and block hashes checked in steps 2 and 5, binding these sender hashes to the verified DA stream and execution-proof chain.

4. **Verify the l2-execution proofs.** Recursively verify each `Eᵢ` against `PI_Eᵢ`, using `programVk_e` (private input, above) as the recursive verifier's verifying key for proof `Eᵢ`.

5. **Bind conflation blocks to the l2-execution-proof chain.** Two checks together pin every block in the conflations — boundary *and* intermediate — to the chain that the l2-execution proofs verified.

    a. **Boundary alignment.** For every l2-execution proof `Eᵢ`, its `endBlockHash` (PI) must equal the `blockHash` of the corresponding entry in the flat truncated-block list (across all conflations) at index `Eᵢ.endBlockNumber − firstBlockNumber`. This pins the *last* block of each l2-execution proof.

    b. **Parent-hash continuity over the full range.** Decode the `header.parent_hash` of every witnessed block RLP and walk the resulting list:

       ```
       parent_hash[0]            == PI_E₁.parentBlockHash         // anchors the chain head
       parent_hash[i]            == blockHash[i-1] for i ≥ 1      // chains internal blocks
       blockHash[last]           == PI_Eₙ.endBlockHash             // already enforced by (a)
       ```

       Without (b), a malicious prover could swap a non-boundary block's header (e.g., timestamp or `prevRandao`) for a different value as long as its successor's `parent_hash` still pointed at the *original* hash, leaving the new block dangling outside the proven chain. The `from`-list cross-check (step 3) catches transaction substitutions but not header-only changes, so (b) is the load-bearing constraint for intermediate blocks.

    Adjacent l2-execution proofs already chain `endBlockHash → parentBlockHash` via step 7 below, so the head-anchor in (b) only needs to look at `PI_E₁.parentBlockHash`.

 6. **Concatenate the L2→L1 messages.** Concatenate the ordered `PI_Eₑ.l2L1Messages` lists from the recursively verified execution public inputs in proof order and emit the combined list as `l2L1Messages`. The rollup-aggregation guest builds the fixed-depth trees once over the full finalization (§2.3 step 3).

7. **Chain the l2-execution proofs.** For each consecutive pair `(Eᵢ, Eᵢ₊₁)` assert:
   ```
   assert_eq!(PI_Eᵢ.endBlockHash,                              PI_Eᵢ₊₁.parentBlockHash)
   assert_eq!(PI_Eᵢ.dynamicChainConfigHash,                    PI_Eᵢ₊₁.dynamicChainConfigHash)
   assert_eq!(PI_Eᵢ.endFtxRollingHash,                         PI_Eᵢ₊₁.parentFtxRollingHash)
   assert_eq!(PI_Eᵢ.endProcessedFtxNumber,                     PI_Eᵢ₊₁.parentFtxNumber)
   ```
   These checks are agnostic to chunk boundaries — they apply uniformly whether or not a conflation pair happens to share a chunk.

8. **Collect forced-transaction outputs and emit PI.** Concatenate the recursively verified `PI_E_e.filteredAddresses` lists for `e ∈ [1, N]`, in conflation order, and emit the result as `filteredAddresses`. Take `parentFtxRollingHash` and `parentFtxNumber` from `PI_E₁` and `endFtxRollingHash` / `endProcessedFtxNumber` / `endBlockTimestamp` from `PI_Eₙ`. Output the public-input tuple covering the entire `N`-conflation, `T`-chunk range.

9. **Emit `programVks`.** Canonicalize the recursively-verified `programVk_e` for `e ∈ [1, N]` (step 4) into `programVks`: deduplicate and sort ascending by byte value. The aggregation guest folds these verified VKs into the final PI's `programVks` (§2.6).

### 2.3 rollup-aggregation Proof

The rollup-aggregation prover request recursively verifies the `M` rollup proofs covering a finalization range, outputs a single public-input tuple over the full range, and performs the emulation/SNARK wrap needed for L1 submission. The recursive rollup-aggregation topology is **flat**: one guest invocation consumes all `M` rollup proofs at once. Hierarchical / k-ary aggregation is a future option.

**Public Inputs**

The final rollup-aggregation PI (§2.4) carries the rollup proof's boundary values, proven messaging offsets, and the newly built roots and fixed `l2L1TreeDepth = 5`. The rollup PI also carries `blockCount` for range validation; the final PI omits that field.

The final `programVks` are the verified inner guest VKs (§2.6).

**Private Inputs (Witness)**

- The `M` rollup proofs `B₁ … Bₘ`, ordered by range. Each `Bᵢ` has:
  - `proof` — the recursive STARK artifact, verified against `Bᵢ.programVk` (step 1).
  - `publicInputs` (`PI_Bᵢ`) — the rollup PI (§2.2), including the ordered `l2L1Messages` list and the ordered `filteredAddresses` list.
  - `programVk` (`programVk_i`) — the 32-byte verifying key of the rollup guest that produced `Bᵢ` — the key the recursive verifier checks `Bᵢ` against (step 1). As at the rollup level, a guest cannot attest its own VK, so it is carried on the proof.
  - `startBlockNumber` — first block number of `Bᵢ`'s range — used to verify proof tiling.

**Statement (RISC-V Guest)**

1. **Verify** all `M` inner proofs cryptographically against their claimed public inputs, using each proof's `programVk_i` (private input, above) as the recursive verifier's verifying key.

2. **Assert continuity** in software, for each consecutive pair `(Bᵢ, Bᵢ₊₁)`:
   ```
   assert_eq!(PI_Bᵢ.endDataRollingHash,                                 PI_Bᵢ₊₁.parentDataRollingHash)
   assert_eq!(PI_Bᵢ.finalSharedBlobCarryOverTailBytes,                               PI_Bᵢ₊₁.parentSharedBlobCarryOverTailBytes)
   assert_eq!(PI_Bᵢ.endBlockHash,                            PI_Bᵢ₊₁.parentBlockHash)
   assert_eq!(PI_Bᵢ.dynamicChainConfigHash,                 PI_Bᵢ₊₁.dynamicChainConfigHash)
   assert_eq!(PI_Bᵢ.endFtxRollingHash,                      PI_Bᵢ₊₁.parentFtxRollingHash)
   assert_eq!(PI_Bᵢ.endProcessedFtxNumber,                  PI_Bᵢ₊₁.parentFtxNumber)
   ```
   The dataRollingHash and tail count are checked as a pair (§3.1) — this excludes both byte gaps and overlaps at the seam, neither of which KZG or block-hash continuity alone can detect. Execution continuity (`endBlockHash`/`parentBlockHash`) is now explicit rather than folded into the DA accumulator, since a shared chunk's dataRollingHash fold no longer determines "the last block completing here" on its own.

3. **Build the L2→L1 roots.** Concatenate the recursively verified `PI_Bᵢ.l2L1Messages` lists in proof order, partition the full finalization's messages into groups of 32 leaves, and zero-pad only the final incomplete group. Hash adjacent pairs as `keccak256(left ‖ right)` to depth 5. Emit the ordered roots and `l2L1TreeDepth = 5`; empty messages emit empty roots.

4. **Concatenate filtered address lists.** Concatenate the `PI_Bᵢ.filteredAddresses` arrays in proof order and emit the result in the public inputs.

5. **Commit `programVks`.** Collect each `PI_Bᵢ.programVks` (§2.2) and the rollup proof's own `programVk_i` across `i ∈ [1, M]`, then canonicalize them (deduplicate, sort ascending by byte value) into `programVks` (§2.6). The set holds the VKs of the l2-execution and rollup guests only: the aggregation guest's own VK reaches L1 outside the PI (§2.6).

6. **Output** the combined public inputs covering the full range: take `parentDataRollingHash`, `parentSharedBlobCarryOverTailBytes`, `parentBlockHash`, `parentFtxRollingHash`, `parentFtxNumber`, and `dynamicChainConfigHash` from `PI_B₁`; take `endBlockNumber`, `endBlockTimestamp`, `endFtxRollingHash`, `endProcessedFtxNumber`, `endDataRollingHash`, `finalSharedBlobCarryOverTailBytes`, and `endBlockHash` from `PI_Bₘ`; take `endL1L2BridgeRollingHash` and `endL1L2BridgeRollingHashMessageNumber` from the last `PI_Bᵢ` whose `endL1L2BridgeRollingHashMessageNumber` is non-zero, or zero if every `PI_Bᵢ` carries zero; use the ordered roots from step 3, the canonical `filteredAddresses` from step 4, and `programVks` from step 5. The first proof's start position (`parentDataRollingHash`/`parentSharedBlobCarryOverTailBytes`) and the last proof's end position (`endDataRollingHash`/`finalSharedBlobCarryOverTailBytes`/`endBlockHash`) are exposed here without any internal check — only step 2's `assert_eq!` block checks continuity between *adjacent* rollup proofs; these two boundary values of the whole aggregated range are simply forwarded, and L1 checks them against its own committed state at finalization (§5).

The rollup-aggregation prover request includes the STARK→SNARK emulation wrap after this guest statement, so the response is directly L1-submittable: it is the `FinalizationSubmission` — the PI (including proven `l2MessagingBlocksOffsets`) and prover-attached `proof` — together with `programVk`, the VK of the aggregation guest that produced the proof (§2.6), and `verifierHash`, the hash of the verifier the proof is checked with (§5.6); L1 consumes `l2L1Roots` and `filteredAddresses` from the PI (§5). No separate emulation request file or prover invocation exists.

---

### 2.4 Final Aggregated Public Inputs

The rollup-aggregation proof's root exposes the following values to the L1 contract:

| # | Field |
|---|---|
| 1 | `endBlockNumber` |
| 2 | `endBlockTimestamp` |
| 3 | `l2L1Roots` |
| 4 | `l2L1TreeDepth` |
| 5 | `endL1L2BridgeRollingHash` |
| 6 | `endL1L2BridgeRollingHashMessageNumber` |
| 7 | `dynamicChainConfigHash` |
| 8 | `parentFtxRollingHash` |
| 9 | `parentFtxNumber` |
| 10 | `endFtxRollingHash` |
| 11 | `endProcessedFtxNumber` |
| 12 | `filteredAddresses` |
| 13 | `parentDataRollingHash` |
| 14 | `endDataRollingHash` |
| 15 | `parentBlockHash` |
| 16 | `endBlockHash` |
| 17 | `parentSharedBlobCarryOverTailBytes` |
| 18 | `finalSharedBlobCarryOverTailBytes` |
| 19 | `programVks` |
| 20 | `l2MessagingBlocksOffsets` |

Note: The variable-length public-input lists include `l2L1Roots`, `filteredAddresses`, `programVks`, and `l2MessagingBlocksOffsets`. `programVks` is encoded canonically as a distinct, sorted-ascending array (§2.6); `filteredAddresses` is a plain concatenation that preserves proof order and may contain duplicates (§6.5) — L1's membership check does not require dedup or sort order. The prover hashes **each list field internally** when constructing its recursive and on-chain public-input commitment. The Coordinator receives and supplies the lists as contract-facing data; L1's `_computePublicInputs` independently hashes the submitted root, filtered-address, program-VK, and offset lists (§5, §5.3). The frame of the guest output carries the lists; the commitment of the aggregation output is the public-input hash of §5.3.

These twenty fields are the **guest PI tuple** — the logical values the rollup-aggregation proof attests to. They are *not* the on-chain public input byte-for-byte: the L1 contract repacks them (in a different order, with the variable-length lists replaced by their keccak hashes) into the public-input hash of §5.3, mirrored by `l1_rollup.compute_public_input`.

Note: `parentBlockHash` and `endBlockHash` carry execution continuity explicitly. This is a deliberate change from the earlier 3-input shnarf formula, which folded the last block hash into the DA accumulator itself: under shared chunks (§3.1), "the last block completing in a given chunk" can depend on two adjacent proofs' witnesses, so a single proof can no longer always compute that value alone. The Data Rolling Hash (`parentDataRollingHash`/`endDataRollingHash`) is therefore a pure DA accumulator — `Hash(prevDataRollingHash, chunkHash)` — and execution continuity travels as its own pair of fields, checked independently by the L1 contract (§5).

Note: `parentSharedBlobCarryOverTailBytes`/`finalSharedBlobCarryOverTailBytes` are canonical tail byte counts that pair with `parentDataRollingHash`/`endDataRollingHash` to give this range's start and end stream positions (§3.1). Count `0` encodes a chunk boundary, regardless of whether the chunk is calldata or blob; a positive `parentSharedBlobCarryOverTailBytes` takes the last N bytes of the first blob’s actual unpacked payload, and a positive `finalSharedBlobCarryOverTailBytes` counts the unconsumed suffix of the last blob. Each positive count must be smaller than that blob’s payload length. Adjacent proofs match the counts exactly. They let a blob be shared between adjacent rollup proofs or finalization ranges without wasting space on padding (§5).

---

### 2.5 Guest Termination Semantics

The Python reference uses `raise Exception(...)` as compact notation for proof, witness, or public-input rejection. Production Zig and Rust guests must map these failed checks to the zkVM standard failed-termination interface described in [Execution Termination Semantics](https://github.com/eth-act/zkvm-standards/blob/main/standards/standard-termination-semantics/README.md). For Lineth validity proofs this spec assumes Type 1 verifier semantics: a guest failure is not an accepted proof. Type 2 proof-of-failure verification is out of scope unless a future flow explicitly needs to prove a rejected execution.

Classification:

- Guest invariant failures in `l2_execution.py`, `rollup.py`, `rollup_aggregation.py`, `block.py`, and the MPT/account checks in `state_transition.py` are proof rejection points. Zig/Rust implementations should return explicit deterministic error codes and terminate as failed executions rather than relying on an uncontrolled panic path.
- `state_transition.py::execute_stateless_input` raises `NotImplementedError`: it marks the delegation boundary to the underlying stateless-execution engine, not a guest rejection point. A production guest satisfies it by calling that engine, not by terminating.
- L1 finalization failures in `l1_rollup.py` model Solidity reverts, not zkVM guest termination.
- Host/environment failures in this Python reference, such as a missing trusted setup file or a host library/runtime fault, must not be collapsed into ordinary proof-invalid errors in production. The production guest should use fixed trusted-setup semantics and typed errors around KZG, MPT, compression, and recursive-verifier primitives.
- The current Python MPT helper rejects inline child nodes as "not supported in this reference". Inline MPT children are valid Ethereum trie encodings; production must either support them or document and enforce a witness-normalization rule that rejects them with a standardized failed-termination code.

---

### 2.6 Guest Program Anchoring

A guest program has two identifiers. They are not interchangeable:

| | Program ID | Program VK |
|---|---|---|
| What it is | `keccak256` of the guest ELF | The 32-byte key the proving system derives from the guest ELF |
| Depends on the proving system | No | Yes |
| Where it appears | `guestProgramId` in request envelopes | `programVk` on responses and nested proofs; `programVks` in the rollup PI and the final PI; the L1 approved set; the second public input of the final SNARK |
| What it is for | Selecting the guest: the Coordinator names the guest to run, the prover finds its ELF | Identifying the guest wherever a proof is checked |

A proof is verified against a program VK, so the VK is the only guest identity a proof can bind.

**Inner guests.** Each recursively verified proof supplies a `programVk` to its verifying guest.
The rollup guest emits its verified execution VKs as `programVks` (§2.2); the aggregation guest
verifies rollup proofs with their VKs and commits those VKs, with the `programVks` of every rollup
PI, as `programVks` in the final PI (§2.4).

**The aggregation guest.** The aggregation proof is the final STARK→SNARK-wrapped proof verified
by L1. Its own VK cannot be in `programVks`: a guest cannot state its own key. The prover returns it
as the response's `programVk`, the Coordinator submits it with the finalization as
`aggregationProgramVk`, and L1 passes it to the verifier as a second public input, next to the
public-input hash (§5.3). The proof verifies only for the VK it was made with, so this binds the
final proof to an approved aggregation guest without fixing that VK inside the verifier contract:
a new aggregation guest needs its VK approved, like any other guest, and not a new verifier.

`programVks` is semantically a **set**, carried as an array in **canonical form: distinct and sorted ascending by
byte value**, so its commitment is a pure function of the set's contents. The schema marks the array `uniqueItems`.
The guest emits the list; the prover hashes it for the public-input commitment, and L1 hashes
the submitted program-VK list in `_computePublicInputs`.

**On-chain check.** L1 keeps one approved set, `approvedProgramVks` (the `programKeys` allowlist
on-chain, §5.3), and checks both roles against it (§5):

- The inner guests: every `programVks` entry must be approved. This is an order-independent
  set-membership test.
- The aggregation guest: the submitted `aggregationProgramVk` must be approved.

The set does not record the role a VK is approved for. The VK is a public input, and the verifier
accepts a valid proof of any guest program, so a wrapped proof of an inner guest passes the VK check;
the mismatch between its output and the public-input hash rejects it.

**List management.** The security council manages the set directly (add/remove), the same trust model as
`setVerifierAddress`:

- **Soundness bug fix:** the affected program VK is *replaced* — removed and the fixed VK added in one operation — so
  lingering proofs from the buggy guest no longer finalize.
- **Non-soundness update** (e.g. a performance or tooling change that doesn't change the attested statement): the
  new program VK is *added* alongside the old one, so in-flight proofs from either version keep finalizing during rollout.
- **Periodic cleanup:** decommissioned program VKs (no longer produced, nothing in flight) are removed.

**Fork upgrades ride on this mechanism.** The EVM fork is hardcoded into the l2-execution guest binary, Osaka or
Amsterdam, and the guest rejects a block of another fork, so one conflation = one fork = one exec guest program, and a
new fork is approved by adding its program VK to `approvedProgramVks`. The approval check is aggregation-grained:
different rollup proofs folded into one rollup-aggregation proof may carry different (all-approved) guest program VKs,
so conflations spanning a fork boundary can finalize together in one call, each proving against its own fork rules.

---

## 3. Data Availability

### 3.1 dataRollingHash and Stream Structure

Instead of one blob holding exactly the blocks of one conflation, the DA layer is a **continuous byte stream**. Each conflation's truncated-block payload (§3.2) is compressed independently as one zstd frame, preceded by its compressed length as a 4-byte big-endian unsigned integer; the resulting segments are concatenated in block order:

```
stream = [len₁][zstd(conflation₁)] ‖ [len₂][zstd(conflation₂)] ‖ …
```

Each `lenᵢ` is the nonzero byte length of the zstd frame that follows it (uint32, big-endian), so it fixes where each segment ends. The guest reads it from the verified chunk bytes and checks that the zstd frame has the form fixed in §3.2 and decompresses completely with the dictionary fixed by the rollup guest program.

A **chunk** is a transport window over that stream, of one of two kinds. A **blob chunk** is an EIP-4844 blob — fixed-size (`chunkSize = BLOB_BYTES_LENGTH = 4096 × 32 = 131 072` bytes, since EIP-4844 pads every blob to 128 KiB), bound by its KZG commitment / versioned hash. A **calldata chunk** is one calldata submission — variable size (the exact `_compressedData` length the L1 contract hashed), bound by `keccak256`. Chunk boundaries carry no block or conflation semantics — a conflation, or even a single block, may span chunks; several small conflations may share one chunk.

The two kinds differ in whether they can be **shared** across a proof-range boundary. A blob chunk is fixed-size, so a range may begin or end mid-blob, sharing that blob with a neighbouring rollup proof or finalization range; the neighbour's bytes reside in the physical blob witness. A calldata chunk is **range-aligned**: it shares no bytes with a neighbouring proof, so it is wholly owned by exactly one proof — never shared, never reconstructed from opaque bytes, and never entered at a non-zero `parentSharedBlobCarryOverTailBytes`. Its first bytes may finish a segment begun in the immediately preceding blob.

**Chunk-kind dispatch is explicit.** Each `chunks` entry carries an `isCalldata` flag and exact physical bytes. The flag selects the in-guest check: a blob chunk requires empty `calldataBytes` and a 48-byte `kzgCommitment` and `kzgProof`, versioned-hashes the commitment (`0x01 ‖ sha256(kzgCommitment)[1:]`) and compares it against `chunkHash`, and joins the single EIP-4844 `verify_blob_kzg_proof_batch` over all touched blob chunks, which binds `blobBytes` to `kzgCommitment` (G1 point validation included); a calldata chunk requires nonempty `calldataBytes` and empty `kzgCommitment` and `kzgProof`, and verifies `keccak256` of those exact bytes against `chunkHash`. The flag and bytes are witness data — the anchored `chunkHash` records the binding, not the kind or extent — and need no independent L1 verification because both arms terminate in `derived hash == chunkHash`. The rollup-aggregation request only ever sees the folded stream positions (§2.4), never raw chunks.

The two kinds differ in size, sharing, and boundary rules. Segments may cross blob-to-blob or blob-to-calldata boundaries under four layout rules: a blob followed by another blob holds a full payload; a positive `parentSharedBlobCarryOverTailBytes` starts the stream inside a first blob with a strictly longer payload; every chunk owns at least one byte; every calldata chunk ends at a segment boundary. `finalSharedBlobCarryOverTailBytes` counts the bytes left unconsumed after the last segment. Consequently, a calldata chunk starts mid-segment only right after a blob, terminal calldata leaves no trailing bytes, and each positive count is below its blob's payload length. The guest reads verified chunk bytes directly. A shared blob supplies foreign prefix and suffix bytes within the same physical witness.

The **dataRollingHash** is a cumulative on-chain accumulator over the ordered sequence of *published chunks only* — a pure DA accumulator, deliberately not carrying execution continuity:

```
dataRollingHash_i = Hash(dataRollingHash_{i-1}, chunkHash_i)
```

where `chunkHash` is the blob's versioned hash, or `keccak256(compressedData)` for calldata. This is a 2-input fold, replacing the legacy 5-input shnarf `keccak256(parentShnarf, snarkHash, finalStateRootHash, dataEvaluationPoint, dataEvaluationClaim)`: under shared chunks, "the last block completing in chunk `i`" can depend on two adjacent proofs' witnesses, so a single proof can no longer always compute an execution-carrying chain unassisted. Execution continuity (§2.4's `parentBlockHash`/`endBlockHash`) is carried as its own explicit public-input field instead.

A **stream boundary** is the pair `(R, c)`. At a chunk boundary, `R` is the dataRollingHash after folding that chunk and `c = 0`; this is the canonical encoding for the end of every calldata or blob chunk. Inside a shared blob, `R` is the dataRollingHash after folding that blob and `c` is the number of unconsumed unpacked payload bytes left for the next proof. The previous proof’s `finalSharedBlobCarryOverTailBytes` equals the next proof’s `parentSharedBlobCarryOverTailBytes`, which reads precisely those final `c` bytes. Positive counts are only valid for blob boundaries and are strictly smaller than the actual unpacked blob payload length (and at most 130046). On-chain, the live boundary is stored as the plain pair `currentDataRollingHash` / `currentDataTailBytes` (§5). Because the blob KZG proofs are verified inside the zkVM, the commitment, proof, evaluation point `X` and claim `Y` never appear on-chain — the L1 contract only checks `chunkHash` against the transaction's `VERSIONED_HASH` (or `keccak256(compressedData)` on the calldata path).

### 3.2 DA Payload

The DA payload must contain the exact inputs required to re-execute the L2 blocks from the previous finalized state. Because the zk-proof guarantees transition validity, any data that is a deterministic *output* of execution can be stripped.

**What is included:**

- **Block context variables** — fields required to resolve EVM opcodes: `timestamp` (for `TIMESTAMP`) and `mixHash`/`prevrandao` (for `PREVRANDAO`). `baseFeePerGas` is not part of the truncated DA block: `BASEFEE` is resolved from the dynamic chain configuration, whose `baseFee` component is committed through `dynamicChainConfigHash`. Note: `gasLimit` and fields that are deterministic outputs of execution (such as `withdrawalsRoot`) are not included. `coinbase` (for `COINBASE`) is also supplied by the chain configuration.
- **Target block hash** — `blockHash` is included so that users can infer the return value of the keccak opcode without having access to the entire block header since a Type-1 block hash requires a perfect RLP-encoding of the full header
- **Signature-stripped transactions** — the ordered transaction list including `from` (sender address), `nonce`, gas parameters, `to`, `value`, `data`, and `accessLists`; ECDSA signatures `(v, r, s)` are omitted since the l2-execution proof guarantees they were validly signed. `from` is stored explicitly so the sender can be recovered without signature verification during re-execution. However, the transaction must figure their corresponding access-lists.

**What is stripped:**

- ECDSA signatures `(v, r, s)`
- Intermediate state roots and receipt roots — these are deterministic outputs of execution, not inputs to it. No state root ever appears on-chain; execution continuity is carried by explicit `parentBlockHash`/`endBlockHash` public-input fields (§2.4) rather than by any DA accumulator input.
- ChainID

**Accepted blocks:** The truncation reads blocks an l2-execution proof executed, bound to the proven chain by the block-hash chain (§2.2 step 5) and the `transactionsRoot`, so their transactions are valid Ethereum transactions. A block is the canonical RLP `[header, transactions, ommers, withdrawals]` with all the header fields of Osaka (21) or of Amsterdam (23, which adds the block access list hash and the slot number). Its transactions form the trie that the header's `transactionsRoot` is the root of (key `RLP(index)`, value the transaction's wire form), so the transactions in the DA payload are those the l2-execution proof executed. Every transaction is a legacy list or a type 1, 2 or 4 envelope, so a blob transaction (type 3) is rejected. The truncation recovers senders under the range's `chainID`, which is positive.

**Encoding and compression:** Each conflation is published as a 4-byte big-endian compressed-length prefix followed by one independently compressed zstd frame. Every frame is compressed against the zstd dictionary fixed by the rollup guest program, `v2025-04-21` (`riscv-guests/lineth_da/dictionaries/v2025-04-21.bin`), and the guest decompresses each frame with that dictionary. A frame has exactly one form: its header declares the content size, equal to the length of the conflation's canonical payload (§2.2 step 2), and the ID of that dictionary; it carries no content checksum; and it is single-segment: its header sets the RFC 8878 `Single_Segment_flag`, so its window is its content size, of at most 2^27 + 1 bytes, the limit of the libzstd streaming decoder, so that standard libzstd decoders decode the published data. A frame of any other form is invalid, and so is one that does not decompress to exactly its canonical payload or one that leaves bytes of its segment behind its end. The segments concatenate into the DA stream, which blob or calldata chunks transport (§3.1).


### 3.3 Prover I/O — On-Wire Format

The fixtures under `prover_io/testdata/` document the request/response JSON the coordinator exchanges with the prover; they validate against the JSON Schemas under `prover_io/schemas/` (the versioned contract), and `proof_io_v1.py` is the codec that converts schema-valid JSON to/from the guest dataclasses. The bytes carried into the zkVM guest are binary, not this JSON.

**Guest output on the wire.** The l2-execution and rollup responses carry the guest output as the guest wrote it, `guestOutput` (`keccak256(frame) ‖ frame`, with `frame = schemaId ‖ SSZ(PI)`), and the proofs embedded in the rollup and aggregation requests carry it unchanged. The rollup-aggregation guest output is `publicInput ‖ frame`, with `publicInput` the hash of §5.3 (`_computePublicInputs` before its reduction modulo the field). The aggregation response carries its public inputs as JSON (`publicInputs`), the aggregation guest's `programVk` and the `verifierHash` of the verifier that checks the proof (§5.6); the Coordinator submits the three to L1.

**Transport.** The guest reads input bytes via the zkVM's read-input primitive (`ziskos::read_input()` on Zisk). The Lineth l2-execution envelope length-delimits a vanilla SSZ `StatelessInput` byte slice per payload, then carries Lineth rollup-extension fields beside that slice. The Python reference models this boundary in `stateless_input.py::decode_stateless_input_ssz`, using the `remerkleable` decoder for the same raw/Ere-prefixed stateless-input container shape while keeping Lineth extension parsing outside the stateless-input slice. Do not append Lineth bytes to that slice itself: the SSZ decoder treats the final field as consuming the remainder of the slice, so trailing Lineth data would be interpreted as stateless input rather than ignored.

**Container.** The logical request and witness shapes are defined once in the
Python reference; this section does not restate their field lists, to avoid a
second source of truth that drifts. See:

- `l2_execution.py`
- `block.py`
- `state_transition.py`

The on-wire SSZ schema (the `Ssz*` containers) lives in `stateless_input.py` and
`canonical_ssz.py`, mirroring execution-specs `forks/amsterdam/stateless_ssz.py` —
the same schema the underlying engine (e.g. Zesu) decodes.

Full block RLPs still exist in the rollup-proof DA witness (`blockRlps_b`) because the rollup guest derives the canonical truncated-block encoding and checks it against the parsed compressed segments from the verified DA stream, but l2-execution consumes `NewPayloadRequest` instead. The per-FTX `signedTxRlp` payloads and proof-range `chainConfig` fields are Lineth wrapper fields outside the EIP-8025 `StatelessInput`. Rollup-proof and rollup-aggregation-proof containers follow their own schemas and are pinned alongside the corresponding guest implementations.

**Readable input vs guest bytes.** The request carries `statelessInput` as a
decoded JSON object (the schema form), not raw SSZ bytes. The codec
(`proof_io_v1.py`, via `stateless_input.py::encode_stateless_input_ssz`)
SSZ-encodes it into the length-delimited bytes the guest reads — the prover's
encode step — and `run_l2_execution_guest` decodes them back with
`decode_stateless_input_ssz`. The readable `chainConfig` carries
`{chainId, forkName}` only; the encoder reconstructs the full SSZ fork config
(the guest validates only the fork index, which must be its own fork's). Optional witness `keys` are JSON-only
debug documentation and are not carried by the canonical stateless-input SSZ
schema.

---

## 4. Bridge Mechanics

### 4.1 L1 → L2 (Deposits)

The L1→L2 bridge state is tracked via `endL1L2BridgeRollingHash` and its associated `endL1L2BridgeRollingHashMessageNumber`. The L2MessageService contract emits `RollingHashUpdated(messageNumber, rollingHash)` from its `anchorL1L2MessageHashes` flow whenever the anchored message number advances, as a side effect of normal EVM execution. The l2-execution guest does not consume the L1→L2 message list directly — it takes the pair from the last `RollingHashUpdated` log of its range (§2.1), and a range that anchored nothing carries zeros.

Security against L1 re-orgs is not the responsibility of the proof. The Coordinator handles this by waiting for L1 epochs to finalize before anchoring the L1 -> L2 messages — the same model as today.

The rollup and rollup-aggregation proofs forward the pair of the last child proof whose message number is non-zero (§2.2, §2.3). The new `endL1L2BridgeRollingHash` is cross-checked against L1's authoritative `l1RollingHash[messageNumber]` chain at finalization, and its message number must exceed the one finalized before (§5).

### 4.2 L2 → L1 (Withdrawals)

The L2→L1 bridge state is tracked through an ordered list of fixed-depth Merkle tree roots. The message commitment is represented differently at each level of the proof tree.

**How it works across proof levels:**

- **l2-execution proof** — outputs `l2L1Messages`, the ordered withdrawal message hashes.
- **rollup proof** — concatenates recursively verified execution PI message lists in proof order and outputs that list.
- **rollup-aggregation proof** — concatenates recursively verified rollup PI message lists and packs the result into 32-leaf trees for the complete finalization. A 20-message rollup followed by another 20-message rollup produces a first tree with the first 32 messages and a final zero-padded tree with the remaining 8.

**On-chain storage and withdrawal claims.** At finalization, the Coordinator submits the guest's root list as contract-facing calldata. L1 hashes it in `_computePublicInputs` as `keccak256(roots)` before verifying the proof, then stores each root via `l2MerkleRootsDepths[root] = D` exactly as today. Users claim withdrawals identically to the current flow: they provide a `merkleRoot`, `leafIndex`, and `proof[]`; the contract looks up the stored depth and verifies the sparse Merkle proof.

**Leaf position within a finalization.** Withdrawal messages are assigned monotonically increasing message numbers. For a message at zero-based offset `k` among the ordered L2→L1 messages in its finalization, `treeIndex = k / 2^D` and `leafIndex = k mod 2^D`. The L1→L2 rolling-hash message-number fields refer to deposits, not withdrawals. Off-chain claim builders obtain the ordered withdrawal message hashes for the finalized block range and reconstruct the trees in finalization order.

**`l2MessagingBlocksOffsets`.** The execution guest derives one strictly increasing uint16 offset for each block containing a L2MessageService MessageSent receipt log. Offsets are relative to the parent block (first block is 1); the execution and rollup PIs also carry `blockCount`. Rollup and aggregation validate ranges and rebase the verified offsets into their own block ranges. The final offset list lives inside the aggregation PI; L1 hashes the submitted list into the public input as `keccak256(l2MessagingBlocksOffsets)` (§5.3), so the calldata preimage cannot be swapped without invalidating the proof, and emits its exact values as big-endian uint16 bytes for `L2MessagingBlockAnchored` events.

**Comparison with the current approach:** The structure is identical to today — fixed-depth, zero-padded trees, one depth for all, roots stored per finalization in `l2MerkleRootsDepths`. The rollup-aggregation guest builds the trees and emits their roots; the prover commits to the list internally, while L1 retains its existing root-list hashing.

---

## 5. L1 Smart Contract

The new architecture dramatically simplifies the `LinethRollup` contract.
In the Python reference, this contract-facing logic lives in `l1_rollup.py`; it is
separate from the l2-execution, rollup, and rollup-aggregation guest programs.

**What the contract does:**

1. **On submission:** fold every chunk of the transaction in order, `dataRollingHash_i = keccak256(dataRollingHash_{i-1}, chunkHash_i)`, and anchor only the final value in storage (§5.1, §5.2).
2. **On finalization:** use the Coordinator-submitted lists in `_computePublicInputs` (`keccak256(roots)`, `keccak256(filteredAddresses)`, and program-VK list hashing), select the verifier mapped under the submitted `verifierHash` (revert with `InvalidVerifierHash` if none is set, §5.6), assert every VK in the proof's `programVks` set and the submitted `aggregationProgramVk` are members of `approvedProgramVks` (guest-program anchoring; revert otherwise, see §2.6 for the management policy), verify the STARK-to-SNARK proof with that verifier against two public inputs, that commitment and the submitted `aggregationProgramVk` (§2.4, §2.6, §5.3), then:
   - Assert `PI.parentDataRollingHash == currentDataRollingHash` (DA continuity) and `PI.parentSharedBlobCarryOverTailBytes == currentDataTailBytes` (canonical tail-count continuity — §3.1). The live DA stream boundary is tracked directly and readably on-chain as the plain `currentDataRollingHash` / `currentDataTailBytes` pair — there is no opaque position commitment to open, and the coordinator reads the live boundary off the contract to build the next submission/finalization. The same dataRollingHash can recur at different tail counts, so both must match exactly.
   - Assert both `parentSharedBlobCarryOverTailBytes` and `finalSharedBlobCarryOverTailBytes` lie within a single blob chunk: `0 ≤ count ≤ MAX_DATA_TAIL_BYTES` (`MAX_DATA_TAIL_BYTES = 130046`, the blob's usable payload length minus one). Calldata-based submissions are open-ended in length (not bound to a fixed blob size), so they always carry tail count 0 and satisfy this trivially.
   - If `parentDataRollingHash == endDataRollingHash` (no new chunk anchored), assert `parentSharedBlobCarryOverTailBytes > finalSharedBlobCarryOverTailBytes`: both counts measure bytes from the same chunk's tail, so forward progress is required.
   - Assert `endDataRollingHash` was anchored by a prior submission (DA anchoring — `l1_rollup.py` rejects an un-anchored `endDataRollingHash`). Only the final dataRollingHash of each submission transaction is anchored, so a finalization can only end in the last chunk of a submission transaction: the coordinator must close a submission wherever a finalization will end.
   - Assert `parentBlockHash == blockHashes[lastFinalizedBlockNumber]` (execution rooting — explicit now that block-hash continuity no longer folds into the DA accumulator; see §3.1). On the one-time migration path (legacy finalized state hash still stored) the check is skipped and `parentBlockHash` is taken from calldata — see §5.4.
   - Validate the L1→L2 rolling hash pair (deposit bridge authenticity, mirroring `_validateL2ComputedRollingHash`): if `endL1L2BridgeRollingHashMessageNumber == 0`, assert `endL1L2BridgeRollingHash == 0` ("no transition"); otherwise assert `endL1L2BridgeRollingHashMessageNumber > lastFinalizedL1RollingHashMessageNumber` and `endL1L2BridgeRollingHash == rollingHashes[endL1L2BridgeRollingHashMessageNumber]`, so the proof's claimed rolling hash matches L1's authoritative chain. The guest only emits a non-zero pair when anchoring advanced (§2.1), so a valid proof never carries a stale pair; the explicit monotonicity check is an additional on-chain safeguard for finalization paths that do not rely on a zk proof (e.g. signed attestations). `lastFinalizedL1RollingHashMessageNumber` arrives in calldata and is validated against `currentFinalizedState` in the same call.
   - Assert `parentFtxRollingHash == currentFinalizedFtxRollingHash` and `parentFtxNumber == currentFinalizedProcessedFtxNumber` (FTX transition continuity — these two values together describe the forced-transaction state at the start of this finalization range and must match what was stored at the end of the previous one; this is the FTX analogue of the `_computeLastFinalizedState` check that covers rolling hash, message number, and timestamp)
   - Assert the proof's `dynamicChainConfigHash` matches what the selected verifier was deployed with: `pi.dynamicChainConfigHash == IPlonkVerifier(verifier).getChainConfiguration()`. The verifier holds this digest as an immutable `bytes32` (`CHAIN_CONFIGURATION`); its preimage — the nine `ChainConfigurationParameter` entries of the §2.1 `dynamicChainConfigHash` formula, in that order (only the order is hashed, not the names) — is bound at verifier deploy time and emitted in the `ChainConfigurationSet` event, so the values are auditable on-chain via the deploy log + the verifier's verified constructor args. Changing any of the nine values means deploying a new verifier and registering it via `setVerifierAddress`. It has the same verifying key, so the same verifier hash, and replaces the registered verifier (§5.6); there is no separate L1 storage slot for the chain-config preimage that could fall out of sync.
   - Store every public-input `l2L1Roots` entry via `l2MerkleRootsDepths[root] = D`; assert every public-input `filteredAddresses` entry is sanctioned
   - Encode the proven `publicInputs.l2MessagingBlocksOffsets` as big-endian uint16 bytes to emit `L2MessagingBlockAnchored` events; the list is bound into the public input (§5.3) so it cannot be swapped without invalidating the proof
   - Update storage: `blockHashes[endBlockNumber] = finalBlockHash`, `currentDataRollingHash = endDataRollingHash`, `currentDataTailBytes = finalSharedBlobCarryOverTailBytes`, `currentL2BlockNumber`, `currentFinalizedState = keccak256(l1RollingHashMessageNumber, l1RollingHash, finalForcedTransactionNumber, finalForcedTransactionRollingHash, finalTimestamp)`; the L1→L2 pair (`l1RollingHashMessageNumber`, `l1RollingHash`) is updated only when `endL1L2BridgeRollingHashMessageNumber` is non-zero and otherwise keeps its stored value
   - Emit `DataFinalizedV4(startBlockNumber, endBlockNumber, endDataRollingHash, finalSharedBlobCarryOverTailBytes, parentBlockHash, finalBlockHash)` — see §5.4, carrying the end position so the Coordinator and state-recovery tooling can read it from logs rather than replaying finalization calldata

3. **Guest-program approval (security-council managed):** maintains `approvedProgramVks`, one combined set of approved program VKs: those of the inner guests, which the proof surfaces as `programVks` (§2.4), and those of the aggregation guest, one of which is the proof's second public input. The security council manages membership under the same trust model as `setVerifierAddress` (§2.6).

**What is removed:**

- The call to the `0x0A` point evaluation precompile — the KZG binding is now guaranteed by the proof
- All Type-2 conflation metadata processing (timestamps, batch indices, dynamic array unpacking)
- SNARK-friendly hash routing

The result is a contract that takes the finalization fields and guest-derived lists as calldata, hashes the lists in `_computePublicInputs`, checks continuity and approved VK membership against stored state, updates storage slots, and delegates proof verification to a generated verifier.

### 5.1 Blob Submission Interface

The L1 blob submission entry point collapses to just the parent and expected final dataRollingHash values — no per-blob calldata at all. Execution continuity no longer rides with submission (it is now an explicit rollup-proof public-input field, §2.4), and the contract no longer validates data availability itself; that obligation has moved into the compression proof (§2.2).

```solidity
function submitBlobs(
  bytes32 _parentDataRollingHash,
  bytes32 _finalDataRollingHash
) external;
```

**Per-blob dataRollingHash computation.** For each blob carried by the calling transaction, the contract reads the blob's versioned hash via the EIP-4844 `blobhash(i)` opcode and folds it into the running dataRollingHash. The hash function is the standard 2-input form from §3.1, applied iteratively:

```
K = 0
while blobhash(K) != EMPTY_HASH: K += 1
if K == 0: revert BlobSubmissionDataIsMissing()

computedDataRollingHash = _parentDataRollingHash

for i in [0, K):
  computedDataRollingHash = EfficientLeftRightKeccak._efficientKeccak(
    computedDataRollingHash,      // prevDataRollingHash (dataRollingHash_{i-1}; dataRollingHash_0 = _parentDataRollingHash)
    blobhash(i)       // chunkHash of blob i (from the EIP-4844 opcode)
  )

if computedDataRollingHash != _finalDataRollingHash: revert DataRollingHashMismatch(_finalDataRollingHash, computedDataRollingHash)
```

After the loop the contract anchors `(_parentDataRollingHash, _finalDataRollingHash)` via `_acceptDataRollingHash`, which requires the parent to be anchored and the final value not to be, emits `DataSubmittedV4(parentDataRollingHash, dataRollingHash)` and marks `_finalDataRollingHash` as existing in the anchor set so that a later finalization can assert `endDataRollingHash` was anchored by a prior submission. The intermediate folds of a multi-blob submission are not anchored, so a finalization cannot end in any blob but the last of its transaction (§5). The contract never recomputes a KZG commitment, never calls the `0x0A` point-evaluation precompile, and never reads a polynomial evaluation point or claim — those obligations have moved into the compression proof.

**Removed from the per-blob calldata.** The previous `BlobSubmission` struct carried five fields (`kzgCommitment`, `kzgProof`, `dataEvaluationClaim`, `snarkHash`, `finalStateRootHash`); all five are deleted — the KZG obligations moved into the compression proof (§2.2), and `finalStateRootHash`'s Type-1 replacement, the per-blob last-block-hash, is *also* deleted: execution continuity is no longer tied to submission at all, since it now travels as an explicit rollup-proof public-input field checked at finalization (§2.4, §5) rather than folded into the DA accumulator.

**Binding to the compression proof.** For each submitted blob, the prover produces a compression proof that attests to (a) correct decompression of each segment covered by the blob's chunk range and its match against the canonical truncated-block encoding, and (b) the EIP-4844 blob KZG proof against a commitment whose versioned hash is the L1-anchored `chunkHash`. Compared to the prior design, the compression proof is also tasked with aggregating its related l2-execution proofs: it is the smallest unit of aggregation, chains the l2-execution proofs whose block ranges tile its conflations' combined range, and emits the rollup public-input tuple (§2.2). The L1 contract does not verify any of this at submission time — it only anchors the dataRollingHash. The compression proof is verified at finalization (§5) together with the rollup-aggregation proof that assembles the per-conflation compression proofs across the finalization range.

### 5.2 Calldata Submission Interface

The calldata DA path is the non-blob analogue of §5.1: instead of reading a versioned hash from the EIP-4844 `blobhash` opcode, the contract hashes the submitted `compressedData` directly. Both chunk kinds are the same abstraction on-chain (§3.1) — the calldata submission struct collapses to a single field, since neither a per-submission block hash (moved to the rollup-proof PI, §5.1) nor the SNARK-friendly `snarkHash`/Horner-method polynomial evaluation (moved into the compression proof, §2.2) is needed on L1 anymore.

```solidity
function submitDataAsCalldata(
  bytes calldata _compressedData,
  bytes32 _parentDataRollingHash,
  bytes32 _expectedDataRollingHash
) external;
```

**Per-submission dataRollingHash computation.** The contract hashes `_compressedData` with keccak256 and folds the result into the dataRollingHash. The hash function is the same 2-input form from §3.1, applied once per submission (the calldata path submits one logical chunk per call):

```
if _compressedData.length == 0: revert EmptySubmissionData()

currentChunkHash = keccak256(_compressedData)
computedDataRollingHash = EfficientLeftRightKeccak._efficientKeccak(
  _parentDataRollingHash,           // prevDataRollingHash
  currentChunkHash      // chunkHash (keccak256 of compressedData — plays the role of the blob's versioned hash on the calldata path)
)

if computedDataRollingHash != _expectedDataRollingHash: revert DataRollingHashMismatch(_expectedDataRollingHash, computedDataRollingHash)
```

After the computation the contract anchors `(_parentDataRollingHash, _expectedDataRollingHash)` via `_acceptDataRollingHash`, which emits `DataSubmittedV4(parentDataRollingHash, dataRollingHash)` and marks `_expectedDataRollingHash` in the anchor set. The contract never runs the Horner-method polynomial evaluation, never reduces modulo the BLS scalar field, and never reads a `dataEvaluationPoint` or `dataEvaluationClaim` — those obligations have moved into the compression proof.

**Tail counts on the calldata path.** A calldata submission is a single logical chunk of *open-ended* length (no fixed blob byte size), so the shared-blob tail model does not apply: calldata chunks are range-aligned and finalizations over calldata-submitted data always carry tail count `0` at the calldata boundary. The `[0, MAX_DATA_TAIL_BYTES]` bounds check at finalization (§5) therefore admits them trivially.

**Removed from the submission struct.** The previous `CompressedCalldataSubmissionV2` struct carried `blockHash` and `compressedData`; `blockHash` is now deleted (execution continuity is a rollup-proof PI field, not tied to submission — §5.1), leaving `compressedData` as the sole parameter, passed directly rather than wrapped in a single-field struct.

**Removed in-contract computation.** The `_calculateY` routine, `BytesLengthNotMultipleOf32`, and `FirstByteIsNotZero` are removed from the interface; `EmptySubmissionData` is retained. The polynomial evaluation they supported is now proven inside the compression proof against the in-guest computed commitment (§2.2).

**Binding to the rollup proof.** The rollup guest verifies `keccak256(compressedData)` against the anchored calldata `chunkHash`, then parses the combined chunk stream and checks each complete zstd frame against its canonical truncated-block encoding (§2.2). A calldata submission may finish a segment begun in the immediately preceding blob (which may have a short unpacked payload); calldata must end at a segment boundary and remains wholly owned by one proof. The proof aggregates the related l2-execution proofs and emits the rollup public-input tuple. The L1 contract only anchors the dataRollingHash at submission time; verification happens at finalization (§5).

### 5.3 Guest Program VK Registry

The contract maintains one on-chain allowlist of guest program VKs (`bytes32`), distinct from the verifier contracts used for the final SNARK proof (§5.6): `approvedProgramVks`, the `programKeys` mapping on-chain. It holds the VKs of the recursively verified guest programs, which the aggregation PI commits, and of the aggregation guest that produces the final proof (§2.6).

**Storage and management.** The security council maintains the allowlist, seeded at initialization
from `BaseInitializationData.programKeys` and updated as guest programs change (§2.6):
`setProgramKeys` adds VKs (`SET_PROGRAM_KEY_ROLE`) and `unsetProgramKeys` removes them
(`UNSET_PROGRAM_KEY_ROLE`). A VK cannot be zero; `setProgramKeys` rejects a VK already set and
`unsetProgramKeys` one that is not set. In the finalization calldata (`FinalizationDataV5`),
`programVks` is the `programKeys` field and `aggregationProgramVk` is the `aggregationProgramKey`
field.

**Inclusion in the public input hash.** The guest emits root, filtered-address, and program-VK lists; its output commits to them through the hash below, and the Coordinator passes the lists as calldata. The finalization call's `programVks` array is hashed along with the roots and filtered addresses in `_computePublicInputs`, where each `uint` is a 32-byte big-endian word, each address is left-padded to a 32-byte word and each offset is 2 bytes big-endian:

```
publicInput = keccak256(
  parentBlockHash,
  endBlockHash,
  endBlockTimestamp,
  endBlockNumber,
  endL1L2BridgeRollingHash,
  endL1L2BridgeRollingHashMessageNumber,
  parentFtxRollingHash,
  endFtxRollingHash,
  parentFtxNumber,
  endProcessedFtxNumber,
  l2L1TreeDepth,
  parentDataRollingHash,
  endDataRollingHash,
  parentSharedBlobCarryOverTailBytes,
  finalSharedBlobCarryOverTailBytes,
  keccak256(l2L1Roots),
  dynamicChainConfigHash,
  keccak256(filteredAddresses),
  keccak256(programVks),         // binds the VKs of the inner guest programs
  keccak256(l2MessagingBlocksOffsets)
)
```

**Public inputs of the verifier.** The verifier takes two public inputs. Each is a 32-byte value read as a big-endian number and reduced modulo the scalar field order `r`:

```
publicInputs[0] = uint256(publicInput) mod r            // the hash above; the aggregation guest outputs it
publicInputs[1] = uint256(aggregationProgramVk) mod r   // the aggregation response's programVk, submitted as calldata
```

Before proof verification, the contract validates every VK in the submitted final PI and
`aggregationProgramVk` against `approvedProgramVks` (§2.6). The
membership tests use the 32-byte values; only the verifier's inputs are reduced.

This checks approval of the committed guest programs and of the guest that produced the final proof; guest upgrades require an explicit governance action to add new VKs before finalization.

### 5.4 Migration: State-Root-Hash to Block-Hash Finalization

The initial deployment of the new contract must transition existing execution-continuity state that was committed under the old state-root-hash model to the new block-hash model. This is independent of the DA-accumulator change (shnarf → dataRollingHash, §5.5) — the two transitions ship together but are governed separately.

**`FinalizationDataV5` parent field.** Continuity is anchored by a single parent field; there is no separate migration struct field:

```solidity
bytes32 parentBlockHash;      // expected starting block hash (unchecked on the migration path)
```

**How it works.** The contract stores a `blockHashes` mapping keyed by L2 block number. At initialization, the genesis block hash is written. On each finalization, the contract checks whether the legacy finalized state hash is still stored (`_legacyFinalizedStateHashUpperBits != 0`, true only until the first post-upgrade finalization, when `blockHashes[lastFinalizedBlockNumber]` is also empty):

- **Migration path (legacy state still stored):** The parent was committed under the old state-root-hash model, so there is no parent block hash to soft-check against. The contract skips the continuity check and takes `finalizationData.parentBlockHash` from calldata as-is; it is bound into the public input, so the proof (not L1 storage) attests it. After this path runs, it writes `blockHashes[endBlockNumber] = finalBlockHash` and clears the legacy state, which moves the *next* finalization round onto the new path. This path runs exactly once.
- **New path (legacy state cleared):** The parent was committed under the block-hash model. The contract asserts `blockHashes[lastFinalizedBlockNumber] == finalizationData.parentBlockHash` (revert: `StartingBlockHashDoesNotMatch`) as a soft continuity check — the on-chain mapping is authoritative, but the caller must declare which parent they are building from.

Note that no shnarf is computed on either path anymore: DA continuity is bound directly from the plain `parentDataRollingHash`/`endDataRollingHash`/`parentSharedBlobCarryOverTailBytes`/`finalSharedBlobCarryOverTailBytes` fields via the 2-argument `EfficientLeftRightKeccak._efficientKeccak` fold, and execution continuity via the explicit `parentBlockHash`/`finalBlockHash` pair (§3.1, §5).

On the very first post-upgrade finalization the new path is not yet active (migration path runs instead); the `parentBlockHash` in the emitted `DataFinalizedV4` event will be `EMPTY_HASH` — indexers should treat this as the transition marker.

**`DataFinalizedV4` event.** A single finalization event is emitted for all paths (no dual-event emission):

```solidity
event DataFinalizedV4(
  uint256 indexed startBlockNumber,
  uint256 indexed endBlockNumber,
  bytes32 indexed dataRollingHash,
  uint256 finalSharedBlobCarryOverTailBytes,
  bytes32 parentBlockHash,   // EMPTY_HASH on the first post-upgrade finalization
  bytes32 finalBlockHash
);
```

`DataFinalizedV3` is retired and no longer emitted after this upgrade.

### 5.5 Migration: Legacy Shnarf to Data Rolling Hash

Separately from the execution-continuity transition above (§5.4), the DA accumulator itself changes. On the live (pre-upgrade) chain, `currentFinalizedShnarf` holds the 5-argument shnarf `keccak256(parentShnarf, snarkHash, finalStateRootHash, dataEvaluationPoint, dataEvaluationClaim)`. The new model replaces this with the 2-argument dataRollingHash (`Hash(parentDataRollingHash, chunkHash)`, §3.1). The transition is implemented by the parameterless `reinitializeLineaRollupV10()` bridge on `LinethRollup` with the following path-selection rule:

- **Fresh-genesis networks** (new testnets / local / CI): `initialize` leaves the genesis DA stream position at `currentDataRollingHash = EMPTY_HASH` (no chunks folded yet) and `currentDataTailBytes = 0` (fresh-start). `EMPTY_HASH` is anchored into `_dataRollingHashExists` so the first submission can chain from it, and the genesis block hash is written to `blockHashes[initialL2BlockNumber]`. `currentFinalizedShnarf_DEPRECATED` is left at `EMPTY_HASH` — fresh networks have no legacy shnarf to migrate.
- **Live chains (in-place upgrade):** the bridge reinterprets the slot that held the plain finalized shnarf (`currentFinalizedShnarf_DEPRECATED`) as the previous end dataRollingHash and adopts it directly as the live position: `currentDataRollingHash = currentFinalizedShnarf_DEPRECATED`, anchored into `_dataRollingHashExists` so post-upgrade submissions chain from it, with `currentDataTailBytes` left at `0`. The legacy slot is then wiped to `EMPTY_HASH` (never written again) and `LegacyShnarfMigrated(migratedDataRollingHash)` is emitted. The bridge is parameterless — it trusts the on-chain slot directly (that value was itself the proven output of the prior contract version's `finalizeBlocks`), so there is no caller-supplied value to drift; `reinitializer(10)` guarantees it runs exactly once per proxy. The first post-upgrade finalization then supplies `parentDataRollingHash = migratedShnarf` and `parentSharedBlobCarryOverTailBytes = 0`, matching the stored position exactly.

### 5.6 Verifier Registry

The contract holds the verifier contracts of the final SNARK in a `verifiers` mapping keyed by **verifier hash**, and each finalization names the verifier its proof is checked with.

**Verifier hash.** A RISC-V verifier exposes `VERIFIER_HASH()` (`IPlonkVerifierRiscV`): the hash of the PLONK verifying key of the final SNARK wrapper (the circuit VK), as gnark's `VerifyingKey.Hash()` computes it (gnark PR #1972). It is not the aggregation program VK (§2.6), which is a separate public input.

- **Hash:** `SHA-256(preimage)`, computed off chain from the verifying key and written into the verifier as the constant `bytes32 public constant VERIFIER_HASH` when the contract is exported with `solidity.WithVerifierHash()`. The contract does not compute it.
- **Preimage:** the following fields of the BN254 PLONK verifying key, concatenated in order with no padding or separators:
  `tag, Size, SizeInv, Generator, NbPublicVariables, CosetShift, S[0], S[1], S[2], Ql, Qr, Qm, Qo, Qk, list(Qcp), list(CommitmentConstraintIndexes), Kzg.G1, Kzg.G2[0], Kzg.G2[1]`
  - `tag` is the ASCII string `gnark/vk-hash/v1/plonk/bn254`, written as a list.
  - A list is its element count as a big-endian `uint64`, followed by its elements.
  - `Size`, `NbPublicVariables`, and commitment constraint indexes are big-endian `uint64`.
  - `SizeInv`, `Generator`, and `CosetShift` are canonical big-endian scalar field elements of 32 bytes.
  - `S[i]`, `Q*`, `Qcp[i]`, and `Kzg.G1` are G1 points; `Kzg.G2[i]` are G2 points. Points use gnark-crypto `RawBytes`: `X ‖ Y`, each coordinate canonical big-endian, with G2 coordinates ordered `A1 ‖ A0`. The point at infinity is all zeros.
  - `Kzg.Lines` (pairing precomputation) and the key's serialization version are not hashed, so the hash does not depend on how the key is serialized.

Anyone holding the verifying key, such as the prover, can recompute it. The hash identifies the verifying key, not the deployed contract or its bytecode: two verifiers exported from the same verifying key with other export options or gnark versions, or deployed with different chain configurations (§5), have the same hash. The mapping therefore holds one verifier, and so one chain configuration, per verifying key. Registering a verifier with another chain configuration replaces the registered one: from that transaction, a proof made for the earlier chain configuration no longer finalizes.

**Management.** The security council manages the mapping:

- `setVerifierAddress(verifier, verifierHash)` (`VERIFIER_SETTER_ROLE`) maps `verifier` under `verifierHash`. It reverts with `ZeroHashNotAllowed` for a zero `verifierHash`, and with `VerifierHashMismatch` unless `verifierHash == verifier.VERIFIER_HASH()`, so a verifier set this way is only reachable under its own hash. It replaces a verifier already mapped under that hash.
- `unsetVerifierAddress(verifierHash)` (`VERIFIER_UNSETTER_ROLE`) removes the entry.
- At initialization, `BaseInitializationData.defaultVerifier` is mapped under `BaseInitializationData.defaultVerifierHash`. Initialization does not check the hash against the verifier's `VERIFIER_HASH()` and does not reject a zero hash: the deployer must supply the verifier's own hash.

**Finalization.** `finalizeBlocks(aggregatedProof, verifierHash, finalizationData)` selects `verifiers[verifierHash]` and reverts with `InvalidVerifierHash` if no verifier is mapped there. The selected verifier supplies `dynamicChainConfigHash` (§5) and verifies the proof against the two public inputs of §5.3. The Coordinator takes `verifierHash` from the aggregation response (§3.3): the prover makes the final SNARK, so it returns the hash of the verifying key the proof verifies under. The proof does not bind `verifierHash`: another value selects no verifier, or a verifier that rejects the proof.

**In-place upgrades.** The mapping keeps its `uint256` key type, so the storage layout is unchanged; a verifier hash is used as the numeric value of the key. Entries set under the earlier proof-type keys (`0`, `1`) stay in storage until unset, and `finalizeBlocks` still selects them with `verifierHash = bytes32(0)` or `bytes32(uint256(1))`. They hold legacy verifiers, which have no `VERIFIER_HASH()` and cannot be set again. The upgrade does not write the mapping, so the security council also calls `unsetVerifierAddress` for each legacy key and `setVerifierAddress` for the RISC-V verifier. Until that `setVerifierAddress` call, the only verifiers a finalization can select are the legacy ones, which are not verifiers of the RISC-V aggregation proof.

In the Python reference, `l1_rollup.py` models the mapping as `LinethRollupState.verifiers`, with `set_verifier_address` and `unset_verifier_address`; `finalize_rollup` takes the verifier hash.

---

## 6. Escape Hatch (Forced Transaction Inclusion)

### 6.1 Overview

The escape hatch lets a user submit a transaction directly to the L1 contract if they fear the L2 sequencer is censoring them. Once accepted, a deadline block is set. The rollup cannot finalize past that deadline unless it proves the forced transaction (FTX) has been handled — either executed (successfully or with a pre-validation failure) or explicitly refused for compliance reasons.

### 6.2 On-Chain Submission (unchanged)

The user calls `storeForcedTransaction(rlpEncodedSignedTx)`, paying a fee. The L1 assigns a monotonically increasing `forcedTransactionNumber`, records `deadlineBlockNumber`, and updates its running keccak256 FTX rolling hash (replacing MiMC — see §7.3). The hash is computed over all submissions in order; the per-FTX value is stored and used by the proof to assert authenticity.

### 6.3 Rolling Hash

MiMC is replaced with keccak256, consistent with the rest of the new design. The formula matches the fields used in the current circuit (transaction hash, deadline, sender), all committed per FTX:

```
ftxRollingHash_n = keccak256(ftxRollingHash_{n-1} ‖ txHash ‖ deadlineBlockNumber ‖ fromAddress)
```

where `txHash = keccak256(signedTxRlp)` is the standard Ethereum transaction hash and `fromAddress = recover_sender(signedTxRlp, chainID)`

### 6.4 New l2-execution Public Inputs

Five FTX fields are part of the l2-execution proof public input tuple (see §2.1):

| Field | Description |
|---|---|
| `parentFtxRollingHash` | FTX rolling hash at the start of this range |
| `parentFtxNumber` | Sequence number of the last FTX handled before this range |
| `endFtxRollingHash` | FTX rolling hash after all FTXs handled in this range |
| `endProcessedFtxNumber` | Sequence number of the last FTX handled in this range |
| `filteredAddresses` | Plain list of addresses named by FTXs refused in this range, in refusal order (duplicates allowed) (§6.5) |

These propagate through the proof tree: the rollup proof chains `endFtxRollingHash == parentFtxRollingHash` and `endProcessedFtxNumber == parentFtxNumber` across consecutive l2-execution proofs (and implicitly across chunk boundaries within a rollup proof); the rollup-aggregation proof adds the same assertions across consecutive rollup proofs; the final public inputs expose all five (§2.4).

### 6.5 l2-execution Statement

The guest processes FTXs in ascending `ftxNumber` order after completing normal block execution. For each FTX in the range:

**Deadline constraint.** For a FTX handled in the block with number `handlingBlockNumber`, assert:
```
ftx.deadlineBlockNumber >= handlingBlockNumber
```
Handling a FTX after its deadline would break the forced-inclusion promise, so the declared outcome must land in a block at or before the deadline. This also subsumes range-level expiry: a FTX whose deadline falls before the start of this range was already expired and must have been handled in a prior range — otherwise finalization of the prior range would have been blocked.

**Authenticity.** Re-derive the rolling hash step and assert it matches the L1-stored value:
```
keccak256(rollingHash ‖ txHash ‖ deadlineBlockNumber ‖ fromAddress) == ftxRollingHash[ftx.number]
```
where `txHash = keccak256(signedTxRlp)` is the standard Ethereum transaction hash of the FTX's signed RLP (as stored on L1 by `storeForcedTransaction`). The guest decodes `signedTxRlp` once, derives `fromAddress = recover_sender(signedTxRlp, chainID)`, and uses that same derived address for the rolling-hash step and any refused-from output.

**Outcome.** Each FTX carries the sequencer's declared `acceptance`, one of five variants — the cases the guest program can actually observe under RISC-V proving. The five variants and their proof-level treatment:

- *INCLUDED* — the guest asserts `txHash` appears in the declared payload's transaction list (`newPayloadRequest.executionPayload.transactions`).
- *Invalid sub-cases* (`BAD_NONCE` / `BAD_BALANCE`) — pre-validation must fail. The guest asserts `txHash` is NOT in the payload transaction list, then reads the FTX sender's account from the L2 state at the parent state root of the payload where the FTX would have been included, via the EVM state interface (a standard SLOAD/`basic`-style read against the in-process state DB backed by `ExecutionWitness.state`). It then asserts the specific failure condition:
  - `BAD_NONCE`: `account.nonce != tx.nonce`
  - `BAD_BALANCE`: `account.balance < tx.gasLimit × tx.maxFeePerGas + tx.value` (using the canonical gas-cost formula per tx type, including the blob-gas surcharge for Type-3 transactions)

  No separate per-FTX state witness is needed; the `ExecutionWitness.state` MPT node pool must include the sender account's proof path at the parent state root (§2.1).
- *Refused sub-cases* — the rollup declines for compliance reasons. No governance witness is required inside the proof; the sequencer simply declares the refusal. The L1 contract verifies a-posteriori that each bubbled-up address appears in its reference sanction list — if any entry is absent, the finalization call reverts.
  - `FILTERED_ADDRESS_FROM`: sender on the sanction list; `fromAddress` is appended to the filtered address list.
  - `FILTERED_ADDRESS_TO`: recipient on the sanction list; `toAddress` (decoded from `signedTxRlp`; rejected if the FTX is a contract-creation transaction with `to == None`) is appended instead.

After the loop the guest asserts `rollingHash == endFtxRollingHash` and emits the appended addresses as `filteredAddresses`, in refusal order, with duplicates allowed.

`filteredAddresses` is a plain list, not a canonical set. L1 checks each entry against its sanction list (§6.7); every refusal in the range names a listed address, so the check accepts duplicates and any order. The rollup and rollup-aggregation proofs concatenate their inputs' lists in proof order (§2.2 step 8, §2.3 step 4), the public-input commitment binds the exact list, and L1 hashes the Coordinator-submitted list in `_computePublicInputs` (§5.3).

### 6.6 Propagation Through the Proof Tree

- **rollup proof:** asserts `PI_Eᵢ.endFtxRollingHash == PI_Eᵢ₊₁.parentFtxRollingHash` and `PI_Eᵢ.endProcessedFtxNumber == PI_Eᵢ₊₁.parentFtxNumber` across consecutive l2-execution proofs (§2.2 step 7); concatenates the l2-execution `filteredAddresses` lists into the public-input list (§2.2 step 8).
- **rollup-aggregation proof:** adds `assert_eq!(PI_Bᵢ.endFtxRollingHash, PI_Bᵢ₊₁.parentFtxRollingHash)` and `assert_eq!(PI_Bᵢ.endProcessedFtxNumber, PI_Bᵢ₊₁.parentFtxNumber)` to the continuity block (§2.3 step 2); concatenates public-input filtered-address lists across all `M` rollup proofs (§2.3 step 4).
- **Final public inputs:** exposes `parentFtxRollingHash`, `parentFtxNumber`, `endFtxRollingHash`, `endProcessedFtxNumber`, and `filteredAddresses` (§2.4).

### 6.7 L1 Contract Changes

**New storage slots:** `currentFinalizedFtxRollingHash`, `currentFinalizedProcessedFtxNumber`.

**On finalization, add:**
- Assert `parentFtxRollingHash == currentFinalizedFtxRollingHash` and `parentFtxNumber == currentFinalizedProcessedFtxNumber` (FTX transition continuity — verifies that this proof continues exactly from the forced-transaction state last stored on L1, analogous to `_computeLastFinalizedState` which commits rolling hash, message number, and timestamp into a single hash for the equivalent check on the L1→L2 bridge).
- Assert `endFtxRollingHash == ftxRollingHash[endProcessedFtxNumber]` (authenticity against L1-stored per-FTX hash).
- For each public-input `filteredAddresses` entry, assert the address is on the sanction list — revert if any is absent — then emit `ForcedTransactionRefused(address)` per entry.
- Deadline check: revert if any FTX K with `ftxDeadline[K] <= endBlockNumber` has K > `endProcessedFtxNumber`.
- Update `currentFinalizedFtxRollingHash` and `currentFinalizedProcessedFtxNumber`.

**Rolling hash migration:** existing FTX submissions used MiMC; at upgrade, any already-submitted FTXs must either be re-hashed or the contract must support both hash functions during a transition window.

---

## 7. What Changes from Today

| Component | Current (Type-2)                                                                                                      | New (Type-1 RISC-V) |
|---|-----------------------------------------------------------------------------------------------------------------------|---|
| **Shnarf / dataRollingHash formula** | `keccak256(parent, snarkHash, stateRoot, X, Y)` — 5 inputs; `snarkHash` must be computed in-circuit                   | `keccak256(parentDataRollingHash, chunkHash)` — 2 standard inputs; renamed dataRollingHash, a pure DA accumulator. Execution continuity (formerly folded into the shnarf as the state root) moves to explicit `parentBlockHash`/`endBlockHash` public-input fields (§2.4, §3.1) |
| **KZG verification** | L1 contract calls `0x0A` precompile; `X` and `Y` exposed on-chain                                                     | Blob KZG proofs verified inside the zkVM guest as one EIP-4844 `verify_blob_kzg_proof_batch` against witnessed commitments; `kzgCommitment`, `kzgProof`, `X`, and `Y` never appear on-chain |
| **Blob submission interface** | `submitBlobs(BlobSubmission[] calldata, bytes32, bytes32)` — per-blob struct carries `kzgCommitment`, `kzgProof`, `dataEvaluationClaim`, `finalStateRootHash`, `snarkHash`; contract calls `0x0A` precompile per blob | `submitBlobs(bytes32 _parentDataRollingHash, bytes32 _finalDataRollingHash)` — no per-blob calldata at all; KZG verification moved into the compression proof, no precompile call, and execution continuity moved off submission entirely (it's a rollup-proof PI field, §5.1) |
| **Calldata submission interface** | `submitDataAsCalldata(CompressedCalldataSubmission calldata, bytes32, bytes32)` — struct carries `finalStateRootHash`, `snarkHash`, `compressedData`; contract runs in-contract Horner-method polynomial evaluation (`_calculateY`) over 32-byte chunks mod BLS scalar field | `submitDataAsCalldata(CompressedCalldataSubmissionV2 calldata, bytes32, bytes32)` — new struct `CompressedCalldataSubmissionV2` carries `blockHash` + `compressedData`; polynomial evaluation moved into the compression proof; Horner method, `BytesLengthNotMultipleOf32`, and `FirstByteIsNotZero` deleted |
| **Compression** | Custom SNARK-friendly LZSS; arithmetization-constrained compression ratio                                             | Standard zstd compiled into RISC-V guest; unconstrained ratio |
| **Proof interconnection** | Bespoke pi-interconnection circuit in Go/Gnark; gate-level array mapping                                              | rollup proof: recursively verifies N l2-execution proofs across T ≥ 1 mixed chunks and chains them with `assert_eq!` in the RISC-V guest. rollup-aggregation proof: flat recursion over M rollup proofs, same continuity assertions across rollup-proof boundaries |
| **l2-execution public inputs** | Type-2 parameters (timestamps, batch indices, conflation data, dynamic arrays)                                    | See §2.1. Drops state roots (block-hash chain anchors continuity); keeps `endBlockTimestamp`; adds FTX fields (`parent`/`endFtxRollingHash`, `parent`/`endProcessedFtxNumber`, `filteredAddresses`) and `txFromsHash` |
| **L2→L1 tree construction** | l2-execution proof outputs flat hash of message list; pi-interconnection organizes into fixed-depth Merkle trees | Execution and rollup proofs emit ordered message lists; aggregation concatenates verified PI lists and builds fixed-depth zero-padded trees once over the full finalization; guest outputs commit to the entire PI and L1 hashes submitted roots in `_computePublicInputs` |
| **l2MessagingBlocksOffsets** | Unproven sequencer hint; L1 emits `L2MessagingBlockAnchored` events for off-chain indexing | Offsets are proven from receipt logs, rebased across proofs, and bound in the final PI; L1 hashes the list into `_computePublicInputs` (`keccak256(l2MessagingBlocksOffsets)`) and emits its exact values |
| **DA payload — intermediate roots** | `blockHash`, `timestamp` and transaction RLP without signature + From                                                 | adding `prevRandao` |
| **L1 contract** | Complex: precompile calls, dynamic Type-2 input formatting, SNARK-friendly hash routing                               | Verify proof against the finalization commitment, hashing submitted root, filtered-address, program-VK, and offset lists in `_computePublicInputs`, and against the aggregation guest's program VK as a second public input; check continuity against stored state (including the plain `currentDataRollingHash` / `currentDataTailBytes` boundary) and update storage slots |
| **Final aggregated public inputs** | Shnarfs, timestamps, block numbers, rolling hashes, Merkle roots…                                      | See §2.4 |
| **Guest program anchoring** | The aggregation circuit's own verifying key is deployed via `setVerifierAddress` | Inner proofs are recursively verified using their `programVk`s; the final PI commits them as `programVks`, checked against council-managed `approvedProgramVks` at finalization. The aggregation guest's own `programVk` is the second public input of the final proof, checked against the same set (§2.6, §5). |
| **rollup-proof granularity** | n/a (no rollup proof existed; compression was a separate proof per blob)                                                | Configurable: one rollup proof can cover `K ≥ 1` mixed chunks (analogous to today's M-block conflation inside an l2-execution proof). `K = 1` is the simplest case; `K > 1` amortizes recursion overhead |
| **Guest Program VK registry** | n/a | One on-chain allowlist of `bytes32` guest program VKs (distinct from verifier contract addresses), for the inner guests and the aggregation guest. The finalization batch declares the VKs; L1 checks membership, commits the inner VK list in its public input hash and passes the aggregation VK to the verifier (§5.3). |
| **Finalization event** | `DataFinalizedV3(startBlockNumber, endBlockNumber, shnarf, parentStateRootHash, finalStateRootHash)` | `DataFinalizedV4(startBlockNumber, endBlockNumber, dataRollingHash, finalSharedBlobCarryOverTailBytes, parentBlockHash, finalBlockHash)` — single event for all paths; carries the end stream position (§3.1) for log-only recovery; `parentBlockHash` is `EMPTY_HASH` on the first post-upgrade finalization (migration marker) — see §5.4 |
| **L1 block hash storage** | n/a | `mapping(uint256 blockNumber => bytes32 blockHash) public blockHashes` — populated at initialization with the genesis block hash and updated on every finalization; drives the migration path selection (§5.4) |

**Guest identifiers.** V1 requests select a guest with the ELF-derived `guestProgramId` and request-only `provingSystem` string. Responses and nested recursive proofs carry the proving-system-specific `programVk`. The final PI and L1 approval use program VKs (§2.6): a guest proven by more than one proving system has one VK per system, and each must be approved.
