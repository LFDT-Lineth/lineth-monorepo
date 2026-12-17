package lineth.coordinator.app

import io.micrometer.core.instrument.MeterRegistry
import io.vertx.core.Vertx
import io.vertx.micrometer.backends.BackendRegistries
import io.vertx.micrometer.backends.NoopBackendRegistry
import io.vertx.sqlclient.SqlClient
import linea.DisabledService
import linea.LongRunningService
import linea.clients.StateManagerV1JsonRpcClient
import linea.contract.l1.FinalizedStateDataClientReadOnly
import linea.contract.l1.Web3JLineaValidiumSmartContractClientReadOnly
import linea.contract.l1.Web3JLinethRollupSmartContractClientReadOnly
import linea.domain.BlockParameter
import linea.domain.RetryConfig
import linea.ethapi.EthLogsSearcherImpl
import linea.persistence.db.Db
import linea.persistence.db.PersistenceRetryer
import linea.web3j.createWeb3jHttpClient
import linea.web3j.ethapi.createEthApiClient
import lineth.coordinator.api.Api
import lineth.coordinator.app.conflation.ConflationAppHelper
import lineth.coordinator.app.conflation.ConflationAppOrchestrator
import lineth.coordinator.app.conflation.TracesClientFactory.createTracesClients
import lineth.coordinator.app.conflation.TracesClients
import lineth.coordinator.app.conflationbacktesting.ConflationBacktestingService
import lineth.coordinator.clients.prover.ProverClientFactoryBuilder
import lineth.coordinator.config.toJsonRpcRetry
import lineth.coordinator.config.v2.CoordinatorConfig
import lineth.coordinator.config.v2.DatabaseConfig
import lineth.coordinator.config.v2.L1SubmissionConfig
import lineth.coordinator.config.v2.isEnabled
import lineth.coordinator.config.v2.logPretty
import lineth.coordinator.extensions.CoordinatorContext
import lineth.coordinator.extensions.CoordinatorExtensionFactory
import lineth.persistence.DisabledForcedTransactionsDao
import lineth.persistence.FeeHistoriesPostgresDao
import lineth.persistence.RiscvRollupsDao
import lineth.persistence.conflation.AggregationsRepositoryImpl
import lineth.persistence.conflation.AggregationsRepositoryImplV2
import lineth.persistence.conflation.BatchesPostgresDao
import lineth.persistence.conflation.BlobsPostgresDao
import lineth.persistence.conflation.BlobsRepositoryImpl
import lineth.persistence.conflation.PostgresAggregationsDao
import lineth.persistence.conflation.PostgresAggregationsDaoV2
import lineth.persistence.conflation.PostgresBatchesRepository
import lineth.persistence.conflation.RetryingBatchesPostgresDao
import lineth.persistence.conflation.RetryingBlobsPostgresDao
import lineth.persistence.conflation.RetryingPostgresAggregationsDao
import lineth.persistence.conflation.RetryingPostgresAggregationsDaoV2
import lineth.persistence.conflation.RetryingRiscvRollupsPostgresDao
import lineth.persistence.conflation.RiscvRollupsPostgresDao
import lineth.persistence.ftx.PostgresForcedTransactionsDao
import lineth.persistence.ftx.RetryingPostgresForcedTransactionsDao
import net.consensys.linea.async.toSafeFuture
import net.consensys.linea.jsonrpc.client.LoadBalancingJsonRpcClient
import net.consensys.linea.jsonrpc.client.VertxHttpJsonRpcClientFactory
import net.consensys.linea.metrics.micrometer.MicrometerMetricsFacade
import org.apache.logging.log4j.Level
import org.apache.logging.log4j.LogManager
import org.apache.logging.log4j.Logger
import tech.pegasys.teku.infrastructure.async.SafeFuture
import kotlin.time.Clock
import kotlin.time.Duration.Companion.seconds

class CoordinatorApp(
  private val configs: CoordinatorConfig,
  private val clock: Clock = Clock.System,
  val vertx: Vertx,
  // Single seam for downstream distributions: contributes extra services and JSON-RPC
  // handlers that share this app's Vertx, metrics and DB. Defaults to no-op so the app
  // behaves identically when no extension is supplied.
  extensionsFactory: CoordinatorExtensionFactory = CoordinatorExtensionFactory.NOOP,
  signerFactory: SignerFactory = DefaultSignerFactory,
  proverClientFactoryBuilder: ProverClientFactoryBuilder = ProverClientFactoryBuilder.FILE_BASED,
) {
  private val log: Logger = LogManager.getLogger(this::class.java)

  init {
    // Raw single-line dump kept for existing tooling that parses this line.
    log.info("App configs: {}", configs)
    // Human-readable form: one fully-qualified `path: value` per INFO event so each config is a
    // separate line in log aggregators (Grafana/Loki) instead of a collapsed multi-line blob.
    configs.logPretty(log)
    log.trace(
      "Full smartContractErrors ({} entries): {}",
      configs.smartContractErrors.size,
      configs.smartContractErrors,
    )
    val dgc = configs.l1Submission.dynamicGasPriceCap
    log.trace("dynamicGasPriceCap.timeOfDayMultipliers: {}", dgc.timeOfDayMultipliers)
    log.trace(
      "dynamicGasPriceCap.gasPriceCapCalculation.timeOfTheDayMultipliers: {}",
      dgc.gasPriceCapCalculation.timeOfTheDayMultipliers,
    )
  }

  private val meterRegistry: MeterRegistry = BackendRegistries.getDefaultNow()
  private val micrometerMetricsFacade = MicrometerMetricsFacade(meterRegistry, "linea")
  private val httpJsonRpcClientFactory =
    VertxHttpJsonRpcClientFactory(
      vertx = vertx,
      metricsFacade = micrometerMetricsFacade,
      requestResponseLogLevel = Level.TRACE,
      failuresLogLevel = Level.WARN,
    )

  private val conflationBacktestingService = ConflationBacktestingService(
    vertx = vertx,
    configs = configs,
    metricsFacade = MicrometerMetricsFacade(NoopBackendRegistry.INSTANCE.meterRegistry, "conflationbacktesting"),
  )

  private val persistenceRetryer =
    PersistenceRetryer(
      vertx = vertx,
      config =
      PersistenceRetryer.Config(
        backoffDelay = configs.database.persistenceRetries.backoffDelay,
        maxRetries = configs.database.persistenceRetries.maxRetries?.toInt(),
        timeout = configs.database.persistenceRetries.timeout,
        ignoreFirstExceptionsUntilTimeElapsed =
        configs.database.persistenceRetries.ignoreFirstExceptionsUntilTimeElapsed,
      ),
    )

  private val sqlClient: SqlClient = initDb(configs.database)
  private val batchesRepository =
    PostgresBatchesRepository(
      batchesDao =
      RetryingBatchesPostgresDao(
        delegate =
        BatchesPostgresDao(
          connection = sqlClient,
          schemaVersion = configs.database.schemaVersion,
        ),
        persistenceRetryer = persistenceRetryer,
      ),
    )
  private val blobsRepository =
    BlobsRepositoryImpl(
      blobsDao =
      RetryingBlobsPostgresDao(
        delegate =
        BlobsPostgresDao(
          config =
          BlobsPostgresDao.Config(
            maxBlobsToReturn = configs.l1Submission.blob.dbMaxBlobsToReturn,
          ),
          connection = sqlClient,
        ),
        persistenceRetryer = persistenceRetryer,
      ),
    )

  // RISC-V rollups and their blobs, in the riscv_rollups, riscv_blobs and riscv_rollup_blobs tables. Null on a schema
  // without those tables: no rollup can exist there, so there is nothing to resume from or clean up.
  private val riscvRollupsDao: RiscvRollupsDao? =
    if (configs.database.schemaVersion >= RiscvRollupsPostgresDao.MIN_DB_SCHEMA_VERSION) {
      RetryingRiscvRollupsPostgresDao(
        delegate =
        RiscvRollupsPostgresDao(
          config =
          RiscvRollupsPostgresDao.Config(
            maxRollupProofsToReturn = configs.l1Submission.blob.dbMaxBlobsToReturn,
          ),
          connection = sqlClient,
        ),
        persistenceRetryer = persistenceRetryer,
      )
    } else {
      null
    }
  private val aggregationsRepository =
    AggregationsRepositoryImpl(
      aggregationsDao =
      RetryingPostgresAggregationsDao(
        delegate =
        PostgresAggregationsDao(
          connection = sqlClient,
        ),
        persistenceRetryer = persistenceRetryer,
      ),
    )

  // The same aggregations table, reading and writing the RISC-V proof format.
  private val riscvAggregationsRepository =
    AggregationsRepositoryImplV2(
      aggregationsDao =
      RetryingPostgresAggregationsDaoV2(
        delegate = PostgresAggregationsDaoV2(connection = sqlClient),
        persistenceRetryer = persistenceRetryer,
      ),
    )

  // Must agree with the forcedTransactionsApp wiring below; see ConflationAppHelper.forcedTransactionsEnabled.
  private val forcedTransactionsDao = run {
    if (!ConflationAppHelper.forcedTransactionsEnabled(
        configs.forcedTransactions,
        configs.l1Submission.dataAvailability,
      )
    ) {
      DisabledForcedTransactionsDao()
    } else {
      RetryingPostgresForcedTransactionsDao(
        delegate =
        PostgresForcedTransactionsDao(
          connection = sqlClient,
        ),
        persistenceRetryer = persistenceRetryer,
      )
    }
  }
  private val feeHistoriesDao = FeeHistoriesPostgresDao(sqlClient)

  private val l1ChainId: ULong = createEthApiClient(
    rpcUrl = configs.l1FinalizationMonitor.l1Endpoint.toString(),
    log = LogManager.getLogger("clients.l1.eth"),
    vertx = vertx,
    requestRetryConfig = RetryConfig.endlessRetry(
      backoffDelay = 1.seconds,
      failuresWarningThreshold = 3u,
    ),
  ).ethChainId().get()

  // The finalization monitor reads the L1 contract, so its client must match the deployed contract
  // flavour: a rollup client pointed at a validium contract fails version detection and the
  // coordinator cannot start.
  private val finalizationMonitorClient: FinalizedStateDataClientReadOnly = run {
    val web3j = createWeb3jHttpClient(
      rpcUrl = configs.l1FinalizationMonitor.l1Endpoint.toString(),
      log = LogManager.getLogger("clients.l1.eth.finalization-monitor"),
    )
    when (configs.l1Submission.dataAvailability) {
      L1SubmissionConfig.DataAvailability.ROLLUP ->
        Web3JLinethRollupSmartContractClientReadOnly(
          contractAddress = configs.protocol.l1.contractAddress,
          web3j = web3j,
          ethLogsSearcher = EthLogsSearcherImpl(
            vertx = vertx,
            ethApiClient = createEthApiClient(
              web3jClient = web3j,
              requestRetryConfig = configs.l1FinalizationMonitor.l1RequestRetries,
              vertx = vertx,
            ),
          ),
          finalizedStateSearchInitialBlockParameter = configs.protocol.l1.contractDeploymentBlockNumber
            ?: BlockParameter.Tag.EARLIEST,
        )

      L1SubmissionConfig.DataAvailability.VALIDIUM ->
        // No logs searcher / l1FinalizationMonitor.l1RequestRetries here: the validium client has no
        // event search yet. When getFinalizedStateData's V2 branch adds the FinalizedStateUpdated
        // search, the searcher + those retries must be wired in here too.
        Web3JLineaValidiumSmartContractClientReadOnly(
          contractAddress = configs.protocol.l1.contractAddress,
          web3j = web3j,
        )
    }
  }

  private val lastFinalizedBlock: ULong = L1BasedLastFinalizedBlockProvider(
    vertx,
    lineaSmartContractClient = finalizationMonitorClient,
    consistentNumberOfBlocksOnL1 = configs.conflation.consistentNumberOfBlocksOnL1ToWait,
  ).getLastFinalizedBlock().get()

  private val l2EthClientForConflation = createEthApiClient(
    rpcUrl = configs.conflation.l2Endpoint.toString(),
    log = LogManager.getLogger("clients.l2.eth.conflation"),
    requestRetryConfig = configs.conflation.l2RequestRetries,
    vertx = vertx,
  )

  private val zkStateClient: StateManagerV1JsonRpcClient = StateManagerV1JsonRpcClient.create(
    rpcClientFactory = httpJsonRpcClientFactory,
    endpoints = configs.stateManager.endpoints.map { it.toURI() },
    maxInflightRequestsPerClient = configs.stateManager.requestLimitPerEndpoint,
    requestRetry = configs.stateManager.requestRetries.toJsonRpcRetry(),
    requestTimeout = configs.stateManager.requestTimeout,
    logger = LogManager.getLogger("clients.StateManagerShomeiClient"),
  )

  private val tracesClients: TracesClients = createTracesClients(
    vertx = vertx,
    rpcClientFactory = httpJsonRpcClientFactory,
    configs = configs.traces,
    fallBackTracesCounters = configs.conflation.tracesLimits.emptyTracesCounters,
  )

  private val conflationAppOrchestrator = ConflationAppOrchestrator(
    vertx = vertx,
    clock = clock,
    batchesRepository = batchesRepository,
    blobsRepository = blobsRepository,
    riscvRollupsDao = riscvRollupsDao,
    aggregationsRepository = aggregationsRepository,
    riscvAggregationsRepository = riscvAggregationsRepository,
    forcedTransactionsDao = forcedTransactionsDao,
    lastFinalizedBlock = lastFinalizedBlock,
    l1ContractClient = finalizationMonitorClient,
    configs = configs,
    metricsFacade = micrometerMetricsFacade,
    httpJsonRpcClientFactory = httpJsonRpcClientFactory,
    l2EthClient = l2EthClientForConflation,
    zkStateClient = zkStateClient,
    tracesClients = tracesClients,
    proverClientFactoryBuilder = proverClientFactoryBuilder,
  )

  private val l1FinalizationMonitorApp = L1FinalizationMonitorApp(
    configs = configs,
    vertx = vertx,
    httpJsonRpcClientFactory = httpJsonRpcClientFactory,
    finalizedStateDataProvider = finalizationMonitorClient,
    lastFinalizedBlock = lastFinalizedBlock,
    batchesRepository = batchesRepository,
    blobsRepository = blobsRepository,
    aggregationsRepository = aggregationsRepository,
    forcedTransactionsDao = forcedTransactionsDao,
    riscvRollupsDao = riscvRollupsDao,
    metricsFacade = micrometerMetricsFacade,
    l1FinalizationUpdateHandler = conflationAppOrchestrator::updateLatestL1FinalizedBlock,
  )

  private val messageAnchoringApp: LongRunningService = MessageAnchoringAppConfigurator.create(
    vertx = vertx,
    configs = configs,
    signerFactory = signerFactory,
  )

  private val l1RelayingApp: LongRunningService = run {
    if (configs.l1Submission.isEnabled()) {
      val relayingMetrics = L1RelayingMetrics(micrometerMetricsFacade, lastFinalizedBlock)
      val l1FeeHistoryCaching = L1FeeHistoryCaching.create(
        l1SubmissionConfig = configs.l1Submission,
        l1BlockTime = configs.protocol.l1.blockTime,
        feeHistoriesDao = feeHistoriesDao,
        vertx = vertx,
      )
      val riscvCutoverTimestamp = configs.conflation.riscvStartingBlockTimestampInclusive
      L1RelayingAppOrchestrator(
        riscvCutoverConfigured = riscvCutoverTimestamp != null,
        riscvCutoverCrossed = conflationAppOrchestrator.riscvCutoverCrossed(),
        awaitRiscvCutoverCrossed = {
          ConflationAppHelper.awaitRiscvCutoverCrossed(
            vertx = vertx,
            pollingInterval = configs.l1FinalizationMonitor.l1PollingInterval,
            riscvCutoverTimestamp = riscvCutoverTimestamp!!,
            latestL1FinalizedBlock = conflationAppOrchestrator::latestL1FinalizedBlock,
            l2EthClient = l2EthClientForConflation,
          )
        },
        awaitL1ContractUpgradedForV2 = {
          L1RelayingAppOrchestrator.awaitL1ContractUpgradedForRiscv(
            vertx = vertx,
            pollingInterval = configs.l1FinalizationMonitor.l1PollingInterval,
            contractClient = finalizationMonitorClient,
          )
        },
        l1FeeHistoryCachingService = l1FeeHistoryCaching.service,
        l1RelayingAppV1Factory = {
          L1RelayingAppV1(
            configs = configs,
            l1SubmissionConfig = configs.l1Submission,
            vertx = vertx,
            l1ChainId = l1ChainId,
            lastFinalizedBlock = lastFinalizedBlock,
            smartContractErrors = configs.smartContractErrors,
            metricsFacade = micrometerMetricsFacade,
            l1FeeHistoriesRepository = l1FeeHistoryCaching.repository,
            blobsRepository = blobsRepository,
            aggregationsRepository = aggregationsRepository,
            relayingMetrics = relayingMetrics,
            signerFactory = signerFactory,
          )
        },
        l1RelayingAppV2Factory = {
          if (riscvRollupsDao == null) {
            // No rollup can exist on a schema without the rollup tables, so there is nothing to submit.
            log.warn(
              "L1 submission of RISC-V blobs and aggregations disabled: DB schemaVersion={} has no rollup tables",
              configs.database.schemaVersion,
            )
            DisabledService("L1RelayingAppV2")
          } else {
            L1RelayingAppV2(
              configs = configs,
              l1SubmissionConfig = configs.l1Submission,
              vertx = vertx,
              l1ChainId = l1ChainId,
              smartContractErrors = configs.smartContractErrors,
              metricsFacade = micrometerMetricsFacade,
              relayingMetrics = relayingMetrics,
              l1FeeHistoriesRepository = l1FeeHistoryCaching.repository,
              riscvRollupsDao = riscvRollupsDao,
              aggregationsRepository = riscvAggregationsRepository,
              signerFactory = signerFactory,
              clock = clock,
            )
          }
        },
      )
    } else {
      log.warn("L1 submission disabled for blobs and aggregations")
      DisabledService("L1RelayingApp")
    }
  }

  private val l2PricingApp: LongRunningService =
    if (configs.l2NetworkGasPricing.isEnabled()) {
      L2PricingApp(
        l2NetworkGasPricingConfig = configs.l2NetworkGasPricing!!,
        vertx = vertx,
        metricsFacade = micrometerMetricsFacade,
        httpJsonRpcClientFactory = httpJsonRpcClientFactory,
      )
    } else {
      log.warn("L2 Network dynamic gas pricing is disabled")
      DisabledService("L2PricingApp")
    }

  // Resolve extensions once, against the infrastructure already built above. Done before any
  // service is started so their services join the lifecycle and their handlers join the router.
  private val extensions =
    extensionsFactory.create(
      object : CoordinatorContext {
        override val vertx: Vertx = this@CoordinatorApp.vertx
        override val metricsFacade = micrometerMetricsFacade
        override val sqlClient: SqlClient = this@CoordinatorApp.sqlClient
      },
    )
  private val extensionServices = extensions.flatMap { it.services() }
  private val extensionRpcHandlers = extensions.flatMap { it.jsonRpcHandlers().entries }
    .associate { it.key to it.value }
    .also { handlers ->
      if (handlers.isNotEmpty()) {
        log.info("Registered {} extension JSON-RPC handler(s): {}", handlers.size, handlers.keys)
      }
    }

  private val api =
    Api(
      configs = Api.Config(
        observabilityPort = configs.api.observabilityPort,
        jsonRpcPort = configs.api.jsonRpcPort,
        jsonRpcPath = configs.api.jsonRpcPath,
        jsonRpcServerVerticles = configs.api.jsonRpcServerVerticles,
      ),
      vertx = vertx,
      conflationBacktestingService = conflationBacktestingService,
      metricsFacade = micrometerMetricsFacade,
      conflationCheckpointResumeLatch = conflationAppOrchestrator::signalTargetCheckpointResumeFromApi,
      additionalRequestHandlers = extensionRpcHandlers,
    )

  init {
    log.info("Coordinator app instantiated")
  }

  fun start() {
    SafeFuture.completedFuture(Unit)
      .thenCompose { l1FinalizationMonitorApp.start() }
      .thenCompose { conflationAppOrchestrator.start() }
      .thenCompose { l1RelayingApp.start() }
      .thenCompose { messageAnchoringApp.start() }
      .thenCompose { l2PricingApp.start() }
      .thenCompose { conflationBacktestingService.start() }
      .thenCompose {
        SafeFuture.allOf(*extensionServices.map { it.start().toSafeFuture() }.toTypedArray())
      }
      .thenCompose { api.start() }
      .get()

    log.info("Started :)")
  }

  fun stop(): Int {
    return try {
      l1FinalizationMonitorApp.stop()
        .thenCompose { conflationAppOrchestrator.stop() }
        .thenCompose {
          SafeFuture.allOf(
            SafeFuture.allOf(*extensionServices.map { it.stop().toSafeFuture() }.toTypedArray()),
            l2PricingApp.stop(),
            messageAnchoringApp.stop(),
            l1RelayingApp.stop(),
            api.stop(),
            conflationBacktestingService.stop(),
          )
        }.thenApply {
          LoadBalancingJsonRpcClient.stop()
        }.thenApply {
          log.info("CoordinatorApp Stopped")
        }.get()
      0
    } catch (e: Exception) {
      log.error("CoordinatorApp Stopped with error: errorMessage={}", e.message, e)
      1
    }
  }

  private fun initDb(dbConfig: DatabaseConfig): SqlClient {
    Db.applyDbMigrations(
      host = dbConfig.host,
      port = dbConfig.port,
      database = dbConfig.databaseName,
      target = dbConfig.schemaVersion.toString(),
      username = dbConfig.username,
      password = dbConfig.password.value,
      migrationLocations = "classpath:db/coordinator",
    )
    return Db.vertxSqlClient(
      vertx = vertx,
      host = dbConfig.host,
      port = dbConfig.port,
      database = dbConfig.databaseName,
      username = dbConfig.username,
      password = dbConfig.password.value,
      maxPoolSize = dbConfig.transactionalPoolSize,
      pipeliningLimit = dbConfig.readPipeliningLimit,
    )
  }
}
