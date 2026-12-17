package linea.contract.l1

import linea.EthLogsSearcher
import linea.SearchDirection
import linea.contract.FAKE_READ_ONLY_CREDENTIALS
import linea.contract.LinethRollupV6
import linea.contract.LinethRollupV8
import linea.contract.LinethRollupV9
import linea.contract.events.FinalizedStateUpdatedEvent
import linea.domain.BlockParameter
import linea.domain.EthLogEvent
import linea.domain.toBlockParameter
import linea.kotlin.toBigInteger
import linea.kotlin.toULong
import linea.web3j.domain.toWeb3j
import net.consensys.linea.async.toSafeFuture
import org.apache.logging.log4j.LogManager
import org.apache.logging.log4j.Logger
import org.web3j.abi.FunctionEncoder
import org.web3j.abi.FunctionReturnDecoder
import org.web3j.abi.TypeReference
import org.web3j.abi.datatypes.Function
import org.web3j.abi.datatypes.generated.Uint64
import org.web3j.protocol.Web3j
import org.web3j.protocol.core.methods.request.Transaction
import org.web3j.tx.Contract
import org.web3j.tx.gas.StaticGasProvider
import org.web3j.utils.Async
import tech.pegasys.teku.infrastructure.async.SafeFuture
import java.math.BigInteger
import java.util.concurrent.atomic.AtomicReference
import kotlin.time.Clock
import kotlin.time.Duration
import kotlin.time.Duration.Companion.seconds
import kotlin.time.Instant

open class Web3JLinethRollupSmartContractClientReadOnly(
  val web3j: Web3j,
  val contractAddress: String,
  private val ethLogsSearcher: EthLogsSearcher,
  private val l1EventSearchMaxBlockRange: UInt = 10_000u,
  private val finalizedStateSearchInitialBlockParameter: BlockParameter = BlockParameter.Tag.EARLIEST,
  private val versionRefreshInterval: Duration = 6.seconds,
  private val clock: Clock = Clock.System,
  private val log: Logger = LogManager.getLogger(Web3JLinethRollupSmartContractClientReadOnly::class.java),
) : LinethRollupSmartContractClientReadOnly,
  LinethRollupSmartContractClientReadOnlyFinalizedStateProvider,
  FinalizedStateDataClientReadOnly {

  protected fun contractClientV8AtBlock(blockParameter: BlockParameter): LinethRollupV8 {
    return contractClientAtBlock(blockParameter, LinethRollupV8::class.java)
  }

  protected fun contractClientV9AtBlock(blockParameter: BlockParameter): LinethRollupV9 {
    return contractClientAtBlock(blockParameter, LinethRollupV9::class.java)
  }

  protected fun <T : Contract> loadContractClient(contract: Class<T>): T {
    @Suppress("UNCHECKED_CAST")
    return when {
      LinethRollupV6::class.java.isAssignableFrom(contract) -> LinethRollupV6.load(
        contractAddress,
        web3j,
        FAKE_READ_ONLY_CREDENTIALS,
        StaticGasProvider(BigInteger.ZERO, BigInteger.ZERO),
      )

      LinethRollupV8::class.java.isAssignableFrom(contract) -> LinethRollupV8.load(
        contractAddress,
        web3j,
        FAKE_READ_ONLY_CREDENTIALS,
        StaticGasProvider(BigInteger.ZERO, BigInteger.ZERO),
      )

      LinethRollupV9::class.java.isAssignableFrom(contract) -> LinethRollupV9.load(
        contractAddress,
        web3j,
        FAKE_READ_ONLY_CREDENTIALS,
        StaticGasProvider(BigInteger.ZERO, BigInteger.ZERO),
      )

      else -> throw IllegalArgumentException("Unsupported contract type: ${contract.name}")
    } as T
  }

  protected fun <T : Contract> contractClientAtBlock(blockParameter: BlockParameter, contract: Class<T>): T {
    @Suppress("UNCHECKED_CAST")
    return loadContractClient(contract).apply {
      this.setDefaultBlockParameter(blockParameter.toWeb3j())
    }
  }

  private data class CachedVersion(
    val version: LinethRollupContractVersion,
    val fetchedAt: Instant,
  )

  private val smartContractVersionCache = AtomicReference<CachedVersion>(null)

  private fun getSmartContractVersion(): SafeFuture<LinethRollupContractVersion> {
    val cached = smartContractVersionCache.get()
    return when {
      // once upgraded, it's not downgraded
      cached?.version == LinethRollupContractVersion.latest ->
        SafeFuture.completedFuture(LinethRollupContractVersion.latest)

      // below latest: serve from cache within the refresh interval so repeated getVersion calls
      // don't refetch on every call, while still detecting an upgrade within versionRefreshInterval
      cached != null && clock.now() < cached.fetchedAt + versionRefreshInterval ->
        SafeFuture.completedFuture(cached.version)

      else ->
        fetchSmartContractVersion()
          .thenPeek { fetchedVersion ->
            val current = smartContractVersionCache.get()
            // prevent inflight request to override and rollback
            if (current == null || fetchedVersion >= current.version) {
              smartContractVersionCache.set(CachedVersion(fetchedVersion, clock.now()))

              if (current != null && fetchedVersion != current.version) {
                log.info(
                  "Smart contract upgraded: prevVersion={} upgradedVersion={}",
                  current.version,
                  fetchedVersion,
                )
              }
            }
          }
    }
  }

  internal open fun fetchSmartContractVersion(
    blockParameter: BlockParameter = BlockParameter.Tag.LATEST,
  ): SafeFuture<LinethRollupContractVersion> {
    return contractClientAtBlock(blockParameter, LinethRollupV6::class.java)
      .CONTRACT_VERSION()
      .sendAsync()
      .toSafeFuture()
      .thenApply(::parseContractVersion)
  }

  internal fun parseContractVersion(version: String): LinethRollupContractVersion {
    return when {
      version.startsWith("6") -> LinethRollupContractVersion.V6
      version.startsWith("7") -> LinethRollupContractVersion.V7
      version.startsWith("8") -> LinethRollupContractVersion.V8
      version.startsWith("9") -> LinethRollupContractVersion.V9
      else -> throw IllegalStateException("Unsupported contract version: $version")
    }
  }

  override fun getAddress(): String = contractAddress

  override fun getVersion(blockParameter: BlockParameter): SafeFuture<LinethRollupContractVersion> {
    return if (blockParameter == BlockParameter.Tag.LATEST) {
      getSmartContractVersion()
    } else {
      fetchSmartContractVersion(blockParameter)
    }
  }

  /**
   * `currentL2BlockNumber()` has the same signature from V6 to V9, so the V8 wrapper's call works on every version.
   */
  override fun finalizedL2BlockNumber(blockParameter: BlockParameter): SafeFuture<ULong> {
    return contractClientV8AtBlock(blockParameter)
      .currentL2BlockNumber().sendAsync()
      .thenApply { it.toULong() }
      .toSafeFuture()
  }

  override fun getMessageRollingHash(blockParameter: BlockParameter, messageNumber: Long): SafeFuture<ByteArray> {
    require(messageNumber >= 0) { "messageNumber must be greater than or equal to 0" }

    return contractClientV8AtBlock(
      blockParameter,
    ).rollingHashes(messageNumber.toBigInteger()).sendAsync().toSafeFuture()
  }

  override fun isBlobShnarfPresent(blockParameter: BlockParameter, shnarf: ByteArray): SafeFuture<Boolean> {
    return getVersion()
      .thenCompose { version ->
        when (version) {
          LinethRollupContractVersion.V6,
          LinethRollupContractVersion.V7,
          LinethRollupContractVersion.V8,
          -> contractClientV8AtBlock(blockParameter).blobShnarfExists(shnarf)
          LinethRollupContractVersion.V9 -> // just ensure not regression while WIP
            throw UnsupportedOperationException("isBlobShnarfPresent was deprecated on V9")
        }
          .sendAsync()
          .thenApply { it != BigInteger.ZERO }
          .toSafeFuture()
      }
  }

  override fun blockStateRootHash(blockParameter: BlockParameter, lineaL2BlockNumber: ULong): SafeFuture<ByteArray> {
    return contractClientV8AtBlock(blockParameter)
      .stateRootHashes(lineaL2BlockNumber.toBigInteger()).sendAsync()
      .toSafeFuture()
  }

  override fun currentDataRollingHash(blockParameter: BlockParameter): SafeFuture<ByteArray> {
    // The version at the read block: around the V9 upgrade, LATEST can be V9 while an older block still runs V8.
    return getVersion(blockParameter)
      .thenCompose { version ->
        when (version) {
          LinethRollupContractVersion.V6,
          LinethRollupContractVersion.V7,
          LinethRollupContractVersion.V8,
          -> contractClientV8AtBlock(blockParameter).currentFinalizedShnarf()
          LinethRollupContractVersion.V9 -> contractClientV9AtBlock(blockParameter).currentDataRollingHash()
        }
          .sendAsync()
          .toSafeFuture()
      }
  }

  override fun dataRollingHashExists(blockParameter: BlockParameter, dataRollingHash: ByteArray): SafeFuture<Boolean> {
    return getVersion(blockParameter)
      .thenCompose { version ->
        when (version) {
          LinethRollupContractVersion.V6,
          LinethRollupContractVersion.V7,
          LinethRollupContractVersion.V8,
          -> throw UnsupportedOperationException("dataRollingHashExists is only supported from V9: version=$version")
          LinethRollupContractVersion.V9 -> contractClientV9AtBlock(
            blockParameter,
          ).dataRollingHashExists(dataRollingHash)
        }
          .sendAsync()
          .thenApply { it != BigInteger.ZERO }
          .toSafeFuture()
      }
  }

  /**
   * The code path is chosen with the contract version at [blockParameter], not at LATEST: around the V9 upgrade,
   * LATEST can be V9 while an older block, such as FINALIZED, still runs V8.
   * - V8: from the `FinalizedStateUpdated` event of the last finalized block, which is missing until the first
   * finalization after the upgrade.
   * - V9: see [getLatestFinalizedStateV9].
   */
  override fun getLatestFinalizedState(blockParameter: BlockParameter): SafeFuture<LinethRollupFinalizedState> {
    return getVersion(blockParameter)
      .thenCompose { contractVersion ->
        when (contractVersion) {
          LinethRollupContractVersion.V6,
          LinethRollupContractVersion.V7,
          -> throw UnsupportedOperationException("Contract $contractVersion does not support getLatestFinalizedState")
          LinethRollupContractVersion.V8 -> getLatestFinalizedStateFromEvent(blockParameter)
          LinethRollupContractVersion.V9 ->
            resolveBlockNumber(blockParameter).thenCompose(::getLatestFinalizedStateV9)
        }
      }
  }

  /**
   * The V9 finalized state, read at [blockParameter]. V9 keeps it in storage, but after an in-place upgrade from V8
   * its three fields share the storage slot of the legacy finalized-state hash: until the first V9 finalization they
   * read as fragments of that hash, and that finalization must carry the V8 state, which the contract checks against
   * the hash. So the state comes from the `FinalizedStateUpdated` event of the last finalized block, which V8 and V9
   * both emit, and from storage only when there is none: on a fresh deployment, where storage holds the genesis
   * state. Every storage field is read at the same block, so a new L1 block or a reorg between the reads cannot mix
   * two finalized states.
   *
   * TEMPORARY: the event search only covers the in-place upgrade from V8. Once every network has finalized on V9 and
   * the contract's TEMPORARY MIGRATION CODE is removed, read the state from storage only, which is cheaper than
   * searching for the event.
   */
  private fun getLatestFinalizedStateV9(
    blockParameter: BlockParameter.BlockNumber,
  ): SafeFuture<LinethRollupFinalizedState> {
    return finalizedL2BlockNumber(blockParameter)
      .thenCompose { finalizedBlockNumber ->
        findFinalizedStateEvent(upToBlock = blockParameter, finalizedBlockNumber = finalizedBlockNumber)
      }
      .thenCompose { event ->
        if (event != null) {
          SafeFuture.completedFuture(event.toFinalizedState())
        } else {
          getLatestFinalizedStateFromStorage(blockParameter)
        }
      }
  }

  private fun getLatestFinalizedStateFromEvent(blockParameter: BlockParameter): SafeFuture<LinethRollupFinalizedState> {
    return finalizedL2BlockNumber(blockParameter)
      .thenCompose { finalizedBlockNumber ->
        getFinalizedStateEvent(upToBlock = blockParameter, finalisedBlockNumber = finalizedBlockNumber)
      }
      .thenApply { it.toFinalizedState() }
  }

  private fun FinalizedStateUpdatedEvent.toFinalizedState() = LinethRollupFinalizedState(
    blockNumber = blockNumber,
    blockTimestamp = timestamp,
    messageNumber = messageNumber,
    forcedTransactionNumber = forcedTransactionNumber,
  )

  private fun getLatestFinalizedStateFromStorage(
    blockParameter: BlockParameter.BlockNumber,
  ): SafeFuture<LinethRollupFinalizedState> {
    val blockNumber = contractClientV9AtBlock(blockParameter).currentL2BlockNumber().sendAsync().toSafeFuture()
    val timestamp = currentFinalizedTimestampV9(blockParameter)
    val messageNumber = currentFinalizedL1RollingHashMessageNumberV9(blockParameter)
    val forcedTransactionNumber = currentFinalizedForcedTransactionNumberV9(blockParameter)
    return SafeFuture.allOf(blockNumber, timestamp, messageNumber, forcedTransactionNumber)
      .thenApply {
        LinethRollupFinalizedState(
          blockNumber = blockNumber.join().toULong(),
          blockTimestamp = Instant.fromEpochSeconds(timestamp.join().toLong()),
          messageNumber = messageNumber.join(),
          forcedTransactionNumber = forcedTransactionNumber.join(),
        )
      }
  }

  /** [blockParameter] as a block number, so that several reads can be pinned to the same L1 block. */
  internal open fun resolveBlockNumber(blockParameter: BlockParameter): SafeFuture<BlockParameter.BlockNumber> {
    if (blockParameter is BlockParameter.BlockNumber) {
      return SafeFuture.completedFuture(blockParameter)
    }
    return web3j.ethGetBlockByNumber(blockParameter.toWeb3j(), false)
      .sendAsync()
      .toSafeFuture()
      .thenApply { response ->
        val block = checkNotNull(response.block) { "L1 block $blockParameter not found" }
        BlockParameter.BlockNumber(block.number.toULong())
      }
  }

  // TODO(#4446): the V9 getters below are not in the generated LinethRollupV9 wrapper yet. Once #4446 is merged and
  //  the wrapper is regenerated, replace each with `contractClientV9AtBlock(blockParameter).<getter>().sendAsync()`.
  protected fun currentFinalizedTimestampV9(blockParameter: BlockParameter): SafeFuture<ULong> =
    callUint64Getter("currentFinalizedTimestamp", blockParameter)

  protected fun currentFinalizedL1RollingHashMessageNumberV9(blockParameter: BlockParameter): SafeFuture<ULong> =
    callUint64Getter("currentFinalizedL1RollingHashMessageNumber", blockParameter)

  protected fun currentFinalizedForcedTransactionNumberV9(blockParameter: BlockParameter): SafeFuture<ULong> =
    callUint64Getter("currentFinalizedForcedTransactionNumber", blockParameter)

  private fun callUint64Getter(functionName: String, blockParameter: BlockParameter): SafeFuture<ULong> {
    val function = Function(functionName, emptyList(), listOf(object : TypeReference<Uint64>() {}))
    val call = Transaction.createEthCallTransaction(null, contractAddress, FunctionEncoder.encode(function))
    return Async.run { web3j.ethCall(call, blockParameter.toWeb3j()).send() }
      .toSafeFuture()
      .thenApply { response ->
        if (response.hasError() || response.isReverted) {
          throw IllegalStateException(
            "eth_call $functionName() failed on contract=$contractAddress at block=$blockParameter: " +
              (response.error?.message ?: response.revertReason),
          )
        }
        val decoded = FunctionReturnDecoder.decode(response.value, function.outputParameters)
        check(decoded.size == 1) { "$functionName() returned no value: ${response.value}" }
        (decoded.single() as Uint64).value.toULong()
      }
  }

  override fun getFinalizedStateData(
    blockParameter: BlockParameter,
  ): SafeFuture<FinalizedStateDataProvider.FinalizedStateData> {
    // The version at the read block, as in getLatestFinalizedState.
    return getVersion(blockParameter)
      .thenCompose { version ->
        when (version) {
          LinethRollupContractVersion.V6,
          LinethRollupContractVersion.V7,
          ->
            finalizedL2BlockNumber(blockParameter).thenApply { finalizedBlockNumber ->
              FinalizedStateDataProvider.FinalizedStateData(
                blockNumber = finalizedBlockNumber,
                forcedTransactionNumber = 0UL, // ftx is not available in V6 and V7 contract, return the initial value
              )
            }

          LinethRollupContractVersion.V8 ->
            finalizedL2BlockNumber(blockParameter).thenCompose { finalizedBlockNumber ->
              findFinalizedStateEvent(blockParameter, finalizedBlockNumber)
                .thenApply { finalizedState ->
                  FinalizedStateDataProvider.FinalizedStateData(
                    blockNumber = finalizedBlockNumber,
                    forcedTransactionNumber = finalizedState?.forcedTransactionNumber ?: 0UL,
                  )
                }
            }

          LinethRollupContractVersion.V9 ->
            resolveBlockNumber(blockParameter)
              .thenCompose(::getLatestFinalizedStateV9)
              .thenApply { finalizedState ->
                FinalizedStateDataProvider.FinalizedStateData(
                  blockNumber = finalizedState.blockNumber,
                  forcedTransactionNumber = finalizedState.forcedTransactionNumber,
                )
              }
        }
      }
  }

  // The finalized L2 block number increases monotonically, so each FinalizedStateUpdated event is at
  // an L1 block >= the previous one. We remember the last found L1 block and start the next search
  // there, turning the repeated finalization-monitor lookups (polled every ~500ms) into a small
  // forward search instead of a full-chain binary search. A full-range fallback covers the rare case
  // where the cached window overshoots (e.g. an L1 reorg moved the event earlier, or a caller queries
  // a historical block).
  private val finalizedStateSearchFromBlock = AtomicReference<BlockParameter>(
    finalizedStateSearchInitialBlockParameter,
  )

  internal fun findFinalizedStateEvent(
    upToBlock: BlockParameter,
    finalizedBlockNumber: ULong,
  ): SafeFuture<FinalizedStateUpdatedEvent?> {
    val fromBlock = finalizedStateSearchFromBlock.get()
    val search =
      if (fromBlock == BlockParameter.Tag.EARLIEST) {
        searchFinalizedStateEvent(BlockParameter.Tag.EARLIEST, upToBlock, finalizedBlockNumber)
      } else {
        searchFinalizedStateEvent(fromBlock, upToBlock, finalizedBlockNumber)
          // The cached forward window is only an optimization: on a miss OR any failure (e.g. it sits
          // after a historical upToBlock, which EthLogsSearcher rejects as an invalid range) fall back
          // to the authoritative full-range search, which re-surfaces any genuine (e.g. RPC) error.
          .exceptionally { null }
          .thenCompose { event ->
            if (event != null) {
              SafeFuture.completedFuture(event)
            } else {
              searchFinalizedStateEvent(finalizedStateSearchInitialBlockParameter, upToBlock, finalizedBlockNumber)
            }
          }
      }
    return search.thenApply { event ->
      event?.also { finalizedStateSearchFromBlock.set(it.log.blockNumber.toBlockParameter()) }
        ?.event
    }
  }

  private fun searchFinalizedStateEvent(
    fromBlock: BlockParameter,
    upToBlock: BlockParameter,
    finalizedBlockNumber: ULong,
  ): SafeFuture<EthLogEvent<FinalizedStateUpdatedEvent>?> {
    // FinalizedStateUpdated has a unique, monotonically-increasing indexed blockNumber, so we binary
    // search for it in bounded chunks instead of an unbounded getLogs(EARLIEST..upToBlock) query,
    // which rate-limited providers (e.g. Infura) reject for spans > 10_000 blocks.
    return ethLogsSearcher.findLog(
      fromBlock = fromBlock,
      toBlock = upToBlock,
      chunkSize = l1EventSearchMaxBlockRange.toInt(),
      address = contractAddress,
      topics = listOf(FinalizedStateUpdatedEvent.topic),
    ) { ethLog ->
      val foundBlockNumber = FinalizedStateUpdatedEvent.fromEthLog(ethLog).event.blockNumber
      when {
        foundBlockNumber < finalizedBlockNumber -> SearchDirection.FORWARD
        foundBlockNumber > finalizedBlockNumber -> SearchDirection.BACKWARD
        else -> null
      }
    }.thenApply { ethLog ->
      ethLog?.let(FinalizedStateUpdatedEvent::fromEthLog)
    }
  }

  private fun getFinalizedStateEvent(
    upToBlock: BlockParameter,
    finalisedBlockNumber: ULong,
  ): SafeFuture<FinalizedStateUpdatedEvent> {
    return findFinalizedStateEvent(upToBlock = upToBlock, finalizedBlockNumber = finalisedBlockNumber)
      .thenApply { event ->
        // it means contract was just upgraded but no event published yet,
        // we cannot deterministically get the finalized fields
        // throw unsupported operation exception to let caller decide what to do, either retry later or fail
        event ?: throw UnsupportedOperationException("event FinalizedStateUpdated not found on L1")
      }
  }
}
