package lineth.coordinator.app.conflation

import com.github.michaelbull.result.Ok
import com.github.michaelbull.result.Result
import io.micrometer.core.instrument.simple.SimpleMeterRegistry
import io.vertx.core.Vertx
import io.vertx.junit5.VertxExtension
import linea.blob.BlobCompressor
import linea.clients.GetTracesCountersResponse
import linea.clients.TracesCountersClientV2
import linea.clients.TracesServiceErrorType
import linea.domain.BlockHeaderSummary
import linea.domain.ConflationCalculationResult
import linea.domain.ConflationTrigger
import linea.domain.createBlock
import linea.error.ErrorResponse
import linea.kotlin.ByteArrayExt
import lineth.conflation.AlwaysSafeBlockNumberProvider
import lineth.coordination.blob.FakeBlobCompressor
import lineth.coordination.blockcreation.BlockCreated
import lineth.coordination.conflation.ConflationServiceImpl
import lineth.coordinator.config.v2.CoordinatorConfig
import lineth.coordinator.config.v2.toml.loadConfigs
import net.consensys.linea.metrics.micrometer.MicrometerMetricsFacade
import net.consensys.linea.traces.TracesCounters
import org.assertj.core.api.Assertions.assertThat
import org.awaitility.Awaitility.await
import org.junit.jupiter.api.Test
import org.junit.jupiter.api.extension.ExtendWith
import org.mockito.kotlin.mock
import tech.pegasys.teku.infrastructure.async.SafeFuture
import java.nio.file.Path
import java.util.concurrent.CopyOnWriteArrayList
import java.util.concurrent.atomic.AtomicInteger
import kotlin.time.Clock
import kotlin.time.Duration.Companion.seconds
import kotlin.time.Instant
import kotlin.time.toJavaDuration

/**
 * Pre-RISC-V conflation built as ConflationAppV1 builds it, fed the blocks up to the RISC-V cutover block, with a tracer
 * that cannot count RISC-V blocks.
 */
@ExtendWith(VertxExtension::class)
class PreRiscvConflationCutoverTest {
  private val genesisTimestamp = Instant.parse("2026-01-01T00:00:00Z")
  private val cutoverBlockNumber = 4UL
  private val cutoverTimestamp = timestampOf(cutoverBlockNumber)

  private fun timestampOf(blockNumber: ULong): Instant = genesisTimestamp.plus(blockNumber.toInt().seconds)

  private fun configs(): CoordinatorConfig {
    val base = loadConfigs(
      coordinatorConfigFiles = listOf(
        Path.of("../../docker/config/coordinator/coordinator-config-v2.toml"),
        Path.of("../../docker/config/coordinator/coordinator-config-v2-override-local-dev.toml"),
      ),
      tracesLimitsFileV5 = Path.of("../../docker/config/common/traces-limits-v5.toml"),
      gasPriceCapTimeOfDayMultipliersFile = Path.of(
        "../../docker/config/common/gas-price-cap-time-of-day-multipliers.toml",
      ),
      enforceStrict = true,
    )
    return base.copy(
      conflation = base.conflation.copy(
        blocksLimit = 2u,
        riscvStartingBlockTimestampInclusive = cutoverTimestamp,
        proofAggregation = base.conflation.proofAggregation.copy(timestampBasedHardForks = listOf(cutoverTimestamp)),
      ),
    )
  }

  /** Counts the blocks the conflation appends to the blob compressor. */
  private class CountingBlobCompressor(
    private val delegate: BlobCompressor = FakeBlobCompressor(dataLimit = 100_000),
  ) : BlobCompressor by delegate {
    val appendedBlocks = AtomicInteger(0)

    override fun appendBlock(blockRLPEncoded: ByteArray): BlobCompressor.AppendResult {
      appendedBlocks.incrementAndGet()
      return delegate.appendBlock(blockRLPEncoded)
    }
  }

  /** A tracer with a tracing end timestamp: it counts the blocks before [firstUntracedBlock] only. */
  private class TracerEndingAt(
    private val firstUntracedBlock: ULong,
    private val counters: TracesCounters,
  ) : TracesCountersClientV2 {
    val requestedBlocks: MutableList<ULong> = CopyOnWriteArrayList()

    override fun getTracesCounters(
      blockNumber: ULong,
    ): SafeFuture<Result<GetTracesCountersResponse, ErrorResponse<TracesServiceErrorType>>> {
      requestedBlocks.add(blockNumber)
      return if (blockNumber < firstUntracedBlock) {
        SafeFuture.completedFuture(Ok(GetTracesCountersResponse(counters, "test")))
      } else {
        SafeFuture.failedFuture(IllegalStateException("block=$blockNumber is not traced"))
      }
    }
  }

  @Test
  fun `the cutover block seals the last pre-RISC-V batch without a traces request and is not conflated`(vertx: Vertx) {
    val configs = configs()
    val metricsFacade = MicrometerMetricsFacade(SimpleMeterRegistry(), "linea")
    val blobCompressor = CountingBlobCompressor()
    val genesis = BlockHeaderSummary(number = 0UL, hash = ByteArrayExt.random32(), timestamp = genesisTimestamp)
    val calculators = createPreRiscvConflationCalculators(
      configs = configs,
      lastConflatedBlock = genesis,
      lastAggregatedBlock = genesis,
      blobCompressor = blobCompressor,
      extraSyncCalculators = emptyList(),
      timerFactory = mock(),
      safeBlockProvider = mock(),
      metricsFacade = metricsFacade,
      clock = Clock.System,
    )
    calculators.blockConflationCalculator.onBlobCreation { SafeFuture.completedFuture(Unit) }
    val conflationService = ConflationServiceImpl(
      calculator = calculators.blockConflationCalculator,
      safeBlockNumberProvider = AlwaysSafeBlockNumberProvider(),
      metricsFacade = metricsFacade,
    )
    val conflations = CopyOnWriteArrayList<ConflationCalculationResult>()
    conflationService.onConflatedBatch {
      conflations.add(it.conflationResult)
      SafeFuture.completedFuture(Unit)
    }
    val tracesCountersClient = TracerEndingAt(cutoverBlockNumber, configs.conflation.tracesLimits.emptyTracesCounters)
    val blockToBatch = createPreRiscvBlockToBatchSubmissionCoordinator(
      configs = configs,
      conflationService = conflationService,
      tracesCountersClient = tracesCountersClient,
      vertx = vertx,
    )

    (1UL..cutoverBlockNumber).forEach { blockNumber ->
      blockToBatch.acceptBlock(BlockCreated(createBlock(number = blockNumber, timestamp = timestampOf(blockNumber))))
    }

    await().atMost(5.seconds.toJavaDuration()).untilAsserted {
      assertThat(conflations.map { it.blocksRange to it.conflationTrigger }).containsExactly(
        1UL..2UL to ConflationTrigger.BLOCKS_LIMIT,
        3UL..3UL to ConflationTrigger.HARD_FORK,
      )
    }
    assertThat(tracesCountersClient.requestedBlocks).containsExactlyInAnyOrder(1UL, 2UL, 3UL)
    assertThat(blobCompressor.appendedBlocks.get()).isEqualTo(3)
    assertThat(calculators.blockConflationCalculator.lastBlockNumber).isEqualTo(3UL)
  }
}
