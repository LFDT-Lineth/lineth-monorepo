package linea.contract.l1

import linea.contract.LinethRollupV9
import linea.contract.ValidiumV3
import linea.domain.BlockParameter
import linea.kotlin.toULong
import linea.web3j.domain.toWeb3j
import net.consensys.linea.async.toSafeFuture
import org.web3j.protocol.Web3j
import org.web3j.protocol.core.RemoteFunctionCall
import tech.pegasys.teku.infrastructure.async.SafeFuture
import java.math.BigInteger
import java.util.concurrent.CompletionException
import kotlin.time.Instant

/*
 * Reads of the finalized state from the storage of the RISC-V L1 contracts (rollup V9 and validium V3), shared by
 * their read-only clients.
 */

/** [blockParameter] as a block number, so that several reads can be pinned to the same L1 block. */
internal fun resolveBlockNumber(web3j: Web3j, blockParameter: BlockParameter): SafeFuture<BlockParameter.BlockNumber> {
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

/** Reads the finalized state from the storage of this contract, all at the L1 block the wrapper is loaded at. */
internal fun LinethRollupV9.getLatestFinalizedStateFromStorage(): SafeFuture<LinethRollupFinalizedState> =
  getLatestFinalizedStateFromStorage(
    contractAddress = contractAddress,
    currentL2BlockNumber = currentL2BlockNumber(),
    currentFinalizedTimestamp = currentFinalizedTimestamp(),
    currentFinalizedL1RollingHashMessageNumber = currentFinalizedL1RollingHashMessageNumber(),
    currentFinalizedForcedTransactionNumber = currentFinalizedForcedTransactionNumber(),
  )

/** Reads the finalized state from the storage of this contract, all at the L1 block the wrapper is loaded at. */
internal fun ValidiumV3.getLatestFinalizedStateFromStorage(): SafeFuture<LinethRollupFinalizedState> =
  getLatestFinalizedStateFromStorage(
    contractAddress = contractAddress,
    currentL2BlockNumber = currentL2BlockNumber(),
    currentFinalizedTimestamp = currentFinalizedTimestamp(),
    currentFinalizedL1RollingHashMessageNumber = currentFinalizedL1RollingHashMessageNumber(),
    currentFinalizedForcedTransactionNumber = currentFinalizedForcedTransactionNumber(),
  )

// The generated LinethRollupV9 and ValidiumV3 wrappers share no interface, so each passes its own getters here.
private fun getLatestFinalizedStateFromStorage(
  contractAddress: String,
  currentL2BlockNumber: RemoteFunctionCall<BigInteger>,
  currentFinalizedTimestamp: RemoteFunctionCall<BigInteger>,
  currentFinalizedL1RollingHashMessageNumber: RemoteFunctionCall<BigInteger>,
  currentFinalizedForcedTransactionNumber: RemoteFunctionCall<BigInteger>,
): SafeFuture<LinethRollupFinalizedState> {
  val blockNumber = currentL2BlockNumber.read("currentL2BlockNumber", contractAddress)
  val timestamp = currentFinalizedTimestamp.read("currentFinalizedTimestamp", contractAddress)
  val messageNumber =
    currentFinalizedL1RollingHashMessageNumber.read("currentFinalizedL1RollingHashMessageNumber", contractAddress)
  val forcedTransactionNumber =
    currentFinalizedForcedTransactionNumber.read("currentFinalizedForcedTransactionNumber", contractAddress)
  return SafeFuture.allOf(blockNumber, timestamp, messageNumber, forcedTransactionNumber)
    .thenApply {
      LinethRollupFinalizedState(
        blockNumber = blockNumber.join(),
        blockTimestamp = Instant.fromEpochSeconds(timestamp.join().toLong()),
        messageNumber = messageNumber.join(),
        forcedTransactionNumber = forcedTransactionNumber.join(),
      )
    }
}

/** Sends this eth_call, naming [functionName] in its error, as the wrapper's error does not. */
private fun RemoteFunctionCall<BigInteger>.read(functionName: String, contractAddress: String): SafeFuture<ULong> =
  sendAsync()
    .toSafeFuture()
    .exceptionallyCompose { error ->
      val cause = (error as? CompletionException)?.cause ?: error
      SafeFuture.failedFuture(
        IllegalStateException("eth_call $functionName() failed on contract=$contractAddress: ${cause.message}", cause),
      )
    }
    .thenApply { it.toULong() }
