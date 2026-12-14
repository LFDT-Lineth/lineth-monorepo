package lineth.coordinator.clients.prover

import io.vertx.core.Vertx
import linea.clients.BlobCompressionProverClientV2
import linea.clients.ExecutionProverClientV2
import linea.clients.L2ExecutionProverClientV1
import linea.clients.ProofAggregationProverClientV2
import linea.clients.ProverClientV2
import linea.clients.ProverFileNameProvider
import linea.clients.ProverProofTransport
import linea.clients.RollupAggregationProverClientV1
import linea.clients.RollupProverClientV1
import linea.domain.BlockIntervalProofIndex
import linea.domain.ProofIndex
import lineth.coordinator.clients.prover.serialization.JsonSerialization
import lineth.coordinator.config.v2.FileBasedRiscvProverConfig
import lineth.coordinator.config.v2.ProversConfig
import lineth.fileio.FileReader
import lineth.fileio.FileWriter
import lineth.metrics.LineaMetricsCategory
import net.consensys.linea.metrics.MetricsFacade
import net.consensys.linea.metrics.micrometer.GaugeAggregator
import org.apache.logging.log4j.Logger
import tech.pegasys.teku.infrastructure.async.SafeFuture

fun interface ProofProvider<P> {
  fun findProof(proofIndex: BlockIntervalProofIndex): SafeFuture<P?>
}

/**
 * Builds a prover client honouring the configured prover switch: when a switch point is set and
 * both [currentConfig] and [nextConfig] are present, requests are routed per proof through an
 * [ABProverClientRouter]; otherwise a single client is built from whichever side is configured.
 *
 * Public so alternative [ProverClientFactory] implementations route exactly like
 * [DefaultProverClientFactory].
 */
fun <Config, ProofRequest : Any, ProofResponse, TProofIndex : ProofIndex> ProversConfig.buildSwitchAwareClient(
  currentConfig: Config?,
  nextConfig: Config?,
  clientBuilder: (Config) -> ProverClientV2<ProofRequest, ProofResponse, TProofIndex>,
): ProverClientV2<ProofRequest, ProofResponse, TProofIndex> {
  val hasSwitchEnabled = switchBlockTimestamp != null || switchBlockNumberInclusive != null
  val hasBothProversOfSameTypeToSwitch = currentConfig != null && nextConfig != null

  return if (hasSwitchEnabled && hasBothProversOfSameTypeToSwitch) {
    ABProverClientRouter.create(
      proverAConfig = currentConfig,
      proverBConfig = nextConfig,
      switchBlockNumberInclusive = switchBlockNumberInclusive,
      switchBlockTimestamp = switchBlockTimestamp,
      clientBuilder = clientBuilder,
    )
  } else {
    clientBuilder((currentConfig ?: nextConfig)!!)
  }
}

/**
 * Builds the prover clients a conflation app needs.
 *
 * Implementors that do not delegate to [DefaultProverClientFactory] must register the
 * `prover.waiting` gauges themselves (see [ProverClientFactorySupport.registerWaitingGauges]) —
 * those gauges are per-instance state, so an implementation that neither delegates nor registers
 * them silently reports nothing.
 */
interface ProverClientFactory {
  fun preRiscvExecutionProverClient(): ExecutionProverClientV2

  fun preRiscvBlobCompressionProverClient(
    log: Logger = PreRiscvBlobCompressionProverClient.LOG,
  ): BlobCompressionProverClientV2

  fun preRiscvProofAggregationProverClient(
    log: Logger = PreRiscvProofAggregationClient.LOG,
  ): ProofAggregationProverClientV2

  /**
   * RISC-V l2-execution prover client.
   */
  fun l2ExecutionProverClient(): L2ExecutionProverClientV1

  /**
   * RISC-V rollup prover client: recursively verifies the execution proofs of the conflations it
   * covers.
   */
  fun rollupProverClient(): RollupProverClientV1

  /** RISC-V rollup-aggregation prover client: aggregates a span of rollup proofs. */
  fun rollupAggregationProverClient(): RollupAggregationProverClientV1
}

/**
 * Builds a [ProverClientFactory] for one prover configuration.
 */
fun interface ProverClientFactoryBuilder {
  fun build(
    vertx: Vertx,
    config: ProversConfig,
    l2MessageServiceAddress: String,
    chainId: ULong,
    metricsFacade: MetricsFacade,
  ): ProverClientFactory

  companion object {
    /** The built-in, file-based factory. */
    val FILE_BASED = ProverClientFactoryBuilder {
        vertx,
        config,
        l2MessageServiceAddress,
        chainId,
        metricsFacade,
      ->
      DefaultProverClientFactory(vertx, config, chainId, l2MessageServiceAddress, metricsFacade)
    }
  }
}

/**
 * The seven `prover.waiting` gauges, one per proof category, shared by every [ProverClientFactory]
 * implementation.
 *
 * Extracted so an implementation that does not delegate to [DefaultProverClientFactory] can still
 * report them: each [GaugeAggregator] accumulates the clients registered against *this* instance,
 * so the registration cannot be inherited by construction alone. Registering the same gauge name
 * twice against one Micrometer registry silently discards the second supplier, so create one of
 * these per factory instance and no more.
 */
class ProverClientFactorySupport(metricsFacade: MetricsFacade) {
  val executionWaitingResponses = GaugeAggregator()
  val blobRollupWaitingResponses = GaugeAggregator()
  val aggregationWaitingResponses = GaugeAggregator()
  val invalidityWaitingResponses = GaugeAggregator()

  init {
    registerWaitingGauges(metricsFacade)
  }

  private fun registerWaitingGauges(metricsFacade: MetricsFacade) {
    metricsFacade.createGauge(
      category = LineaMetricsCategory.BATCH,
      name = "prover.waiting",
      description = "Number of execution proof waiting responses",
      measurementSupplier = executionWaitingResponses,
    )
    metricsFacade.createGauge(
      category = LineaMetricsCategory.BLOB,
      name = "prover.waiting",
      description = "Number of blob compression proof waiting responses",
      measurementSupplier = blobRollupWaitingResponses,
    )
    metricsFacade.createGauge(
      category = LineaMetricsCategory.ROLLUP,
      name = "prover.waiting",
      // would be the number of blob compression proof waiting responses during Pre-Riscv
      description = "Number of RISC-V rollup proof waiting responses",
      measurementSupplier = blobRollupWaitingResponses,
    )
    metricsFacade.createGauge(
      category = LineaMetricsCategory.AGGREGATION,
      name = "prover.waiting",
      description = "Number of aggregation proof waiting responses",
      measurementSupplier = aggregationWaitingResponses,
    )
    metricsFacade.createGauge(
      category = LineaMetricsCategory.FORCED_TRANSACTION,
      name = "prover.waiting",
      description = "Number of invalidity proof waiting responses",
      measurementSupplier = invalidityWaitingResponses,
    )
  }
}

class DefaultProverClientFactory(
  private val vertx: Vertx,
  private val config: ProversConfig,
  private val chainId: ULong,
  private val l2MessageServiceAddress: String,
  metricsFacade: MetricsFacade,
  private val support: ProverClientFactorySupport = ProverClientFactorySupport(metricsFacade),
) : ProverClientFactory {
  init {
    if (config.switchBlockTimestamp != null || config.switchBlockNumberInclusive != null) {
      require(config.nextProver != null) {
        "nextProver must be provided when switchBlockNumberInclusive or switchBlockTimestamp is set"
      }
    }
  }

  private fun requireRiscvConfig(): ProversConfig {
    require(
      config.currentProver.riscvConfig != null ||
        config.nextProver?.riscvConfig != null,
    ) {
      "RISC-V prover config must be configured in either current or next"
    }
    return config
  }

  private fun requirePreRiscvConfig(): ProversConfig {
    require(config.currentProver.preRiscvConfig != null) {
      "Pre RISC-V prover config must be configured in current"
    }
    return config
  }

  private fun <Config, ProofRequest : Any, ProofResponse, TProofIndex : ProofIndex> buildClient(
    currentConfig: Config?,
    nextConfig: Config?,
    clientBuilder: (Config) -> ProverClientV2<ProofRequest, ProofResponse, TProofIndex>,
  ): ProverClientV2<ProofRequest, ProofResponse, TProofIndex> =
    config.buildSwitchAwareClient(currentConfig, nextConfig, clientBuilder)

  override fun l2ExecutionProverClient(): L2ExecutionProverClientV1 {
    val config = requireRiscvConfig()
    return buildClient(
      config.currentProver.riscvConfig?.l2Execution,
      config.nextProver?.riscvConfig?.l2Execution,
    ) { l2Execution ->
      buildFileBasedL2ExecutionProverClient(l2Execution)
        .also { support.executionWaitingResponses.addReporter(it) }
    }
  }

  override fun rollupProverClient(): RollupProverClientV1 {
    val config = requireRiscvConfig()
    return buildClient(
      config.currentProver.riscvConfig,
      config.nextProver?.riscvConfig,
    ) { riscvConfig ->
      buildFileBasedRollupProverClient(
        proverConfig = riscvConfig.rollup,
        l2ExecutionProverConfig = riscvConfig.l2Execution,
      )
        .also { support.blobRollupWaitingResponses.addReporter(it) }
    }
  }

  override fun rollupAggregationProverClient(): RollupAggregationProverClientV1 {
    val config = requireRiscvConfig()
    return buildClient(
      config.currentProver.riscvConfig,
      config.nextProver?.riscvConfig,
    ) { riscvConfig ->
      buildFileBasedRollupAggregationProverClient(
        proverConfig = riscvConfig.rollupAggregation,
        rollupProverConfig = riscvConfig.rollup,
      )
        .also { support.aggregationWaitingResponses.addReporter(it) }
    }
  }

  override fun preRiscvExecutionProverClient(): ExecutionProverClientV2 {
    val config = requirePreRiscvConfig()
    return buildClient(
      config.currentProver.preRiscvConfig?.execution,
      config.nextProver?.preRiscvConfig?.execution,
    ) { executionConfig ->
      PreRiscvExecutionProverClient(
        config = executionConfig,
        vertx = vertx,
        enableRequestFilesCleanup = config.enableRequestFilesCleanup,
      ).also { support.executionWaitingResponses.addReporter(it) }
    }
  }

  override fun preRiscvBlobCompressionProverClient(
    log: Logger,
  ): BlobCompressionProverClientV2 {
    val config = requirePreRiscvConfig()
    return buildClient(
      config.currentProver.preRiscvConfig?.blobCompression,
      config.nextProver?.preRiscvConfig?.blobCompression,
    ) { blobCompressionConfig ->
      PreRiscvBlobCompressionProverClient(
        config = blobCompressionConfig,
        vertx = vertx,
        enableRequestFilesCleanup = config.enableRequestFilesCleanup,
        log = log,
      ).also { support.blobRollupWaitingResponses.addReporter(it) }
    }
  }

  override fun preRiscvProofAggregationProverClient(
    log: Logger,
  ): ProofAggregationProverClientV2 {
    val config = requirePreRiscvConfig()
    return buildClient(
      config.currentProver.preRiscvConfig,
      config.nextProver?.preRiscvConfig,
    ) { preRiscvConfig ->
      PreRiscvProofAggregationClient(
        config = preRiscvConfig.proofAggregation,
        vertx = vertx,
        enableRequestFilesCleanup = config.enableRequestFilesCleanup,
        log = log,
      ).also { support.aggregationWaitingResponses.addReporter(it) }
    }
  }

  private fun <RequestDto : Any, ResponseDto> fileBasedTransport(
    proverConfig: FileBasedRiscvProverConfig,
    requestFileNameProvider: ProverFileNameProvider<BlockIntervalProofIndex>,
    responseFileNameProvider: ProverFileNameProvider<BlockIntervalProofIndex>,
    responseDtoClass: Class<ResponseDto>,
  ): ProverProofTransport<RequestDto, ResponseDto, BlockIntervalProofIndex> {
    return FileBasedProverProofTransport<
      RequestDto,
      ResponseDto,
      BlockIntervalProofIndex,
      >(
      config = proverConfig.requireFileBased(),
      vertx = vertx,
      fileWriter = FileWriter(vertx, JsonSerialization.proofResponseMapperV1),
      fileReader = FileReader(
        vertx,
        JsonSerialization.proofResponseMapperV1,
        responseDtoClass,
      ),
      requestFileNameProvider = requestFileNameProvider,
      responseFileNameProvider = responseFileNameProvider,
      enableRequestFilesCleanup = config.enableRequestFilesCleanup,
    )
  }

  private fun buildL2ExecutionProofTransport(proverConfig: FileBasedRiscvProverConfig) =
    fileBasedTransport<L2ExecutionProofRequestDto, L2ExecutionProofResponseDto>(
      proverConfig = proverConfig,
      requestFileNameProvider = L2ExecutionProofFileNameProvider,
      responseFileNameProvider = L2ExecutionProofFileNameProvider,
      responseDtoClass = L2ExecutionProofResponseDto::class.java,
    )

  private fun <RequestDto : Any> buildRollupProofTransport(proverConfig: FileBasedRiscvProverConfig) =
    fileBasedTransport<RequestDto, RollupProofResponseDto>(
      proverConfig = proverConfig,
      requestFileNameProvider = RollupProofFileNameProvider,
      responseFileNameProvider = RollupProofFileNameProvider,
      responseDtoClass = RollupProofResponseDto::class.java,
    )

  private fun <RequestDto : Any> buildRollupAggregationProofTransport(proverConfig: FileBasedRiscvProverConfig) =
    fileBasedTransport<RequestDto, RollupAggregationProofResponseDto>(
      proverConfig = proverConfig,
      requestFileNameProvider = RollupAggregationProofFileNameProvider,
      responseFileNameProvider = RollupAggregationProofFileNameProvider,
      responseDtoClass = RollupAggregationProofResponseDto::class.java,
    )

  private fun buildFileBasedL2ExecutionProverClient(proverConfig: FileBasedRiscvProverConfig): L2ExecutionProverClient {
    return L2ExecutionProverClient(
      transport = buildL2ExecutionProofTransport(proverConfig),
      guestProgramId = proverConfig.programId,
      provingSystem = proverConfig.provingSystemVersion,
      l2MessageServiceAddress = l2MessageServiceAddress,
      forkName = proverConfig.forkName,
      laterForks = proverConfig.laterForks,
    )
  }

  private fun buildFileBasedRollupProverClient(
    proverConfig: FileBasedRiscvProverConfig,
    l2ExecutionProverConfig: FileBasedRiscvProverConfig,
  ): RollupProverClient {
    return RollupProverClient(
      transport = buildRollupProofTransport(proverConfig),
      l2ExecutionProofProvider = buildL2ExecutionProofTransport(l2ExecutionProverConfig)::findResponse,
      guestProgramId = proverConfig.programId,
      provingSystem = proverConfig.provingSystemVersion,
      chainId = chainId.toLong(),
    )
  }

  private fun buildFileBasedRollupAggregationProverClient(
    proverConfig: FileBasedRiscvProverConfig,
    rollupProverConfig: FileBasedRiscvProverConfig,
  ): RollupAggregationProverClient {
    return RollupAggregationProverClient(
      transport = buildRollupAggregationProofTransport(proverConfig),
      rollupProofProvider = buildRollupProofTransport<FileBasedRollupProofRequestDto>(rollupProverConfig)::findResponse,
      guestProgramId = proverConfig.programId,
      provingSystem = proverConfig.provingSystemVersion,
    )
  }
}
