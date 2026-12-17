package lineth.coordination.riscv.aggregation

import io.vertx.core.Vertx
import linea.clients.RollupAggregationProofResponseV1
import linea.clients.RollupAggregationProverClientV1
import linea.domain.BlockIntervalProofIndex
import linea.timer.TimerSchedule
import linea.timer.VertxPeriodicPollingService
import lineth.metrics.LineaMetricsCategory
import net.consensys.linea.metrics.MetricsFacade
import org.apache.logging.log4j.LogManager
import org.apache.logging.log4j.Logger
import tech.pegasys.teku.infrastructure.async.SafeFuture
import java.util.concurrent.ConcurrentLinkedDeque
import kotlin.time.Duration

fun interface RollupAggregationProofHandler {
  fun acceptNewAggregationProof(
    proof: RollupAggregationProofResponseV1,
    context: RollupAggregationProofPoller.ProofContext,
  ): SafeFuture<*>
}

/**
 * Polls the requested rollup aggregation proofs and hands each to [proofHandler], strictly in request order: only the
 * oldest request is polled, and the next one only once the handler accepted it. Persisted aggregations so stay
 * consecutive; a proof the handler rejects stays at the head, and is polled and rejected again on every tick.
 */
class RollupAggregationProofPoller(
  private val proverClient: RollupAggregationProverClientV1,
  private val proofHandler: RollupAggregationProofHandler,
  vertx: Vertx,
  private val config: Config,
  metricsFacade: MetricsFacade,
  private val log: Logger = LogManager.getLogger(RollupAggregationProofPoller::class.java),
) : VertxPeriodicPollingService(
  vertx = vertx,
  name = "RollupAggregationProofPoller",
  pollingIntervalMs = config.pollingInterval.inWholeMilliseconds,
  log = log,
  timerSchedule = TimerSchedule.FIXED_DELAY,
) {
  /** @property proofPollsPerTick the most proofs handled in one tick, when several are ready in a row. */
  data class Config(
    val pollingInterval: Duration,
    val proofPollsPerTick: Int = 20,
  )

  /**
   * What the coordinator built for a request.
   *
   * @property proofIndex the requested aggregation: its block range, its first block's timestamp, and its hash
   * @property batchesCount the batches the aggregated rollups cover
   */
  data class ProofContext(
    val proofIndex: BlockIntervalProofIndex,
    val batchesCount: UInt,
  )

  private val proofRequestsInProgress = ConcurrentLinkedDeque<ProofContext>()

  init {
    metricsFacade.createGauge(
      category = LineaMetricsCategory.AGGREGATION,
      name = "prover.riscv.aggregation.pendingproofs",
      description = "Number of rollup aggregation proof requests waiting for responses",
      measurementSupplier = { proofRequestsInProgress.size },
    )
  }

  fun addProofInProgress(context: ProofContext) {
    proofRequestsInProgress.addLast(context)
  }

  override fun action(): SafeFuture<*> = pollHead(remainingPolls = config.proofPollsPerTick)

  private fun pollHead(remainingPolls: Int): SafeFuture<Unit> {
    val head = proofRequestsInProgress.peekFirst()
    if (head == null || remainingPolls == 0) return SafeFuture.completedFuture(Unit)
    return proverClient.findProofResponse(head.proofIndex).thenCompose { proof ->
      if (proof == null) {
        SafeFuture.completedFuture(Unit)
      } else {
        log.info("rollup aggregation proof generated: aggregation={}", head.proofIndex.intervalString())
        proofHandler.acceptNewAggregationProof(proof, head).thenCompose {
          proofRequestsInProgress.removeFirst()
          pollHead(remainingPolls - 1)
        }
      }
    }
  }
}
