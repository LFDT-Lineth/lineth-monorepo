package linea.contract.l1

import io.vertx.core.Vertx
import linea.contract.events.FactoryFinalizedStateUpdatedEvent
import linea.domain.BlockParameter
import linea.domain.toBlockParameter
import linea.ethapi.EthLogsSearcherImpl
import linea.ethapi.FakeEthApiClient
import linea.kotlin.encodeHex
import lineth.vertx.vertxTestOptions
import net.consensys.FakeFixedClock
import org.assertj.core.api.Assertions.assertThat
import org.assertj.core.api.Assertions.assertThatThrownBy
import org.junit.jupiter.api.AfterEach
import org.junit.jupiter.api.BeforeEach
import org.junit.jupiter.api.Test
import org.mockito.kotlin.any
import org.mockito.kotlin.doReturn
import org.mockito.kotlin.mock
import org.mockito.kotlin.whenever
import org.web3j.abi.FunctionEncoder
import org.web3j.abi.TypeEncoder
import org.web3j.abi.datatypes.Function
import org.web3j.abi.datatypes.generated.Uint256
import org.web3j.protocol.Web3j
import org.web3j.protocol.core.DefaultBlockParameter
import org.web3j.protocol.core.DefaultBlockParameterNumber
import org.web3j.protocol.core.Request
import org.web3j.protocol.core.Response
import org.web3j.protocol.core.methods.request.Transaction
import org.web3j.protocol.core.methods.response.EthBlock
import org.web3j.protocol.core.methods.response.EthCall
import tech.pegasys.teku.infrastructure.async.SafeFuture
import java.util.concurrent.CompletableFuture
import kotlin.time.Duration.Companion.seconds
import kotlin.time.Instant

class Web3JLinethRollupSmartContractClientReadOnlyTest {
  private val contractAddress = "0x" + "aa".repeat(20)
  private lateinit var vertx: Vertx
  private lateinit var l1Client: FakeEthApiClient
  private lateinit var client: Web3JLinethRollupSmartContractClientReadOnly

  @BeforeEach
  fun setUp() {
    vertx = Vertx.vertx(vertxTestOptions)
    l1Client = FakeEthApiClient()
    client = Web3JLinethRollupSmartContractClientReadOnly(
      web3j = mock<Web3j>(), // not used by findFinalizedStateEvent
      contractAddress = contractAddress,
      ethLogsSearcher = EthLogsSearcherImpl(vertx = vertx, ethApiClient = l1Client),
      // deliberately small so the search spans multiple bounded chunks instead of one query
      l1EventSearchMaxBlockRange = 100u,
    )
  }

  @AfterEach
  fun tearDown() {
    vertx.close()
  }

  @Test
  fun `parseContractVersion maps major version prefixes and rejects unsupported versions`() {
    assertThat(client.parseContractVersion("6.0")).isEqualTo(LinethRollupContractVersion.V6)
    assertThat(client.parseContractVersion("7.1")).isEqualTo(LinethRollupContractVersion.V7)
    assertThat(client.parseContractVersion("8.0")).isEqualTo(LinethRollupContractVersion.V8)
    assertThat(client.parseContractVersion("9.0")).isEqualTo(LinethRollupContractVersion.V9)
    assertThat(client.parseContractVersion("9.0.0-rc.1")).isEqualTo(LinethRollupContractVersion.V9)

    assertThatThrownBy { client.parseContractVersion("5.0") }
      .isInstanceOf(IllegalStateException::class.java)
      .hasMessageContaining("Unsupported contract version: 5.0")
  }

  @Test
  fun `getVersion caches below-latest versions for the refresh interval and short-circuits at latest`() {
    val fakeClock = FakeFixedClock()
    var onChainVersion = LinethRollupContractVersion.V8
    var fetchCount = 0
    val fakeClient = object : Web3JLinethRollupSmartContractClientReadOnly(
      web3j = mock<Web3j>(),
      contractAddress = contractAddress,
      ethLogsSearcher = EthLogsSearcherImpl(vertx = vertx, ethApiClient = l1Client),
      versionRefreshInterval = 30.seconds,
      clock = fakeClock,
    ) {
      override fun fetchSmartContractVersion(
        blockParameter: BlockParameter,
      ): SafeFuture<LinethRollupContractVersion> {
        fetchCount++
        return SafeFuture.completedFuture(onChainVersion)
      }
    }

    // first call fetches and caches
    assertThat(fakeClient.getVersion().get()).isEqualTo(LinethRollupContractVersion.V8)
    assertThat(fetchCount).isEqualTo(1)

    // within the refresh interval: served from cache, no RPC
    fakeClock.advanceBy(29.seconds)
    assertThat(fakeClient.getVersion().get()).isEqualTo(LinethRollupContractVersion.V8)
    assertThat(fetchCount).isEqualTo(1)

    // after the refresh interval: refetches and detects the upgrade
    fakeClock.advanceBy(2.seconds)
    onChainVersion = LinethRollupContractVersion.V9
    assertThat(fakeClient.getVersion().get()).isEqualTo(LinethRollupContractVersion.V9)
    assertThat(fetchCount).isEqualTo(2)

    // at the latest known version: short-circuits forever, even after the interval elapses
    fakeClock.advanceBy(300.seconds)
    assertThat(fakeClient.getVersion().get()).isEqualTo(LinethRollupContractVersion.V9)
    assertThat(fetchCount).isEqualTo(2)
  }

  @Test
  fun `currentDataRollingHash reads with the contract version at the requested block`() {
    val v8Shnarf = ByteArray(32) { 0x08 }
    val v9DataRollingHash = ByteArray(32) { 0x09 }
    val web3j = mock<Web3j>()
    whenever(web3j.ethCall(any(), any())).thenAnswer { invocation ->
      val data = invocation.getArgument<Transaction>(0).data
      val result = when {
        data.startsWith(methodId("currentFinalizedShnarf")) -> v8Shnarf
        data.startsWith(methodId("currentDataRollingHash")) -> v9DataRollingHash
        else -> error("unexpected eth_call data=$data")
      }
      mock<Request<*, EthCall>> { on { send() } doReturn EthCall().apply { this.result = result.encodeHex() } }
    }
    // Upgraded to V9 at LATEST, while the finalized block still runs V8.
    val upgradingClient = object : Web3JLinethRollupSmartContractClientReadOnly(
      web3j = web3j,
      contractAddress = contractAddress,
      ethLogsSearcher = EthLogsSearcherImpl(vertx = vertx, ethApiClient = l1Client),
    ) {
      override fun fetchSmartContractVersion(
        blockParameter: BlockParameter,
      ): SafeFuture<LinethRollupContractVersion> =
        SafeFuture.completedFuture(
          if (blockParameter == BlockParameter.Tag.LATEST) {
            LinethRollupContractVersion.V9
          } else {
            LinethRollupContractVersion.V8
          },
        )
    }

    assertThat(upgradingClient.currentDataRollingHash(BlockParameter.Tag.FINALIZED).get()).isEqualTo(v8Shnarf)
    assertThat(upgradingClient.currentDataRollingHash(BlockParameter.Tag.LATEST).get()).isEqualTo(v9DataRollingHash)
  }

  @Test
  fun `finalized state is read with the contract version at the requested block`() {
    l1Client.setLogs(
      listOf(
        event(l1Block = 1_000UL, l2FinalizedBlockNumber = 100UL, forcedTransactionNumber = 5UL),
        event(l1Block = 3_000UL, l2FinalizedBlockNumber = 200UL, forcedTransactionNumber = 9UL),
      ),
    )
    l1Client.setLatestBlockTag(6_000UL)
    val web3j = mock<Web3j>()
    // only the V8 path's read is answered: the V9 storage getters and eth_getBlockByNumber are not mocked, so a
    // read at a block that still runs V8 fails if the V9 path is taken
    whenever(web3j.ethCall(any(), any())).thenAnswer { invocation ->
      val data = invocation.getArgument<Transaction>(0).data
      require(data.startsWith(methodId("currentL2BlockNumber"))) { "unexpected eth_call data=$data" }
      mock<Request<*, EthCall>> { on { send() } doReturn EthCall().apply { result = uint256Result(200) } }
    }
    // Upgraded to V9 at LATEST, while block 4_000 still runs V8.
    val upgradingClient = object : Web3JLinethRollupSmartContractClientReadOnly(
      web3j = web3j,
      contractAddress = contractAddress,
      ethLogsSearcher = EthLogsSearcherImpl(vertx = vertx, ethApiClient = l1Client),
    ) {
      override fun fetchSmartContractVersion(
        blockParameter: BlockParameter,
      ): SafeFuture<LinethRollupContractVersion> =
        SafeFuture.completedFuture(
          if (blockParameter == BlockParameter.Tag.LATEST) {
            LinethRollupContractVersion.V9
          } else {
            LinethRollupContractVersion.V8
          },
        )
    }
    val v8Block = BlockParameter.BlockNumber(4_000UL)

    assertThat(upgradingClient.getLatestFinalizedState(v8Block).get())
      .extracting({ it.blockNumber }, { it.forcedTransactionNumber })
      .containsExactly(200UL, 9UL)
    assertThat(upgradingClient.getFinalizedStateData(v8Block).get())
      .isEqualTo(FinalizedStateDataProvider.FinalizedStateData(blockNumber = 200UL, forcedTransactionNumber = 9UL))
  }

  private fun uint256Result(value: Long): String = "0x" + TypeEncoder.encode(Uint256(value))

  /**
   * A V9 contract whose finalized state is (10, 1000s, 5, 3) at L1 block 100, and (20, 2000s, 9, 4) at any later block,
   * as if a finalization landed at block 101 while the client was reading.
   */
  private fun v9ClientWithStorage(
    latestL1Block: Long = 100,
    missingGetter: String? = null,
  ): Web3JLinethRollupSmartContractClientReadOnly {
    val web3j = mock<Web3j>()
    whenever(web3j.ethGetBlockByNumber(any(), any())).thenAnswer {
      val block = EthBlock.Block().apply { setNumber("0x" + latestL1Block.toString(16)) }
      mock<Request<*, EthBlock>> {
        on { sendAsync() } doReturn CompletableFuture.completedFuture(EthBlock().apply { result = block })
      }
    }
    whenever(web3j.ethCall(any(), any())).thenAnswer { invocation ->
      val data = invocation.getArgument<Transaction>(0).data
      val atBlock100 = (invocation.getArgument<DefaultBlockParameter>(1) as? DefaultBlockParameterNumber)
        ?.blockNumber == 100.toBigInteger()
      val response = EthCall()
      if (missingGetter != null && data.startsWith(methodId(missingGetter))) {
        response.error = Response.Error(3, "execution reverted")
      } else {
        response.result = uint256Result(
          when {
            data.startsWith(methodId("currentL2BlockNumber")) -> if (atBlock100) 10 else 20
            data.startsWith(methodId("currentFinalizedTimestamp")) -> if (atBlock100) 1000 else 2000
            data.startsWith(methodId("currentFinalizedL1RollingHashMessageNumber")) -> if (atBlock100) 5 else 9
            data.startsWith(methodId("currentFinalizedForcedTransactionNumber")) -> if (atBlock100) 3 else 4
            else -> error("unexpected eth_call data=$data")
          },
        )
      }
      mock<Request<*, EthCall>> { on { send() } doReturn response }
    }
    return object : Web3JLinethRollupSmartContractClientReadOnly(
      web3j = web3j,
      contractAddress = contractAddress,
      ethLogsSearcher = EthLogsSearcherImpl(vertx = vertx, ethApiClient = l1Client),
    ) {
      override fun fetchSmartContractVersion(
        blockParameter: BlockParameter,
      ): SafeFuture<LinethRollupContractVersion> = SafeFuture.completedFuture(LinethRollupContractVersion.V9)
    }
  }

  @Test
  fun `V9 getLatestFinalizedState reads the contract storage, all at the L1 block resolved once`() {
    // no FinalizedStateUpdated event at all on L1 (l1Client has no logs), as on a fresh deployment
    val finalizedState = v9ClientWithStorage(
      latestL1Block = 100,
    ).getLatestFinalizedState(BlockParameter.Tag.LATEST).get()

    assertThat(finalizedState).isEqualTo(
      LinethRollupFinalizedState(
        blockNumber = 10UL,
        blockTimestamp = Instant.fromEpochSeconds(1000),
        messageNumber = 5UL,
        forcedTransactionNumber = 3UL,
      ),
    )
  }

  @Test
  fun `V9 finalized state comes from the event of the last finalized block, not the storage, after an upgrade`() {
    // Upgraded in place from V8: storage still holds the legacy finalized-state hash, whose fragments the storage
    // getters return (here 1000s, 5 and 3), while the last FinalizedStateUpdated event, emitted by V8, holds the state.
    l1Client.setLogs(
      listOf(
        FactoryFinalizedStateUpdatedEvent.createEthLog(
          blockNumber = 50UL,
          contractAddress = contractAddress,
          l2FinalizedBlockNumber = 10UL,
          timestamp = 777UL,
          messageNumber = 4UL,
          forcedTransactionNumber = 2UL,
        ),
      ),
    )
    l1Client.setLatestBlockTag(100UL)
    val client = v9ClientWithStorage(latestL1Block = 100)

    assertThat(client.getLatestFinalizedState(BlockParameter.Tag.LATEST).get()).isEqualTo(
      LinethRollupFinalizedState(
        blockNumber = 10UL,
        blockTimestamp = Instant.fromEpochSeconds(777),
        messageNumber = 4UL,
        forcedTransactionNumber = 2UL,
      ),
    )
    assertThat(client.getFinalizedStateData(BlockParameter.Tag.LATEST).get())
      .isEqualTo(FinalizedStateDataProvider.FinalizedStateData(blockNumber = 10UL, forcedTransactionNumber = 2UL))
  }

  @Test
  fun `V9 getLatestFinalizedState reads at the given block number`() {
    val client = v9ClientWithStorage(latestL1Block = 101)

    assertThat(client.getLatestFinalizedState(BlockParameter.Tag.LATEST).get().blockNumber).isEqualTo(20UL)
    assertThat(client.getLatestFinalizedState(BlockParameter.BlockNumber(100UL)).get().blockNumber).isEqualTo(10UL)
  }

  @Test
  fun `V9 getFinalizedStateData reads the block and forced transaction numbers at the same L1 block`() {
    val finalizedStateData = v9ClientWithStorage(
      latestL1Block = 100,
    ).getFinalizedStateData(BlockParameter.Tag.LATEST).get()

    assertThat(finalizedStateData)
      .isEqualTo(FinalizedStateDataProvider.FinalizedStateData(blockNumber = 10UL, forcedTransactionNumber = 3UL))
  }

  @Test
  fun `V9 getLatestFinalizedState fails when the contract has no finalized state getter`() {
    val client = v9ClientWithStorage(missingGetter = "currentFinalizedTimestamp")

    assertThatThrownBy { client.getLatestFinalizedState(BlockParameter.Tag.LATEST).get() }
      .hasMessageContaining("eth_call currentFinalizedTimestamp() failed")
      .hasMessageContaining("execution reverted")
  }

  private fun methodId(name: String): String = FunctionEncoder.encode(Function(name, emptyList(), emptyList()))

  @Test
  fun `findFinalizedStateEvent locates the event by finalized block number across bounded chunks`() {
    // FinalizedStateUpdated events are sparse across the L1 range; the indexed L2 block number is
    // monotonic with the L1 block, so the binary search must converge on the matching one.
    l1Client.setLogs(
      listOf(
        event(l1Block = 1_000UL, l2FinalizedBlockNumber = 100UL, forcedTransactionNumber = 5UL),
        event(l1Block = 3_000UL, l2FinalizedBlockNumber = 200UL, forcedTransactionNumber = 9UL),
        event(l1Block = 5_000UL, l2FinalizedBlockNumber = 300UL, forcedTransactionNumber = 14UL),
      ),
    )
    l1Client.setLatestBlockTag(6_000UL)

    val result = client.findFinalizedStateEvent(
      upToBlock = BlockParameter.Tag.LATEST,
      finalizedBlockNumber = 200UL,
    ).get()

    assertThat(result).isNotNull
    assertThat(result!!.blockNumber).isEqualTo(200UL)
    assertThat(result.forcedTransactionNumber).isEqualTo(9UL)
  }

  @Test
  fun `findFinalizedStateEvent returns null when no event matches the finalized block number`() {
    l1Client.setLogs(
      listOf(
        event(l1Block = 1_000UL, l2FinalizedBlockNumber = 100UL, forcedTransactionNumber = 5UL),
      ),
    )
    l1Client.setLatestBlockTag(6_000UL)

    val result = client.findFinalizedStateEvent(
      upToBlock = BlockParameter.Tag.LATEST,
      finalizedBlockNumber = 999UL,
    ).get()

    assertThat(result).isNull()
  }

  @Test
  fun `findFinalizedStateEvent falls back to a full-range search when the cached window overshoots`() {
    l1Client.setLogs(
      listOf(
        event(l1Block = 1_000UL, l2FinalizedBlockNumber = 100UL, forcedTransactionNumber = 5UL),
        event(l1Block = 3_000UL, l2FinalizedBlockNumber = 200UL, forcedTransactionNumber = 9UL),
        event(l1Block = 5_000UL, l2FinalizedBlockNumber = 300UL, forcedTransactionNumber = 14UL),
      ),
    )
    l1Client.setLatestBlockTag(6_000UL)

    // Advance the high-water-mark to the latest finalization (L1 block 5_000).
    assertThat(client.findFinalizedStateEvent(BlockParameter.Tag.LATEST, finalizedBlockNumber = 300UL).get())
      .isNotNull

    // A subsequent query for an earlier finalization sits before the cached window, so the bounded
    // search misses and the full-range fallback must still resolve it.
    val result = client.findFinalizedStateEvent(BlockParameter.Tag.LATEST, finalizedBlockNumber = 200UL).get()

    assertThat(result).isNotNull
    assertThat(result!!.blockNumber).isEqualTo(200UL)
    assertThat(result.forcedTransactionNumber).isEqualTo(9UL)
  }

  @Test
  fun `findFinalizedStateEvent recovers when the cached window sits after a historical upToBlock`() {
    l1Client.setLogs(
      listOf(
        event(l1Block = 1_000UL, l2FinalizedBlockNumber = 100UL, forcedTransactionNumber = 5UL),
        event(l1Block = 3_000UL, l2FinalizedBlockNumber = 200UL, forcedTransactionNumber = 9UL),
        event(l1Block = 5_000UL, l2FinalizedBlockNumber = 300UL, forcedTransactionNumber = 14UL),
      ),
    )
    l1Client.setLatestBlockTag(6_000UL)

    // Advance the high-water-mark to L1 block 5_000.
    assertThat(client.findFinalizedStateEvent(BlockParameter.Tag.LATEST, finalizedBlockNumber = 300UL).get())
      .isNotNull

    // Query a historical upToBlock (2_000) that is before the cached window, so the bounded search
    // would be an invalid range; it must recover via the full-range fallback.
    val result = client.findFinalizedStateEvent(
      upToBlock = 2_000UL.toBlockParameter(),
      finalizedBlockNumber = 100UL,
    ).get()

    assertThat(result).isNotNull
    assertThat(result!!.blockNumber).isEqualTo(100UL)
    assertThat(result.forcedTransactionNumber).isEqualTo(5UL)
  }

  private fun event(l1Block: ULong, l2FinalizedBlockNumber: ULong, forcedTransactionNumber: ULong) =
    FactoryFinalizedStateUpdatedEvent.createEthLog(
      blockNumber = l1Block,
      contractAddress = contractAddress,
      l2FinalizedBlockNumber = l2FinalizedBlockNumber,
      forcedTransactionNumber = forcedTransactionNumber,
    )
}
