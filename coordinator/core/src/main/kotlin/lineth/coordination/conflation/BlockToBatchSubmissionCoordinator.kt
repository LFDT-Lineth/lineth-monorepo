package lineth.coordination.conflation

import com.github.michaelbull.result.Err
import com.github.michaelbull.result.Ok
import io.vertx.core.Vertx
import linea.clients.GetTracesCountersResponse
import linea.clients.TracesCountersClientV2
import linea.clients.TracesServiceErrorType
import linea.domain.Block
import linea.domain.BlockCounters
import linea.error.ErrorResponse
import linea.kotlin.encodeHex
import lineth.conflation.ConflationService
import lineth.coordination.blockcreation.BlockCreated
import lineth.coordination.blockcreation.BlockCreationListener
import lineth.encoding.BlockEncoder
import net.consensys.linea.async.toSafeFutureNonNull
import net.consensys.linea.traces.TracesCounters
import org.apache.logging.log4j.LogManager
import org.apache.logging.log4j.Logger
import tech.pegasys.teku.infrastructure.async.SafeFuture
import java.util.concurrent.Callable
import kotlin.time.Instant

/**
 * @param untracedBlocks blocks the tracer does not trace, e.g. from the RISC-V cutover: the conflation only needs the
 *   cutover block to seal its last batch at the hard fork, so they get empty traces counters instead of a request the
 *   tracer cannot answer.
 */
class BlockToBatchSubmissionCoordinator(
  private val conflationService: ConflationService,
  private val tracesCountersClient: TracesCountersClientV2,
  private val vertx: Vertx,
  private val encoder: BlockEncoder,
  private val untracedBlocks: UntracedBlocks? = null,
  private val log: Logger = LogManager.getLogger(BlockToBatchSubmissionCoordinator::class.java),
) : BlockCreationListener {
  /** Blocks with a timestamp at or after [fromTimestampInclusive] get [emptyTracesCounters] without a request. */
  data class UntracedBlocks(
    val fromTimestampInclusive: Instant,
    val emptyTracesCounters: TracesCounters,
  )

  private fun getTracesCounters(block: Block): SafeFuture<TracesCounters> {
    if (untracedBlocks != null && block.timestamp >= untracedBlocks.fromTimestampInclusive.epochSeconds.toULong()) {
      log.info(
        "block={} timestamp={} is not traced (from {}): using empty traces counters",
        block.number,
        Instant.fromEpochSeconds(block.timestamp.toLong()),
        untracedBlocks.fromTimestampInclusive,
      )
      return SafeFuture.completedFuture(untracedBlocks.emptyTracesCounters)
    }
    return tracesCountersClient
      .getTracesCounters(block.number)
      .thenCompose { result ->
        when (result) {
          is Err<ErrorResponse<TracesServiceErrorType>> -> {
            SafeFuture.failedFuture(result.error.asException("Traces api error: "))
          }

          is Ok<GetTracesCountersResponse> -> {
            SafeFuture.completedFuture(result.value.tracesCounters)
          }
        }
      }
  }

  override fun acceptBlock(blockEvent: BlockCreated): SafeFuture<Unit> {
    log.debug("accepting new block={}", blockEvent.block.number)
    encodeBlock(blockEvent.block)
      .thenCombine(getTracesCounters(blockEvent.block)) { blockRLPEncoded, traces ->
        conflationService.newBlock(
          blockEvent.block,
          BlockCounters(
            blockNumber = blockEvent.block.number,
            blockTimestamp = Instant.fromEpochSeconds(blockEvent.block.timestamp.toLong()),
            tracesCounters = traces,
            blockRLPEncoded = blockRLPEncoded,
            numOfTransactions = blockEvent.block.transactions.size.toUInt(),
            gasUsed = blockEvent.block.gasUsed,
            coinbase = blockEvent.block.miner.encodeHex(),
          ),
        )
      }.whenException { th ->
        log.error(
          "Failed to conflate block={} errorMessage={}",
          blockEvent.block.number,
          th.message,
          th,
        )
      }

    // This is to parallelize `getTracesCounters` requests which would otherwise be sent sequentially
    return SafeFuture.completedFuture(Unit)
  }

  private fun encodeBlock(block: Block): SafeFuture<ByteArray> {
    return vertx.executeBlocking(
      Callable {
        encoder.encode(block)
      },
    )
      .toSafeFutureNonNull()
  }
}
