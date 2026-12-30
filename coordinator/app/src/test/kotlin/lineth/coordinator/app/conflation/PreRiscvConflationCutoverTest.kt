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
import lineth.coordination.conflation.BlockToBatchSubmissionCoordinator
import lineth.coordination.conflation.ConflationServiceImpl
import lineth.coordinator.config.v2.CoordinatorConfig
import lineth.coordinator.config.v2.toml.loadConfigs
import lineth.encoding.BlockRLPEncoder
import lineth.metrics.ConflationMetrics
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
 * Pre-RISC-V conflation built as ConflationAppV1 builds it, fed the blocks up to the RISC-V cutover block.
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

  /** Counts every block it is asked for. */
  private class CountingTracer(private val counters: TracesCounters) : TracesCountersClientV2 {
    val requestedBlocks: MutableList<ULong> = CopyOnWriteArrayList()

    override fun getTracesCounters(
      blockNumber: ULong,
    ): SafeFuture<Result<GetTracesCountersResponse, ErrorResponse<TracesServiceErrorType>>> {
      requestedBlocks.add(blockNumber)
      return SafeFuture.completedFuture(Ok(GetTracesCountersResponse(counters, "test")))
    }
  }

  @Test
  fun `the cutover block seals the last pre-RISC-V batch and is not conflated`(vertx: Vertx) {
    val configs = configs()
    val conflationMetrics = ConflationMetrics(MicrometerMetricsFacade(SimpleMeterRegistry(), "linea"))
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
      conflationMetrics = conflationMetrics,
      clock = Clock.System,
    )
    calculators.blockConflationCalculator.onBlobCreation { SafeFuture.completedFuture(Unit) }
    val conflationService = ConflationServiceImpl(
      calculator = calculators.blockConflationCalculator,
      safeBlockNumberProvider = AlwaysSafeBlockNumberProvider(),
      conflationMetrics = conflationMetrics,
    )
    val conflations = CopyOnWriteArrayList<ConflationCalculationResult>()
    conflationService.onConflatedBatch {
      conflations.add(it.conflationResult)
      SafeFuture.completedFuture(Unit)
    }
    val tracesCountersClient = CountingTracer(configs.conflation.tracesLimits.emptyTracesCounters)
    val blockToBatch = BlockToBatchSubmissionCoordinator(
      conflationService = conflationService,
      tracesCountersClient = tracesCountersClient,
      vertx = vertx,
      encoder = BlockRLPEncoder,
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
    assertThat(tracesCountersClient.requestedBlocks).containsExactlyInAnyOrder(1UL, 2UL, 3UL, 4UL)
    assertThat(blobCompressor.appendedBlocks.get()).isEqualTo(3)
    assertThat(calculators.blockConflationCalculator.lastBlockNumber).isEqualTo(3UL)
  }
}
