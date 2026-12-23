package linea.contract.l1

import linea.domain.BlobRecord
import linea.domain.BlockParameter
import linea.domain.gas.GasPriceCaps
import linea.kotlin.encodeHex
import tech.pegasys.teku.infrastructure.async.SafeFuture
import java.util.concurrent.CopyOnWriteArrayList
import kotlin.random.Random

/**
 * [LinethRollupSmartContractClient] for V9 blob submission and finalization, whose reads come from [readOnlyClient].
 * [submitBlobsRiscv] records each call and, unless it is only an eth_call, stores the transaction's last data rolling hash
 * in [readOnlyClient] and increments the nonce, as the contract does.
 *
 * [finalizeBlocksRiscv] fails with a failed future, and records nothing, when `endDataRollingHash` is not on L1, when
 * the end block does not follow the last finalized block, or when `lastFinalizedTimestamp` or
 * `lastFinalizedL1RollingHashMessageNumber` is not the finalized state of [readOnlyClient]. Otherwise it records the
 * call, finalizes the end block in [readOnlyClient], updates its finalized state as the `FinalizedStateUpdated` event
 * does, and increments the nonce.
 *
 * Other writes are not supported.
 */
class FakeLinethRollupSmartContractClient(
  readOnlyClient: FakeLinethRollupSmartContractClientReadOnly = FakeLinethRollupSmartContractClientReadOnly(),
) : FakeLinethSmartContractClient(readOnlyClient), LinethRollupSmartContractClient {
  data class SubmitBlobsRiscvCall(
    val blobData: BlobsSubmissionV9,
    val gasPriceCaps: GasPriceCaps?,
    val nonce: ULong,
    val onlyEthCall: Boolean,
  )

  data class FinalizeBlocksCall(
    val data: FinalizationDataV5,
    val gasPriceCaps: GasPriceCaps?,
    val nonce: ULong,
  )

  val submitBlobsRiscvCalls: MutableList<SubmitBlobsRiscvCall> = CopyOnWriteArrayList()

  /** Finalizations sent as transactions, in order. */
  val finalizeBlocksCalls: MutableList<FinalizeBlocksCall> = CopyOnWriteArrayList()

  /** Blobs submissions sent as transactions, in order. */
  val submittedBlobs: List<BlobsSubmissionV9>
    get() = submitBlobsRiscvCalls.filterNot { it.onlyEthCall }.map { it.blobData }

  /** Blobs submissions sent as eth_calls only, in order. */
  val ethCalledBlobs: List<BlobsSubmissionV9>
    get() = submitBlobsRiscvCalls.filter { it.onlyEthCall }.map { it.blobData }

  override fun getVersion(blockParameter: BlockParameter): SafeFuture<LinethRollupContractVersion> =
    readOnlyClient.getVersion(blockParameter)

  @Synchronized
  override fun submitBlobsRiscv(
    blobData: BlobsSubmissionV9,
    gasPriceCaps: GasPriceCaps?,
    preflightWithEthCall: Boolean,
    onlyEthCall: Boolean,
  ): SafeFuture<String> {
    submitBlobsRiscvCalls += SubmitBlobsRiscvCall(blobData, gasPriceCaps, currentNonce(), onlyEthCall)
    if (!onlyEthCall) {
      readOnlyClient.storeDataRollingHash(blobData.storedDataRollingHash)
      nonce.incrementAndGet()
    }
    return SafeFuture.completedFuture(Random.nextBytes(32).encodeHex())
  }

  override fun submitBlobsEthCall(blobs: List<BlobRecord>, gasPriceCaps: GasPriceCaps?): SafeFuture<String?> =
    SafeFuture.failedFuture(UnsupportedOperationException("submitBlobsEthCall is not supported"))

  override fun submitBlobs(blobs: List<BlobRecord>, gasPriceCaps: GasPriceCaps?): SafeFuture<String> =
    SafeFuture.failedFuture(UnsupportedOperationException("submitBlobs is not supported"))

  @Synchronized
  override fun finalizeBlocksRiscv(
    data: FinalizationDataV5,
    gasPriceCaps: GasPriceCaps?,
    preflightWithEthCall: Boolean,
  ): SafeFuture<String> {
    val finalizedState = readOnlyClient.finalizedStateProvider.l1FinalizedState
    val lastFinalizedBlockNumber = readOnlyClient.finalizedL2BlockNumber().get()
    val rejection = when {
      !readOnlyClient.storedDataRollingHashes.contains(data.endDataRollingHash.encodeHex()) ->
        "endDataRollingHash=${data.endDataRollingHash.encodeHex()} was not submitted"
      data.endBlockNumber <= lastFinalizedBlockNumber ->
        "endBlockNumber=${data.endBlockNumber} must be greater than lastFinalizedBlockNumber=$lastFinalizedBlockNumber"
      data.lastFinalizedTimestamp != finalizedState.blockTimestamp ->
        "lastFinalizedTimestamp=${data.lastFinalizedTimestamp} is not the finalized " +
          "timestamp=${finalizedState.blockTimestamp}"
      data.lastFinalizedL1RollingHashMessageNumber != finalizedState.messageNumber ->
        "lastFinalizedL1RollingHashMessageNumber=${data.lastFinalizedL1RollingHashMessageNumber} is not the " +
          "finalized messageNumber=${finalizedState.messageNumber}"
      else -> null
    }
    if (rejection != null) {
      return SafeFuture.failedFuture(IllegalStateException(rejection))
    }
    finalizeBlocksCalls += FinalizeBlocksCall(data, gasPriceCaps, currentNonce())
    readOnlyClient.setFinalizedBlock(number = data.endBlockNumber, timestamp = data.finalTimestamp)
    readOnlyClient.finalizedStateProvider.l1FinalizedState = LinethFinalizedState(
      blockNumber = data.endBlockNumber,
      blockTimestamp = data.finalTimestamp,
      // as the contract, a zero message number means no L1 to L2 rolling hash transition: the stored one is kept
      messageNumber = if (data.l1RollingHashMessageNumber == 0UL) {
        finalizedState.messageNumber
      } else {
        data.l1RollingHashMessageNumber
      },
      forcedTransactionNumber = data.finalForcedTransactionNumber,
    )
    nonce.incrementAndGet()
    return SafeFuture.completedFuture(Random.nextBytes(32).encodeHex())
  }
}
