package lineth.conflation.calculators

import linea.domain.BlocksConflation
import lineth.conflation.calculators.DaTestConflations.baseTime
import lineth.conflation.calculators.DaTestConflations.conflation
import lineth.conflation.calculators.DaTestConflations.encoder
import lineth.conflation.calculators.DaTestConflations.genesisDataRollingHash
import lineth.coordination.riscv.da.FakeDaCompressor
import lineth.coordination.riscv.da.FakeDaStream
import lineth.da.DaCodecVersion
import lineth.da.DaConstants.BLOB_BYTES
import lineth.da.DaConstants.BLOB_PAYLOAD_CAPACITY
import lineth.da.DaConstants.KZG_POINT_BYTES
import lineth.da.DaConstants.SEGMENT_LENGTH_PREFIX_BYTES
import lineth.da.DaStream
import lineth.da.DaStreamErrorType
import lineth.da.DaStreamException
import lineth.da.DaStreamPosition
import lineth.da.SealedBlob
import lineth.da.SegmentEnd
import org.assertj.core.api.Assertions.assertThat
import org.assertj.core.api.Assertions.assertThatThrownBy
import org.junit.jupiter.api.Test
import kotlin.time.Duration.Companion.minutes
import kotlin.time.Duration.Companion.seconds

class GlobalBlobCalculatorTest {
  private val events = mutableListOf<BlobEvent>()

  private fun calculator(
    stream: DaStream = FakeDaStream(DaStreamPosition.fresh(genesisDataRollingHash)),
    triggers: List<BlobTriggerCalculator> = emptyList(),
    blobDeadline: kotlin.time.Duration? = null,
    sharedBlobCarryOverTailBytes: UInt = 0u,
  ) = GlobalBlobCalculator(
    FakeDaCompressor(),
    stream,
    triggers,
    encoder,
    { events += it },
    blobDeadline,
    sharedBlobCarryOverTailBytes,
  )

  private fun BlobEvent.conflationEnds(): List<ULong> = conflations.map { it.conflation.conflation.endBlockNumber }

  // A = 50k, B = 100k, C = 40k, D = 80k: blob1 = [A, start of B], blob2 = [end of B, C, start of D], blob3 = [end of D].
  private val a = conflation(1UL, 50_000)
  private val b = conflation(2UL, 100_000)
  private val c = conflation(3UL, 40_000)
  private val d = conflation(4UL, 80_000)

  @Test
  fun `pairs each sealed blob's cut points with the oldest queued conflations and reports next`() {
    val calculator = calculator()

    calculator.newConflation(a)
    assertThat(events).isEmpty()
    calculator.newConflation(b)
    assertThat(events).hasSize(1)
    calculator.newConflation(c)
    assertThat(events).hasSize(1)
    calculator.newConflation(d)

    assertThat(events).hasSize(2)
    assertThat(events[0].conflationEnds()).containsExactly(1UL)
    assertThat(
      events[0].conflations.single().cut,
    ).isEqualTo(SegmentEnd(1UL, unusedTailBytes = (BLOB_PAYLOAD_CAPACITY - 50_000).toUInt()))
    assertThat(events[0].next!!.conflation).isEqualTo(b)
    assertThat(events[0].flushed).isFalse()
    assertThat(events[1].conflationEnds()).containsExactly(2UL, 3UL)
    assertThat(events[1].conflations.map { it.cut.unusedTailBytes })
      .containsExactly((BLOB_PAYLOAD_CAPACITY - 19_953).toUInt(), (BLOB_PAYLOAD_CAPACITY - 59_953).toUInt())
    assertThat(events[1].next!!.conflation).isEqualTo(d)
    assertThat(
      SEGMENT_LENGTH_PREFIX_BYTES + events[1].conflations.first().conflation.frame.size,
    ).isEqualTo(100_000)
  }

  @Test
  fun `a conflation spanning blobs produces events without conflations, then ends in a later blob`() {
    val calculator = calculator()
    val spanning = conflation(2UL, 3 * BLOB_PAYLOAD_CAPACITY)

    calculator.newConflation(conflation(1UL, 10_000))
    calculator.newConflation(spanning)
    assertThat(calculator.tryFlush()).isTrue()

    assertThat(events.map { it.conflationEnds() }).containsExactly(listOf(1UL), emptyList(), emptyList(), listOf(2UL))
    assertThat(events.take(3).map { it.next!!.conflation }).containsOnly(spanning)
    assertThat(events.last().flushed).isTrue()
    assertThat(events.last().next).isNull()
  }

  @Test
  fun `a target block number flushes the blob right after that conflation`() {
    val calculator = calculator(triggers = listOf(BlobTriggerCalculatorByTargetBlockNumbers(setOf(2UL))))

    calculator.newConflation(conflation(1UL, 10_000))
    assertThat(events).isEmpty()
    calculator.newConflation(conflation(2UL, 10_000))

    assertThat(events).hasSize(1)
    assertThat(events.single().conflationEnds()).containsExactly(1UL, 2UL)
    assertThat(events.single().flushed).isTrue()
    assertThat(events.single().next).isNull()
  }

  @Test
  fun `a conflation whose append seals a blob and that hits a trigger seals two different blobs`() {
    val calculator = calculator(triggers = listOf(BlobTriggerCalculatorByTargetBlockNumbers(setOf(4UL))))
    listOf(a, b, c).forEach(calculator::newConflation)
    events.clear()

    // D needs a new blob, so its append seals blob2 = [end of B, C, start of D]; the trigger then flushes blob3.
    calculator.newConflation(d)

    assertThat(events).hasSize(2)
    assertThat(events[0].conflationEnds()).containsExactly(2UL, 3UL)
    assertThat(events[0].flushed).isFalse()
    assertThat(events[0].next!!.conflation).isEqualTo(d)
    assertThat(events[1].conflationEnds()).containsExactly(4UL)
    assertThat(events[1].flushed).isTrue()
    assertThat(events[1].next).isNull()
    assertThat(events[1].blob.parentDataRollingHash).isEqualTo(events[0].blob.dataRollingHash)
    assertThat(events[1].blob.payloadBytes).isLessThan(BLOB_PAYLOAD_CAPACITY.toUInt())
  }

  @Test
  fun `a trigger on a conflation spanning blobs flushes the blob where it ends`() {
    val calculator = calculator(triggers = listOf(BlobTriggerCalculatorByTargetBlockNumbers(setOf(2UL))))
    val spanning = conflation(2UL, 2 * BLOB_PAYLOAD_CAPACITY)

    calculator.newConflation(conflation(1UL, 10_000))
    calculator.newConflation(spanning)

    assertThat(events.map { it.conflationEnds() }).containsExactly(listOf(1UL), emptyList(), listOf(2UL))
    assertThat(events.map { it.flushed }).containsExactly(false, false, true)
    assertThat(calculator.tryFlush()).isFalse()
  }

  @Test
  fun `a hard fork flushes the blob before the first conflation after the fork`() {
    val fork = baseTime + 1.minutes
    val calculator = calculator(
      triggers = listOf(BlobTriggerCalculatorByHardForkTimestamp(listOf(fork))),
    )

    calculator.newConflation(conflation(1UL, 10_000, timestamp = fork - 10.seconds))
    calculator.newConflation(conflation(2UL, 10_000, timestamp = fork - 5.seconds))
    assertThat(events).isEmpty()
    calculator.newConflation(conflation(3UL, 10_000, timestamp = fork))

    assertThat(events).hasSize(1)
    assertThat(events.single().conflationEnds()).containsExactly(1UL, 2UL)
    assertThat(events.single().flushed).isTrue()
    assertThat(calculator.tryFlush()).isTrue()
    assertThat(events.last().conflationEnds()).containsExactly(3UL)
  }

  @Test
  fun `a first conflation at a hard fork goes into the open blob`() {
    val fork = baseTime + 1.minutes
    val calculator = calculator(triggers = listOf(BlobTriggerCalculatorByHardForkTimestamp(listOf(fork))))

    calculator.newConflation(conflation(1UL, 10_000, timestamp = fork))

    assertThat(events).isEmpty()
    assertThat(calculator.tryFlush()).isTrue()
    assertThat(events.single().conflationEnds()).containsExactly(1UL)
  }

  @Test
  fun `the blob deadline flushes once the oldest unsealed conflation is old enough`() {
    val calculator = calculator(blobDeadline = 1.minutes)
    val first = conflation(1UL, 10_000, timestamp = baseTime)
    calculator.newConflation(first)

    assertThat(calculator.checkDeadline(baseTime + 59.seconds)).isFalse()
    assertThat(events).isEmpty()
    assertThat(calculator.checkDeadline(baseTime + 60.seconds)).isTrue()
    assertThat(events.single().conflationEnds()).containsExactly(1UL)
    assertThat(calculator.checkDeadline(baseTime + 10.minutes)).isFalse()
  }

  @Test
  fun `multi-block conflations are paired with cut points by their end block`() {
    // Same layout as a, b, c, d: blob1 = [1..3, start of 4..7], blob2 = [end of 4..7, 8..9, start of 10..12].
    val first = conflation(1UL, 3UL, 50_000)
    val second = conflation(4UL, 7UL, 100_000)
    val third = conflation(8UL, 9UL, 40_000)
    val fourth = conflation(10UL, 12UL, 80_000)

    calculator().apply { listOf(first, second, third, fourth).forEach(::newConflation) }

    assertThat(events).hasSize(2)
    assertThat(events[0].conflations.single().conflation.conflation).isEqualTo(first)
    assertThat(
      events[0].conflations.single().cut,
    ).isEqualTo(SegmentEnd(3UL, unusedTailBytes = (BLOB_PAYLOAD_CAPACITY - 50_000).toUInt()))
    assertThat(events[0].next!!.conflation).isEqualTo(second)
    assertThat(events[1].conflations.map { it.conflation.conflation }).containsExactly(second, third)
    assertThat(events[1].conflations.map { it.cut.conflationEndBlock }).containsExactly(7UL, 9UL)
    assertThat(events[1].next!!.conflation).isEqualTo(fourth)
  }

  @Test
  fun `the blob deadline counts from the oldest conflation's first block, not its last`() {
    val calculator = calculator(blobDeadline = 1.minutes)
    // Blocks 1..5 at baseTime, +2s, ..., +8s.
    calculator.newConflation(conflation(1UL, 5UL, 10_000, firstTimestamp = baseTime))

    assertThat(calculator.checkDeadline(baseTime + 59.seconds)).isFalse()
    assertThat(calculator.checkDeadline(baseTime + 60.seconds)).isTrue()
    assertThat(events.single().conflationEnds()).containsExactly(5UL)
  }

  @Test
  fun `a target block number flushes only when a multi-block conflation ends at it`() {
    val calculator = calculator(triggers = listOf(BlobTriggerCalculatorByTargetBlockNumbers(setOf(5UL, 7UL))))

    // 5 is inside 4..6: no flush.
    calculator.newConflation(conflation(1UL, 3UL, 10_000))
    calculator.newConflation(conflation(4UL, 6UL, 10_000))
    assertThat(events).isEmpty()
    // 7 ends 7..7: the blob is flushed right after it.
    calculator.newConflation(conflation(7UL, 7UL, 10_000))

    assertThat(events.single().conflationEnds()).containsExactly(3UL, 6UL, 7UL)
    assertThat(events.single().flushed).isTrue()
  }

  @Test
  fun `a hard fork compares the last block of the previous conflation with the first block of the next`() {
    val fork = baseTime + 1.minutes
    val calculator = calculator(
      triggers = listOf(BlobTriggerCalculatorByHardForkTimestamp(listOf(fork))),
    )

    // Blocks 1..3 at fork-20s, -18s, -16s; blocks 4..6 at fork-6s, -4s, -2s: no fork between them.
    calculator.newConflation(conflation(1UL, 3UL, 10_000, firstTimestamp = fork - 20.seconds))
    calculator.newConflation(conflation(4UL, 6UL, 10_000, firstTimestamp = fork - 6.seconds))
    assertThat(events).isEmpty()
    // Blocks 7..9 start at the fork: the open blob is flushed before them.
    calculator.newConflation(conflation(7UL, 9UL, 10_000, firstTimestamp = fork))

    assertThat(events.single().conflationEnds()).containsExactly(3UL, 6UL)
    assertThat(events.single().flushed).isTrue()
    assertThat(calculator.tryFlush()).isTrue()
    assertThat(events.last().conflationEnds()).containsExactly(9UL)
  }

  @Test
  fun `tryFlush with no open blob flushes nothing`() {
    val calculator = calculator()

    assertThat(calculator.tryFlush()).isFalse()
    assertThat(events).isEmpty()
  }

  @Test
  fun `after resuming inside a shared blob, flushing is skipped until the shared blob is re-sealed`() {
    calculator().apply { listOf(a, b, c, d).forEach(::newConflation) }
    val blob2 = events[1].blob
    val cutAfterC = events[1].conflations.last().cut
    val position = DaStreamPosition(
      dataRollingHash = blob2.dataRollingHash,
      sharedBlobCarryOverTailBytes = cutAfterC.unusedTailBytes,
      sharedBlob = blob2.blob,
      parentBlobDataRollingHash = blob2.parentDataRollingHash,
    )
    events.clear()
    val resumed = calculator(
      stream = FakeDaStream(position),
      sharedBlobCarryOverTailBytes = position.sharedBlobCarryOverTailBytes,
      blobDeadline = 1.seconds,
    )

    assertThat(resumed.tryFlush()).isFalse()
    assertThat(resumed.checkDeadline(baseTime + 1000.minutes)).isFalse()
    resumed.newConflation(d)

    assertThat(events).hasSize(1)
    assertThat(events.single().blob.blob).isEqualTo(blob2.blob)
    assertThat(events.single().conflations).isEmpty()
    assertThat(events.single().next!!.conflation).isEqualTo(d)
    assertThat(resumed.tryFlush()).isTrue()
    assertThat(events.last().conflationEnds()).containsExactly(4UL)
  }

  /** Seals a short (flushed) blob [a, short], and returns the stream position after a's cut inside it. */
  private fun positionInsideShortFlushedBlob(short: BlocksConflation): Pair<DaStreamPosition, BlobEvent> {
    calculator().apply {
      newConflation(a)
      newConflation(short)
      tryFlush()
    }
    val flushed = events.single()
    events.clear()
    val position = DaStreamPosition(
      dataRollingHash = flushed.blob.dataRollingHash,
      sharedBlobCarryOverTailBytes = flushed.conflations.first().cut.unusedTailBytes,
      sharedBlob = flushed.blob.blob,
      parentBlobDataRollingHash = flushed.blob.parentDataRollingHash,
    )
    return position to flushed
  }

  @Test
  fun `once the carry-over tail of a resumed short shared blob is filled, tryFlush re-seals it without waiting`() {
    val short = conflation(2UL, 30_000)
    val (position, original) = positionInsideShortFlushedBlob(short)
    val resumed = calculator(
      stream = FakeDaStream(position),
      sharedBlobCarryOverTailBytes = position.sharedBlobCarryOverTailBytes,
    )

    assertThat(resumed.tryFlush()).isFalse()
    // The segment fills the shared blob exactly, so append does not seal it: the blob stays open until flushed.
    resumed.newConflation(short)
    assertThat(events).isEmpty()

    assertThat(resumed.tryFlush()).isTrue()
    assertThat(events.single().blob.blob).isEqualTo(original.blob.blob)
    assertThat(events.single().flushed).isTrue()
    assertThat(events.single().conflationEnds()).containsExactly(2UL)
  }

  @Test
  fun `once the carry-over tail of a resumed short shared blob is filled, the blob deadline re-seals it`() {
    val short = conflation(2UL, 30_000)
    val (position, original) = positionInsideShortFlushedBlob(short)
    val resumed = calculator(
      stream = FakeDaStream(position),
      sharedBlobCarryOverTailBytes = position.sharedBlobCarryOverTailBytes,
      blobDeadline = 1.seconds,
    )

    resumed.newConflation(short)

    assertThat(resumed.checkDeadline(baseTime + 1000.minutes)).isTrue()
    assertThat(events.single().blob.blob).isEqualTo(original.blob.blob)
  }

  @Test
  fun `a failed append leaves the conflation unqueued`() {
    calculator().apply { listOf(a, b, c, d).forEach(::newConflation) }
    val blob2 = events[1].blob
    val position = DaStreamPosition(
      dataRollingHash = blob2.dataRollingHash,
      sharedBlobCarryOverTailBytes = events[1].conflations.last().cut.unusedTailBytes,
      sharedBlob = blob2.blob,
      parentBlobDataRollingHash = blob2.parentDataRollingHash,
    )
    events.clear()
    val resumed = calculator(
      stream = FakeDaStream(position),
      sharedBlobCarryOverTailBytes = position.sharedBlobCarryOverTailBytes,
    )

    assertThatThrownBy { resumed.newConflation(conflation(4UL, 80_001)) }
      .isInstanceOfSatisfying(DaStreamException::class.java) {
        assertThat(it.errorType).isEqualTo(DaStreamErrorType.SEEDED_BLOB_MISMATCH)
      }
    resumed.newConflation(d)
    resumed.tryFlush()

    assertThat(events.last().conflationEnds()).containsExactly(4UL)
  }

  @Test
  fun `a cut that does not match the oldest queued conflation fails`() {
    val stream = ScriptedDaStream(sealOnAppend = listOf(blobWithCuts(SegmentEnd(99UL, 10u))))
    val calculator = calculator(stream = stream)

    assertThatThrownBy { calculator.newConflation(conflation(1UL, 10_000)) }
      .isInstanceOf(IllegalStateException::class.java)
      .hasMessageContaining("does not match the oldest queued conflation")
  }

  @Test
  fun `a flushed blob without conflations fails`() {
    val stream = ScriptedDaStream(flushResult = blobWithCuts())
    val calculator = calculator(stream = stream)

    assertThatThrownBy { calculator.tryFlush() }
      .isInstanceOf(IllegalStateException::class.java)
      .hasMessageContaining("a flushed blob must end at least one conflation")
  }

  private fun blobWithCuts(vararg cuts: SegmentEnd) = SealedBlob(
    blob = ByteArray(BLOB_BYTES),
    chunkHash = ByteArray(32),
    kzgCommitment = ByteArray(KZG_POINT_BYTES),
    kzgProof = ByteArray(KZG_POINT_BYTES),
    parentDataRollingHash = ByteArray(32),
    dataRollingHash = ByteArray(32),
    payloadBytes = BLOB_PAYLOAD_CAPACITY.toUInt(),
    segmentEnds = cuts.toList(),
  )

  /** Returns scripted blobs from append and flush. */
  private inner class ScriptedDaStream(
    private val sealOnAppend: List<SealedBlob> = emptyList(),
    private val flushResult: SealedBlob? = null,
  ) : DaStream {
    override val version = DaCodecVersion.FAKE
    override fun append(frame: ByteArray, conflationEndBlock: ULong): List<SealedBlob> = sealOnAppend
    override fun flush(): SealedBlob? = flushResult
    override fun close() = Unit
  }
}
