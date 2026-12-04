package lineth.coordinator.app.conflation

import linea.LongRunningService
import linea.ftx.ForcedTransactionsApp
import lineth.coordinator.blockcreation.BatchesRepoBasedLastProvenBlockNumberProvider
import lineth.coordinator.blockcreation.ConflationTargetCheckpointPauseController
import lineth.coordinator.clients.prover.ProverClientFactory

/** Builds the pre-RISC-V conflation app from what [ConflationAppOrchestrator] resolves at startup. */
fun interface ConflationAppV1Factory {
  fun create(inputs: Inputs): LongRunningService

  data class Inputs(
    val lastProcessedBlocks: LastProcessedBlocks,
    val proverClientFactory: ProverClientFactory,
    val forcedTransactionsApp: ForcedTransactionsApp,
    val targetCheckpointPauseController: ConflationTargetCheckpointPauseController,
    val lastProvenBlockNumberProvider: BatchesRepoBasedLastProvenBlockNumberProvider,
  )
}
