package linea.contract.l1

import io.vertx.core.Vertx
import linea.EthLogsSearcher
import linea.contract.events.FactoryFinalizedStateUpdatedEvent
import linea.domain.BlockParameter
import linea.ethapi.EthLogsSearcherImpl
import linea.ethapi.FakeEthApiClient
import lineth.vertx.vertxTestOptions
import net.consensys.FakeFixedClock
import org.assertj.core.api.Assertions.assertThat
import org.assertj.core.api.Assertions.assertThatThrownBy
import org.junit.jupiter.api.AfterEach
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
import org.web3j.protocol.core.methods.request.Transaction
import org.web3j.protocol.core.methods.response.EthBlock
import org.web3j.protocol.core.methods.response.EthCall
import tech.pegasys.teku.infrastructure.async.SafeFuture
import java.util.concurrent.CompletableFuture
import kotlin.time.Duration.Companion.seconds
import kotlin.time.Instant

class Web3JLinethValidiumSmartContractClientReadOnlyTest {
  private val contractAddress = "0x" + "aa".repeat(20)
  private val vertx = Vertx.vertx(vertxTestOptions)
  private val l1Client = FakeEthApiClient()

  private val client = Web3JLinethValidiumSmartContractClientReadOnly(
    web3j = mock<Web3j>(), // not used by parseContractVersion
    contractAddress = contractAddress,
    ethLogsSearcher = mock<EthLogsSearcher>(),
  )

  @AfterEach
  fun tearDown() {
    vertx.close()
  }

  @Test
  fun `parseContractVersion maps major version prefixes and rejects unsupported versions`() {
    assertThat(client.parseContractVersion("1.0")).isEqualTo(LinethValidiumContractVersion.V1)
    assertThat(client.parseContractVersion("2.0")).isEqualTo(LinethValidiumContractVersion.V2)
    assertThat(client.parseContractVersion("3.0")).isEqualTo(LinethValidiumContractVersion.V3)
    assertThat(client.parseContractVersion("3.1.0-rc.1")).isEqualTo(LinethValidiumContractVersion.V3)

    assertThatThrownBy { client.parseContractVersion("4.0") }
      .isInstanceOf(IllegalStateException::class.java)
      .hasMessageContaining("Unsupported Validium contract version: 4.0")

    // "10.0" must not be misread as V1 by a bare "1" prefix. It is unsupported, so reject it.
    assertThatThrownBy { client.parseContractVersion("10.0") }
      .isInstanceOf(IllegalStateException::class.java)
      .hasMessageContaining("Unsupported Validium contract version: 10.0")
  }

  @Test
  fun `getVersion caches below-latest versions for the refresh interval and short-circuits at latest`() {
    val fakeClock = FakeFixedClock()
    var onChainVersion = LinethValidiumContractVersion.V1
    var fetchCount = 0
    val fakeClient = object : Web3JLinethValidiumSmartContractClientReadOnly(
      web3j = mock<Web3j>(),
      contractAddress = contractAddress,
      ethLogsSearcher = mock<EthLogsSearcher>(),
      versionRefreshInterval = 30.seconds,
      clock = fakeClock,
    ) {
      override fun fetchSmartContractVersion(
        blockParameter: BlockParameter,
      ): SafeFuture<LinethValidiumContractVersion> {
        fetchCount++
        return SafeFuture.completedFuture(onChainVersion)
      }
    }

    // first call fetches and caches
    assertThat(fakeClient.getVersion().get()).isEqualTo(LinethValidiumContractVersion.V1)
    assertThat(fetchCount).isEqualTo(1)

    // within the refresh interval: served from cache, no RPC
    fakeClock.advanceBy(29.seconds)
    assertThat(fakeClient.getVersion().get()).isEqualTo(LinethValidiumContractVersion.V1)
    assertThat(fetchCount).isEqualTo(1)

    // after the refresh interval: refetches and detects the upgrade to V2
    fakeClock.advanceBy(2.seconds)
    onChainVersion = LinethValidiumContractVersion.V2
    assertThat(fakeClient.getVersion().get()).isEqualTo(LinethValidiumContractVersion.V2)
    assertThat(fetchCount).isEqualTo(2)

    // after the refresh interval: refetches and detects the upgrade to latest
    fakeClock.advanceBy(30.seconds)
    onChainVersion = LinethValidiumContractVersion.latest
    assertThat(fakeClient.getVersion().get()).isEqualTo(LinethValidiumContractVersion.latest)
    assertThat(fetchCount).isEqualTo(3)

    // at the latest known version: short-circuits forever, even after the interval elapses
    fakeClock.advanceBy(300.seconds)
    assertThat(fakeClient.getVersion().get()).isEqualTo(LinethValidiumContractVersion.latest)
    assertThat(fetchCount).isEqualTo(3)
  }

  @Test
  fun `getFinalizedStateData reports the finalized block with a zero forced-transaction number`() {
    // V1 has no forced transactions; V2 has them on-chain but the coordinator does not support them
    // on validium yet, so both report the initial value (0) until that support lands.
    LinethValidiumContractVersion.entries.forEach { version ->
      val fakeClient = object : Web3JLinethValidiumSmartContractClientReadOnly(
        web3j = mock<Web3j>(),
        contractAddress = contractAddress,
        ethLogsSearcher = mock<EthLogsSearcher>(),
      ) {
        override fun fetchSmartContractVersion(
          blockParameter: BlockParameter,
        ): SafeFuture<LinethValidiumContractVersion> = SafeFuture.completedFuture(version)

        override fun finalizedL2BlockNumber(blockParameter: BlockParameter): SafeFuture<ULong> =
          SafeFuture.completedFuture(42UL)
      }

      assertThat(fakeClient.getFinalizedStateData(BlockParameter.Tag.LATEST).get())
        .isEqualTo(
          FinalizedStateDataProvider.FinalizedStateData(
            blockNumber = 42UL,
            forcedTransactionNumber = 0UL,
          ),
        )
    }
  }

  @Test
  fun `dataRollingHashExists is not supported before V3`() {
    listOf(LinethValidiumContractVersion.V1, LinethValidiumContractVersion.V2).forEach { version ->
      val fakeClient = object : Web3JLinethValidiumSmartContractClientReadOnly(
        web3j = mock<Web3j>(),
        contractAddress = contractAddress,
        ethLogsSearcher = mock<EthLogsSearcher>(),
      ) {
        override fun fetchSmartContractVersion(
          blockParameter: BlockParameter,
        ): SafeFuture<LinethValidiumContractVersion> = SafeFuture.completedFuture(version)
      }

      assertThatThrownBy { fakeClient.dataRollingHashExists(dataRollingHash = ByteArray(32)).get() }
        .hasCauseInstanceOf(UnsupportedOperationException::class.java)
        .hasMessageContaining("dataRollingHashExists is only supported from V3: version=$version")
    }
  }

  private fun methodId(name: String): String = FunctionEncoder.encode(Function(name, emptyList(), emptyList()))

  private fun uint256Result(value: Long): String = "0x" + TypeEncoder.encode(Uint256(value))

  /**
   * A validium contract at [version] whose finalized state is (10, 1000s, 5, 3) at L1 block 100, and (20, 2000s, 9, 4)
   * at any later block, as if a finalization landed at block 101 while the client was reading.
   */
  private fun clientWithStorage(
    version: LinethValidiumContractVersion = LinethValidiumContractVersion.V3,
    latestL1Block: Long = 100,
  ): Web3JLinethValidiumSmartContractClientReadOnly {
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
      val response = EthCall().apply {
        result = uint256Result(
          when {
            data.startsWith(methodId("currentL2BlockNumber")) -> if (atBlock100) 10 else 20
            data.startsWith(methodId("currentFinalizedTimestamp")) -> if (atBlock100) 1000 else 2000
            data.startsWith(methodId("currentFinalizedL1RollingHashMessageNumber")) -> if (atBlock100) 5 else 9
            data.startsWith(methodId("currentFinalizedForcedTransactionNumber")) -> if (atBlock100) 3 else 4
            else -> error("unexpected eth_call data=$data")
          },
        )
      }
      mock<Request<*, EthCall>> {
        on { send() } doReturn response
        on { sendAsync() } doReturn CompletableFuture.completedFuture(response)
      }
    }
    return object : Web3JLinethValidiumSmartContractClientReadOnly(
      web3j = web3j,
      contractAddress = contractAddress,
      ethLogsSearcher = EthLogsSearcherImpl(vertx = vertx, ethApiClient = l1Client),
    ) {
      override fun fetchSmartContractVersion(
        blockParameter: BlockParameter,
      ): SafeFuture<LinethValidiumContractVersion> = SafeFuture.completedFuture(version)
    }
  }

  @Test
  fun `V3 getLatestFinalizedState reads the contract storage, all at the L1 block resolved once`() {
    // no FinalizedStateUpdated event at all on L1 (l1Client has no logs), as on a fresh deployment
    val finalizedState = clientWithStorage(latestL1Block = 100).getLatestFinalizedState(BlockParameter.Tag.LATEST).get()

    assertThat(finalizedState).isEqualTo(
      LinethFinalizedState(
        blockNumber = 10UL,
        blockTimestamp = Instant.fromEpochSeconds(1000),
        messageNumber = 5UL,
        forcedTransactionNumber = 3UL,
      ),
    )
  }

  @Test
  fun `V3 finalized state comes from the event of the last finalized block, not the storage, after an upgrade`() {
    // Upgraded in place from V2: storage still holds the legacy finalized-state hash, whose fragments the storage
    // getters return (here 1000s, 5 and 3), while the last FinalizedStateUpdated event, emitted by V2, holds the state.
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

    assertThat(clientWithStorage(latestL1Block = 100).getLatestFinalizedState(BlockParameter.Tag.LATEST).get())
      .isEqualTo(
        LinethFinalizedState(
          blockNumber = 10UL,
          blockTimestamp = Instant.fromEpochSeconds(777),
          messageNumber = 4UL,
          forcedTransactionNumber = 2UL,
        ),
      )
  }

  @Test
  fun `V3 getLatestFinalizedState reads at the given block number`() {
    val client = clientWithStorage(latestL1Block = 101)

    assertThat(client.getLatestFinalizedState(BlockParameter.Tag.LATEST).get().blockNumber).isEqualTo(20UL)
    assertThat(client.getLatestFinalizedState(BlockParameter.BlockNumber(100UL)).get().blockNumber).isEqualTo(10UL)
  }

  @Test
  fun `getLatestFinalizedState is not supported before V3`() {
    listOf(LinethValidiumContractVersion.V1, LinethValidiumContractVersion.V2).forEach { version ->
      assertThatThrownBy {
        clientWithStorage(
          version = version,
        ).getLatestFinalizedState(BlockParameter.Tag.LATEST).get()
      }
        .hasCauseInstanceOf(UnsupportedOperationException::class.java)
        .hasMessageContaining("Contract $version does not support getLatestFinalizedState")
    }
  }
}
