package lineth.coordinator.clients.prover

import io.micrometer.core.instrument.MeterRegistry
import io.micrometer.core.instrument.simple.SimpleMeterRegistry
import io.vertx.core.Vertx
import io.vertx.junit5.VertxExtension
import linea.domain.BlockIntervalProofIndex
import linea.domain.BlockIntervals
import linea.domain.CompressionProofIndex
import linea.domain.ExecutionProofIndex
import linea.domain.ProofsToAggregate
import linea.kotlin.ByteArrayExt
import lineth.coordinator.config.v2.FileBasedProverConfig
import lineth.coordinator.config.v2.FileBasedRiscvProverConfig
import lineth.coordinator.config.v2.PreRiscvProverConfig
import lineth.coordinator.config.v2.ProverConfig
import lineth.coordinator.config.v2.ProversConfig
import lineth.coordinator.config.v2.RiscvProverConfig
import net.consensys.linea.metrics.MetricsFacade
import net.consensys.linea.metrics.micrometer.MicrometerMetricsFacade
import org.assertj.core.api.Assertions.assertThat
import org.assertj.core.api.Assertions.assertThatCode
import org.assertj.core.api.Assertions.assertThatThrownBy
import org.awaitility.Awaitility.await
import org.junit.jupiter.api.BeforeEach
import org.junit.jupiter.api.Test
import org.junit.jupiter.api.extension.ExtendWith
import org.junit.jupiter.api.io.TempDir
import java.nio.file.Files
import java.nio.file.Path
import kotlin.random.Random
import kotlin.time.Clock
import kotlin.time.Duration
import kotlin.time.Duration.Companion.milliseconds
import kotlin.time.Duration.Companion.seconds
import kotlin.time.Instant
import kotlin.time.toJavaDuration

@ExtendWith(VertxExtension::class)
class ProverClientFactoryTest {
  private fun buildFileBasedProverConfig(
    proverDir: Path,
    pollingTimeout: Duration = 500.milliseconds,
  ): FileBasedProverConfig {
    return FileBasedProverConfig(
      requestsDirectory = proverDir.resolve("requests"),
      responsesDirectory = proverDir.resolve("responses"),
      pollingInterval = 100.milliseconds,
      pollingTimeout = pollingTimeout,
      inprogressProvingSuffixPattern = ".*\\.inprogress\\.prover.*",
      inprogressRequestWritingSuffix = ".inprogress_coordinator_writing",
    )
  }

  private fun buildRiscvProverConfig(proverDir: Path): RiscvProverConfig {
    return RiscvProverConfig(
      l2Execution = FileBasedRiscvProverConfig(
        fileBased = buildFileBasedProverConfig(proverDir.resolve("execution")),
        programId = RiscvProverClientTestFixtures.L2_EXECUTION_PROGRAM_ID,
        provingSystemVersion = RiscvProverClientTestFixtures.PROVING_SYSTEM_VERSION,
        forkName = RiscvProverClientTestFixtures.FORK_NAME,
        systemContracts = RiscvProverClientTestFixtures.SYSTEM_CONTRACTS,
      ),
      rollup = FileBasedRiscvProverConfig(
        fileBased = buildFileBasedProverConfig(proverDir.resolve("rollup")),
        programId = RiscvProverClientTestFixtures.ROLLUP_PROGRAM_ID,
        provingSystemVersion = RiscvProverClientTestFixtures.PROVING_SYSTEM_VERSION,
        forkName = RiscvProverClientTestFixtures.FORK_NAME,
      ),
      rollupAggregation = FileBasedRiscvProverConfig(
        fileBased = buildFileBasedProverConfig(proverDir.resolve("aggregation")),
        programId = RiscvProverClientTestFixtures.ROLLUP_AGGREGATION_PROGRAM_ID,
        provingSystemVersion = RiscvProverClientTestFixtures.PROVING_SYSTEM_VERSION,
        forkName = RiscvProverClientTestFixtures.FORK_NAME,
      ),
    )
  }

  private fun buildPreRiscvProverConfig(
    proverDir: Path,
    pollingTimeout: Duration = 500.milliseconds,
  ): PreRiscvProverConfig {
    return PreRiscvProverConfig(
      execution = buildFileBasedProverConfig(proverDir.resolve("execution"), pollingTimeout),
      blobCompression = buildFileBasedProverConfig(proverDir.resolve("compression"), pollingTimeout),
      proofAggregation = buildFileBasedProverConfig(proverDir.resolve("aggregation"), pollingTimeout),
    )
  }

  private fun buildRiscvProversConfig(
    tmpDir: Path,
    switchBlockNumber: Int? = null,
    switchBlockTimestamp: Instant? = null,
    withProverB: Boolean = switchBlockNumber != null || switchBlockTimestamp != null,
  ): ProversConfig {
    return ProversConfig(
      currentProver = ProverConfig(
        riscvConfig = buildRiscvProverConfig(tmpDir.resolve("riscv-prover/v1")),
      ),
      nextProver = if (withProverB) {
        ProverConfig(
          riscvConfig = buildRiscvProverConfig(tmpDir.resolve("riscv-prover/v2")),
        )
      } else {
        null
      },
      switchBlockNumberInclusive = switchBlockNumber?.toULong(),
      switchBlockTimestamp = switchBlockTimestamp,
      enableRequestFilesCleanup = false,
    )
  }

  private fun buildPreRiscvProversConfig(
    tmpDir: Path,
    switchBlockNumber: Int? = null,
    switchBlockTimestamp: Instant? = null,
    withProverB: Boolean = switchBlockNumber != null || switchBlockTimestamp != null,
    pollingTimeout: Duration = 500.milliseconds,
  ): ProversConfig {
    require(!(switchBlockNumber != null && switchBlockTimestamp != null)) {
      "Only one of switchBlockNumber and switchBlockTimestamp may be set"
    }
    return ProversConfig(
      currentProver = ProverConfig(
        preRiscvConfig = buildPreRiscvProverConfig(tmpDir.resolve("prover/v2"), pollingTimeout),
      ),
      nextProver = if (withProverB) {
        ProverConfig(
          preRiscvConfig = buildPreRiscvProverConfig(tmpDir.resolve("prover/v3"), pollingTimeout),
        )
      } else {
        null
      },
      switchBlockNumberInclusive = switchBlockNumber?.toULong(),
      switchBlockTimestamp = switchBlockTimestamp,
      enableRequestFilesCleanup = false,
    )
  }

  /** Builds a [ProversConfig] switching from a pre-RISC-V `current` prover to a RISC-V `next` prover. */
  private fun buildPreRiscvToRiscvSwitchProversConfig(
    tmpDir: Path,
    switchBlockNumberInclusive: ULong,
  ): ProversConfig {
    return ProversConfig(
      currentProver = ProverConfig(
        preRiscvConfig = buildPreRiscvProverConfig(tmpDir.resolve("prover-switch/pre-riscv")),
      ),
      nextProver = ProverConfig(
        riscvConfig = buildRiscvProverConfig(tmpDir.resolve("prover-switch/riscv")),
      ),
      switchBlockNumberInclusive = switchBlockNumberInclusive,
      switchBlockTimestamp = null,
      enableRequestFilesCleanup = false,
    )
  }

  private lateinit var meterRegistry: MeterRegistry
  private lateinit var metricsFacade: MetricsFacade
  private lateinit var preRiscvProverClientFactory: ProverClientFactory
  private lateinit var vertx: Vertx
  private lateinit var testTmpDir: Path

  private val request1 = ProofsToAggregate(
    compressionProofIndexes = listOf(
      CompressionProofIndex(
        startBlockNumber = 1uL,
        endBlockNumber = 9uL,
        hash = Random.nextBytes(32),
        startBlockTimestamp = Instant.fromEpochSeconds(1),
      ),
    ),
    executionProofs = BlockIntervals(startingBlockNumber = 1uL, listOf(9uL)),
    invalidityProofs = emptyList(),
    parentAggregationLastBlockTimestamp = Clock.System.now(),
    parentAggregationLastL1RollingHashMessageNumber = 0uL,
    parentAggregationLastL1RollingHash = ByteArrayExt.random32(),
    parentAggregationLastFtxNumber = 0uL,
    parentAggregationLastFtxRollingHash = ByteArrayExt.random32(),
    startBlockTimestamp = Instant.fromEpochSeconds(1),
  )
  private val request2 = ProofsToAggregate(
    compressionProofIndexes = listOf(
      CompressionProofIndex(
        startBlockNumber = 10uL,
        endBlockNumber = 19uL,
        hash = Random.nextBytes(32),
        startBlockTimestamp = Instant.fromEpochSeconds(10),
      ),
    ),
    invalidityProofs = emptyList(),
    executionProofs = BlockIntervals(startingBlockNumber = 10uL, listOf(19uL)),
    parentAggregationLastBlockTimestamp = Clock.System.now(),
    parentAggregationLastL1RollingHashMessageNumber = 9uL,
    parentAggregationLastL1RollingHash = ByteArrayExt.random32(),
    parentAggregationLastFtxNumber = 0uL,
    parentAggregationLastFtxRollingHash = ByteArrayExt.random32(),
    startBlockTimestamp = Instant.fromEpochSeconds(10),
  )
  private val request3 = ProofsToAggregate(
    compressionProofIndexes = listOf(
      CompressionProofIndex(
        startBlockNumber = 300uL,
        endBlockNumber = 319uL,
        hash = Random.nextBytes(32),
        startBlockTimestamp = Instant.fromEpochSeconds(300),
      ),
    ),
    executionProofs = BlockIntervals(startingBlockNumber = 300uL, listOf(319uL)),
    invalidityProofs = emptyList(),
    parentAggregationLastBlockTimestamp = Clock.System.now(),
    parentAggregationLastL1RollingHashMessageNumber = 299uL,
    parentAggregationLastL1RollingHash = ByteArrayExt.random32(),
    parentAggregationLastFtxNumber = 0uL,
    parentAggregationLastFtxRollingHash = ByteArrayExt.random32(),
    startBlockTimestamp = Instant.fromEpochSeconds(300),
  )

  @BeforeEach
  fun beforeEach(vertx: Vertx, @TempDir tmpDir: Path) {
    this.vertx = vertx
    this.testTmpDir = tmpDir
    meterRegistry = SimpleMeterRegistry()
    metricsFacade = MicrometerMetricsFacade(registry = meterRegistry, "linea")
    preRiscvProverClientFactory =
      DefaultProverClientFactory(
        vertx = vertx,
        config = buildPreRiscvProversConfig(testTmpDir, switchBlockNumber = 200),
        chainId = 59144UL,
        l2MessageServiceAddress = "0xa",
        metricsFacade = metricsFacade,
      )
  }

  // --- RISC-V l2-execution prover client ---

  @Test
  fun `l2ExecutionProverClient should build L2 execution prover client`() {
    val factory = DefaultProverClientFactory(
      vertx = vertx,
      config = buildRiscvProversConfig(testTmpDir),
      l2MessageServiceAddress = "0x508Ca82Df566dCD1B0DE8296e70a96332cD644ec",
      chainId = 59144UL,
      metricsFacade = metricsFacade,
    )

    val client = factory.l2ExecutionProverClient()
    assertThat(client).isNotNull
  }

  // --- current/next prover switching (ABProverClientRouter) ---

  private val switchBlockNumberInclusive = 2_000_000UL
  private val currentProgramId = "0xfedcba1"
  private val currentProvingSystemVersion = "0xabcdef1"
  private val nextProgramId = "0xfedcba4"
  private val nextProvingSystemVersion = "0xabcdef2"

  private fun l2ExecutionRequestAt(blockNumber: ULong) =
    RiscvProverClientTestFixtures.l2ExecutionProofRequestV1(
      executions = listOf(RiscvProverClientTestFixtures.executionInfo(blockNumber)),
    )

  private fun l2ExecutionClientConfig(
    fileBased: FileBasedProverConfig,
    programId: String = currentProgramId,
    provingSystemVersion: String = currentProvingSystemVersion,
  ): FileBasedRiscvProverConfig = FileBasedRiscvProverConfig(
    fileBased = fileBased,
    programId = programId,
    provingSystemVersion = provingSystemVersion,
    forkName = RiscvProverClientTestFixtures.FORK_NAME,
    systemContracts = RiscvProverClientTestFixtures.SYSTEM_CONTRACTS,
  )

  private fun requestFilePath(config: FileBasedProverConfig, proofIndex: BlockIntervalProofIndex): Path =
    config.requestsDirectory.resolve(L2ExecutionProofFileNameProvider.getFileName(proofIndex))

  private fun requestDtoFromFile(
    config: FileBasedProverConfig,
    proofIndex: BlockIntervalProofIndex,
  ): L2ExecutionProofRequestDto =
    RiscvProverClientTestFixtures.jsonMapper.readValue(
      requestFilePath(config, proofIndex).toFile(),
      L2ExecutionProofRequestDto::class.java,
    )

  /** Builds a [ProversConfig] switching l2-execution (and dummy file-based rollup/aggregation) at [switchBlockNumberInclusive]. */
  private fun buildSwitchProversConfig(
    currentL2Execution: FileBasedRiscvProverConfig,
    nextL2Execution: FileBasedRiscvProverConfig,
    tmpDir: Path,
  ): ProversConfig {
    fun proverConfig(dirSuffix: String, l2Execution: FileBasedRiscvProverConfig) = RiscvProverConfig(
      l2Execution = l2Execution,
      rollup = l2ExecutionClientConfig(
        fileBased = RiscvProverClientTestFixtures.fileBasedProverConfig(tmpDir.resolve("$dirSuffix/rollup")),
      ).copy(programId = RiscvProverClientTestFixtures.ROLLUP_PROGRAM_ID),
      rollupAggregation = l2ExecutionClientConfig(
        fileBased = RiscvProverClientTestFixtures.fileBasedProverConfig(tmpDir.resolve("$dirSuffix/aggregation")),
      ).copy(programId = RiscvProverClientTestFixtures.ROLLUP_AGGREGATION_PROGRAM_ID),
    )
    return ProversConfig(
      currentProver = ProverConfig(
        riscvConfig = proverConfig("v1", currentL2Execution),
      ),
      nextProver = ProverConfig(
        riscvConfig = proverConfig("v2", nextL2Execution),
      ),
      switchBlockNumberInclusive = switchBlockNumberInclusive,
      switchBlockTimestamp = null,
      enableRequestFilesCleanup = false,
    )
  }

  private fun buildL2ExecutionClient(proversConfig: ProversConfig) =
    DefaultProverClientFactory(
      vertx = vertx,
      config = proversConfig,
      l2MessageServiceAddress = RiscvProverClientTestFixtures.L2_MESSAGE_SERVICE_ADDRESS,
      chainId = 59144UL,
      metricsFacade = metricsFacade,
    ).l2ExecutionProverClient()

  @Test
  fun `should switch from current to next prover at switchBlockNumberInclusive when both are file-based`() {
    val currentFileConfig = RiscvProverClientTestFixtures.fileBasedProverConfig(
      testTmpDir.resolve("v1/execution"),
    )
    val nextFileConfig = RiscvProverClientTestFixtures.fileBasedProverConfig(
      testTmpDir.resolve("v2/execution"),
    )

    val client = buildL2ExecutionClient(
      buildSwitchProversConfig(
        currentL2Execution = l2ExecutionClientConfig(
          fileBased = currentFileConfig,
          programId = currentProgramId,
          provingSystemVersion = currentProvingSystemVersion,
        ),
        nextL2Execution = l2ExecutionClientConfig(
          fileBased = nextFileConfig,
          programId = nextProgramId,
          provingSystemVersion = nextProvingSystemVersion,
        ),
        tmpDir = testTmpDir,
      ),
    )

    val beforeSwitchProofIndex = client.createProofRequest(
      l2ExecutionRequestAt(switchBlockNumberInclusive - 1UL),
    ).get()
    assertThat(requestFilePath(currentFileConfig, beforeSwitchProofIndex)).exists()
    assertThat(requestFilePath(nextFileConfig, beforeSwitchProofIndex)).doesNotExist()
    val beforeSwitchDto = requestDtoFromFile(currentFileConfig, beforeSwitchProofIndex)
    assertThat(beforeSwitchDto.guestProgramId).isEqualTo(currentProgramId)
    assertThat(beforeSwitchDto.provingSystem).isEqualTo(currentProvingSystemVersion)

    val atSwitchProofIndex =
      client.createProofRequest(l2ExecutionRequestAt(switchBlockNumberInclusive)).get()
    assertThat(requestFilePath(nextFileConfig, atSwitchProofIndex)).exists()
    assertThat(requestFilePath(currentFileConfig, atSwitchProofIndex)).doesNotExist()
    val atSwitchDto = requestDtoFromFile(nextFileConfig, atSwitchProofIndex)
    assertThat(atSwitchDto.guestProgramId).isEqualTo(nextProgramId)
    assertThat(atSwitchDto.provingSystem).isEqualTo(nextProvingSystemVersion)
  }

  // --- current (pre-RISC-V) to next (RISC-V) prover-type switching ---

  private fun preRiscvToRiscvFactory() = DefaultProverClientFactory(
    vertx = vertx,
    config = buildPreRiscvToRiscvSwitchProversConfig(testTmpDir, switchBlockNumberInclusive),
    l2MessageServiceAddress = RiscvProverClientTestFixtures.L2_MESSAGE_SERVICE_ADDRESS,
    chainId = 59144UL,
    metricsFacade = metricsFacade,
  )

  @Test
  fun `should build all riscv clients when only next prover is riscv and current is pre-riscv`() {
    val factory = preRiscvToRiscvFactory()

    // regression: the riscv clients must not try to build from the pre-riscv current prover config
    assertThatCode {
      factory.l2ExecutionProverClient()
      factory.rollupProverClient()
      factory.rollupAggregationProverClient()
    }.doesNotThrowAnyException()
  }

  @Test
  fun `should build pre-riscv clients when only current prover is pre-riscv and next is riscv`() {
    val factory = preRiscvToRiscvFactory()

    // regression: the pre-riscv clients must not try to build from the riscv next prover config
    assertThatCode {
      factory.preRiscvExecutionProverClient()
      factory.preRiscvBlobCompressionProverClient()
      factory.preRiscvProofAggregationProverClient()
    }.doesNotThrowAnyException()
  }

  @Test
  fun `should not route cross-type clients, each family uses its own prover config on both sides of the switch`() {
    val factory = preRiscvToRiscvFactory()
    val riscvFileConfig = RiscvProverClientTestFixtures.fileBasedProverConfig(
      testTmpDir.resolve("prover-switch/riscv/execution"),
    )

    val preRiscvClient = factory.preRiscvExecutionProverClient()
    val riscvClient = factory.l2ExecutionProverClient()

    // the switch between pre-riscv and riscv is owned by the pipelines, not by the clients
    assertThat(preRiscvClient).isNotInstanceOf(ABProverClientRouter::class.java)
    assertThat(riscvClient).isNotInstanceOf(ABProverClientRouter::class.java)

    // the riscv client is used as-is on both sides of the switch block number, always from the next prover config
    listOf(switchBlockNumberInclusive - 1UL, switchBlockNumberInclusive).forEach { blockNumber ->
      val proofIndex = riscvClient.createProofRequest(l2ExecutionRequestAt(blockNumber)).get()
      assertThat(requestFilePath(riscvFileConfig, proofIndex)).exists()
    }

    // the pre-riscv client is likewise used as-is on both sides, without ever touching the riscv config
    listOf(switchBlockNumberInclusive - 1UL, switchBlockNumberInclusive).forEach { blockNumber ->
      val proofIndex = ExecutionProofIndex(
        startBlockNumber = blockNumber,
        endBlockNumber = blockNumber,
        startBlockTimestamp = Instant.fromEpochSeconds(blockNumber.toLong()),
      )
      assertThat(preRiscvClient.isProofAlreadyDone(proofIndex).get()).isFalse()
    }
  }

  // --- pre-RISC-V prover client ---

  @Test
  fun `should fail with clear error when block number switch has no prover B`() {
    assertThatThrownBy {
      DefaultProverClientFactory(
        vertx = vertx,
        chainId = 123UL,
        l2MessageServiceAddress = "0xa",
        config = buildPreRiscvProversConfig(
          tmpDir = testTmpDir,
          switchBlockNumber = 200,
          withProverB = false,
        ),
        metricsFacade = metricsFacade,
      )
    }
      .isInstanceOf(IllegalArgumentException::class.java)
      .hasMessageContaining("nextProver must be provided")
  }

  @Test
  fun `should fail with clear error when timestamp switch has no prover B`() {
    assertThatThrownBy {
      DefaultProverClientFactory(
        vertx = vertx,
        chainId = 123UL,
        l2MessageServiceAddress = "0xa",
        config = buildPreRiscvProversConfig(
          tmpDir = testTmpDir,
          switchBlockTimestamp = Instant.fromEpochSeconds(50),
          withProverB = false,
        ),
        metricsFacade = metricsFacade,
      )
    }
      .isInstanceOf(IllegalArgumentException::class.java)
      .hasMessageContaining("nextProver must be provided")
  }

  @Test
  fun `should create a prover with routing when switch is defined`() {
    val proverClient = preRiscvProverClientFactory.preRiscvProofAggregationProverClient()
    assertThat(proverClient).isInstanceOf(ABProverClientRouter::class.java)

    // swallow timeout exception because responses are not available
    runCatching { proverClient.requestProof(request1).get() }
    runCatching { proverClient.requestProof(request2).get() }
    runCatching { proverClient.requestProof(request3).get() }

    await()
      .atMost(5.seconds.toJavaDuration())
      .untilAsserted {
        Files.list(testTmpDir.resolve("prover/v2/aggregation/requests")).use {
          assertThat(it.count()).isEqualTo(2)
        }
        Files.list(testTmpDir.resolve("prover/v3/aggregation/requests")).use {
          assertThat(it.count()).isEqualTo(1)
        }
      }
  }

  @Test
  fun `should create a prover with routing when switchBlockTimestamp is defined`() {
    val factory =
      DefaultProverClientFactory(
        vertx = vertx,
        config = buildPreRiscvProversConfig(testTmpDir, switchBlockTimestamp = Instant.fromEpochSeconds(50)),
        chainId = 59144UL,
        l2MessageServiceAddress = "0xa",
        metricsFacade = metricsFacade,
      )
    val proverClient = factory.preRiscvProofAggregationProverClient()
    assertThat(proverClient).isInstanceOf(ABProverClientRouter::class.java)

    runCatching { proverClient.requestProof(request1).get() }
    runCatching { proverClient.requestProof(request2).get() }
    runCatching { proverClient.requestProof(request3).get() }

    await()
      .atMost(5.seconds.toJavaDuration())
      .untilAsserted {
        Files.list(testTmpDir.resolve("prover/v2/aggregation/requests")).use {
          assertThat(it.count()).isEqualTo(2)
        }
        Files.list(testTmpDir.resolve("prover/v3/aggregation/requests")).use {
          assertThat(it.count()).isEqualTo(1)
        }
      }
  }

  @Test
  fun `should create metrics gauge and aggregate them`() {
    // long enough for the in-flight gauge assertion to run before the requests time out
    meterRegistry = SimpleMeterRegistry()
    val factory = DefaultProverClientFactory(
      vertx = vertx,
      config = buildPreRiscvProversConfig(testTmpDir, switchBlockNumber = 200, pollingTimeout = 3.seconds),
      chainId = 59144UL,
      l2MessageServiceAddress = "0xa",
      metricsFacade = MicrometerMetricsFacade(registry = meterRegistry, "linea"),
    )
    val proverClientI1 = factory.preRiscvProofAggregationProverClient()
    val proverClientI2 = factory.preRiscvProofAggregationProverClient()

    val requests = listOf(
      proverClientI1.requestProof(request1),
      proverClientI2.requestProof(request2),
      proverClientI1.requestProof(request3),
    )

    assertThat(meterRegistry.find("linea.batch.prover.waiting").gauge()).isNotNull
    assertThat(meterRegistry.find("linea.blob.prover.waiting").gauge()).isNotNull
    assertThat(meterRegistry.find("linea.aggregation.prover.waiting").gauge()).isNotNull

    await()
      .pollDelay(0.milliseconds.toJavaDuration())
      .pollInterval(10.milliseconds.toJavaDuration())
      .atMost(5.seconds.toJavaDuration())
      .untilAsserted {
        assertThat(meterRegistry.find("linea.aggregation.prover.waiting").gauge()!!.value()).isEqualTo(3.0)
      }
    assertThat(meterRegistry.find("linea.batch.prover.waiting").gauge()!!.value()).isEqualTo(0.0)
    assertThat(meterRegistry.find("linea.blob.prover.waiting").gauge()!!.value()).isEqualTo(0.0)

    // swallow timeout exception because responses are not available
    requests.forEach { runCatching { it.get() } }

    // waiting counter must be released even when the request fails (e.g. response timeout)
    assertThat(meterRegistry.find("linea.aggregation.prover.waiting").gauge()!!.value()).isEqualTo(0.0)
  }
}
