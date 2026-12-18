# Rollup

> LinethRollup contracts, data submission, and ZK finalization — the full L1 settlement pipeline.

## Overview

Lineth operates as a zk-rollup where L2 state transitions are posted to and verified on Ethereum L1. The pipeline has three phases:

1. **Submission** — Compressed L2 block data posted to L1 via EIP-4844 blobs or calldata.
2. **Shnarf chaining** — Each submission extends a rolling commitment (`shnarf`) linking all prior submissions.
3. **Finalization** — An aggregated ZK proof verifies state transitions on-chain, updating the finalized state.

ABI string: `CONTRACT_VERSION()` returns `"9.0"`. Continuity is anchored on `blockHashes[blockNumber]` (with a one-way migration from legacy `stateRootHashes` on upgraded proxies).

Two contract variants exist:

- **LinethRollup** — Full rollup with EIP-4844 blob DA. Inherits L1 messaging, yield management, and liveness recovery.
- **Validium** — Calldata-only shnarf submission. Lighter footprint, weaker DA guarantees.

Both share `LinethRollupBase` for finalization logic, verifier management, and shnarf computation.

## Components

| Component | Path | Role |
|-----------|------|------|
| LinethRollup | `contracts/src/rollup/LinethRollup.sol` | Main L1 rollup contract |
| LinethRollupBase | `contracts/src/rollup/LinethRollupBase.sol` | Shared finalization, verifier, shnarf logic |
| Validium | `contracts/src/rollup/Validium.sol` | Calldata-only DA variant |
| LivenessRecovery | `contracts/src/rollup/LivenessRecovery.sol` | Emergency operator recovery after 6-month inactivity |
| Eip4844BlobAcceptor | `contracts/src/rollup/dataAvailability/Eip4844BlobAcceptor.sol` | EIP-4844 blob submission (final block hashes per blob) |
| CalldataBlobAcceptor | `contracts/src/rollup/dataAvailability/CalldataBlobAcceptor.sol` | Calldata compressed-data submission |
| ShnarfDataAcceptor | `contracts/src/rollup/dataAvailability/ShnarfDataAcceptor.sol` | Validium shnarf submission |
| PlonkVerifierForDataAggregation | `contracts/src/verifiers/PlonkVerifierForDataAggregation.sol` | Aggregation proof verification |
| BlobSubmissionCoordinator | `coordinator/ethereum/blob-submitter/` | Periodic blob submission to L1 |
| AggregationFinalizationCoordinator | `coordinator/ethereum/blob-submitter/` | Schedules finalization after aggregation proof |
| Blob Compressor | `jvm-libs/linea/blob-compressor/` | Go native library for block compression |
| Shnarf Calculator | `jvm-libs/linea/blob-shnarf-calculator/` | Go native library for shnarf computation (coordinator still on the pre-9.0 formula until stack cutover) |

## Inheritance

```
LinethRollup
  ├── LinethRollupBase
  │     ├── PauseManager, RateLimiter, PermissionsManager
  │     └── L1MessageService
  ├── LinethRollupYieldExtension
  ├── LivenessRecovery
  ├── Eip4844BlobAcceptor
  └── ClaimMessageV1

Validium
  ├── LinethRollupBase
  ├── LocalShnarfProvider
  └── ShnarfDataAcceptor
```

## Key State and Roles

| Variable | Type | Description |
|----------|------|-------------|
| `blockHashes` | `mapping(uint256 => bytes32)` | Authoritative L2 block hash per finalized block number |
| `stateRootHashes` | `mapping(uint256 => bytes32)` | **DEPRECATED** in favor of `blockHashes`. No longer written; holds state roots only for blocks finalized before the block-hash anchoring upgrade. Consumers must migrate to `blockHashes` |
| `currentFinalizedShnarf` | `bytes32` | Latest finalized shnarf hash |
| `currentFinalizedTimestamp` / `currentFinalizedL1RollingHashMessageNumber` / `currentFinalizedForcedTransactionNumber` | `uint64` x3 | Three consecutive public variables auto-packed into one slot (bits 0-63 / 64-127 / 128-191), the slot that formerly held the `currentFinalizedState` hash; rolling hashes are not stored. Getters are meaningless until the first finalization after an in-place upgrade (the slot still holds the legacy hash) |
| `verifierKeys` | `mapping(bytes32 => bool)` | Allowed guest-program verifier keys |
| `livenessRecoveryOperator` | `address` | Emergency recovery operator address |

| Role | Purpose |
|------|---------|
| `OPERATOR_ROLE` | Submit blobs, finalize blocks |
| `VERIFIER_SETTER_ROLE` / `VERIFIER_UNSETTER_ROLE` | Manage verifier contract addresses |
| `SET_VERIFIER_KEY_ROLE` / `UNSET_VERIFIER_KEY_ROLE` | Manage guest-program verifier keys |
| `DEFAULT_ADMIN_ROLE` | Grant/revoke roles |

---

## Data Submission

The coordinator compresses batches of L2 blocks into blobs and submits them to LinethRollup on L1. On-chain blob acceptance no longer verifies KZG commitments via the point-evaluation precompile; operators supply the final L2 block hash per blob and the expected shnarf chain.

### Submission Flow

```mermaid
sequenceDiagram
    participant Coord as Coordinator
    participant Comp as BlobCompressor
    participant L1 as LinethRollup (L1)

    Coord->>Comp: Compress batches into blob
    Comp-->>Coord: compressedData (≤127KB)
    Coord->>L1: submitBlobs(blobFinalBlockHashes[], parentShnarf, finalBlobShnarf)
    L1->>L1: Chain 3-field shnarf per blobhash(i)
    L1->>L1: Store shnarf, emit DataSubmittedV4
```

### Contract Interface

```solidity
function submitBlobs(
    bytes32[] calldata _blobFinalBlockHashes,
    bytes32 _parentShnarf,
    bytes32 _finalBlobShnarf
) external;

function submitDataAsCalldata(
    CompressedCalldataSubmissionV2 calldata _submission,
    bytes32 _parentShnarf,
    bytes32 _expectedShnarf
) external;

struct CompressedCalldataSubmissionV2 {
    bytes32 blockHash;
    bytes compressedData;
}
```

For EIP-4844 submissions, `dataHash` in the shnarf formula is `blobhash(i)`. For calldata, it is `keccak256(compressedData)`.

### Shnarf Computation

The shnarf is a rolling commitment linking consecutive submissions:

```
shnarf = keccak256(parentShnarf, finalBlockHash, dataHash)
```

Genesis shnarf at init: `keccak256(EMPTY, initialBlockHash, EMPTY)`.

Legacy 5-field `_computeShnarf(parent, snarkHash, finalStateRootHash, evalPoint, evalClaim)` remains as an unused-by-finalization overload for transition helpers only.

### Blob Structure

Blobs pack arbitrary data into BLS12-381 scalar field elements (254 usable bits per 32-byte chunk):

```
Header:
  version      uint16   // currently 0xffff
  dictChecksum [32]byte
  nbBatches    uint16
  batchNbBytes []uint24 // per-batch size

Payload:
  compress header (version uint16, bypassed uint8)
  RLP-encoded blocks (boundary from header)
```

Padding uses `0xFF000000...` to fill to exactly 127 KB (130,047 bytes usable).

### Coordinator Blob Grouping

`BlobsGrouperForSubmission` chunks blobs into groups of up to 6 for multi-blob transactions. `L1ShnarfBasedAlreadySubmittedBlobsFilter` skips blobs already on-chain. `ContractUpgradeSubmissionLatchFilter` blocks submission during contract upgrades.

---

## Finalization

Finalization posts an aggregated ZK proof to LinethRollup, proving that a range of L2 blocks were executed correctly.

### Finalization Flow

```mermaid
sequenceDiagram
    participant Prover
    participant Coord as Coordinator
    participant L1 as LinethRollup (L1)
    participant Verifier as PlonkVerifier

    Prover-->>Coord: Aggregation proof response (file system)
    Coord->>L1: finalizeBlocks(aggregatedProof, verifierHash, finalizationData)
    L1->>L1: Validate verifierKeys allowlist
    alt blockHashes parent empty
        L1->>L1: Migration path via stateRootHashes
    else blockhash path
        L1->>L1: Soft parentBlockHash continuity check
    end
    L1->>L1: Look up L1 rolling hash by message number (L1→L2 message integrity)
    L1->>L1: Authenticate previous finalized state (compare with the three stored variables, temporary legacy-hash branch)
    L1->>L1: Anchor L2→L1 Merkle roots
    L1->>Verifier: _verifyProof([publicInput, aggregationProgramKey], proof)
    Verifier-->>L1: proof valid
    L1->>L1: Update blockHashes, currentFinalizedShnarf, currentFinalizedTimestamp/MessageNumber/ForcedTransactionNumber
    L1->>L1: Emit DataFinalizedV4
```

### Contract Interface

```solidity
function finalizeBlocks(
    bytes calldata _aggregatedProof,
    bytes32 _verifierHash,                  // selects verifiers[_verifierHash], set under the verifier's VERIFIER_HASH()
    FinalizationDataV5 calldata _finalizationData
) external whenTypeAndGeneralNotPaused(PauseType.FINALIZATION) onlyRole(OPERATOR_ROLE);

struct FinalizationDataV5 {
    bytes32 parentBlockHash;
    uint256 endBlockNumber;
    uint64 lastFinalizedTimestamp;
    uint64 finalTimestamp;
    uint64 lastFinalizedL1RollingHashMessageNumber;
    uint64 l1RollingHashMessageNumber;      // 0 = no L1 rolling hash transition
    uint256 l2MerkleTreesDepth;
    uint64 lastFinalizedForcedTransactionNumber;
    uint64 finalForcedTransactionNumber;
    bytes32 finalBlockHash;
    bytes32 parentDataRollingHash;
    bytes32 endDataRollingHash;
    uint256 parentDataTailTakeBytes;
    uint256 finalDataTailDiscardBytes;
    bytes32 aggregationProgramKey;          // must be allowed; second public input
    bytes32[] l2MerkleRoots;
    address[] filteredAddresses;
    bytes32[] programKeys;
    bytes l2MessagingBlocksOffsets;
}
```

The L1 rolling hash, the last finalized forced transaction rolling hash and the final forced transaction rolling hash are not supplied: the contract looks them up from `rollingHashes[l1RollingHashMessageNumber]` and `forcedTransactionRollingHashes[n]` (message number `0` marks no transition and skips the lookup; forced transaction number `0` is read like any other and yields the zero hash). Only the previous `timestamp`, message number and forced transaction number are supplied; they are compared with the three stored `currentFinalized*` variables. If the shared slot's upper 64 bits are non-zero it still holds the legacy hash (before the first finalization after an in-place upgrade); then the legacy 5-field keccak, rebuilt from the supplied numbers and the stored rolling hashes, is compared with the raw slot instead. The upper-bits test stops fragments of a legacy hash, read via the getters, from being accepted as a state. This temporary branch is removed once all networks have finalized once on this version.

### Public Input Computation

The verifier receives two `uint256` public inputs from `_computePublicInputs` in `LinethRollupBase`: the finalization hash below, and `aggregationProgramKey mod MODULO_R`, which binds the proof to the aggregation guest that produced it. The finalization hash is (field order abbreviated):

```
keccak256(
    parentBlockHash, finalBlockHash,
    finalTimestamp, endBlockNumber,
    l1RollingHash, l1RollingHashMessageNumber,
    lastFinalizedForcedTransactionRollingHash, finalForcedTransactionRollingHash,
    lastFinalizedForcedTransactionNumber, finalForcedTransactionNumber,
    l2MerkleTreesDepth,
    parentDataRollingHash, endDataRollingHash,
    parentDataTailTakeBytes, finalDataTailDiscardBytes,
    keccak256(l2MerkleRoots),
    verifierChainConfiguration,
    keccak256(filteredAddresses),
    keccak256(programKeys),
    keccak256(l2MessagingBlocksOffsets)
) mod MODULO_R
```

20 words. The previous L1→L2 messaging values (`lastFinalizedL1RollingHash` and its message number) are not part of the public input; the previous forced transaction number and rolling hash are. `l1RollingHash`, `lastFinalizedForcedTransactionRollingHash` and `finalForcedTransactionRollingHash` are the looked-up values.

`MODULO_R` is the BN254 scalar field order. `verifierChainConfiguration` comes from `IPlonkVerifier.getChainConfiguration()`. Guest-program `programKeys` used in the batch and the `aggregationProgramKey` must be present in the on-chain allowlist.

### Rolling Hash Validation

Finalization looks up the L1 rolling hash on L1 by `l1RollingHashMessageNumber` (reverting with `MissingRollingHashForMessageNumber` if none is stored, or `L1RollingHashMessageNumberDecreasing` if the number goes backwards) and binds it into the public input, so the proof only verifies if the value computed on L2 matches. This guarantees no censored or fabricated messages and preserved ordering.

### Proof System

The aggregation proof recursively verifies N execution proofs and M compression proofs:

- **BLS12-377** — Execution and compression proofs
- **BW6** — Intermediate recursion (2-chain with BLS12-377)
- **BN254** — Final proof, verifiable on Ethereum via `ecPairing` precompile

### Errors

| Error | Condition |
|-------|-----------|
| `FinalShnarfNotSubmitted` | Finalization references a shnarf not yet submitted |
| `FinalizationStateIncorrect(timestamp, messageNumber, forcedTransactionNumber)` | Supplied previous state does not match the stored finalized state (or the legacy hash during migration); args are the supplied values |
| `FinalizationInTheFuture` | Final timestamp exceeds current block timestamp |
| `InvalidProof` | Proof verification failed |
| `StartingRootHashDoesNotMatch` | Migration path: parent state root mismatch |
| `StartingBlockHashDoesNotMatch` | Soft continuity: declared `parentBlockHash` mismatch |
| `VerifierKeyNotFound` | Finalization uses a verifier key not in the allowlist |
| `FinalizationBlockHashIsZeroHash` | `finalBlockHash` is zero |

---

## Liveness Recovery

If no finalization occurs for `SIX_MONTHS_IN_SECONDS` (182 days, due to Solidity integer division `365 / 2`), any caller can invoke `setLivenessRecoveryOperator(uint64 timestamp, uint64 messageNumber, uint64 forcedTransactionNumber)` (the last finalized state, authenticated like finalization) to grant `OPERATOR_ROLE` to the pre-configured recovery operator. This prevents permanent lock-up of bridged funds.

## Events

| Event | Description |
|-------|-------------|
| `DataSubmittedV4` | Blob/calldata accepted (`parentShnarf`, indexed `shnarf`, `finalBlockHash`) |
| `DataFinalizedV4` | Blocks finalized (`start`/`end`, indexed `shnarf`, `parentBlockHash`, `finalBlockHash`) |
| `VerifierAddressChangedV2` | Verifier contract set or unset for a verifier hash |
| `VerifierKeysSet` / `VerifierKeysUnset` | Guest-program verifier key allowlist changed |
| `LineaRollupVersionChanged` | ABI string bump recorded on upgrade |

## Test Coverage

| Test File | Runner | Validates |
|-----------|--------|-----------|
| `contracts/test/hardhat/rollup/LinethRollup.ts` | Hardhat | Init, roles, pause, V10 reinit, verifier-key admin |
| `contracts/test/hardhat/rollup/LinethRollup/CalldataSubmission.ts` | Hardhat | V2 calldata submit, `DataSubmittedV4` |
| `contracts/test/hardhat/rollup/LinethRollup/BlobSubmission.ts` | Hardhat | Hash-array blob submit, shnarf continuity errors |
| `contracts/test/hardhat/rollup/LinethRollup/Finalization.ts` | Hardhat | V5 finalization, events, error cases |
| `contracts/test/hardhat/rollup/LinethRollup/FinalizationMigration.ts` | Hardhat | `stateRootHashes` → `blockHashes` migration + soft continuity |
| `contracts/test/hardhat/rollup/Validium.ts` | Hardhat | Validium-specific behavior |
| `contracts/test/hardhat/verifiers/PlonkVerifierForDataAggregation.ts` | Hardhat | Verifier contract correctness |
| `contracts/test/foundry/LinethRollup.t.sol` | Foundry | V2 submit, 3-field shnarf, blockhash finalize |
| `e2e/src/submission-finalization.spec.ts` | Jest | End-to-end submission and finalization (stack still on prior ABI until cutover) |
| `e2e/src/restart.spec.ts` | Jest | Finalization resumes after coordinator restart |

## Related Documentation

- [Architecture: Coordinator](../architecture-description.md#coordinator)
- [Architecture: Blob Compressor](../architecture-description.md#blob-compressor)
- [Architecture: Provers](../architecture-description.md#provers)
- [Tech: Contracts Component](../tech/components/contracts.md) — Contract addresses, directory structure, deployment details
- [Workflow: LinethRollup](../../contracts/docs/workflows/LinethRollup.md)
- [Workflow: Blob Submission and Finalization](../../contracts/docs/workflows/operations/blobSubmissionAndFinalization.md)
- [Deployment: LinethRollup](../../contracts/docs/deployment/l1/lineth-rollup.md)
- [Official docs: Smart Contracts](https://docs.linea.build/protocol/architecture/smart-contracts)
- [Official docs: Transaction Lifecycle](https://docs.linea.build/technology/transaction-lifecycle)
