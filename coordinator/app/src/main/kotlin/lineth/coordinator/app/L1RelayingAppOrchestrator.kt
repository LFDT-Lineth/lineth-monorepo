package lineth.coordinator.app

import io.vertx.core.Vertx
import linea.LongRunningService
import linea.contract.l1.ContractVersionProvider
import linea.contract.l1.FinalizedStateDataClientReadOnly
import linea.contract.l1.LinethRollupContractVersion
import linea.contract.l1.LinethRollupSmartContractClientReadOnly
import linea.contract.l1.LinethValidiumContractVersion
import linea.contract.l1.LinethValidiumSmartContractClientReadOnly
import linea.domain.BlockParameter
import lineth.coordinator.app.L1RelayingAppOrchestrator.Companion.awaitL1ContractUpgradedForRiscv
import net.consensys.linea.async.AsyncRetryer
import org.apache.logging.log4j.LogManager
import org.apache.logging.log4j.Logger
import tech.pegasys.teku.infrastructure.async.SafeFuture
import java.util.concurrent.CompletableFuture
import kotlin.time.Duration

/**
 * Switches L1 relaying from [L1RelayingAppV1] to [L1RelayingAppV2] at the RISC-V cutover, as
 * `ConflationAppOrchestrator` does for conflation:
 *   - no RISC-V cutover configured: runs V1 only;
 *   - cutover already crossed at startup (L1 has finalized the last pre-RISC-V block, or a RISC-V block): runs V2 only;
 *   - otherwise: runs V1 until L1 finalizes the last pre-RISC-V block, then stops V1 and starts V2.
 *
 * V2 starts only once [awaitL1ContractUpgradedForV2] completes, as V2 submits with functions that only the RISC-V
 * version of the L1 contract has. Until then neither app runs: V1 has nothing left to submit after the cutover. The
 * wait runs in the background, so the rest of the coordinator starts without waiting for the upgrade.
 *
 * The two apps never run together. They read the same aggregations table, where V1's and V2's proofs have different
 * formats, so each would fail on the other's rows. V1 has nothing left to submit once L1 finalizes the last
 * pre-RISC-V block, and there is no RISC-V rollup to submit before: ConflationAppV2 only starts rollups from then.
 *
 * Each app is built only when it is started, so a process that never reaches the cutover builds no V2 L1 clients.
 *
 * It also runs [l1FeeHistoryCachingService], which caches the L1 fee histories that the gas price caps of both apps are
 * computed from. It is started before the first app and keeps running through the switch, so V2 starts with the cache
 * that V1 used, warm.
 *
 * @param riscvCutoverConfigured whether a RISC-V cutover timestamp is configured
 * @param riscvCutoverCrossed whether the cutover was already crossed at startup, as `ConflationAppOrchestrator` resolved
 * @param awaitRiscvCutoverCrossed completes once L1 has finalized the last pre-RISC-V block, or a RISC-V block
 * @param awaitL1ContractUpgradedForV2 completes once the L1 contract is upgraded to its RISC-V version, as
 * [awaitL1ContractUpgradedForRiscv] does
 * @param l1FeeHistoryCachingService [L1FeeHistoryCaching.service], filling the repository that both apps read
 */
class L1RelayingAppOrchestrator(
  private val riscvCutoverConfigured: Boolean,
  private val riscvCutoverCrossed: Boolean,
  private val awaitRiscvCutoverCrossed: () -> SafeFuture<*>,
  private val awaitL1ContractUpgradedForV2: () -> SafeFuture<*>,
  private val l1FeeHistoryCachingService: LongRunningService,
  private val l1RelayingAppV1Factory: () -> LongRunningService,
  private val l1RelayingAppV2Factory: () -> LongRunningService,
  private val log: Logger = LogManager.getLogger(L1RelayingAppOrchestrator::class.java),
) : LongRunningService {
  init {
    require(riscvCutoverConfigured || !riscvCutoverCrossed) {
      "the RISC-V cutover cannot be crossed when none is configured"
    }
  }

  private var activeApp: LongRunningService? = null

  @Volatile
  private var stopped = false

  // The background wait for the cutover and the contract upgrade; stop() cancels it so it cannot start V2 after a stop.
  @Volatile
  private var switchFuture: CompletableFuture<*>? = null

  @Synchronized
  private fun startApp(factory: () -> LongRunningService): SafeFuture<Unit> {
    if (stopped) {
      return SafeFuture.completedFuture(Unit)
    }
    val app = factory()
    activeApp = app
    return SafeFuture.of(app.start())
  }

  override fun start(): CompletableFuture<Unit> {
    return SafeFuture.of(l1FeeHistoryCachingService.start()).thenCompose { startActiveApp() }
  }

  private fun startActiveApp(): SafeFuture<Unit> {
    return when {
      !riscvCutoverConfigured -> {
        log.info("no RISC-V cutover configured: starting L1RelayingAppV1")
        startApp(l1RelayingAppV1Factory)
      }

      riscvCutoverCrossed -> {
        log.info("RISC-V cutover already crossed: starting L1RelayingAppV2 once the L1 contract is upgraded")
        // In the background, so the rest of the coordinator can start without waiting for the contract upgrade.
        switchFuture = startV2OnceL1ContractUpgraded().whenException(::logV2StartFailure)
        SafeFuture.completedFuture(Unit)
      }

      else -> {
        log.info("before the RISC-V cutover: starting L1RelayingAppV1 until L1 finalizes the last pre-RISC-V block")
        startApp(l1RelayingAppV1Factory).thenPeek {
          // In the background, so the rest of the coordinator can start without waiting for the cutover.
          switchFuture = awaitRiscvCutoverCrossed()
            .thenCompose { switchToV2() }
            .whenException(::logV2StartFailure)
        }
      }
    }
  }

  private fun logV2StartFailure(error: Throwable) {
    if (!stopped) {
      log.error("failed to switch L1 relaying to L1RelayingAppV2: errorMessage={}", error.message, error)
    }
  }

  private fun startV2OnceL1ContractUpgraded(): SafeFuture<Unit> {
    if (stopped) {
      return SafeFuture.completedFuture(Unit)
    }
    return awaitL1ContractUpgradedForV2()
      .thenCompose { startApp(l1RelayingAppV2Factory) }
      .thenPeek { if (!stopped) log.info("started L1RelayingAppV2") }
  }

  private fun switchToV2(): SafeFuture<Unit> {
    val v1 = synchronized(this) { activeApp.takeIf { !stopped } } ?: return SafeFuture.completedFuture(Unit)
    log.info(
      "L1 finalized the last pre-RISC-V block: stopping L1RelayingAppV1, " +
        "then starting L1RelayingAppV2 once the L1 contract is upgraded",
    )
    // V1 is stopped first, as it may fail on the RISC-V aggregations that ConflationAppV2 starts storing from now.
    return SafeFuture.of(v1.stop())
      .thenPeek {
        synchronized(this) { if (activeApp === v1) activeApp = null }
      }
      .thenCompose { startV2OnceL1ContractUpgraded() }
  }

  override fun stop(): CompletableFuture<Unit> {
    val app = synchronized(this) {
      stopped = true
      activeApp
    }
    switchFuture?.cancel(true)
    return SafeFuture.of(app?.stop() ?: SafeFuture.completedFuture(Unit))
      .thenCompose { l1FeeHistoryCachingService.stop() }
  }

  companion object {
    /**
     * Completes once the L1 contract read by [contractClient] is upgraded to its RISC-V version: V9 for a rollup
     * contract, V3 for a validium one. It polls the contract version at the latest block every [pollingInterval],
     * retrying on errors.
     */
    fun awaitL1ContractUpgradedForRiscv(
      vertx: Vertx,
      pollingInterval: Duration,
      contractClient: FinalizedStateDataClientReadOnly,
      log: Logger = LogManager.getLogger(L1RelayingAppOrchestrator::class.java),
    ): SafeFuture<*> =
      when (contractClient) {
        is LinethRollupSmartContractClientReadOnly ->
          awaitVersion(vertx, pollingInterval, contractClient, LinethRollupContractVersion.V9, log)

        is LinethValidiumSmartContractClientReadOnly ->
          awaitVersion(vertx, pollingInterval, contractClient, LinethValidiumContractVersion.V3, log)

        else -> SafeFuture.failedFuture<Unit>(
          IllegalArgumentException("unsupported L1 contract client: ${contractClient::class.java.name}"),
        )
      }

    private fun <V : Comparable<V>> awaitVersion(
      vertx: Vertx,
      pollingInterval: Duration,
      versionProvider: ContractVersionProvider<V>,
      minVersion: V,
      log: Logger,
    ): SafeFuture<V> =
      AsyncRetryer.retry(
        vertx = vertx,
        backoffDelay = pollingInterval,
        stopRetriesPredicate = { version -> version >= minVersion },
      ) {
        versionProvider.getVersion(BlockParameter.Tag.LATEST).thenPeek { version ->
          if (version < minVersion) {
            log.info("waiting for the L1 contract upgrade: currentVersion={} minVersion={}", version, minVersion)
          } else {
            log.info("L1 contract upgraded: currentVersion={} minVersion={}", version, minVersion)
          }
        }
      }
  }
}
