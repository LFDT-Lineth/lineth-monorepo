@file:Suppress(
  "DEPRECATION",
)

package lineth.staterecovery.plugin

import io.micrometer.core.instrument.simple.SimpleMeterRegistry
import lineth.staterecovery.BlockHeaderStaticFields
import lineth.staterecovery.FileBasedRecoveryStatusPersistence
import lineth.staterecovery.RecoveryStatusPersistence
import lineth.staterecovery.StateRecoveryApp
import lineth.staterecovery.clients.ExecutionLayerInProcessClient
import net.consensys.linea.async.get
import net.consensys.linea.vertx.VertxFactory.createVertx
import org.apache.logging.log4j.LogManager
import org.apache.logging.log4j.Logger
import org.hyperledger.besu.plugin.BesuPlugin
import org.hyperledger.besu.plugin.RegistrationContext
import org.hyperledger.besu.plugin.RunningContext
import org.hyperledger.besu.plugin.StartContext
import org.hyperledger.besu.plugin.services.BesuConfiguration
import org.hyperledger.besu.plugin.services.BesuEvents
import org.hyperledger.besu.plugin.services.BlockSimulationService
import org.hyperledger.besu.plugin.services.BlockchainService
import org.hyperledger.besu.plugin.services.PicoCLIOptions
import org.hyperledger.besu.plugin.services.mining.MiningService
import org.hyperledger.besu.plugin.services.p2p.P2PService
import org.hyperledger.besu.plugin.services.sync.SynchronizationService
import kotlin.time.Duration.Companion.minutes

open class LineaStateRecoveryPlugin : BesuPlugin {
  private val log: Logger = LogManager.getLogger(LineaStateRecoveryPlugin::class.java)
  private val vertx =
    createVertx(
      maxEventLoopExecuteTime = 3.minutes,
      maxWorkerExecuteTime = 3.minutes,
      warningExceptionTime = 5.minutes,
      jvmMetricsEnabled = false,
      prometheusMetricsEnabled = false,
      preferNativeTransport = false,
    )
  private val cliOptions = PluginCliOptions()
  private lateinit var config: PluginConfig
  private lateinit var blockHeaderStaticFields: BlockHeaderStaticFields
  private lateinit var recoveryModeManager: RecoveryModeManager
  private lateinit var recoveryStatusPersistence: RecoveryStatusPersistence
  private lateinit var stateRecoverApp: StateRecoveryApp

  override fun defineOptions(options: PicoCLIOptions) {
    options.addPicoCLIOptions(PluginCliOptions.cliPluginPrefixName, cliOptions)
  }

  override fun register(context: RegistrationContext) {
    log.debug("registered")
  }

  override fun start(context: StartContext) {
    config = cliOptions.getConfig()
    val blockchainService = context.getBesuService(BlockchainService::class.java)
    blockHeaderStaticFields =
      BlockHeaderStaticFields(
        coinbase = config.lineaSequencerBeneficiaryAddress.bytes.toArray(),
        gasLimit = config.lineaBlockGasLimit,
        difficulty = config.lineaBlockDifficulty,
      )
    this.recoveryStatusPersistence =
      FileBasedRecoveryStatusPersistence(
        context.getBesuService(BesuConfiguration::class.java)
          .dataPath
          .resolve("plugin-staterecovery-status.json"),
      )
    log.info(
      "starting: config={} blockHeaderStaticFields={} previousRecoveryStartBlockNumber={} headBlockNumber={}",
      config,
      blockHeaderStaticFields,
      this.recoveryStatusPersistence.getRecoveryStartBlockNumber(),
      blockchainService.chainHeadHeader.number,
    )
  }

  /**
   * Builds the recovery machinery once the main loop is up: the synchronization, P2P and mining
   * services it controls are running-phase services, so they are available only here.
   */
  override fun afterMainLoop(context: RunningContext) {
    val blockchainService = context.getBesuService(BlockchainService::class.java)
    val synchronizationService = context.getBesuService(SynchronizationService::class.java)
    this.recoveryModeManager =
      RecoveryModeManager(
        p2pService = context.getBesuService(P2PService::class.java),
        miningService = context.getBesuService(MiningService::class.java),
        recoveryStatePersistence = this.recoveryStatusPersistence,
        synchronizationService = synchronizationService,
        headBlockNumber = blockchainService.chainHeadHeader.number.toULong(),
        debugForceSyncStopBlockNumber = config.debugForceSyncStopBlockNumber,
      )
    val simulatorService = context.getBesuService(BlockSimulationService::class.java)
    val executionLayerClient =
      ExecutionLayerInProcessClient.create(
        blockchainService = blockchainService,
        stateRecoveryModeManager = this.recoveryModeManager,
        stateRecoveryStatusPersistence = this.recoveryStatusPersistence,
        simulatorService = simulatorService,
        synchronizationService = synchronizationService,
      )

    this.stateRecoverApp =
      run {
        createAppAllInProcess(
          vertx = vertx,
          // Metrics won't be exposed. Needs proper integration with Besu Metrics, not priority now.
          meterRegistry = SimpleMeterRegistry(),
          elClient = executionLayerClient,
          stateManagerClientEndpoint = config.shomeiEndpoint,
          l1Endpoint = config.l1Endpoint,
          l1SuccessBackoffDelay = config.l1RequestSuccessBackoffDelay,
          l1RequestRetryConfig = config.l1RequestRetryConfig,
          blobScanEndpoint = config.blobscanEndpoint,
          blobScanRequestRetryConfig = config.blobScanRequestRetryConfig,
          blobscanRequestRatelimitBackoffDelay = config.blobscanRequestRatelimitBackoffDelay,
          blockHeaderStaticFields = blockHeaderStaticFields,
          appConfig =
          StateRecoveryApp.Config(
            smartContractAddress = config.l1SmartContractAddress.bytes.toHexString(),
            l1getLogsChunkSize = config.l1GetLogsChunkSize,
            l1EarliestSearchBlock = config.l1EarliestSearchBlock,
            l1LatestSearchBlock = config.l1HighestSearchBlock,
            l1PollingInterval = config.l1PollingInterval,
            overridingRecoveryStartBlockNumber = config.overridingRecoveryStartBlockNumber,
            debugForceSyncStopBlockNumber = config.debugForceSyncStopBlockNumber,
          ),
        )
      }
    // add recovery mode manager as listener to block added events
    // so it stops P2P sync when it got target block
    context
      .getBesuService(BesuEvents::class.java)
      .addBlockAddedListener(recoveryModeManager)

    // blocks imported between the manager's construction and the subscription above reached
    // neither its stored head nor the listener: re-read the head now that the listener is in place
    // so the target check covers them; this also re-runs the check with sync and mining running,
    // as the previous lifecycle did in its post-main-loop hook
    this.recoveryModeManager.refreshHead(blockchainService.chainHeadHeader.number.toULong())
    log.info(
      "started: recoveryStartBlockNumber={}",
      this.recoveryStatusPersistence.getRecoveryStartBlockNumber(),
    )
    this.stateRecoverApp.start().get()
  }

  override fun stop() {
    // stop() runs for every plugin whose start() returned, also when the node failed before
    // afterMainLoop(), in which case the app was never built
    if (!this::stateRecoverApp.isInitialized) {
      vertx.close().get()
      return
    }
    stateRecoverApp.stop()
      .whenComplete { _, throwable ->
        vertx.close().get()
        if (throwable != null) {
          throw throwable
        }
      }
      .get()
  }
}
