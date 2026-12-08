package lineth.coordination.conflation

import com.github.michaelbull.result.Ok
import io.vertx.core.Vertx
import io.vertx.junit5.VertxExtension
import linea.clients.GetTracesCountersResponse
import linea.clients.TracesCountersClientV2
import linea.domain.BlockCounters
import linea.domain.createBlock
import lineth.conflation.AlwaysSafeBlockNumberProvider
import lineth.conflation.ConflationService
import lineth.coordination.blockcreation.BlockCreated
import net.consensys.linea.traces.TracesCountersV5
import net.consensys.linea.traces.TracingModuleV5
import org.apache.logging.log4j.LogManager
import org.apache.logging.log4j.Logger
import org.assertj.core.api.Assertions
import org.awaitility.Awaitility
import org.junit.jupiter.api.Test
import org.junit.jupiter.api.extension.ExtendWith
import org.mockito.Mockito.mock
import org.mockito.kotlin.any
import org.mockito.kotlin.argumentCaptor
import org.mockito.kotlin.eq
import org.mockito.kotlin.never
import org.mockito.kotlin.times
import org.mockito.kotlin.verify
import org.mockito.kotlin.whenever
import tech.pegasys.teku.infrastructure.async.SafeFuture
import kotlin.time.Duration.Companion.seconds
import kotlin.time.Instant
import kotlin.time.toJavaDuration

@ExtendWith(VertxExtension::class)
class BlockToBatchSubmissionCoordinatorTest {
  companion object {
    private val defaultConflationService = ConflationServiceImpl(
      calculator = mock(),
      metricsFacade = mock(),
      safeBlockNumberProvider = AlwaysSafeBlockNumberProvider(),
    )
    private val randomBlock = createBlock(number = 100UL)
    private val baseBlock = BlockCreated(randomBlock)
    private val blockRlpEncoded = ByteArray(0)
    private val tracesCounters = TracesCountersV5.EMPTY_TRACES_COUNT
  }

  private fun createBlockToBatchSubmissionCoordinator(
    vertx: Vertx,
    conflationService: ConflationService = defaultConflationService,
    tracesCountersClient: TracesCountersClientV2 = tracesCountersClientReturning(tracesCounters),
    untracedBlocks: BlockToBatchSubmissionCoordinator.UntracedBlocks? = null,
    log: Logger = LogManager.getLogger(this::class.java),
  ): BlockToBatchSubmissionCoordinator {
    return BlockToBatchSubmissionCoordinator(
      conflationService = conflationService,
      tracesCountersClient = tracesCountersClient,
      vertx = vertx,
      encoder = { blockRlpEncoded },
      untracedBlocks = untracedBlocks,
      log = log,
    )
  }

  private fun tracesCountersClientReturning(counters: TracesCountersV5): TracesCountersClientV2 =
    mock<TracesCountersClientV2>().also {
      whenever(it.getTracesCounters(any()))
        .thenReturn(SafeFuture.completedFuture(Ok(GetTracesCountersResponse(counters, ""))))
    }

  private fun conflatedCounters(
    vertx: Vertx,
    block: linea.domain.Block,
    tracesCountersClient: TracesCountersClientV2,
    untracedBlocks: BlockToBatchSubmissionCoordinator.UntracedBlocks,
  ): BlockCounters {
    val conflationService: ConflationService = mock()
    createBlockToBatchSubmissionCoordinator(
      vertx = vertx,
      conflationService = conflationService,
      tracesCountersClient = tracesCountersClient,
      untracedBlocks = untracedBlocks,
    ).acceptBlock(BlockCreated(block))
    val captor = argumentCaptor<BlockCounters>()
    Awaitility.await().atMost(1.seconds.toJavaDuration()).untilAsserted {
      verify(conflationService).newBlock(eq(block), captor.capture())
    }
    return captor.firstValue
  }

  @Test
  fun `blocks before the untraced timestamp get their traces counters from the tracer`(vertx: Vertx) {
    val cutover = Instant.fromEpochSeconds(1_000)
    val tracedCounters = TracesCountersV5(TracingModuleV5.entries.associateWith { 1u })
    val tracesCountersClient = tracesCountersClientReturning(tracedCounters)
    val block = createBlock(number = 10UL, timestamp = Instant.fromEpochSeconds(999))

    val counters = conflatedCounters(
      vertx,
      block,
      tracesCountersClient,
      BlockToBatchSubmissionCoordinator.UntracedBlocks(cutover, TracesCountersV5.EMPTY_TRACES_COUNT),
    )

    Assertions.assertThat(counters.tracesCounters).isEqualTo(tracedCounters)
    verify(tracesCountersClient).getTracesCounters(10UL)
  }

  @Test
  fun `blocks from the untraced timestamp get empty traces counters without a tracer request`(vertx: Vertx) {
    val cutover = Instant.fromEpochSeconds(1_000)
    val tracesCountersClient = tracesCountersClientReturning(tracesCounters)
    val block = createBlock(number = 11UL, timestamp = cutover)

    val counters = conflatedCounters(
      vertx,
      block,
      tracesCountersClient,
      BlockToBatchSubmissionCoordinator.UntracedBlocks(cutover, TracesCountersV5.EMPTY_TRACES_COUNT),
    )

    Assertions.assertThat(counters.tracesCounters).isEqualTo(TracesCountersV5.EMPTY_TRACES_COUNT)
    Assertions.assertThat(counters.blockNumber).isEqualTo(11UL)
    verify(tracesCountersClient, never()).getTracesCounters(any())
  }

  @Test
  fun `if conflation service fails, error is logged`(vertx: Vertx) {
    val failingConflationService: ConflationService = mock()
    val expectedException = RuntimeException("Conflation service failed!")
    whenever(failingConflationService.newBlock(any(), any())).thenThrow(expectedException)
    val testLogger: Logger = mock()
    val blockToBatchSubmissionCoordinator =
      createBlockToBatchSubmissionCoordinator(
        vertx = vertx,
        conflationService = failingConflationService,
        log = testLogger,
      )

    val captor = argumentCaptor<Throwable>()
    Assertions.assertThat(blockToBatchSubmissionCoordinator.acceptBlock(baseBlock)).isCompleted
    Awaitility.await().atMost(1.seconds.toJavaDuration())
      .untilAsserted {
        verify(testLogger, times(1)).error(
          eq("Failed to conflate block={} errorMessage={}"),
          any(),
          any(),
          captor.capture(),
        )
      }

    Assertions.assertThat(captor.allValues).hasSize(1)
    Assertions.assertThat(captor.allValues.first().cause).isEqualTo(expectedException)
  }
}
