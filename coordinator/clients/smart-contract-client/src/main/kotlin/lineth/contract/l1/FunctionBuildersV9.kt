package lineth.contract.l1

import linea.contract.LinethRollupV9
import linea.contract.l1.BlobsSubmissionV9
import linea.contract.l1.FinalizationDataV5
import linea.kotlin.encodeHex
import linea.kotlin.toBigInteger
import org.web3j.abi.TypeReference
import org.web3j.abi.datatypes.DynamicBytes
import org.web3j.abi.datatypes.Function
import org.web3j.abi.datatypes.generated.Bytes32

internal object FunctionBuildersV9 {
  /**
   * function submitBlobs(
   *   bytes32 _parentDataRollingHash,
   *   bytes32 _storedDataRollingHash
   * )
   */
  fun buildSubmitBlobsFunctionV9(
    blobsSubmission: BlobsSubmissionV9,
  ): Function {
    return Function(
      LinethRollupV9.FUNC_SUBMITBLOBS,
      listOf(
        Bytes32(blobsSubmission.parentDataRollingHash),
        Bytes32(blobsSubmission.storedDataRollingHash),
      ),
      emptyList<TypeReference<*>>(),
    )
  }

  /**
   * function finalizeBlocks(
   *   bytes calldata _aggregatedProof,
   *   bytes32 _verifierHash,
   *   FinalizationDataV5 calldata _finalizationData
   * )
   */
  fun buildFinalizeBlocksFunctionV9(
    finalization: FinalizationDataV5,
  ): Function {
    val finalizationData =
      LinethRollupV9.FinalizationDataV5(
        // parentBlockHash
        finalization.parentBlockHash,
        // endBlockNumber
        finalization.endBlockNumber.toBigInteger(),
        // lastFinalizedTimestamp
        finalization.lastFinalizedTimestamp.epochSeconds.toBigInteger(),
        // finalTimestamp
        finalization.finalTimestamp.epochSeconds.toBigInteger(),
        // lastFinalizedL1RollingHashMessageNumber
        finalization.lastFinalizedL1RollingHashMessageNumber.toBigInteger(),
        // l1RollingHashMessageNumber
        finalization.l1RollingHashMessageNumber.toBigInteger(),
        // l2MerkleTreesDepth
        finalization.l2MerkleTreesDepth.toBigInteger(),
        // lastFinalizedForcedTransactionNumber
        finalization.lastFinalizedForcedTransactionNumber.toBigInteger(),
        // finalForcedTransactionNumber
        finalization.finalForcedTransactionNumber.toBigInteger(),
        // finalBlockHash
        finalization.finalBlockHash,
        // parentDataRollingHash
        finalization.parentDataRollingHash,
        // endDataRollingHash
        finalization.endDataRollingHash,
        // parentDataTailTakeBytes
        finalization.parentDataTailTakeBytes.toBigInteger(),
        // finalDataTailDiscardBytes
        finalization.finalDataTailDiscardBytes.toBigInteger(),
        // aggregationProgramKey
        finalization.aggregationProgramKey,
        // l2MerkleRoots
        finalization.l2MerkleRoots,
        // filteredAddresses
        finalization.filteredAddresses.mapIndexed { i, address ->
          require(address.size == 20) { "filteredAddresses[$i] must be 20 bytes (address), got ${address.size}" }
          address.encodeHex()
        },
        // programKeys
        finalization.programKeys,
        // l2MessagingBlocksOffsets
        finalization.l2MessagingBlocksOffsets,
      )

    return Function(
      LinethRollupV9.FUNC_FINALIZEBLOCKS,
      listOf(
        DynamicBytes(finalization.aggregatedProof),
        Bytes32(finalization.verifierHash),
        finalizationData,
      ),
      emptyList<TypeReference<*>>(),
    )
  }
}
