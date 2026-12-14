package linea.contract.l1

import linea.kotlin.zeroHash32
import org.assertj.core.api.Assertions.assertThat
import org.assertj.core.api.Assertions.assertThatThrownBy
import org.junit.jupiter.api.BeforeEach
import org.junit.jupiter.api.Test
import kotlin.random.Random
import kotlin.time.Duration.Companion.seconds
import kotlin.time.Instant

class FakeLinethRollupSmartContractClientTest {
  private val genesisTimestamp = Instant.parse("2026-01-01T00:00:00Z")
  private val finalizedState = LinethRollupFinalizedState(
    blockNumber = 10UL,
    blockTimestamp = genesisTimestamp.plus(10.seconds),
    messageNumber = 5UL,
    forcedTransactionNumber = 3UL,
  )
  private val endDataRollingHash = Random.nextBytes(32)

  private lateinit var l1Contract: FakeLinethRollupSmartContractClientReadOnly
  private lateinit var client: FakeLinethRollupSmartContractClient

  @BeforeEach
  fun beforeEach() {
    l1Contract = FakeLinethRollupSmartContractClientReadOnly()
    l1Contract.setFinalizedBlock(number = 10UL, timestamp = finalizedState.blockTimestamp)
    l1Contract.finalizedStateProvider.l1FinalizedState = finalizedState
    l1Contract.storeDataRollingHash(endDataRollingHash)
    client = FakeLinethRollupSmartContractClient(l1Contract)
  }

  private fun finalization(
    endBlockNumber: ULong = 20UL,
    lastFinalizedTimestamp: Instant = finalizedState.blockTimestamp,
    lastFinalizedL1RollingHashMessageNumber: ULong = finalizedState.messageNumber,
    l1RollingHashMessageNumber: ULong = 9UL,
  ) = FinalizationDataV5(
    aggregatedProof = Random.nextBytes(64),
    proofType = 1u,
    parentBlockHash = Random.nextBytes(32),
    endBlockNumber = endBlockNumber,
    lastFinalizedTimestamp = lastFinalizedTimestamp,
    finalTimestamp = genesisTimestamp.plus(endBlockNumber.toLong().seconds),
    lastFinalizedL1RollingHash = zeroHash32(),
    l1RollingHash = Random.nextBytes(32),
    lastFinalizedL1RollingHashMessageNumber = lastFinalizedL1RollingHashMessageNumber,
    l1RollingHashMessageNumber = l1RollingHashMessageNumber,
    l2MerkleTreesDepth = 5u,
    lastFinalizedForcedTransactionNumber = finalizedState.forcedTransactionNumber,
    finalForcedTransactionNumber = 4UL,
    lastFinalizedForcedTransactionRollingHash = zeroHash32(),
    finalBlockHash = Random.nextBytes(32),
    parentDataRollingHash = Random.nextBytes(32),
    endDataRollingHash = endDataRollingHash,
    startOffset = 0UL,
    endOffset = 1000UL,
    l2MerkleRoots = emptyList(),
    filteredAddresses = emptyList(),
    verifierKeys = emptyList(),
    l2MessagingBlocksOffsets = ByteArray(0),
  )

  @Test
  fun `finalizeBlocksV9 updates the finalized state and the nonce`() {
    client.finalizeBlocksV9(finalization(l1RollingHashMessageNumber = 9UL), gasPriceCaps = null).get()

    assertThat(l1Contract.finalizedL2BlockNumber().get()).isEqualTo(20UL)
    assertThat(l1Contract.finalizedStateProvider.l1FinalizedState).isEqualTo(
      LinethRollupFinalizedState(
        blockNumber = 20UL,
        blockTimestamp = genesisTimestamp.plus(20.seconds),
        messageNumber = 9UL,
        forcedTransactionNumber = 4UL,
      ),
    )
    assertThat(client.finalizeBlocksV9Calls).hasSize(1)
    assertThat(client.currentNonce()).isEqualTo(1UL)
  }

  @Test
  fun `finalizeBlocksV9 keeps the stored message number when the finalization has none`() {
    client.finalizeBlocksV9(finalization(l1RollingHashMessageNumber = 0UL), gasPriceCaps = null).get()

    assertThat(l1Contract.finalizedStateProvider.l1FinalizedState.messageNumber).isEqualTo(5UL)
    assertThat(l1Contract.finalizedStateProvider.l1FinalizedState.blockNumber).isEqualTo(20UL)
  }

  @Test
  fun `finalizeBlocksV9 fails the future, and records nothing, when the end block does not follow the finalized one`() {
    val rejected = client.finalizeBlocksV9(finalization(endBlockNumber = 10UL), gasPriceCaps = null)

    assertThatThrownBy { rejected.get() }.hasMessageContaining("endBlockNumber=10 must be greater than")
    assertNothingFinalized()
  }

  @Test
  fun `finalizeBlocksV9 fails the future, and records nothing, when the last finalized state is not the stored one`() {
    val wrongTimestamp = client.finalizeBlocksV9(
      finalization(lastFinalizedTimestamp = genesisTimestamp),
      gasPriceCaps = null,
    )
    val wrongMessageNumber = client.finalizeBlocksV9(
      finalization(lastFinalizedL1RollingHashMessageNumber = 4UL),
      gasPriceCaps = null,
    )

    assertThatThrownBy { wrongTimestamp.get() }.hasMessageContaining("lastFinalizedTimestamp")
    assertThatThrownBy { wrongMessageNumber.get() }.hasMessageContaining("lastFinalizedL1RollingHashMessageNumber=4")
    assertNothingFinalized()
  }

  @Test
  fun `finalizeBlocksV9 fails the future, and records nothing, when the end data rolling hash is not on L1`() {
    val rejected = client.finalizeBlocksV9(
      finalization().copy(endDataRollingHash = Random.nextBytes(32)),
      gasPriceCaps = null,
    )

    assertThatThrownBy { rejected.get() }.hasMessageContaining("was not submitted")
    assertNothingFinalized()
  }

  private fun assertNothingFinalized() {
    assertThat(client.finalizeBlocksV9Calls).isEmpty()
    assertThat(client.currentNonce()).isEqualTo(0UL)
    assertThat(l1Contract.finalizedL2BlockNumber().get()).isEqualTo(10UL)
    assertThat(l1Contract.finalizedStateProvider.l1FinalizedState).isEqualTo(finalizedState)
  }
}
