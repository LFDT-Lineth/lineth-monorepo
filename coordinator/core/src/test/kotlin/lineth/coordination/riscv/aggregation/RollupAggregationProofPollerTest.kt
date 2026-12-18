package lineth.coordination.riscv.aggregation

import io.micrometer.core.instrument.simple.SimpleMeterRegistry
import io.vertx.core.Vertx
import linea.clients.FakeRollupAggregationProverClient
import linea.clients.RollupAggregationProofResponseV1
import linea.clients.dummyRollupAggregationProofResponse
import linea.domain.BlockIntervalProofIndex
import lineth.metrics.ConflationMetrics
import lineth.vertx.vertxTestOptions
import net.consensys.linea.async.get
import net.consensys.linea.metrics.micrometer.MicrometerMetricsFacade
import org.assertj.core.api.Assertions.assertThat
import org.assertj.core.api.Assertions.assertThatThrownBy
import org.junit.jupiter.api.AfterEach
import org.junit.jupiter.api.Test
import tech.pegasys.teku.infrastructure.async.SafeFuture
import kotlin.random.Random
import kotlin.time.Duration.Companion.seconds
import kotlin.time.Instant

class RollupAggregationProofPollerTest {
  private val vertx = Vertx.vertx(vertxTestOptions)
  private val meterRegistry = SimpleMeterRegistry()
  private val proverClient = FakeRollupAggregationProverClient()
  private val handled = mutableListOf<ULongRange>()
  private val rejected = mutableSetOf<ULongRange>()
  private val poller = RollupAggregationProofPoller(
    proverClient = proverClient,
    proofHandler = { proof, context ->
      val range = context.proofIndex.startBlockNumber..context.proofIndex.endBlockNumber
      if (range in rejected) {
        SafeFuture.failedFuture<Unit>(IllegalStateException("rejected=$range"))
      } else {
        handled.add(proof.startBlockNumber..proof.endBlockNumber)
        SafeFuture.completedFuture(Unit)
      }
    },
    vertx = vertx,
    config = RollupAggregationProofPoller.Config(pollingInterval = 1.seconds),
    conflationMetrics = ConflationMetrics(MicrometerMetricsFacade(meterRegistry, "test")),
  )

  @AfterEach
  fun tearDown() {
    vertx.close().get()
  }

  private fun request(start: ULong, end: ULong) {
    poller.addProofInProgress(
      RollupAggregationProofPoller.ProofContext(
        proofIndex = BlockIntervalProofIndex(
          start,
          end,
          Instant.fromEpochSeconds(start.toLong()),
          Random.nextBytes(32),
        ),
        batchesCount = 2u,
      ),
    )
  }

  private fun readyFor(vararg ranges: ULongRange): (BlockIntervalProofIndex) -> RollupAggregationProofResponseV1? =
    { index ->
      dummyRollupAggregationProofResponse(index).takeIf {
        index.startBlockNumber..index.endBlockNumber in ranges
      }
    }

  private val pendingProofs: Double
    get() = meterRegistry.get("test.aggregation.prover.pendingproofs").gauge().value()

  @Test
  fun `ready proofs are handled in request order`() {
    request(1UL, 10UL)
    request(11UL, 20UL)
    request(21UL, 30UL)
    assertThat(pendingProofs).isEqualTo(3.0)

    poller.action().get()

    assertThat(handled).containsExactly(1UL..10UL, 11UL..20UL, 21UL..30UL)
    assertThat(pendingProofs).isEqualTo(0.0)
  }

  @Test
  fun `a ready proof waits behind an earlier one that is not ready`() {
    request(1UL, 10UL)
    request(11UL, 20UL)
    proverClient.responseProvider = readyFor(11UL..20UL)

    poller.action().get()
    assertThat(handled).isEmpty()

    proverClient.responseProvider = readyFor(1UL..10UL, 11UL..20UL)
    poller.action().get()
    assertThat(handled).containsExactly(1UL..10UL, 11UL..20UL)
  }

  @Test
  fun `a rejected proof stays at the head and blocks the ones behind it`() {
    request(1UL, 10UL)
    request(11UL, 20UL)
    rejected += 1UL..10UL

    assertThatThrownBy { poller.action().get() }.hasMessageContaining("rejected=1..10")
    assertThatThrownBy { poller.action().get() }.hasMessageContaining("rejected=1..10")
    assertThat(handled).isEmpty()
    assertThat(pendingProofs).isEqualTo(2.0)

    rejected.clear()
    poller.action().get()
    assertThat(handled).containsExactly(1UL..10UL, 11UL..20UL)
  }
}
