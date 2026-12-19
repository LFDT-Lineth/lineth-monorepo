package linea.ftx

import linea.contract.l1.LinethFinalizedState
import linea.contract.l1.LinethSmartContractFinalizedStateProvider
import linea.domain.BlockParameter
import tech.pegasys.teku.infrastructure.async.SafeFuture
import kotlin.time.Clock

class FakeLinethRollupSmartContractClientReadOnlyFinalizedStateProvider(
  var l1FinalizedState: LinethFinalizedState = LinethFinalizedState(
    blockNumber = 0UL,
    blockTimestamp = Clock.System.now(),
    messageNumber = 0UL,
    forcedTransactionNumber = 10UL,
  ),
) :
  LinethSmartContractFinalizedStateProvider {

  override fun getLatestFinalizedState(blockParameter: BlockParameter): SafeFuture<LinethFinalizedState> {
    return SafeFuture.completedFuture(l1FinalizedState)
  }
}
