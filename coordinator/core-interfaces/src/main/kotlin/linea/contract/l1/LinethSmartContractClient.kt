package linea.contract.l1

import linea.domain.BlobRecord
import linea.domain.ProofToFinalize
import linea.domain.gas.GasPriceCaps
import linea.kotlin.byteArrayListEquals
import linea.kotlin.byteArrayListHashCode
import linea.kotlin.encodeHex
import tech.pegasys.teku.infrastructure.async.SafeFuture
import kotlin.time.Instant

data class BlockAndNonce(
  val blockNumber: ULong,
  val nonce: ULong,
)

data class BlobsSubmissionV9(
  val blobs: List<ByteArray>,
  val parentDataRollingHash: ByteArray,
  val storedDataRollingHash: ByteArray,
) {
  override fun equals(other: Any?): Boolean {
    if (this === other) return true
    if (javaClass != other?.javaClass) return false

    other as BlobsSubmissionV9

    if (!blobs.byteArrayListEquals(other.blobs)) return false
    if (!parentDataRollingHash.contentEquals(other.parentDataRollingHash)) return false
    if (!storedDataRollingHash.contentEquals(other.storedDataRollingHash)) return false

    return true
  }

  override fun hashCode(): Int {
    var result = blobs.byteArrayListHashCode()
    result = 31 * result + parentDataRollingHash.contentHashCode()
    result = 31 * result + storedDataRollingHash.contentHashCode()
    return result
  }
}

/**
 * Arguments of `finalizeBlocks(bytes _aggregatedProof, bytes32 _verifierHash, FinalizationDataV5 _finalizationData)`:
 * [aggregatedProof] and [verifierHash] followed by the fields of the contract `FinalizationDataV5` struct, in the same
 * order. The L1 rolling hashes and the forced transaction rolling hashes are not part of the struct: L1 looks them up.
 */
data class FinalizationDataV5(
  val aggregatedProof: ByteArray,
  val verifierHash: ByteArray,
  val parentBlockHash: ByteArray,
  val endBlockNumber: ULong,
  val lastFinalizedTimestamp: Instant,
  val finalTimestamp: Instant,
  val lastFinalizedL1RollingHashMessageNumber: ULong,
  val l1RollingHashMessageNumber: ULong,
  val l2MerkleTreesDepth: UInt,
  val lastFinalizedForcedTransactionNumber: ULong,
  val finalForcedTransactionNumber: ULong,
  val finalBlockHash: ByteArray,
  val parentDataRollingHash: ByteArray,
  val endDataRollingHash: ByteArray,
  val parentDataTailTakeBytes: ULong,
  val finalDataTailDiscardBytes: ULong,
  val aggregationProgramKey: ByteArray,
  val l2MerkleRoots: List<ByteArray>,
  val filteredAddresses: List<ByteArray>,
  val programKeys: List<ByteArray>,
  val l2MessagingBlocksOffsets: ByteArray,
) {
  override fun equals(other: Any?): Boolean {
    if (this === other) return true
    if (javaClass != other?.javaClass) return false

    other as FinalizationDataV5

    if (!aggregatedProof.contentEquals(other.aggregatedProof)) return false
    if (!verifierHash.contentEquals(other.verifierHash)) return false
    if (!parentBlockHash.contentEquals(other.parentBlockHash)) return false
    if (endBlockNumber != other.endBlockNumber) return false
    if (lastFinalizedTimestamp != other.lastFinalizedTimestamp) return false
    if (finalTimestamp != other.finalTimestamp) return false
    if (lastFinalizedL1RollingHashMessageNumber != other.lastFinalizedL1RollingHashMessageNumber) return false
    if (l1RollingHashMessageNumber != other.l1RollingHashMessageNumber) return false
    if (l2MerkleTreesDepth != other.l2MerkleTreesDepth) return false
    if (lastFinalizedForcedTransactionNumber != other.lastFinalizedForcedTransactionNumber) return false
    if (finalForcedTransactionNumber != other.finalForcedTransactionNumber) return false
    if (!finalBlockHash.contentEquals(other.finalBlockHash)) return false
    if (!parentDataRollingHash.contentEquals(other.parentDataRollingHash)) return false
    if (!endDataRollingHash.contentEquals(other.endDataRollingHash)) return false
    if (parentDataTailTakeBytes != other.parentDataTailTakeBytes) return false
    if (finalDataTailDiscardBytes != other.finalDataTailDiscardBytes) return false
    if (!aggregationProgramKey.contentEquals(other.aggregationProgramKey)) return false
    if (!l2MerkleRoots.byteArrayListEquals(other.l2MerkleRoots)) return false
    if (!filteredAddresses.byteArrayListEquals(other.filteredAddresses)) return false
    if (!programKeys.byteArrayListEquals(other.programKeys)) return false
    if (!l2MessagingBlocksOffsets.contentEquals(other.l2MessagingBlocksOffsets)) return false

    return true
  }

  override fun hashCode(): Int {
    var result = aggregatedProof.contentHashCode()
    result = 31 * result + verifierHash.contentHashCode()
    result = 31 * result + parentBlockHash.contentHashCode()
    result = 31 * result + endBlockNumber.hashCode()
    result = 31 * result + lastFinalizedTimestamp.hashCode()
    result = 31 * result + finalTimestamp.hashCode()
    result = 31 * result + lastFinalizedL1RollingHashMessageNumber.hashCode()
    result = 31 * result + l1RollingHashMessageNumber.hashCode()
    result = 31 * result + l2MerkleTreesDepth.hashCode()
    result = 31 * result + lastFinalizedForcedTransactionNumber.hashCode()
    result = 31 * result + finalForcedTransactionNumber.hashCode()
    result = 31 * result + finalBlockHash.contentHashCode()
    result = 31 * result + parentDataRollingHash.contentHashCode()
    result = 31 * result + endDataRollingHash.contentHashCode()
    result = 31 * result + parentDataTailTakeBytes.hashCode()
    result = 31 * result + finalDataTailDiscardBytes.hashCode()
    result = 31 * result + aggregationProgramKey.contentHashCode()
    result = 31 * result + l2MerkleRoots.byteArrayListHashCode()
    result = 31 * result + filteredAddresses.byteArrayListHashCode()
    result = 31 * result + programKeys.byteArrayListHashCode()
    result = 31 * result + l2MessagingBlocksOffsets.contentHashCode()
    return result
  }

  override fun toString(): String {
    return "FinalizationDataV5(" +
      "aggregatedProof=${aggregatedProof.encodeHex()}, " +
      "verifierHash=${verifierHash.encodeHex()}, " +
      "parentBlockHash=${parentBlockHash.encodeHex()}, " +
      "endBlockNumber=$endBlockNumber, " +
      "lastFinalizedTimestamp=$lastFinalizedTimestamp, " +
      "finalTimestamp=$finalTimestamp, " +
      "lastFinalizedL1RollingHashMessageNumber=$lastFinalizedL1RollingHashMessageNumber, " +
      "l1RollingHashMessageNumber=$l1RollingHashMessageNumber, " +
      "l2MerkleTreesDepth=$l2MerkleTreesDepth, " +
      "lastFinalizedForcedTransactionNumber=$lastFinalizedForcedTransactionNumber, " +
      "finalForcedTransactionNumber=$finalForcedTransactionNumber, " +
      "finalBlockHash=${finalBlockHash.encodeHex()}, " +
      "parentDataRollingHash=${parentDataRollingHash.encodeHex()}, " +
      "endDataRollingHash=${endDataRollingHash.encodeHex()}, " +
      "parentDataTailTakeBytes=$parentDataTailTakeBytes, " +
      "finalDataTailDiscardBytes=$finalDataTailDiscardBytes, " +
      "aggregationProgramKey=${aggregationProgramKey.encodeHex()}, " +
      "l2MerkleRoots=$l2MerkleRoots, " +
      "filteredAddresses=$filteredAddresses, " +
      "programKeys=$programKeys, " +
      "l2MessagingBlocksOffsets=${l2MessagingBlocksOffsets.encodeHex()})"
  }
}

/**
 * Write client for the L1 contract. It also provides the finalized state, since finalization continues from it.
 */
interface LinethSmartContractClient :
  LinethSmartContractClientReadOnly,
  LinethSmartContractFinalizedStateProvider {
  fun currentNonce(): ULong

  /**
   * Fetches LATEST block from L1, correspondent nonce at that block
   * and sets internal state to those
   */
  fun updateNonceAndReferenceBlockToLastL1Block(): SafeFuture<BlockAndNonce>

  fun finalizeBlocks(
    aggregation: ProofToFinalize,
    aggregationLastBlob: BlobRecord,
    parentL1RollingHash: ByteArray,
    parentL1RollingHashMessageNumber: Long,
    gasPriceCaps: GasPriceCaps?,
  ): SafeFuture<String>

  fun finalizeBlocksAfterEthCall(
    aggregation: ProofToFinalize,
    aggregationLastBlob: BlobRecord,
    parentL1RollingHash: ByteArray,
    parentL1RollingHashMessageNumber: Long,
    gasPriceCaps: GasPriceCaps?,
  ): SafeFuture<String>

  /**
   * Finalizes blocks for LinethRollupV9/ValidiumV3 (RISC-V arithmetization)
   * @param preflightWithEthCall when true will call eth_call to prevalidate the transaction does not revert
   */
  fun finalizeBlocksRiscv(
    data: FinalizationDataV5,
    gasPriceCaps: GasPriceCaps?,
    preflightWithEthCall: Boolean = true,
  ): SafeFuture<String>
}

interface LinethRollupSmartContractClient :
  LinethRollupSmartContractClientReadOnly,
  LinethSmartContractClient {
  /**
   *  Simulates the sending of a list of blobs to the smart contract, with EIP4844 transaction.
   */
  fun submitBlobsEthCall(blobs: List<BlobRecord>, gasPriceCaps: GasPriceCaps?): SafeFuture<String?>

  /**
   * Submit a list of blobs to the smart contract, with EIP4844 transaction
   */
  fun submitBlobs(blobs: List<BlobRecord>, gasPriceCaps: GasPriceCaps?): SafeFuture<String>

  /**
   * Submits blobs for LinethRollupV9 (RISC-V arithmetization)
   * @param preflightWithEthCall when true will call eth_call to prevalidate the transaction does not revert
   * @param onlyEthCall when true will only call eth_call without doing the actual transaction submission
   */
  fun submitBlobsRiscv(
    blobData: BlobsSubmissionV9,
    gasPriceCaps: GasPriceCaps?,
    preflightWithEthCall: Boolean = true,
    onlyEthCall: Boolean = false,
  ): SafeFuture<String>
}

interface LinethValidiumSmartContractClient :
  LinethValidiumSmartContractClientReadOnly,
  LinethSmartContractClient {
  /**
   * Simulates, with eth_call, accepting the shnarf data of a list of blobs. Validium does not post blob data to L1.
   */
  fun acceptShnarfDataEthCall(blobs: List<BlobRecord>, gasPriceCaps: GasPriceCaps?): SafeFuture<String?>

  /**
   * Submits the shnarf data of a list of blobs to the smart contract. Validium does not post blob data to L1.
   */
  fun acceptShnarfData(blobs: List<BlobRecord>, gasPriceCaps: GasPriceCaps?): SafeFuture<String>

  fun acceptDataRollingHash(
    parentDataRollingHash: ByteArray,
    storedDataRollingHash: ByteArray,
    gasPriceCaps: GasPriceCaps?,
    isEthCall: Boolean = false,
  ): SafeFuture<String?>
}
