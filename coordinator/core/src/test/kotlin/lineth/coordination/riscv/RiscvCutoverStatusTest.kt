package lineth.coordination.riscv

import linea.ethapi.FakeEthApiClient
import org.assertj.core.api.Assertions.assertThat
import org.junit.jupiter.api.Test
import kotlin.time.Duration.Companion.seconds
import kotlin.time.Instant

class RiscvCutoverStatusTest {
  private val genesisTime = Instant.parse("2026-10-01T00:00:00Z")

  /** Block n has timestamp genesis + n seconds; the cutover is at block [cutoverBlock]. */
  private fun status(
    lastFinalizedBlock: ULong,
    cutoverBlock: ULong = 100UL,
    headBlock: ULong = 200UL,
  ): RiscvCutoverStatus =
    RiscvCutoverStatus.resolve(
      lastFinalizedBlock = lastFinalizedBlock,
      lastFinalizedBlockTimestamp = genesisTime + lastFinalizedBlock.toInt().seconds,
      riscvCutoverTimestamp = genesisTime + cutoverBlock.toInt().seconds,
      l2EthClient = FakeEthApiClient(genesisTimestamp = genesisTime, blockTime = 1.seconds)
        .also { it.setLatestBlockTag(headBlock) },
    ).get()

  @Test
  fun `before the last pre-RISC-V block the cutover is not reached`() {
    assertThat(status(98UL)).isEqualTo(RiscvCutoverStatus.NotReached)
  }

  @Test
  fun `the last pre-RISC-V block is recognised by the next block being at or after the cutover`() {
    assertThat(status(99UL)).isEqualTo(RiscvCutoverStatus.LastPreRiscvBlockFinalized(99UL))
  }

  @Test
  fun `the last pre-RISC-V block is not recognised while the cutover block does not exist yet`() {
    assertThat(status(99UL, headBlock = 99UL)).isEqualTo(RiscvCutoverStatus.NotReached)
  }

  @Test
  fun `a finalized block at or after the cutover is a RISC-V block`() {
    assertThat(status(100UL)).isEqualTo(RiscvCutoverStatus.RiscvBlockFinalized(100UL))
    assertThat(status(150UL)).isEqualTo(RiscvCutoverStatus.RiscvBlockFinalized(150UL))
  }

  @Test
  fun `the genesis block of a chain that is RISC-V from genesis counts as the last pre-RISC-V block`() {
    assertThat(status(0UL, cutoverBlock = 0UL)).isEqualTo(RiscvCutoverStatus.LastPreRiscvBlockFinalized(0UL))
  }
}
