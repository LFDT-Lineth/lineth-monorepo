package linea.clients

import linea.domain.BlockInterval
import linea.domain.BlockIntervalProofIndex
import linea.domain.StartBlockTimestampProvider
import linea.domain.assertConsecutiveIntervals
import linea.kotlin.byteArrayListEquals
import linea.kotlin.byteArrayListHashCode
import linea.kotlin.byteArrayListToHexString
import linea.kotlin.encodeHex
import lineth.da.DaConstants.BLOB_BYTES
import lineth.da.DaConstants.KZG_POINT_BYTES
import lineth.da.DaConstants.MAX_TAIL_BYTES
import kotlin.time.Instant

/**
 * Domain request of a rollup proof (rollup_spec §2.2, `RollupProofPrivateInput`).
 *
 * [parentSharedBlobCarryOverTailBytes] is 0 at a chunk boundary. A positive value means the proof starts mid-chunk: it
 * carries over the last N bytes of the first chunk's unpacked payload and requires [parentBlobDataRollingHash] (§3.4).
 */
data class RollupProofRequestV1(
  val conflations: List<ConflationWitness>,
  val l2Executions: List<BlockIntervalProofIndex>,
  val chunks: List<ChunkWitness>,
  val parentDataRollingHash: ByteArray,
  val parentSharedBlobCarryOverTailBytes: UInt,
  val parentBlobDataRollingHash: ByteArray? = null,
) : BlockInterval, StartBlockTimestampProvider {
  init {
    assertConsecutiveIntervals(l2Executions)
    require(parentSharedBlobCarryOverTailBytes <= MAX_TAIL_BYTES) {
      "parentSharedBlobCarryOverTailBytes=$parentSharedBlobCarryOverTailBytes must be in 0..$MAX_TAIL_BYTES"
    }
    require(parentSharedBlobCarryOverTailBytes == 0u || parentBlobDataRollingHash != null) {
      "parentBlobDataRollingHash is required when parentSharedBlobCarryOverTailBytes > 0"
    }
  }

  override val startBlockNumber: ULong
    get() = l2Executions.first().startBlockNumber
  override val endBlockNumber: ULong
    get() = l2Executions.last().endBlockNumber
  override val startBlockTimestamp: Instant
    get() = l2Executions.first().startBlockTimestamp

  override fun equals(other: Any?): Boolean {
    if (this === other) return true
    if (javaClass != other?.javaClass) return false

    other as RollupProofRequestV1

    if (startBlockNumber != other.startBlockNumber) return false
    if (endBlockNumber != other.endBlockNumber) return false
    if (startBlockTimestamp != other.startBlockTimestamp) return false
    if (conflations != other.conflations) return false
    if (l2Executions != other.l2Executions) return false
    if (chunks != other.chunks) return false
    if (!parentDataRollingHash.contentEquals(other.parentDataRollingHash)) return false
    if (parentSharedBlobCarryOverTailBytes != other.parentSharedBlobCarryOverTailBytes) return false
    if (!parentBlobDataRollingHash.contentEquals(other.parentBlobDataRollingHash)) return false

    return true
  }

  override fun hashCode(): Int {
    var result = startBlockNumber.hashCode()
    result = 31 * result + endBlockNumber.hashCode()
    result = 31 * result + startBlockTimestamp.hashCode()
    result = 31 * result + conflations.hashCode()
    result = 31 * result + l2Executions.hashCode()
    result = 31 * result + chunks.hashCode()
    result = 31 * result + parentDataRollingHash.contentHashCode()
    result = 31 * result + parentSharedBlobCarryOverTailBytes.hashCode()
    result = 31 * result + (parentBlobDataRollingHash?.contentHashCode() ?: 0)
    return result
  }

  override fun toString(): String {
    return "RollupProofRequestV1(conflations=$conflations, l2Executions=$l2Executions, " +
      "chunks=$chunks, parentDataRollingHash=${parentDataRollingHash.encodeHex()}, " +
      "parentSharedBlobCarryOverTailBytes=$parentSharedBlobCarryOverTailBytes, " +
      "parentBlobDataRollingHash=${parentBlobDataRollingHash?.encodeHex()})"
  }
}

data class ConflationWitness(
  val blockRlps: List<ByteArray>,
) {
  override fun equals(other: Any?): Boolean {
    if (this === other) return true
    if (javaClass != other?.javaClass) return false

    other as ConflationWitness

    if (!blockRlps.byteArrayListEquals(other.blockRlps)) return false

    return true
  }

  override fun hashCode(): Int = blockRlps.byteArrayListHashCode()

  override fun toString(): String {
    return "ConflationWitness(blockRlps=${blockRlps.byteArrayListToHexString()})"
  }
}

/**
 * One touched DA chunk of a rollup proof (rollup_spec §3.1, `ChunkWitness`).
 *
 * [chunkHash] is the chunk's L1-anchored binding hash: the KZG versioned hash of [kzgCommitment] for a blob chunk, or
 * `keccak256(calldataBytes)` for a calldata chunk. A blob chunk carries the physical EIP-4844 blob in [blobBytes], its
 * 48-byte [kzgCommitment], the 48-byte EIP-4844 blob proof [kzgProof] of [blobBytes] against that commitment, and
 * empty [calldataBytes]. A calldata chunk carries the exact submitted bytes in [calldataBytes] and empty [blobBytes],
 * [kzgCommitment] and [kzgProof].
 */
data class ChunkWitness(
  val chunkHash: ByteArray,
  val isCalldata: Boolean,
  val blobBytes: ByteArray,
  val calldataBytes: ByteArray,
  val kzgCommitment: ByteArray,
  val kzgProof: ByteArray,
) {
  init {
    if (isCalldata) {
      require(
        blobBytes.isEmpty() && calldataBytes.isNotEmpty() && kzgCommitment.isEmpty() && kzgProof.isEmpty(),
      ) {
        "calldata chunk must have non-empty calldataBytes and empty blobBytes, kzgCommitment and kzgProof"
      }
    } else {
      require(blobBytes.size == BLOB_BYTES && calldataBytes.isEmpty()) {
        "blob chunk must have exactly $BLOB_BYTES blobBytes and empty calldataBytes, got " +
          "blobBytes.size=${blobBytes.size} calldataBytes.size=${calldataBytes.size}"
      }
      require(kzgCommitment.size == KZG_POINT_BYTES && kzgProof.size == KZG_POINT_BYTES) {
        "blob chunk must have $KZG_POINT_BYTES-byte kzgCommitment and kzgProof, got " +
          "kzgCommitment.size=${kzgCommitment.size} kzgProof.size=${kzgProof.size}"
      }
    }
  }

  override fun equals(other: Any?): Boolean {
    if (this === other) return true
    if (javaClass != other?.javaClass) return false

    other as ChunkWitness

    if (!chunkHash.contentEquals(other.chunkHash)) return false
    if (isCalldata != other.isCalldata) return false
    if (!blobBytes.contentEquals(other.blobBytes)) return false
    if (!calldataBytes.contentEquals(other.calldataBytes)) return false
    if (!kzgCommitment.contentEquals(other.kzgCommitment)) return false
    if (!kzgProof.contentEquals(other.kzgProof)) return false

    return true
  }

  override fun hashCode(): Int {
    var result = chunkHash.contentHashCode()
    result = 31 * result + isCalldata.hashCode()
    result = 31 * result + blobBytes.contentHashCode()
    result = 31 * result + calldataBytes.contentHashCode()
    result = 31 * result + kzgCommitment.contentHashCode()
    result = 31 * result + kzgProof.contentHashCode()
    return result
  }

  override fun toString(): String {
    return "ChunkWitness(chunkHash=${chunkHash.encodeHex()}, isCalldata=$isCalldata, " +
      "blobBytes.size=${blobBytes.size}, calldataBytes.size=${calldataBytes.size}, " +
      "kzgCommitment=${kzgCommitment.encodeHex()}, kzgProof=${kzgProof.encodeHex()})"
  }
}

/**
 * Response of a rollup proof.
 *
 * Mirrors `lineth.coordinator.clients.prover.RollupProofResponseDto`, so that a proof response, whether read from a
 * JSON file or returned by a REST endpoint, deserializes into the DTO and maps onto this domain type. [guestOutput] is
 * the guest's framed SSZ output. The coordinator does not read it: it forwards it unchanged into the rollup-aggregation
 * request, and takes the proven block range from the request's proof index.
 */
data class RollupProofResponseV1(
  val startBlockNumber: ULong,
  val proof: ByteArray,
  val guestOutput: ByteArray,
  val programVk: ByteArray,
) {
  override fun equals(other: Any?): Boolean {
    if (this === other) return true
    if (javaClass != other?.javaClass) return false

    other as RollupProofResponseV1

    if (startBlockNumber != other.startBlockNumber) return false
    if (!proof.contentEquals(other.proof)) return false
    if (!guestOutput.contentEquals(other.guestOutput)) return false
    if (!programVk.contentEquals(other.programVk)) return false

    return true
  }

  override fun hashCode(): Int {
    var result = startBlockNumber.hashCode()
    result = 31 * result + proof.contentHashCode()
    result = 31 * result + guestOutput.contentHashCode()
    result = 31 * result + programVk.contentHashCode()
    return result
  }
}
