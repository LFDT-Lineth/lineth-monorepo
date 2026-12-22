package lineth.coordinator.config.v2

import com.sksamuel.hoplite.ConfigException
import linea.blob.BlobCompressorVersion
import linea.blob.ShnarfCalculatorVersion
import linea.kotlin.toURL
import lineth.coordinator.config.v2.toml.ConflationToml
import lineth.coordinator.config.v2.toml.DefaultsToml
import lineth.coordinator.config.v2.toml.parseConfig
import net.consensys.linea.traces.TracesCountersV5
import org.assertj.core.api.Assertions.assertThat
import org.junit.jupiter.api.Test
import org.junit.jupiter.api.assertThrows
import org.junit.jupiter.params.ParameterizedTest
import org.junit.jupiter.params.provider.Arguments
import org.junit.jupiter.params.provider.MethodSource
import org.junit.jupiter.params.provider.ValueSource
import java.util.stream.Stream
import kotlin.time.Duration.Companion.minutes
import kotlin.time.Duration.Companion.seconds
import kotlin.time.Instant

class ConflationParsingTest {
  companion object {
    @JvmStatic
    fun blocksLimitsOutOfOrder(): Stream<Arguments> =
      Stream.of(
        Arguments.of(
          "[conflation.l2-executions]\nblocks-limit = 11\n[conflation.rollup]\nblocks-limit = 10",
          "conflation.l2-executions.blocks-limit=11 must be <= conflation.rollup.blocks-limit=10",
        ),
        Arguments.of(
          "[conflation.rollup]\nblocks-limit = 101\n[conflation.rollup-aggregation]\nblocks-limit = 100",
          "conflation.rollup.blocks-limit=101 must be <= conflation.rollup-aggregation.blocks-limit=100",
        ),
        Arguments.of(
          "[conflation.l2-executions]\nblocks-limit = 101\n[conflation.rollup]\n" +
            "[conflation.rollup-aggregation]\nblocks-limit = 100",
          "conflation.l2-executions.blocks-limit=101 must be <= conflation.rollup-aggregation.blocks-limit=100",
        ),
      )

    @JvmStatic
    fun invalidL2ExecutionsSettings(): Stream<Arguments> =
      Stream.of(
        Arguments.of("blocks-limit = 0", "blocksLimit must be > 0"),
        Arguments.of("blocks-limit = 2\nuncompressed-data-limit = 0", "uncompressedDataLimit must be > 0"),
        Arguments.of("gas-limit = 0", "gasLimit must be > 0"),
        Arguments.of("tx-count-limit = 0", "txCountLimit must be > 0"),
        Arguments.of("deadline = \"PT0S\"", "deadline must be > 0"),
        Arguments.of(
          "",
          "at least one of blocksLimit, uncompressedDataLimit, gasLimit, txCountLimit or deadline must be set",
        ),
      )

    @JvmStatic
    fun invalidRollupAggregationSettings(): Stream<Arguments> =
      Stream.of(
        Arguments.of("polling-interval = \"PT0S\"", "pollingInterval must be > 0"),
        Arguments.of("rollups-limit = 0", "rollupsLimit must be in 1..1024"),
        Arguments.of("rollups-limit = 1025", "rollupsLimit must be in 1..1024"),
        Arguments.of("blocks-limit = 0", "blocksLimit must be in 1..65535"),
        Arguments.of("blocks-limit = 65536", "blocksLimit must be in 1..65535"),
        Arguments.of("deadline = \"PT0S\"", "deadline must be > 0"),
      )

    val toml =
      """
      [conflation]
      disabled = true
      blocks-limit = 2
      conflation-deadline = "PT6S"
      conflation-deadline-check-interval = "PT3S"
      conflation-deadline-last-block-confirmation-delay = "PT2S" # recommended: at least 2 * blockInterval
      l2-fetch-blocks-limit = 4_000
      l2-endpoint = "http://l2-node-1:8545"
      l2-engine-endpoint = "http://l2-node-1:8550"
      l2-logs-endpoint = "http://l2-node-2:8545"
      consistent-number-of-blocks-on-l1-to-wait = 1
      force-stop-conflation-at-block-inclusive = 5000
      force-stop-conflation-at-block-timestamp-inclusive= 1758083130
      riscv-starting-block-timestamp-inclusive = 1758083131

      [conflation.l2-executions]
      blocks-limit = 3
      uncompressed-data-limit = 1048576
      gas-limit = 60000000
      tx-count-limit = 1000

      [conflation.blob-compression]
      blob-size-limit = 102_400 # 100KB
      handler-polling-interval = "PT1S"
      # default batches limit is  aggregation-proofs-limit -1
      # batches-limit must be less than or equal to aggregation-proofs-limit-1
      batches-limit = 1
      blob-compressor-version = "V3"

      [conflation.proof-aggregation]
      proofs-limit = 4
      blobs-limit = 2
      deadline = "PT1M"
      coordinator-polling-interval = "PT2S"
      deadline-check-interval = "PT8S"
      target-end-blocks = [10, 20, 30_000]
      timestamp-based-hard-forks = ["2024-01-15T12:00:00Z", "2024-06-01T16:00:00Z", 1758083127]
      wait-for-no-l2-activity-to-trigger-aggregation = true,
      """.trimIndent()
    val config =
      ConflationToml(
        disabled = true,
        blocksLimit = 2u,
        conflationDeadline = 6.seconds,
        conflationDeadlineCheckInterval = 3.seconds,
        conflationDeadlineLastBlockConfirmationDelay = 2.seconds,
        l2FetchBlocksLimit = 4000u,
        l2Endpoint = "http://l2-node-1:8545".toURL(),
        l2EngineEndpoint = "http://l2-node-1:8550".toURL(),
        l2LogsEndpoint = "http://l2-node-2:8545".toURL(),
        consistentNumberOfBlocksOnL1ToWait = 1u,
        forceStopConflationAtBlockInclusive = 5000u,
        forceStopConflationAtBlockTimestampInclusive = Instant.fromEpochSeconds(1758083130),
        riscvStartingBlockTimestampInclusive = Instant.fromEpochSeconds(1758083131),
        l2Executions = ConflationToml.L2ExecutionsToml(
          blocksLimit = 3u,
          uncompressedDataLimit = 1_048_576UL,
          gasLimit = 60_000_000UL,
          txCountLimit = 1_000UL,
        ),
        blobCompression =
        ConflationToml.BlobCompressionToml(
          blobSizeLimit = 102_400U,
          handlerPollingInterval = 1.seconds,
          batchesLimit = 1u,
          blobCompressorVersion = BlobCompressorVersion.V3,
        ),
        proofAggregation =
        ConflationToml.ProofAggregationToml(
          proofsLimit = 4u,
          blobsLimit = 2u,
          deadline = 60.seconds,
          coordinatorPollingInterval = 2.seconds,
          deadlineCheckInterval = 8.seconds,
          targetEndBlocks = listOf(10uL, 20uL, 30_000uL),
          timestampBasedHardForks =
          listOf(
            Instant.parse("2024-01-15T12:00:00Z"),
            Instant.parse("2024-06-01T16:00:00Z"),
            Instant.fromEpochSeconds(1758083127L),
          ),
          waitForNoL2ActivityToTriggerAggregation = true,
          waitTargetBlockL1Finalization = false,
          waitApiResumeAfterTargetBlock = false,
        ),
      )

    val tomlMinimal =
      """
      # all fields are optional, defaults will be used if not specified
      """.trimIndent()
    val configMinimal =
      ConflationToml(
        disabled = false,
        blocksLimit = null,
        conflationDeadline = null,
        l2FetchBlocksLimit = null,
        l2Endpoint = null,
        l2LogsEndpoint = null,
        consistentNumberOfBlocksOnL1ToWait = 32u,
        blobCompression =
        ConflationToml.BlobCompressionToml(
          blobSizeLimit = 102_400U,
          handlerPollingInterval = 1.seconds,
          batchesLimit = null,
          blobCompressorVersion = BlobCompressorVersion.V3,
        ),
        proofAggregation =
        ConflationToml.ProofAggregationToml(
          proofsLimit = 300u,
          deadline = null,
          deadlineCheckInterval = 30.seconds,
          coordinatorPollingInterval = 3.seconds,
          targetEndBlocks = null,
          timestampBasedHardForks = emptyList(),
          waitTargetBlockL1Finalization = false,
          waitApiResumeAfterTargetBlock = false,
        ),
      )

    fun blobCompressionToml(version: BlobCompressorVersion): String =
      """
      [blob-compression]
      blob-size-limit = 102_400 # 100KB
      handler-polling-interval = "PT1S"
      # default batches limit is  aggregation-proofs-limit -1
      # batches-limit must be less than or equal to aggregation-proofs-limit-1
      batches-limit = 1
      blob-compressor-version = "${version.name}"
      """.trimIndent()

    @JvmStatic
    fun blobCompressionVersionTestCases(): Stream<Arguments> = Stream.of(
      Arguments.of(BlobCompressorVersion.V2, ShnarfCalculatorVersion.V1_2),
      Arguments.of(BlobCompressorVersion.V3, ShnarfCalculatorVersion.V3),
      Arguments.of(BlobCompressorVersion.V4, ShnarfCalculatorVersion.V3),
    )
  }

  data class WrapperConfig(
    val conflation: ConflationToml = ConflationToml(),
  )

  data class BlobCompressionWrapperConfig(
    val blobCompression: ConflationToml.BlobCompressionToml = ConflationToml.BlobCompressionToml(),
  )

  @Test
  fun `should parse conflation toml configs - full`() {
    assertThat(
      parseConfig<WrapperConfig>(toml).conflation,
    )
      .isEqualTo(config)
  }

  @Test
  fun `should parse conflation toml configs - minimal`() {
    assertThat(
      parseConfig<WrapperConfig>(tomlMinimal).conflation,
    )
      .isEqualTo(configMinimal)
  }

  @ParameterizedTest(name = "compressor {0} should use calculator {1}")
  @MethodSource("blobCompressionVersionTestCases")
  fun `should parse and reify blob compression toml configs with correct shnarf calculator version`(
    blobCompressorVersion: BlobCompressorVersion,
    expectedShnarfCalculatorVersion: ShnarfCalculatorVersion,
  ) {
    val toml = blobCompressionToml(blobCompressorVersion)
    val expectedBlobCompression = ConflationConfig.BlobCompression(
      blobSizeLimit = 102_400U,
      handlerPollingInterval = 1.seconds,
      batchesLimit = 1u,
      blobCompressorVersion = blobCompressorVersion,
    )

    val reifiedBlobCompression = parseConfig<BlobCompressionWrapperConfig>(toml).blobCompression.reified()

    assertThat(reifiedBlobCompression).isEqualTo(expectedBlobCompression)
    assertThat(reifiedBlobCompression.shnarfCalculatorVersion).isEqualTo(expectedShnarfCalculatorVersion)
  }

  @Test
  fun `should reify riscvStartingBlockTimestampInclusive into domain config`() {
    val domainConfig = config.reified(
      defaults = DefaultsToml(),
      tracesCountersLimitsV5 = TracesCountersV5.EMPTY_TRACES_COUNT,
    )
    assertThat(domainConfig.l2EngineEndpoint).isEqualTo("http://l2-node-1:8550".toURL())
    assertThat(domainConfig.riscvStartingBlockTimestampInclusive)
      .isEqualTo(Instant.fromEpochSeconds(1758083131))
    assertThat(domainConfig.blocksLimit).isEqualTo(2u)
    assertThat(domainConfig.l2Executions)
      .isEqualTo(
        ConflationConfig.L2Executions(
          blocksLimit = 3u,
          uncompressedDataLimit = 1_048_576UL,
          gasLimit = 60_000_000UL,
          txCountLimit = 1_000UL,
        ),
      )

    val domainConfigMinimal = configMinimal.copy(l2Endpoint = "http://l2-node:8545".toURL()).reified(
      defaults = DefaultsToml(),
      tracesCountersLimitsV5 = TracesCountersV5.EMPTY_TRACES_COUNT,
    )
    assertThat(domainConfigMinimal.riscvStartingBlockTimestampInclusive).isNull()
    assertThat(domainConfigMinimal.l2Executions).isNull()
    assertThat(domainConfigMinimal.l2EngineEndpoint).isNull()
  }

  @Test
  fun `should parse and reify the rollup section`() {
    val toml =
      """
      [conflation.rollup]
      da-codec = "fake-v1"
      polling-interval = "PT2S"
      max-conflations-to-feed-per-tick = 50
      blob-deadline = "PT10M"
      blob-target-end-blocks = [100, 200]
      conflations-limit = 10
      blocks-limit = 1000
      deadline = "PT30M"
      uncompressed-data-limit = 786432
      gas-limit = 300000000
      tx-count-limit = 10000
      """.trimIndent()

    val rollup = parseConfig<WrapperConfig>(toml).conflation.rollup!!.reified()

    assertThat(rollup).isEqualTo(
      ConflationConfig.Rollup(
        daCodec = "fake-v1",
        pollingInterval = 2.seconds,
        maxConflationsToFeedPerTick = 50u,
        blobDeadline = 10.minutes,
        blobTargetEndBlocks = setOf(100UL, 200UL),
        conflationsLimit = 10u,
        blocksLimit = 1000u,
        deadline = 30.minutes,
        uncompressedDataLimit = 786432UL,
        gasLimit = 300000000UL,
        txCountLimit = 10000UL,
      ),
    )
  }

  @Test
  fun `should default the rollup section to the real codec without limits`() {
    val toml =
      """
      [conflation.rollup]
      """.trimIndent()

    assertThat(parseConfig<WrapperConfig>(toml).conflation.rollup!!.reified())
      .isEqualTo(ConflationConfig.Rollup(daCodec = "v0.1.0"))
    assertThat(parseConfig<WrapperConfig>("[conflation]").conflation.rollup).isNull()
  }

  @Test
  fun `should reject a rollup section that feeds no conflations per tick`() {
    val toml =
      """
      [conflation.rollup]
      max-conflations-to-feed-per-tick = 0
      """.trimIndent()

    assertThrows<IllegalArgumentException> {
      parseConfig<WrapperConfig>(toml).conflation.rollup!!.reified()
    }
  }

  @Test
  fun `should parse and reify the rollup aggregation section`() {
    val toml =
      """
      [conflation.rollup]
      [conflation.rollup-aggregation]
      polling-interval = "PT2S"
      rollups-limit = 64
      blocks-limit = 30000
      deadline = "PT2H"
      wait-for-no-l2-activity-to-trigger-aggregation = true
      """.trimIndent()

    val rollupAggregation = parseConfig<WrapperConfig>(toml).conflation.rollupAggregation!!.reified()

    assertThat(rollupAggregation).isEqualTo(
      ConflationConfig.RollupAggregation(
        pollingInterval = 2.seconds,
        rollupsLimit = 64u,
        blocksLimit = 30_000u,
        deadline = 120.minutes,
        waitForNoL2ActivityToTriggerAggregation = true,
      ),
    )
  }

  @Test
  fun `should default the rollup aggregation section to the spec limits without a deadline`() {
    val toml =
      """
      [conflation.rollup]
      [conflation.rollup-aggregation]
      """.trimIndent()

    assertThat(parseConfig<WrapperConfig>(toml).conflation.rollupAggregation!!.reified()).isEqualTo(
      ConflationConfig.RollupAggregation(
        pollingInterval = 1.seconds,
        rollupsLimit = 1024u,
        blocksLimit = 65_535u,
        deadline = null,
        waitForNoL2ActivityToTriggerAggregation = false,
      ),
    )
    assertThat(parseConfig<WrapperConfig>("[conflation.rollup]").conflation.rollupAggregation).isNull()
  }

  @Test
  fun `should reject a rollup aggregation section without a rollup section`() {
    val toml =
      """
      [conflation.rollup-aggregation]
      """.trimIndent()

    val error = assertThrows<ConfigException> { parseConfig<WrapperConfig>(toml) }

    assertThat(error.message).contains("conflation.rollup-aggregation requires conflation.rollup")
  }

  @ParameterizedTest
  @MethodSource("blocksLimitsOutOfOrder")
  fun `should reject blocks limits out of order`(toml: String, expectedMessage: String) {
    assertThat(assertThrows<ConfigException> { parseConfig<WrapperConfig>(toml) }.message).contains(expectedMessage)
  }

  @Test
  fun `should accept equal blocks limits`() {
    val toml =
      """
      [conflation.l2-executions]
      blocks-limit = 100
      [conflation.rollup]
      blocks-limit = 100
      [conflation.rollup-aggregation]
      blocks-limit = 100
      """.trimIndent()

    assertThat(parseConfig<WrapperConfig>(toml).conflation.rollupAggregation!!.blocksLimit).isEqualTo(100u)
  }

  @Test
  fun `should fall back to the rollup aggregation blocks limit for the rollup and the batch blocks limits`() {
    val toml =
      """
      [conflation.l2-executions]
      gas-limit = 60000000
      [conflation.rollup]
      [conflation.rollup-aggregation]
      blocks-limit = 1000
      """.trimIndent()

    val conflation = parseConfig<WrapperConfig>(toml).conflation
    val rollup = conflation.rollup!!.reified(conflation.rollupAggregation)
    assertThat(rollup.blocksLimit).isEqualTo(1000u)
    assertThat(conflation.l2Executions!!.reified(rollup).blocksLimit).isEqualTo(1000u)
    assertThat(conflation.rollup.reified().blocksLimit).isNull()
  }

  @Test
  fun `should fall back to the rollup blocks limit for the batch blocks limit`() {
    val toml =
      """
      [conflation.l2-executions]
      gas-limit = 60000000
      [conflation.rollup]
      blocks-limit = 10
      [conflation.rollup-aggregation]
      blocks-limit = 1000
      """.trimIndent()

    val conflation = parseConfig<WrapperConfig>(toml).conflation
    val rollup = conflation.rollup!!.reified(conflation.rollupAggregation)
    assertThat(rollup.blocksLimit).isEqualTo(10u)
    assertThat(conflation.l2Executions!!.reified(rollup).blocksLimit).isEqualTo(10u)
  }

  @ParameterizedTest
  @MethodSource("invalidRollupAggregationSettings")
  fun `should reject an invalid rollup aggregation setting`(setting: String, expectedMessage: String) {
    val toml =
      """
      [conflation.rollup]
      [conflation.rollup-aggregation]
      $setting
      """.trimIndent()

    val error = assertThrows<IllegalArgumentException> {
      parseConfig<WrapperConfig>(toml).conflation.rollupAggregation!!.reified()
    }

    assertThat(error.message).isEqualTo(expectedMessage)
  }

  @Test
  fun `should take the batch limits from the rollup when the RISC-V cutover is set without an l2 executions section`() {
    val domainConfig = configMinimal.copy(
      l2Endpoint = "http://l2-node:8545".toURL(),
      riscvStartingBlockTimestampInclusive = Instant.fromEpochSeconds(1758083131),
      rollup = parseConfig<WrapperConfig>("[conflation.rollup]\ngas-limit = 300000000").conflation.rollup,
    ).reified(defaults = DefaultsToml(), tracesCountersLimitsV5 = TracesCountersV5.EMPTY_TRACES_COUNT)

    assertThat(domainConfig.l2Executions).isEqualTo(ConflationConfig.L2Executions(gasLimit = 300_000_000UL))
  }

  @Test
  fun `should reject the RISC-V cutover without an l2 executions section or a rollup limit`() {
    val error = assertThrows<IllegalArgumentException> {
      configMinimal.copy(
        l2Endpoint = "http://l2-node:8545".toURL(),
        riscvStartingBlockTimestampInclusive = Instant.fromEpochSeconds(1758083131),
      ).reified(defaults = DefaultsToml(), tracesCountersLimitsV5 = TracesCountersV5.EMPTY_TRACES_COUNT)
    }

    assertThat(error.message).startsWith("at least one of blocksLimit")
  }

  @Test
  fun `should parse and reify the l2 executions section`() {
    val toml =
      """
      [conflation.l2-executions]
      blocks-limit = 5
      deadline = "PT6S"
      """.trimIndent()

    assertThat(parseConfig<WrapperConfig>(toml).conflation.l2Executions!!.reified(rollup = null))
      .isEqualTo(ConflationConfig.L2Executions(blocksLimit = 5u, deadline = 6.seconds))
  }

  @Test
  fun `should accept an l2 executions section with only a data limit`() {
    val toml =
      """
      [conflation.l2-executions]
      uncompressed-data-limit = 1048576
      """.trimIndent()

    assertThat(parseConfig<WrapperConfig>(toml).conflation.l2Executions!!.reified(rollup = null))
      .isEqualTo(ConflationConfig.L2Executions(uncompressedDataLimit = 1_048_576UL))
  }

  @Test
  fun `should accept an l2 executions section with only a deadline`() {
    val toml =
      """
      [conflation.l2-executions]
      deadline = "PT6S"
      """.trimIndent()

    assertThat(parseConfig<WrapperConfig>(toml).conflation.l2Executions!!.reified(rollup = null))
      .isEqualTo(ConflationConfig.L2Executions(deadline = 6.seconds))
  }

  @ParameterizedTest
  @MethodSource("invalidL2ExecutionsSettings")
  fun `should reject an invalid l2 executions setting`(settings: String, expectedMessage: String) {
    val toml =
      """
      [conflation.l2-executions]
      $settings
      """.trimIndent()

    val error = assertThrows<IllegalArgumentException> {
      parseConfig<WrapperConfig>(toml).conflation.l2Executions!!.reified(rollup = null)
    }

    assertThat(error.message).isEqualTo(expectedMessage)
  }

  @Test
  fun `should fall back to the rollup limits for the l2 executions limits left unset`() {
    val toml =
      """
      [conflation.l2-executions]
      blocks-limit = 2
      gas-limit = 60000000
      [conflation.rollup]
      uncompressed-data-limit = 4194304
      gas-limit = 300000000
      tx-count-limit = 10000
      """.trimIndent()

    val conflation = parseConfig<WrapperConfig>(toml).conflation
    assertThat(conflation.l2Executions!!.reified(conflation.rollup!!.reified()))
      .isEqualTo(
        ConflationConfig.L2Executions(
          blocksLimit = 2u,
          uncompressedDataLimit = 4_194_304UL,
          gasLimit = 60_000_000UL,
          txCountLimit = 10_000UL,
        ),
      )
  }

  @Test
  fun `should accept an empty l2 executions section when a rollup limit is set`() {
    val toml =
      """
      [conflation.l2-executions]
      [conflation.rollup]
      gas-limit = 300000000
      """.trimIndent()

    val conflation = parseConfig<WrapperConfig>(toml).conflation
    assertThat(conflation.l2Executions!!.reified(conflation.rollup!!.reified()))
      .isEqualTo(ConflationConfig.L2Executions(gasLimit = 300_000_000UL))
  }

  @ParameterizedTest
  @ValueSource(strings = ["uncompressed-data-limit", "gas-limit", "tx-count-limit"])
  fun `should reject a rollup limit below the l2 executions limit`(key: String) {
    val toml =
      """
      [conflation.l2-executions]
      $key = 1000
      [conflation.rollup]
      $key = 999
      """.trimIndent()

    assertThat(assertThrows<ConfigException> { parseConfig<WrapperConfig>(toml) }.message)
      .contains("conflation.rollup.$key=999 must be >= conflation.l2-executions.$key=1000")
  }

  @ParameterizedTest
  @ValueSource(strings = ["uncompressed-data-limit", "gas-limit", "tx-count-limit"])
  fun `should accept a rollup limit at or above the l2 executions limit`(key: String) {
    val toml =
      """
      [conflation.l2-executions]
      $key = 1000
      [conflation.rollup]
      $key = 1000
      """.trimIndent()

    assertThat(parseConfig<WrapperConfig>(toml).conflation.rollup).isNotNull()
  }

  @Test
  fun `should throw when proofsLimit and batchesLimit constraint is violated `() {
    val toml1 =
      """
      [conflation.proof-aggregation]
      proofs-limit = 0
      """.trimIndent()
    val toml2 =
      """
      [conflation.blob-compression]
      batches-limit = 3
      [conflation.proof-aggregation]
      proofs-limit = 3
      """.trimIndent()
    val toml3 =
      """
      [conflation.blob-compression]
      batches-limit = 4
      [conflation.proof-aggregation]
      proofs-limit = 3
      """.trimIndent()
    for (toml in listOf(toml1, toml2, toml3)) {
      assertThrows<ConfigException>(
        "Aggregation proofsLimit must be greater than or equal to Blobs batchesLimit + 1",
      ) {
        parseConfig<WrapperConfig>(toml)
      }
    }
  }

  @Test
  fun `should parse and reify the past forks`() {
    val toml =
      """
      [conflation]
      past-forks = [
        { activation-timestamp = "2027-01-01T00:00:00Z", system-contracts = { BEACON_ROOTS_ADDRESS = "0x01", HISTORY_STORAGE_ADDRESS = "0x02" } },
      ]
      """.trimIndent()
    val pastForks = parseConfig<WrapperConfig>(toml).conflation.pastForks
    val domainConfig = config.copy(pastForks = pastForks)
      .reified(defaults = DefaultsToml(), tracesCountersLimitsV5 = TracesCountersV5.EMPTY_TRACES_COUNT)

    assertThat(domainConfig.pastForks).containsExactly(
      ConflationConfig.PastFork(
        activationTimestamp = Instant.parse("2027-01-01T00:00:00Z"),
        systemContracts = mapOf("BEACON_ROOTS_ADDRESS" to "0x01", "HISTORY_STORAGE_ADDRESS" to "0x02"),
      ),
    )
  }
}
