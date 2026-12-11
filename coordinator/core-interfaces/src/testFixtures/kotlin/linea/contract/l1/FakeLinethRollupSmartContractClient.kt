package linea.contract.l1

import linea.domain.BlobRecord
import linea.domain.BlockParameter
import linea.domain.gas.GasPriceCaps
import linea.kotlin.encodeHex
import tech.pegasys.teku.infrastructure.async.SafeFuture
import java.util.concurrent.CopyOnWriteArrayList
import kotlin.random.Random

/**
 * [LinethRollupSmartContractClient] for V9 blob submission, whose reads come from [readOnlyClient].
 * [submitBlobsV9] records each call and, unless it is only an eth_call, stores the transaction's last data rolling hash
 * in [readOnlyClient] and increments the nonce, as the contract does. Other writes are not supported.
 */
class FakeLinethRollupSmartContractClient(
  readOnlyClient: FakeLinethRollupSmartContractClientReadOnly = FakeLinethRollupSmartContractClientReadOnly(),
) : FakeLineaSmartContractClient(readOnlyClient), LinethRollupSmartContractClient {
  data class SubmitBlobsV9Call(
    val blobData: BlobsSubmissionV9,
    val gasPriceCaps: GasPriceCaps?,
    val nonce: ULong,
    val onlyEthCall: Boolean,
  )

  val submitBlobsV9Calls: MutableList<SubmitBlobsV9Call> = CopyOnWriteArrayList()

  /** Blobs submissions sent as transactions, in order. */
  val submittedBlobs: List<BlobsSubmissionV9>
    get() = submitBlobsV9Calls.filterNot { it.onlyEthCall }.map { it.blobData }

  /** Blobs submissions sent as eth_calls only, in order. */
  val ethCalledBlobs: List<BlobsSubmissionV9>
    get() = submitBlobsV9Calls.filter { it.onlyEthCall }.map { it.blobData }

  override fun getVersion(blockParameter: BlockParameter): SafeFuture<LinethRollupContractVersion> =
    readOnlyClient.getVersion(blockParameter)

  @Synchronized
  override fun submitBlobsV9(
    blobData: BlobsSubmissionV9,
    gasPriceCaps: GasPriceCaps?,
    preflightWithEthCall: Boolean,
    onlyEthCall: Boolean,
  ): SafeFuture<String> {
    submitBlobsV9Calls += SubmitBlobsV9Call(blobData, gasPriceCaps, currentNonce(), onlyEthCall)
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

  override fun finalizeBlocksV9(
    data: FinalizationDataV5,
    gasPriceCaps: GasPriceCaps?,
    preflightWithEthCall: Boolean,
  ): SafeFuture<String> = SafeFuture.failedFuture(UnsupportedOperationException("finalizeBlocksV9 is not supported"))
}
