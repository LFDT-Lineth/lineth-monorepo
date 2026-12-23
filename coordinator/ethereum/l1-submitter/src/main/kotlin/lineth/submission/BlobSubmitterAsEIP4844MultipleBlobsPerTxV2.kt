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
 *
 * Like `chunkBlobs` in V1, it holds back a trailing transaction with fewer than [targetBlobsPerTransaction] blobs that
 * does not end an aggregation, so a later tick can fill it with the blobs that follow.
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
    return transactionsToSubmit(blobs)
      .fold(SafeFuture.completedFuture(emptyList())) { chainOfFutures, txBlobs ->
        chainOfFutures
          .thenCompose { listOfTxHashes ->
            submitBlobsInSingleTx(txBlobs, isEthCall = false)
              .thenApply { txHash -> listOfTxHashes + txHash }
          }
      }
  }

  override fun submitBlobCall(blobs: List<BlobToSubmit>): SafeFuture<*> {
    val firstTxBlobs = transactionsToSubmit(blobs).firstOrNull()
      ?: return SafeFuture.completedFuture(null)
    return submitBlobsInSingleTx(firstTxBlobs, isEthCall = true)
  }

  /**
   * Groups [blobs] into transactions, leaving out the last one when it has fewer than [targetBlobsPerTransaction]
   * blobs and does not end an aggregation. Such a transaction only arises when the blobs to submit on a tick are capped
   * partway through an aggregation; its blobs are submitted on a later tick, packed with the blobs after them.
   *
   * This cannot stall submission: the blobs per tick are at least [targetBlobsPerTransaction], so the first transaction
   * is either full or ends an aggregation, and is never left out.
   */
  private fun transactionsToSubmit(blobs: List<BlobToSubmit>): List<List<BlobToSubmit>> {
    val transactions = groupIntoTransactions(blobs, targetBlobsPerTransaction.toInt())
    val lastTxBlobs = transactions.lastOrNull() ?: return transactions
    return if (lastTxBlobs.size < targetBlobsPerTransaction.toInt() && !lastTxBlobs.last().endsAggregation) {
      log.debug(
        "holding back underfilled transaction until a later tick: rollups={} blobs={} targetBlobsPerTransaction={}",
        rollupsIntervalString(lastTxBlobs),
        lastTxBlobs.size,
        targetBlobsPerTransaction,
      )
      transactions.dropLast(1)
    } else {
      transactions
    }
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

    return contract.submitBlobsRiscv(blobData, gasPriceCaps, preflightWithEthCall = false, onlyEthCall = isEthCall)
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
