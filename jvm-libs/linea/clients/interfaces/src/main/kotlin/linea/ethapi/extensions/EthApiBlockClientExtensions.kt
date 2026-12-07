package linea.ethapi.extensions

import linea.domain.Block
import linea.domain.BlockParameter
import linea.domain.toBlockParameter
import linea.ethapi.EthApiBlockClient
import tech.pegasys.teku.infrastructure.async.SafeFuture

fun EthApiBlockClient.getBlockParameterNumber(blockParameter: BlockParameter): SafeFuture<ULong> {
  return when (blockParameter) {
    is BlockParameter.BlockNumber -> SafeFuture.completedFuture(blockParameter.number)
    BlockParameter.Tag.EARLIEST -> SafeFuture.completedFuture(0UL)
    is BlockParameter.BlockHash ->
      throw UnsupportedOperationException(
        "Block hash resolution requires ethGetBlockByHash; blockParameter=$blockParameter",
      )
    else ->
      this.ethGetBlockByNumberTxHashes(blockParameter)
        .thenApply { block -> block.number }
  }
}

fun EthApiBlockClient.getAbsoluteBlockNumbers(
  fromBlock: BlockParameter,
  toBlock: BlockParameter,
): SafeFuture<Pair<ULong, ULong>> {
  return SafeFuture.collectAll(
    getBlockParameterNumber(fromBlock),
    getBlockParameterNumber(toBlock),
  ).thenApply { (start, end) ->
    start to end
  }
}

/** Blocks `startBlockNumber..endBlockNumber` with full transactions, in order. */
fun EthApiBlockClient.ethGetBlocksByNumberRangeFullTxs(
  startBlockNumber: ULong,
  endBlockNumber: ULong,
): SafeFuture<List<Block>> {
  require(startBlockNumber <= endBlockNumber) { "invalid block range $startBlockNumber..$endBlockNumber" }
  return SafeFuture.collectAll(
    (startBlockNumber..endBlockNumber).map { ethGetBlockByNumberFullTxs(it.toBlockParameter()) }.stream(),
  )
}
