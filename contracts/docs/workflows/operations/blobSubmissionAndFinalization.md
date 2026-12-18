# Blob Submission & Finalization

This document outlines the core data-availability and finalization flows involved in LinethRollup's lifecycle under the blob-spanning `dataRollingHash` model (`CONTRACT_VERSION()` returns `"9.0"`; see [lineth-rollup.md](../../deployment/l1/lineth-rollup.md) for the `reinitializeLineaRollupV10` cutover reinitializer, which moves live proxies from ABI `"8.0"` to `"9.0"`; the `10` is the OpenZeppelin initializer version).

---

## Data Submission

This flow is used by the **Data Submission Operator** to submit DA chunks (EIP-4844 blobs or calldata) to the LinethRollup system. Unlike the legacy shnarf model, a chunk carries no L2 block hash or conflation boundary — it is pure DA, folded into a running `dataRollingHash` accumulator. A single logical stream can span any number of submissions, and a single finalization can start or end part-way through a shared blob chunk (see `parentDataTailTakeBytes`/`finalDataTailDiscardBytes` below), hence "blob-spanning".

### Steps — EIP-4844 blobs

1. **Data Submission Operator** calls `submitBlobs(bytes32 parentDataRollingHash, bytes32 storedDataRollingHash)` on the `LinethRollup` contract via a blob-carrying transaction (1 to N blobs, N = network maximum).
2. For each blob index `i` carried by the transaction:
   - The contract reads `blobhash(i)` as the chunk hash (reverts with `BlobSubmissionDataIsMissing` if `blobhash(0)` is zero).
   - Folds `dataRollingHash = keccak256(dataRollingHash || blobhash(i))`, starting from `parentDataRollingHash`.
3. The final folded value must equal `storedDataRollingHash` (`DataRollingHashMismatch` otherwise) and is anchored.
4. `parentDataRollingHash` must already be anchored (`ParentDataRollingHashNotAnchored` otherwise); `storedDataRollingHash` must not already be anchored (`DataRollingHashAlreadyAnchored` otherwise).
5. `DataSubmittedV4(parentDataRollingHash, dataRollingHash)` is emitted.

### Steps — calldata

Calldata DA (`CalldataOnlyDaRollup`, Validium, test harnesses) uses `submitDataAsCalldata(bytes compressedData, bytes32 parentDataRollingHash, bytes32 storedDataRollingHash)`. The chunk hash is `keccak256(compressedData)`, folded once with the same `dataRollingHash = keccak256(parentDataRollingHash || chunkHash)` accumulator and the same anchoring rules as above.

**Note:** L1 no longer runs the EIP-4844 point-evaluation precompile for DA acceptance; blob DA still requires a real blob-carrying transaction so `blobhash(i)` is non-zero.

**Note:** only the final `dataRollingHash` of each submission is anchored on-chain (`_dataRollingHashExists`); intermediate per-chunk folds within a multi-blob submission are not separately persisted. The first valid parent is anchored explicitly — `EMPTY_HASH` at initialization on fresh networks, or the legacy finalized shnarf migrated by `reinitializeLineaRollupV10` on in-place upgrades (see below). A finalization can therefore only end in the last blob of a submission transaction.

---

## Finalization Submission

This flow finalizes 1 or more DA submissions by verifying correct L2 execution proven via zero-knowledge proofs, and advances the live DA stream position.

### Steps

1. **Finalization Submission Operator** calls `finalizeBlocks(bytes aggregatedProof, bytes32 verifierHash, FinalizationDataV5 finalizationData)`.
2. `LinethRollup` contract:
   - Validates guest-program `programKeys` against the on-chain allowlist.
   - Validates the messaging rolling hash feedback loop (L1 → L2 → L1) preventing manipulation or censorship, and that no forced transaction due within the finalized range is missing. Only the message number and the forced transaction number are supplied: the contract looks up the L1 rolling hash (`rollingHashes[l1RollingHashMessageNumber]`) and the forced transaction rolling hashes (`forcedTransactionRollingHashes[n]`) itself. Message number `0` is the no-transition marker and skips the lookup (zero hash); forced transaction number `0` is not a marker and simply reads its never-written entry (zero hash). A non-zero message number without a stored rolling hash reverts with `MissingRollingHashForMessageNumber`; a non-zero final forced transaction number without one reverts with `MissingRollingHashForForcedTransactionNumber`.
   - Authenticates the previous state: the caller supplies only `lastFinalizedTimestamp`, `lastFinalizedL1RollingHashMessageNumber` and `lastFinalizedForcedTransactionNumber`. They are compared with the three stored variables `currentFinalizedTimestamp`, `currentFinalizedL1RollingHashMessageNumber` and `currentFinalizedForcedTransactionNumber` (`FinalizationStateIncorrect(timestamp, messageNumber, forcedTransactionNumber)`, carrying the supplied values, otherwise). **Temporary migration branch:** the three variables share one storage slot, the one that held the legacy state hash. If that slot's upper 64 bits are non-zero it still holds the legacy 5-field keccak (see below), so the check instead rebuilds the legacy hash from the supplied values and the rolling hashes in storage and compares it with the raw slot; this keeps the first finalization after the upgrade free of downtime. The upper-bits test is what stops fragments of a legacy hash, read through the three getters, from being accepted as a state. This branch is throwaway code and will be removed once every network has finalized once on this version. Storing the finalized state also zeroes the slot's upper 64 bits (held by a private throwaway variable), so the first finalization after the upgrade ends the legacy branch for good.
   - Monotonicity: a non-zero `l1RollingHashMessageNumber` must not be lower than `lastFinalizedL1RollingHashMessageNumber` (`L1RollingHashMessageNumberDecreasing` otherwise), and `finalForcedTransactionNumber` must not be lower than `lastFinalizedForcedTransactionNumber` (`ForcedTransactionNumberDecreasing` otherwise). Equal is allowed in both cases. The guest program enforces the same; the on-chain checks are an explicit safeguard for finalization paths that do not rely on a zk proof.
   - Execution-rooting continuity:
     - If `blockHashes[lastFinalized]` is empty → **one-time migration path**: requires `parentBlockHash == EMPTY_HASH` (no parent block hash exists yet to soft-check against).
     - Else → **block-hash path**: requires the caller-declared `parentBlockHash` to match the on-chain `blockHashes[lastFinalized]`. All rounds after migration rely on the block hash.
   - Requires `finalBlockHash != EMPTY_HASH`.
   - DA continuity: requires `parentDataRollingHash == currentDataRollingHash` and `parentDataTailTakeBytes == currentDataTailBytes`, checked as a pair because the same `dataRollingHash` can recur at different tail counts (`DataRollingHashNotContinuous` / `ParentDataTailTakeBytesNotContinuous` otherwise).
   - Tail bounds: requires `parentDataTailTakeBytes` and `finalDataTailDiscardBytes` to be `<= MAX_DATA_TAIL_BYTES` (130046, a blob's usable payload length minus one; `DataTailBytesOutOfRange` otherwise). Calldata submissions always use `0`.
   - Same-chunk progression: if `parentDataRollingHash == endDataRollingHash` (no new chunk), requires `parentDataTailTakeBytes > finalDataTailDiscardBytes` (`InvalidDataTailProgression` otherwise).
   - DA anchoring: requires `endDataRollingHash` to have been anchored by a prior submission (`FinalDataRollingHashNotAnchored` otherwise).
   - Stores **Merkle roots** of L2 → L1 messages for proof-based claiming, and emits events for L2 blocks containing `MessageSent` events.
3. Computes the first **public input** as a single `keccak256(...) % MODULO_R` over one contiguous, assembly-packed memory region (in order): `parentBlockHash`, `finalBlockHash`, `finalTimestamp`, `endBlockNumber`, `l1RollingHash` (looked up), `l1RollingHashMessageNumber`, `lastFinalizedForcedTransactionRollingHash` (looked up), `finalForcedTransactionRollingHash` (looked up), `lastFinalizedForcedTransactionNumber`, `finalForcedTransactionNumber`, `l2MerkleTreesDepth`, `parentDataRollingHash`, `endDataRollingHash`, `parentDataTailTakeBytes`, `finalDataTailDiscardBytes`, then the hashed dynamic arrays: `keccak256(l2MerkleRoots)`, the verifier chain configuration, `keccak256(filteredAddresses)`, `keccak256(programKeys)`, `keccak256(l2MessagingBlocksOffsets)` (20 words). The previous L1 → L2 messaging values (`lastFinalizedL1RollingHash` and its message number) are not part of the public input; the previous forced transaction number and rolling hash are.
   - Defaults signal no transition: if `l1RollingHashMessageNumber` is `0` (no lookup, rolling hash `0x00..00`), the guest program(s) infer the L1 rolling hash state is unchanged. The defaults are used as-is in the public input only; the stored finalized state and `FinalizedStateUpdated` keep `lastFinalizedL1RollingHashMessageNumber` (so the event always matches stored state). Forced transaction values are always the actual values and are stored as passed in.
4. Calls the Plonk-based **Verifier** registered under `verifierHash` to validate the provided zk-proof against two public inputs: that hash, and `aggregationProgramKey % MODULO_R`. The `aggregationProgramKey` must be in the program key allowlist.
5. Upon success, updates finalized state:
   - Anchors `blockHashes[endBlockNumber] = finalBlockHash`.
   - Updates `currentL2BlockNumber`, `currentDataRollingHash`, `currentDataTailBytes` (= `finalDataTailDiscardBytes`), and the three `currentFinalized*` variables.
   - The finalized state is no longer a hash: it is three consecutive `uint64` public variables, auto-packed into one slot (`currentFinalizedTimestamp` bits 0-63, `currentFinalizedL1RollingHashMessageNumber` bits 64-127, `currentFinalizedForcedTransactionNumber` bits 128-191; top 64 bits zero). The rolling hashes are not stored in it. Until the first finalization after an in-place upgrade the slot still holds the legacy `keccak256(abi.encode(messageNumber, messageRollingHash, forcedTransactionNumber, forcedTransactionRollingHash, timestamp))`, so the three getters return meaningless fragments of it and must not be used as state.
   - Emits `FinalizedStateUpdated` and `DataFinalizedV4`.

**Liveness recovery:** `setLivenessRecoveryOperator(uint64 lastFinalizedTimestamp, uint64 lastFinalizedL1RollingHashMessageNumber, uint64 lastFinalizedForcedTransactionNumber)` authenticates the supplied state exactly like finalization (same `_validateLastFinalizedState`, including the temporary legacy-hash branch).

**Note:** the one-time legacy-shnarf migration is not part of finalization: `reinitializeLineaRollupV10` sets `currentDataRollingHash` to the still-live legacy finalized shnarf, anchors it, wipes the deprecated shnarf slot and emits `LegacyShnarfMigrated`, so the first post-upgrade submission and finalization chain directly from it.

**Note:** the public-input byte layout above (a flat, assembly-packed `keccak256` over the fields in the order listed, with the legacy shnarf pair replaced by `parentBlockHash`/`finalBlockHash`, the DA stream-position fields appended just before the hashed dynamic arrays, and the hashed `l2MessagingBlocksOffsets` appended last) differs from the layout used prior to blob spanning. Any change to this layout must be mirrored bit-for-bit by the off-chain prover/circuit before deployment.

---

### Verifier Contract

The verifier contract is an advanced zero-knowledge proof verifier specifically tailored for the PLONK protocol on Ethereum mainnet. It verifies zk-SNARK proofs generated using [gnark](https://github.com/Consensys/gnark), ensuring that a given proof corresponds to a valid computation without revealing inputs. The contract is written almost entirely in inline Yul assembly for gas efficiency and precision, and it uses elliptic curve operations, pairings, and the Fiat-Shamir heuristic to validate a serialized proof against public inputs. This is critical infrastructure for trustless, privacy-preserving applications such as rollups, where it ensures the integrity of off-chain computations before accepting their results on-chain.

---

<img src="../diagrams/blobSubmissionAndFinalization.png">
