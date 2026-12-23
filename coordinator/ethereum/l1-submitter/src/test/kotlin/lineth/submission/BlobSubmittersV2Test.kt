package lineth.submission

import linea.contract.l1.FakeLinethRollupSmartContractClient
import linea.contract.l1.FakeLinethValidiumSmartContractClient
import linea.contract.l1.LinethRollupSmartContractClient
import linea.domain.BlobData
import linea.domain.BlobSubmittedEvent
import linea.domain.RiscvRollupRecord
import linea.domain.createBlobData
import linea.domain.createRiscvRollupRecord
import org.assertj.core.api.Assertions.assertThat
import org.junit.jupiter.api.Test
import kotlin.random.Random

class BlobSubmittersV2Test {
  private val hashes = List(5) { Random.nextBytes(32) }
  private val blobs = List(4) { createBlobData(parentDataRollingHash = hashes[it], dataRollingHash = hashes[it + 1]) }

  // rollup1 = [b0, b1, b2] ending inside b2; rollup2 = [b2 (shared), b3] ending inside b3; rollup3 lies inside b3.
  private val rollup1 =
    record(1UL, 10UL, hashes[0], hashes[3], blobs.subList(0, 3), parentCarryOver = 0u, finalCarryOver = 100u)
  private val rollup2 =
    record(11UL, 20UL, hashes[3], hashes[4], blobs.subList(2, 4), parentCarryOver = 100u, finalCarryOver = 50u)
  private val rollup3 =
    record(21UL, 30UL, hashes[4], hashes[4], blobs.subList(3, 4), parentCarryOver = 50u, finalCarryOver = 10u)
  private val rollups = listOf(rollup1, rollup2, rollup3)

  private val submittedEvents = mutableListOf<BlobSubmittedEvent>()

  private fun record(
    startBlockNumber: ULong,
    endBlockNumber: ULong,
    parentDataRollingHash: ByteArray,
    dataRollingHash: ByteArray,
    blobsData: List<BlobData>,
    parentCarryOver: UInt,
    finalCarryOver: UInt,
  ): RiscvRollupRecord =
    createRiscvRollupRecord(
      startBlockNumber = startBlockNumber,
      endBlockNumber = endBlockNumber,
      parentDataRollingHash = parentDataRollingHash,
      dataRollingHash = dataRollingHash,
      parentSharedBlobCarryOverTailBytes = parentCarryOver,
      parentBlobDataRollingHash = if (parentCarryOver > 0u) blobsData.first().parentDataRollingHash else null,
      finalSharedBlobCarryOverTailBytes = finalCarryOver,
      blobsData = blobsData,
    )

  private fun toSubmit(aggregationEndBlockNumbers: Set<ULong>): List<BlobToSubmit> =
    BlobSubmissionCoordinatorV2.toBlobsToSubmit(rollups, aggregationEndBlockNumbers)

  private fun eip4844Submitter(contract: LinethRollupSmartContractClient, targetBlobsPerTransaction: UInt = 2U) =
    BlobSubmitterAsEIP4844MultipleBlobsPerTxV2(
      contract = contract,
      targetBlobsPerTransaction = targetBlobsPerTransaction,
      gasPriceCapProvider = null,
      blobSubmittedEventConsumer = { submittedEvents.add(it) },
    )

  @Test
  fun `lists a shared blob once, and a rollup inside it extends that blob`() {
    val blobsToSubmit = toSubmit(setOf(30UL))

    assertThat(blobsToSubmit.map { it.blobData }).containsExactlyElementsOf(blobs)
    assertThat(blobsToSubmit.map { it.endsRollup }).containsExactly(false, false, true, true)
    // b3 ends rollup2 and rollup3, which lies inside it and ends the aggregation
    assertThat(blobsToSubmit[3].startBlockNumber).isEqualTo(11UL)
    assertThat(blobsToSubmit[3].endBlockNumber).isEqualTo(30UL)
    assertThat(blobsToSubmit.map { it.endsAggregation }).containsExactly(false, false, false, true)
  }

  @Test
  fun `several rollups inside the same blob extend it once each`() {
    // rollup4 also lies inside b3; rollup5 starts inside b3 and ends on a fresh blob b4
    val b4 = createBlobData(parentDataRollingHash = hashes[4], dataRollingHash = Random.nextBytes(32))
    val rollup4 =
      record(31UL, 40UL, hashes[4], hashes[4], blobs.subList(3, 4), parentCarryOver = 10u, finalCarryOver = 5u)
    val rollup5 =
      record(41UL, 50UL, hashes[4], b4.dataRollingHash, listOf(blobs[3], b4), parentCarryOver = 5u, finalCarryOver = 0u)

    // an aggregation ends at rollup3, partway through b3, and the next one at rollup5
    val blobsToSubmit =
      BlobSubmissionCoordinatorV2.toBlobsToSubmit(rollups + listOf(rollup4, rollup5), setOf(30UL, 50UL))

    assertThat(blobsToSubmit.map { it.blobData }).containsExactlyElementsOf(blobs + b4)
    // b3 is listed once, from rollup2's start to rollup4's end, and keeps the aggregation end of rollup3
    val b3 = blobsToSubmit[3]
    assertThat(b3.startBlockNumber).isEqualTo(11UL)
    assertThat(b3.endBlockNumber).isEqualTo(40UL)
    assertThat(b3.endBlockTimestamp).isEqualTo(rollup4.endBlockTimestamp)
    assertThat(blobsToSubmit.map { it.endsRollup }).containsExactly(false, false, true, true, true)
    assertThat(blobsToSubmit.map { it.endsAggregation }).containsExactly(false, false, false, true, true)
    assertThat(blobsToSubmit[4].startBlockNumber).isEqualTo(41UL)
    // the aggregation end splits the transactions at b3
    assertThat(groupIntoTransactions(blobsToSubmit, 3).map { tx -> tx.map { it.blobData } })
      .containsExactly(blobs.subList(0, 3), listOf(blobs[3]), listOf(b4))
  }

  @Test
  fun `a first rollup inside a blob already on L1 has no blob to submit`() {
    assertThat(BlobSubmissionCoordinatorV2.toBlobsToSubmit(listOf(rollup3), setOf(30UL))).isEmpty()
  }

  @Test
  fun `packs blobs of different rollups in the same transaction`() {
    val contract = FakeLinethRollupSmartContractClient()

    val txHashes = eip4844Submitter(contract).submitBlobs(toSubmit(setOf(30UL))).get()

    assertThat(txHashes).hasSize(2)
    assertThat(contract.submittedBlobs).hasSize(2)
    val (tx1, tx2) = contract.submittedBlobs
    assertThat(tx1.blobs).containsExactly(blobs[0].blobBytes, blobs[1].blobBytes)
    assertThat(tx1.parentDataRollingHash).isEqualTo(hashes[0])
    assertThat(tx1.storedDataRollingHash).isEqualTo(hashes[2])
    // b2 ends rollup1 and b3 is rollup2's
    assertThat(tx2.blobs).containsExactly(blobs[2].blobBytes, blobs[3].blobBytes)
    assertThat(tx2.parentDataRollingHash).isEqualTo(hashes[2])
    assertThat(tx2.storedDataRollingHash).isEqualTo(hashes[4])
    // only the data rolling hash of each transaction's last blob is stored on L1
    assertThat(contract.dataRollingHashExists(dataRollingHash = hashes[2]).get()).isTrue()
    assertThat(contract.dataRollingHashExists(dataRollingHash = hashes[3]).get()).isFalse()
    assertThat(contract.dataRollingHashExists(dataRollingHash = hashes[4]).get()).isTrue()
    assertThat(contract.currentNonce()).isEqualTo(2UL)
    // tx1 ends no rollup; tx2 ends rollup1, then rollup2 and rollup3
    assertThat(submittedEvents.map { it.endBlockNumber }).containsExactly(30UL)
  }

  @Test
  fun `ends a transaction at an aggregation's last blob`() {
    val contract = FakeLinethRollupSmartContractClient()

    eip4844Submitter(contract, targetBlobsPerTransaction = 6U).submitBlobs(toSubmit(setOf(10UL, 30UL))).get()

    assertThat(contract.submittedBlobs).hasSize(2)
    val (tx1, tx2) = contract.submittedBlobs
    assertThat(tx1.blobs).containsExactly(blobs[0].blobBytes, blobs[1].blobBytes, blobs[2].blobBytes)
    assertThat(tx1.storedDataRollingHash).isEqualTo(hashes[3])
    assertThat(tx2.blobs).containsExactly(blobs[3].blobBytes)
    assertThat(tx2.parentDataRollingHash).isEqualTo(hashes[3])
    assertThat(submittedEvents.map { it.endBlockNumber }).containsExactly(10UL, 30UL)
  }

  @Test
  fun `does not emit a blob submitted event before a rollup's last blob is submitted`() {
    val contract = FakeLinethRollupSmartContractClient()

    eip4844Submitter(contract).submitBlobs(toSubmit(setOf(30UL)).take(2)).get()

    assertThat(contract.submittedBlobs.single().storedDataRollingHash).isEqualTo(hashes[2])
    assertThat(submittedEvents).isEmpty()
  }

  @Test
  fun `holds back a trailing underfilled transaction that does not end an aggregation`() {
    val contract = FakeLinethRollupSmartContractClient()
    // a tick capped at 3 blobs: [b0, b1] fills a transaction, [b2] neither does nor ends the aggregation
    val blobsOfTick = toSubmit(setOf(30UL)).take(3)

    val txHashes = eip4844Submitter(contract).submitBlobs(blobsOfTick).get()

    assertThat(txHashes).hasSize(1)
    assertThat(contract.submittedBlobs.single().blobs).containsExactly(blobs[0].blobBytes, blobs[1].blobBytes)
    assertThat(contract.dataRollingHashExists(dataRollingHash = hashes[3]).get()).isFalse()
    assertThat(submittedEvents).isEmpty()
  }

  @Test
  fun `submits nothing, not even an eth_call, when the only transaction is held back`() {
    val contract = FakeLinethRollupSmartContractClient()
    val blobsOfTick = toSubmit(setOf(30UL)).take(1)

    eip4844Submitter(contract).submitBlobCall(blobsOfTick).get()
    assertThat(eip4844Submitter(contract).submitBlobs(blobsOfTick).get()).isEmpty()

    assertThat(contract.ethCalledBlobs).isEmpty()
    assertThat(contract.submittedBlobs).isEmpty()
  }

  @Test
  fun `eth_call checks only the first transaction`() {
    val contract = FakeLinethRollupSmartContractClient()

    eip4844Submitter(contract).submitBlobCall(toSubmit(setOf(30UL))).get()

    assertThat(contract.ethCalledBlobs.single().blobs).containsExactly(blobs[0].blobBytes, blobs[1].blobBytes)
    // an eth_call sends no transaction: nothing is stored on L1
    assertThat(contract.submittedBlobs).isEmpty()
    assertThat(contract.dataRollingHashExists(dataRollingHash = hashes[2]).get()).isFalse()
    assertThat(contract.currentNonce()).isEqualTo(0UL)
    assertThat(submittedEvents).isEmpty()
  }

  @Test
  fun `validium accepts the rolling hash range of each aggregation in one transaction`() {
    val contract = FakeLinethValidiumSmartContractClient()
    val submitter = ValidiumBlobSubmitterV2(
      contract = contract,
      gasPriceCapProvider = null,
      blobSubmittedEventConsumer = { submittedEvents.add(it) },
    )

    assertThat(submitter.submitBlobs(toSubmit(setOf(10UL, 30UL))).get()).hasSize(2)

    assertThat(contract.submittedCalls.map { it.parentDataRollingHash to it.storedDataRollingHash })
      .containsExactly(hashes[0] to hashes[3], hashes[3] to hashes[4])
    assertThat(contract.submittedCalls.map { it.nonce }).containsExactly(0UL, 1UL)
    assertThat(contract.dataRollingHashExists(dataRollingHash = hashes[3]).get()).isTrue()
    assertThat(contract.dataRollingHashExists(dataRollingHash = hashes[4]).get()).isTrue()
    assertThat(submittedEvents.map { it.endBlockNumber }).containsExactly(10UL, 30UL)
  }

  @Test
  fun `validium eth_call checks only the first transaction, without storing it`() {
    val contract = FakeLinethValidiumSmartContractClient()
    val submitter = ValidiumBlobSubmitterV2(
      contract = contract,
      gasPriceCapProvider = null,
      blobSubmittedEventConsumer = { submittedEvents.add(it) },
    )

    submitter.submitBlobCall(toSubmit(setOf(10UL, 30UL))).get()

    assertThat(contract.ethCalledCalls.map { it.parentDataRollingHash to it.storedDataRollingHash })
      .containsExactly(hashes[0] to hashes[3])
    assertThat(contract.submittedCalls).isEmpty()
    assertThat(contract.dataRollingHashExists(dataRollingHash = hashes[3]).get()).isFalse()
    assertThat(contract.currentNonce()).isEqualTo(0UL)
    assertThat(submittedEvents).isEmpty()
  }
}
