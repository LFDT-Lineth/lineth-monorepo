package lineth.da

import org.apache.tuweni.bytes.Bytes
import org.assertj.core.api.Assertions.assertThat
import org.hyperledger.besu.ethereum.rlp.RLP
import org.junit.jupiter.api.BeforeEach
import org.junit.jupiter.api.Test

/** The decompressor of the library over the blobs of the compressor and the stream, over Linea mainnet blocks. */
class ZigDaDecompressorTest {
  private val genesis = ByteArray(32) { 0x11 }
  private val conflationBlocks = 10

  private data class BlockView(
    val timestamp: ULong,
    val blockHash: String,
    val prevRandao: String,
    val transactionCount: Int,
    val froms: List<String>,
  )

  /** The blobs of a stream whose segment i holds the window blocks [conflations]`[i]` and ends at block i + 1. */
  private class SealedStream(val blobs: List<SealedBlob>, val conflations: List<IntRange>)

  @BeforeEach
  fun requireInputs() {
    MainnetWindow.assumeAvailable()
  }

  private val windowConflations by lazy {
    (0 until MainnetWindow.size step conflationBlocks).map { first ->
      first until minOf(first + conflationBlocks, MainnetWindow.size)
    }
  }

  private val windowFrames by lazy {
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

  private fun decompressor(): DaDecompressor = ZigDaDecompressorFactory.bundled.create(DaCodecVersion.V1)

  private fun decode(blocks: List<ByteArray>): List<BlockView> =
    blocks.map { block ->
      val input = RLP.input(Bytes.wrap(block))
      input.enterList()
      val timestamp = input.readLongScalar().toULong()
      val blockHash = input.readBytes().toHexString()
      val prevRandao = input.readBytes().toHexString()
      var transactionCount = 0
      input.enterList()
      while (!input.isEndOfCurrentList) {
        input.skipNext()
        transactionCount++
      }
      input.leaveList()
      val froms = mutableListOf<String>()
      input.enterList()
      while (!input.isEndOfCurrentList) froms.add(input.readBytes().toHexString())
      input.leaveList()
      input.leaveList()
      BlockView(timestamp, blockHash, prevRandao, transactionCount, froms)
    }

  private fun windowViews(conflations: List<IntRange>): List<BlockView> =
    conflations.flatMap { it.toList() }.map { index ->
      val froms = MainnetWindow.senders(index)
      BlockView(
        MainnetWindow.timestamp(index),
        MainnetWindow.blockHash(index),
        MainnetWindow.prevRandao(index),
        froms.size,
        froms,
      )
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
