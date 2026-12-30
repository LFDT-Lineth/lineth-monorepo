package lineth.da

import io.vertx.core.json.JsonObject
import org.apache.tuweni.bytes.Bytes
import org.assertj.core.api.Assertions.assertThat
import org.hyperledger.besu.ethereum.rlp.BytesValueRLPOutput
import org.hyperledger.besu.ethereum.rlp.RLP
import org.hyperledger.besu.ethereum.rlp.RLPOutput
import org.junit.jupiter.api.BeforeEach
import org.junit.jupiter.api.Test
import java.math.BigInteger

/** The decompressor of the library over the blobs of the compressor and the stream, over Linea mainnet blocks. */
class ZigDaDecompressorTest {
  private val genesis = ByteArray(32) { 0x11 }
  private val conflationBlocks = 10

  private data class BlockView(
    val timestamp: ULong,
    val blockHash: String,
    val prevRandao: String,
    val transactions: List<String>,
    val froms: List<String>,
  )

  /** The blobs of a stream whose segment i holds the window blocks [conflations]`[i]` and ends at block i + 1. */
  private class SealedStream(val blobs: List<SealedBlob>, val conflations: List<IntRange>)

  @BeforeEach
  fun requireInputs() {
    MainnetWindow.requireAvailable()
  }

  private val windowConflations: List<IntRange> by lazy {
    (0 until MainnetWindow.size step conflationBlocks).map { first ->
      first until minOf(first + conflationBlocks, MainnetWindow.size)
    }
  }

  private val windowFrames: List<ByteArray> by lazy {
    ZigDaCompressorFactory.bundled.create(DaCodecVersion.V1, MainnetWindow.chainId).use { compressor ->
      windowConflations.map { compressor.compress(MainnetWindow.blocks(it.first, it.count())) }
    }
  }

  private fun sealWindow(repeats: Int): SealedStream {
    val conflations = List(repeats) { windowConflations }.flatten()
    val frames = List(repeats) { windowFrames }.flatten()
    val blobs = ZigDaStreamFactory.bundled.open(DaCodecVersion.V1, DaStreamPosition.fresh(genesis)).use { stream ->
      frames.flatMapIndexed { index, frame -> stream.append(frame, (index + 1).toULong()) } +
        listOfNotNull(stream.flush())
    }
    return SealedStream(blobs, conflations)
  }

  private fun sealWindowOverBlobs(minBlobs: Int): SealedStream {
    val windowBytes = windowFrames.sumOf { DaConstants.SEGMENT_LENGTH_PREFIX_BYTES + it.size }
    val repeats = (minBlobs - 1) * DaConstants.BLOB_PAYLOAD_CAPACITY / windowBytes + 1
    return sealWindow(repeats).also { assertThat(it.blobs).hasSizeGreaterThanOrEqualTo(minBlobs) }
  }

  private fun decompressor(): DaDecompressor = ZigDaDecompressorFactory.bundled().create(DaCodecVersion.V1)

  private fun decode(blocks: List<ByteArray>): List<BlockView> =
    blocks.map { block ->
      val input = RLP.input(Bytes.wrap(block))
      input.enterList()
      val timestamp = input.readLongScalar().toULong()
      val blockHash = input.readBytes().toHexString()
      val prevRandao = input.readBytes().toHexString()
      val transactions = mutableListOf<String>()
      input.enterList()
      while (!input.isEndOfCurrentList) transactions.add(input.readBytes().toHexString())
      input.leaveList()
      val froms = mutableListOf<String>()
      input.enterList()
      while (!input.isEndOfCurrentList) froms.add(input.readBytes().toHexString())
      input.leaveList()
      input.leaveList()
      BlockView(timestamp, blockHash, prevRandao, transactions, froms)
    }

  private fun windowViews(conflations: List<IntRange>): List<BlockView> =
    conflations.flatMap { it.toList() }.map { index ->
      BlockView(
        MainnetWindow.timestamp(index),
        MainnetWindow.blockHash(index),
        MainnetWindow.prevRandao(index),
        MainnetWindow.transactions(index).map { strippedTransaction(it).toHexString() },
        MainnetWindow.senders(index),
      )
    }

  /** The signature- and chain-ID-stripped encoding of a transaction, built from the fields the node reported. */
  private fun strippedTransaction(json: JsonObject): Bytes {
    fun bytes(hex: String): Bytes = Bytes.fromHexString(hex)

    fun writeAccessList(out: RLPOutput) {
      out.startList()
      json.getJsonArray("accessList").map { it as JsonObject }.forEach { entry ->
        out.startList()
        out.writeBytes(bytes(entry.getString("address")))
        out.startList()
        entry.getJsonArray("storageKeys").map { it as String }.forEach { out.writeBytes(bytes(it)) }
        out.endList()
        out.endList()
      }
      out.endList()
    }

    fun encode(vararg fields: String): Bytes {
      val out = BytesValueRLPOutput()
      out.startList()
      fields.forEach { field ->
        when (field) {
          "to" -> out.writeBytes(bytes(json.getString("to") ?: "0x"))
          "data" -> out.writeBytes(bytes(json.getString("data")))
          "accessList" -> writeAccessList(out)
          else -> out.writeBigIntegerScalar(BigInteger(json.getString(field).removePrefix("0x"), 16))
        }
      }
      out.endList()
      return out.encoded()
    }

    return when (val type = (json.getString("type") ?: "0x00").removePrefix("0x").toInt(16)) {
      0 -> encode("nonce", "gasPrice", "gasLimit", "to", "value", "data")
      1 -> Bytes.concatenate(
        Bytes.of(1),
        encode("nonce", "gasPrice", "gasLimit", "to", "value", "data", "accessList"),
      )
      2 -> Bytes.concatenate(
        Bytes.of(2),
        encode(
          "nonce",
          "maxPriorityFeePerGas",
          "maxFeePerGas",
          "gasLimit",
          "to",
          "value",
          "data",
          "accessList",
        ),
      )
      else -> throw AssertionError("transaction type $type is outside the types of the window")
    }
  }

  private fun assertRangeRoundTrips(sealed: SealedStream, firstConflation: Int, lastConflation: Int) {
    val ends = sealed.blobs.flatMapIndexed { blobIndex, blob -> blob.segmentEnds.map { blobIndex to it } }
    assertThat(ends).hasSize(sealed.conflations.size)
    val (parentBlob, parentEnd) = ends[firstConflation - 1]
    val (finalBlob, finalEnd) = ends[lastConflation]
    val firstBlob = if (parentEnd.unusedTailBytes == 0u) parentBlob + 1 else parentBlob

    val blocks = decompressor().use {
      it.decompress(
        sealed.blobs.subList(firstBlob, finalBlob + 1).map { blob -> blob.blob },
        parentSharedBlobCarryOverTailBytes = parentEnd.unusedTailBytes,
        finalSharedBlobCarryOverTailBytes = finalEnd.unusedTailBytes,
      )
    }

    assertThat(decode(blocks))
      .isEqualTo(windowViews(sealed.conflations.subList(firstConflation, lastConflation + 1)))
  }

  @Test
  fun `the blobs of the window decompress to exactly its blocks in order`() {
    val sealed = sealWindow(repeats = 1)

    val blocks = decompressor().use { it.decompress(sealed.blobs.map { blob -> blob.blob }) }

    assertThat(decode(blocks)).isEqualTo(windowViews(sealed.conflations))
  }

  @Test
  fun `a range between two segment ends of the window decompresses to the conflations in between`() {
    val sealed = sealWindow(repeats = 1)

    assertRangeRoundTrips(sealed, firstConflation = 2, lastConflation = sealed.conflations.size - 3)
  }

  @Test
  fun `a stream over several blobs decompresses to its blocks in order`() {
    val sealed = sealWindowOverBlobs(minBlobs = 3)

    val blocks = decompressor().use { it.decompress(sealed.blobs.map { blob -> blob.blob }) }

    assertThat(decode(blocks)).isEqualTo(windowViews(sealed.conflations))
  }

  @Test
  fun `a range across several blobs decompresses to the conflations in between`() {
    val sealed = sealWindowOverBlobs(minBlobs = 3)

    assertRangeRoundTrips(sealed, firstConflation = 1, lastConflation = sealed.conflations.size - 2)
  }

  @Test
  fun `a frame above the frame limit is LIMIT_EXCEEDED naming its segment`() {
    val sealed = sealWindow(repeats = 1)
    val factory = ZigDaDecompressorFactory.bundled(DecompressionLimits(maxFrameContentBytes = 1))
    factory.create(DaCodecVersion.V1).use { decompressor ->
      expectError(DaDecompressorErrorType.LIMIT_EXCEEDED, "segment 0") {
        decompressor.decompress(sealed.blobs.map { it.blob })
      }
    }
  }

  @Test
  fun `frames above the total limit are LIMIT_EXCEEDED naming the segment that crosses it`() {
    val sealed = sealWindow(repeats = 1)
    val factory = ZigDaDecompressorFactory.bundled(DecompressionLimits(maxDecompressedBytes = 1))
    factory.create(DaCodecVersion.V1).use { decompressor ->
      expectError(DaDecompressorErrorType.LIMIT_EXCEEDED, "segment 0") {
        decompressor.decompress(sealed.blobs.map { it.blob })
      }
    }
  }

  @Test
  fun `limits outside 1 to the largest JVM array are INVALID_ARGUMENT`() {
    val aboveArrays = Int.MAX_VALUE.toLong() + 1
    listOf(
      { DecompressionLimits(maxFrameContentBytes = 0) },
      { DecompressionLimits(maxFrameContentBytes = aboveArrays) },
      { DecompressionLimits(maxDecompressedBytes = 0) },
      { DecompressionLimits(maxDecompressedBytes = aboveArrays) },
    ).forEach { limits ->
      expectError(DaDecompressorErrorType.INVALID_ARGUMENT, "has to be from 1 to ${Int.MAX_VALUE}") { limits() }
    }
  }

  @Test
  fun `limits of the largest JVM array decompress the window`() {
    val sealed = sealWindow(repeats = 1)
    val largest = DecompressionLimits(Int.MAX_VALUE.toLong(), Int.MAX_VALUE.toLong())

    val blocks = ZigDaDecompressorFactory.bundled(largest).create(DaCodecVersion.V1).use {
      it.decompress(sealed.blobs.map { blob -> blob.blob })
    }

    assertThat(decode(blocks)).isEqualTo(windowViews(sealed.conflations))
  }

  @Test
  fun `no blobs is INVALID_ARGUMENT`() {
    decompressor().use { decompressor ->
      expectError(DaDecompressorErrorType.INVALID_ARGUMENT, "no blobs") { decompressor.decompress(emptyList()) }
    }
  }

  @Test
  fun `a blob of the wrong size is INVALID_ARGUMENT naming its index`() {
    decompressor().use { decompressor ->
      val blob = ByteArray(DaConstants.BLOB_BYTES)

      expectError(DaDecompressorErrorType.INVALID_ARGUMENT, "blob 1") {
        decompressor.decompress(listOf(blob, ByteArray(DaConstants.BLOB_BYTES - 1)))
      }
    }
  }

  @Test
  fun `a blob that is no packed payload is INVALID_STREAM`() {
    decompressor().use { decompressor ->
      val blob = ByteArray(DaConstants.BLOB_BYTES) { 0xff.toByte() }

      expectError(DaDecompressorErrorType.INVALID_STREAM, "not the canonical packing") {
        decompressor.decompress(listOf(blob))
      }
    }
  }

  @Test
  fun `a final tail that cuts a segment is INVALID_STREAM`() {
    val sealed = sealWindow(repeats = 1)
    decompressor().use { decompressor ->
      expectError(DaDecompressorErrorType.INVALID_STREAM, "length of segment") {
        decompressor.decompress(sealed.blobs.map { it.blob }, finalSharedBlobCarryOverTailBytes = 1u)
      }
    }
  }

  @Test
  fun `a decompressor stays usable after a rejected call`() {
    val sealed = sealWindow(repeats = 1)
    decompressor().use { decompressor ->
      expectError(DaDecompressorErrorType.INVALID_STREAM, "length of segment") {
        decompressor.decompress(sealed.blobs.map { it.blob }, finalSharedBlobCarryOverTailBytes = 1u)
      }

      val blocks = decompressor.decompress(sealed.blobs.map { it.blob })

      assertThat(decode(blocks)).isEqualTo(windowViews(sealed.conflations))
    }
  }

  @Test
  fun `calls after close are refused`() {
    val sealed = sealWindow(repeats = 1)
    val decompressor = decompressor()
    decompressor.close()

    expectError(DaDecompressorErrorType.INVALID_ARGUMENT, "closed") {
      decompressor.decompress(sealed.blobs.map { it.blob })
    }
    decompressor.close()
  }
}
