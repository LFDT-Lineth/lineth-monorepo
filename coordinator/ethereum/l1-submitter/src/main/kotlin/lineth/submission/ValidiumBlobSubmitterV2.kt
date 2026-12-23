package lineth.submission

import linea.contract.l1.LinethValidiumSmartContractClient
import linea.domain.BlobSubmittedEvent
import lineth.gaspricing.GasPriceCapProviderV2
import org.apache.logging.log4j.LogManager
import org.apache.logging.log4j.Logger
import tech.pegasys.teku.infrastructure.async.SafeFuture
import java.util.function.Consumer
import kotlin.time.Clock

/**
 * Accepts the data rolling hash range of the blobs on L1, without the blobs themselves. With no blobs per transaction
 * limit, it sends one transaction per aggregation (and one for the remaining blobs): a transaction must end at an
 * aggregation's last blob, whose data rolling hash must be stored for the aggregation to finalize.
 */
class ValidiumBlobSubmitterV2(
  private val contract: LinethValidiumSmartContractClient,
  private val gasPriceCapProvider: GasPriceCapProviderV2?,
  private val blobSubmittedEventConsumer: Consumer<BlobSubmittedEvent> = Consumer<BlobSubmittedEvent> { },
  private val clock: Clock = Clock.System,
) : BlobSubmitterV2 {
  private val log: Logger = LogManager.getLogger(this::class.java)

  override fun submitBlobs(blobs: List<BlobToSubmit>): SafeFuture<List<String>> {
    return groupIntoTransactions(blobs, Int.MAX_VALUE)
      .fold(SafeFuture.completedFuture(emptyList())) { chainOfFutures, txBlobs ->
        chainOfFutures
          .thenCompose { listOfTxHashes ->
            submitInSingleTx(txBlobs, isEthCall = false)
              .thenApply { txHash -> listOfTxHashes + txHash }
          }
      }
  }

  override fun submitBlobCall(blobs: List<BlobToSubmit>): SafeFuture<*> {
    val firstTxBlobs = groupIntoTransactions(blobs, Int.MAX_VALUE).firstOrNull()
      ?: return SafeFuture.completedFuture(null)
    return submitInSingleTx(firstTxBlobs, isEthCall = true)
  }

  private fun submitInSingleTx(txBlobs: List<BlobToSubmit>, isEthCall: Boolean): SafeFuture<String> {
    val startBlockTimestamp = txBlobs.first().startBlockTimestamp
    return (
      if (isEthCall) {
        gasPriceCapProvider?.getGasPriceCapsWithCoefficient(startBlockTimestamp)
      } else {
        gasPriceCapProvider?.getGasPriceCaps(startBlockTimestamp)
      } ?: SafeFuture.completedFuture(null)
      )
      .thenCompose { gasPriceCaps ->
        val nonce = contract.currentNonce()
        val rollupsInterval = rollupsIntervalString(txBlobs)
        log.debug(
          "{}submitting data rolling hashes: rollups={} blobs={} nonce={} gasPriceCaps={}",
          if (isEthCall) "eth_call " else "",
          rollupsInterval,
          txBlobs.size,
          nonce,
          gasPriceCaps,
        )
        contract.acceptDataRollingHash(
          txBlobs.first().blobData.parentDataRollingHash,
          txBlobs.last().blobData.dataRollingHash,
          gasPriceCaps,
          isEthCall = isEthCall,
        )
          .whenException { th ->
            logSubmissionError(log, rollupsInterval, th, isEthCall = isEthCall)
          }
          .thenPeek { transactionHash ->
            log.info(
              "{}: rollups={} blobs={} transactionHash={} nonce={} gasPriceCaps={}",
              if (isEthCall) "eth_call data rolling hashes submission passed" else "data rolling hashes submitted",
              rollupsInterval,
              txBlobs.size,
              transactionHash,
              nonce,
              gasPriceCaps,
            )
            if (!isEthCall) {
              emitBlobSubmittedEvent(txBlobs, blobSubmittedEventConsumer, clock.now())
            }
          }
      }
  }
}
