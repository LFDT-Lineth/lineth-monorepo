package lineth.coordinator.app

import io.vertx.core.Vertx
import linea.ethapi.EthApiClient
import linea.ethapi.FakeEthApiClient
import lineth.conflation.calculators.BlobTriggerCalculatorByHardForkTimestamp
import lineth.conflation.calculators.BlobTriggerCalculatorByTargetBlockNumbers
import lineth.coordinator.app.conflation.ConflationAppHelper.awaitLastPreRiscvBlockFinalized
import lineth.coordinator.app.conflation.ConflationAppHelper.rollupBlobTriggers
import lineth.coordinator.app.conflation.ConflationAppHelper.validateRiscvRollupTransition
import lineth.coordinator.config.v2.ConflationConfig
import org.assertj.core.api.Assertions.assertThat
import org.assertj.core.api.Assertions.assertThatThrownBy
import org.awaitility.Awaitility.await
import org.junit.jupiter.api.AfterEach
import org.junit.jupiter.api.Test
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicInteger
import java.util.concurrent.atomic.AtomicLong
import kotlin.time.Duration.Companion.milliseconds
import kotlin.time.Duration.Companion.seconds
import kotlin.time.Instant
import kotlin.time.toJavaDuration

class RiscvRollupStageWiringTest {
  private val genesisTime = Instant.parse("2026-10-01T00:00:00Z")
  private val cutoverBlock = 100UL
  private val cutover = timestampOf(cutoverBlock)
  private val vertx = Vertx.vertx()

  @AfterEach
  fun tearDown() {
    vertx.close().toCompletionStage().toCompletableFuture().get()
  }

  private fun timestampOf(blockNumber: ULong): Instant = Instant.fromEpochSeconds(
    genesisTime.epochSeconds + blockNumber.toLong(),
  )

  /** An L2 chain whose block n has timestamp genesis + n seconds, up to [headBlock]. */
  private fun l2Chain(headBlock: ULong): EthApiClient =
    FakeEthApiClient(genesisTimestamp = genesisTime, blockTime = 1.seconds).also { it.setLatestBlockTag(headBlock) }

  @Test
  fun `waiting completes once L1 finalizes the last pre-RISC-V block`() {
    val latestFinalized = AtomicLong(50)
    val polls = AtomicInteger(0)
    val finalized = awaitLastPreRiscvBlockFinalized(
      vertx = vertx,
      pollingInterval = 10.milliseconds,
      riscvCutoverTimestamp = cutover,
      latestL1FinalizedBlock = {
        polls.incrementAndGet()
        latestFinalized.get().toULong()
      },
      l2EthClient = l2Chain(200UL),
    )

    // A second poll proves the wait retried after seeing an earlier L1 finalized block, rather than finishing or
    // stopping; advancing L1 before any poll would let the wait succeed on its first read.
    await().atMost(5.seconds.toJavaDuration()).until { polls.get() >= 2 }
    assertThat(finalized).isNotDone()

    latestFinalized.set((cutoverBlock - 1UL).toLong())
    assertThat(finalized.get(5, TimeUnit.SECONDS).block).isEqualTo(cutoverBlock - 1UL)
  }

  @Test
  fun `finding a finalized RISC-V block while waiting for the last pre-RISC-V block is an error`() {
    val finalized = awaitLastPreRiscvBlockFinalized(
      vertx = vertx,
      pollingInterval = 10.milliseconds,
      riscvCutoverTimestamp = cutover,
      latestL1FinalizedBlock = { cutoverBlock + 1UL },
      l2EthClient = l2Chain(200UL),
    )

    assertThatThrownBy { finalized.get(5, TimeUnit.SECONDS) }
      .hasMessageContaining("expected L1 to finalize the last pre-RISC-V block")
  }

  private fun validate(
    rollupConfigured: Boolean = true,
    dbSchemaVersion: Int = 5,
    riscvCutoverConfigured: Boolean = true,
    riscvCutoverCrossed: Boolean = true,
    waitTargetBlockL1Finalization: Boolean = false,
  ) = validateRiscvRollupTransition(
    rollupConfigured = rollupConfigured,
    dbSchemaVersion = dbSchemaVersion,
    riscvCutoverConfigured = riscvCutoverConfigured,
    riscvCutoverCrossed = riscvCutoverCrossed,
    waitTargetBlockL1Finalization = waitTargetBlockL1Finalization,
  )

  @Test
  fun `without a rollup stage nothing is required`() {
    validate(rollupConfigured = false, dbSchemaVersion = 4, riscvCutoverConfigured = false, riscvCutoverCrossed = false)
  }

  @Test
  fun `a rollup stage past the cutover needs no L1 finalization wait`() {
    validate(riscvCutoverCrossed = true, waitTargetBlockL1Finalization = false)
  }

  @Test
  fun `a rollup stage before the cutover requires the L1 finalization wait`() {
    validate(riscvCutoverCrossed = false, waitTargetBlockL1Finalization = true)
    assertThatThrownBy { validate(riscvCutoverCrossed = false, waitTargetBlockL1Finalization = false) }
      .hasMessageContaining("wait-target-block-l1-finalization=true")
  }

  @Test
  fun `a rollup stage requires the RISC-V cutover config`() {
    assertThatThrownBy {
      validate(riscvCutoverConfigured = false, riscvCutoverCrossed = false, waitTargetBlockL1Finalization = true)
    }.hasMessageContaining("riscv-starting-block-timestamp-inclusive")
  }

  @Test
  fun `a rollup stage requires DB schema 5`() {
    assertThatThrownBy { validate(dbSchemaVersion = 4) }
      .hasMessageContaining("conflation.rollup requires database.schema-version >= 5")
  }

  @Test
  fun `the rollup stage flushes blobs at hard forks only when hard forks are configured`() {
    val config = ConflationConfig.Rollup(blobTargetEndBlocks = setOf(10UL))

    assertThat(rollupBlobTriggers(config, timestampBasedHardForks = emptyList()))
      .singleElement().isInstanceOf(BlobTriggerCalculatorByTargetBlockNumbers::class.java)
    assertThat(rollupBlobTriggers(config, timestampBasedHardForks = listOf(cutover)))
      .hasExactlyElementsOfTypes(
        BlobTriggerCalculatorByTargetBlockNumbers::class.java,
        BlobTriggerCalculatorByHardForkTimestamp::class.java,
      )
  }
}
