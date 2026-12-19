package lineth.coordinator.app.conflation

import linea.contract.l1.FakeLinethRollupSmartContractClientReadOnly
import linea.contract.l1.LinethSmartContractClientReadOnly
import linea.domain.BlockParameter
import linea.ethapi.FakeEthApiClient
import lineth.coordination.riscv.RiscvCutoverStatus
import org.assertj.core.api.Assertions.assertThat
import org.assertj.core.api.Assertions.assertThatThrownBy
import org.junit.jupiter.api.Test
import tech.pegasys.teku.infrastructure.async.SafeFuture
import java.util.concurrent.CopyOnWriteArrayList
import kotlin.time.Duration.Companion.seconds
import kotlin.time.Instant

class L1FinalizedGenesisDataRollingHashProviderTest {
  private val genesisTime = Instant.parse("2026-10-01T00:00:00Z")
  private val contractClient = FakeLinethRollupSmartContractClientReadOnly().also {
    it.setFinalizedBlock(99UL)
    it.currentDataRollingHash = ByteArray(32) { 0x22 }
  }

  /** The cutover status of an L2 chain whose block n has timestamp genesis + n seconds, with the cutover at 100. */
  private fun lastPreRiscvBlockFinalized(block: ULong): RiscvCutoverStatus.LastPreRiscvBlockFinalized =
    RiscvCutoverStatus.resolve(
      lastFinalizedBlock = block,
      lastFinalizedBlockTimestamp = genesisTime + block.toInt().seconds,
      riscvCutoverTimestamp = genesisTime + (block + 1UL).toInt().seconds,
      l2EthClient = FakeEthApiClient(genesisTimestamp = genesisTime, blockTime = 1.seconds)
        .also { it.setLatestBlockTag(200UL) },
    ).get() as RiscvCutoverStatus.LastPreRiscvBlockFinalized

  @Test
  fun `the data rolling hash L1 finalized with the last pre-RISC-V block is returned`() {
    val provider = provider(contractClient, lastPreRiscvBlockFinalized(99UL))

    assertThat(provider.getGenesisDataRollingHash().get()).isEqualTo(ByteArray(32) { 0x22 })
  }

  @Test
  fun `a data rolling hash L1 finalized with another block is rejected`() {
    val provider = provider(contractClient, lastPreRiscvBlockFinalized(98UL))

    assertThatThrownBy { provider.getGenesisDataRollingHash().get() }
      .hasMessageContaining("expected=98 before=99 after=99")
  }

  @Test
  fun `every L1 read is at the configured block tag`() {
    val readTags = CopyOnWriteArrayList<BlockParameter>()
    val recordingClient = object : LinethSmartContractClientReadOnly by contractClient {
      override fun finalizedL2BlockNumber(blockParameter: BlockParameter): SafeFuture<ULong> =
        contractClient.finalizedL2BlockNumber(blockParameter).also { readTags += blockParameter }

      override fun currentDataRollingHash(blockParameter: BlockParameter): SafeFuture<ByteArray> =
        contractClient.currentDataRollingHash(blockParameter).also { readTags += blockParameter }
    }

    provider(recordingClient, lastPreRiscvBlockFinalized(99UL), BlockParameter.Tag.FINALIZED)
      .getGenesisDataRollingHash().get()

    assertThat(readTags).containsExactly(
      BlockParameter.Tag.FINALIZED,
      BlockParameter.Tag.FINALIZED,
      BlockParameter.Tag.FINALIZED,
    )
  }

  private fun provider(
    contractClient: LinethSmartContractClientReadOnly,
    cutover: RiscvCutoverStatus.LastPreRiscvBlockFinalized,
    l1QueryBlockTag: BlockParameter = BlockParameter.Tag.LATEST,
  ) = L1FinalizedGenesisDataRollingHashProvider(
    contractClient = contractClient,
    cutover = cutover,
    l1QueryBlockTag = l1QueryBlockTag,
  )
}
