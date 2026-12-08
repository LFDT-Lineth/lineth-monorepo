package lineth.submission

import linea.contract.l1.BlobsSubmissionV9
import linea.contract.l1.LinethRollupSmartContractClient
import linea.domain.BlobSubmittedEvent
import linea.domain.gas.GasPriceCaps
import linea.kotlin.encodeHex
import lineth.gaspricing.GasPriceCapProviderV2
import org.apache.logging.log4j.LogManager
import org.apache.logging.log4j.Logger
import tech.pegasys.teku.infrastructure.async.SafeFuture
import java.util.function.Consumer
import kotlin.time.Clock

/**
 * Submits blobs in stream order, packing up to [targetBlobsPerTransaction] blobs per transaction, across rollups.
 * A transaction ends at an aggregation's last blob: the contract stores only the data rolling hash of a transaction's
 * last blob, and the aggregation's end data rolling hash must be stored for it to finalize.
 */
class BlobSubmitterAsEIP4844MultipleBlobsPerTxV2(
  private val contract: LinethRollupSmartContractClient,
  private val targetBlobsPerTransaction: UInt,
  private val gasPriceCapProvider: GasPriceCapProviderV2?,
  private val blobSubmittedEventConsumer: Consumer<BlobSubmittedEvent> = Consumer<BlobSubmittedEvent> { },
  private val clock: Clock = Clock.System,
) : BlobSubmitterV2 {
  private val log: Logger = LogManager.getLogger(this::class.java)

  override fun submitBlobs(blobs: List<BlobToSubmit>): SafeFuture<List<String>> {
    return groupIntoTransactions(blobs, targetBlobsPerTransaction.toInt())
      .fold(SafeFuture.completedFuture(emptyList())) { chainOfFutures, txBlobs ->
        chainOfFutures
          .thenCompose { listOfTxHashes ->
            submitBlobsInSingleTx(txBlobs, isEthCall = false)
              .thenApply { txHash -> listOfTxHashes + txHash }
          }
      }
  }

  override fun submitBlobCall(blobs: List<BlobToSubmit>): SafeFuture<*> {
    val firstTxBlobs = groupIntoTransactions(blobs, targetBlobsPerTransaction.toInt()).firstOrNull()
      ?: return SafeFuture.completedFuture(null)
    return submitBlobsInSingleTx(firstTxBlobs, isEthCall = true)
  }

  private fun submitBlobsInSingleTx(txBlobs: List<BlobToSubmit>, isEthCall: Boolean): SafeFuture<String> {
    // the transaction's first blob is from its earliest rollup
    val startBlockTimestamp = txBlobs.first().startBlockTimestamp
    return (
      if (isEthCall) {
        gasPriceCapProvider?.getGasPriceCapsWithCoefficient(startBlockTimestamp)
      } else {
        gasPriceCapProvider?.getGasPriceCaps(startBlockTimestamp)
      } ?: SafeFuture.completedFuture(null)
      )
      .thenCompose { gasPriceCaps -> submitBlobsInSingleTx(txBlobs, gasPriceCaps, isEthCall) }
      .thenPeek {
        if (!isEthCall) {
          emitBlobSubmittedEvent(txBlobs, blobSubmittedEventConsumer, clock.now())
        }
      }
  }

  private fun submitBlobsInSingleTx(
    txBlobs: List<BlobToSubmit>,
    gasPriceCaps: GasPriceCaps?,
    isEthCall: Boolean,
  ): SafeFuture<String> {
    val nonce = contract.currentNonce()
    val rollupsInterval = rollupsIntervalString(txBlobs)
    val parentDataRollingHash = txBlobs.first().blobData.parentDataRollingHash
    val storedDataRollingHash = txBlobs.last().blobData.dataRollingHash
    log.debug(
      "{}submitting blobs: rollups={} blobs={} parentDataRollingHash={} storedDataRollingHash={} nonce={} " +
        "gasPriceCaps={}",
      if (isEthCall) "eth_call " else "",
      rollupsInterval,
      txBlobs.size,
      parentDataRollingHash.encodeHex(),
      storedDataRollingHash.encodeHex(),
      nonce,
      gasPriceCaps,
    )

    val blobData = BlobsSubmissionV9(
      blobs = txBlobs.map { it.blobData.blobBytes },
      parentDataRollingHash = parentDataRollingHash,
      storedDataRollingHash = storedDataRollingHash,
    )

    return contract.submitBlobsV9(blobData, gasPriceCaps, preflightWithEthCall = false, onlyEthCall = isEthCall)
      .whenException { th ->
        logSubmissionError(log, rollupsInterval, th, isEthCall = isEthCall)
      }
      .thenPeek { transactionHash ->
        log.info(
          "{}: rollups={} blobs={} transactionHash={} parentDataRollingHash={} " +
            "storedDataRollingHash={} nonce={} gasPriceCaps={}",
          if (isEthCall) "eth_call blobs submission passed" else "blobs submitted",
          rollupsInterval,
          txBlobs.size,
          transactionHash,
          parentDataRollingHash.encodeHex(),
          storedDataRollingHash.encodeHex(),
          nonce,
          gasPriceCaps,
        )
      }
  }
}
