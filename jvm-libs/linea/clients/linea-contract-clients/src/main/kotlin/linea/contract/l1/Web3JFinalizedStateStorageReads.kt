package linea.contract.l1

import linea.domain.BlockParameter
import linea.kotlin.toULong
import linea.web3j.domain.toWeb3j
import net.consensys.linea.async.toSafeFuture
import org.web3j.abi.FunctionEncoder
import org.web3j.abi.FunctionReturnDecoder
import org.web3j.abi.TypeReference
import org.web3j.abi.datatypes.Function
import org.web3j.abi.datatypes.generated.Uint64
import org.web3j.protocol.Web3j
import org.web3j.protocol.core.methods.request.Transaction
import org.web3j.utils.Async
import tech.pegasys.teku.infrastructure.async.SafeFuture
import java.math.BigInteger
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

/**
 * Reads the finalized state at [blockParameter]: the last finalized block number, with [currentL2BlockNumber], and
 * the finalized timestamp, message number and forced transaction number, all at that same block.
 */
internal fun getLatestFinalizedStateFromStorage(
  web3j: Web3j,
  contractAddress: String,
  blockParameter: BlockParameter.BlockNumber,
  currentL2BlockNumber: SafeFuture<BigInteger>,
): SafeFuture<LinethRollupFinalizedState> {
  // TODO(#4446): these getters are not in the generated LinethRollupV9 and ValidiumV3 wrappers yet. Once #4446 is
  //  merged and the wrappers are regenerated, read them with the wrappers' getters instead.
  val timestamp = callUint64Getter(web3j, contractAddress, "currentFinalizedTimestamp", blockParameter)
  val messageNumber =
    callUint64Getter(web3j, contractAddress, "currentFinalizedL1RollingHashMessageNumber", blockParameter)
  val forcedTransactionNumber =
    callUint64Getter(web3j, contractAddress, "currentFinalizedForcedTransactionNumber", blockParameter)
  return SafeFuture.allOf(currentL2BlockNumber, timestamp, messageNumber, forcedTransactionNumber)
    .thenApply {
      LinethRollupFinalizedState(
        blockNumber = currentL2BlockNumber.join().toULong(),
        blockTimestamp = Instant.fromEpochSeconds(timestamp.join().toLong()),
        messageNumber = messageNumber.join(),
        forcedTransactionNumber = forcedTransactionNumber.join(),
      )
    }
}

internal fun callUint64Getter(
  web3j: Web3j,
  contractAddress: String,
  functionName: String,
  blockParameter: BlockParameter,
): SafeFuture<ULong> {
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
