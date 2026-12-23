package lineth.contract.l1

import linea.contract.LinethRollupV9
import linea.contract.ValidiumV1
import linea.contract.ValidiumV2
import linea.contract.l1.FinalizationDataV5
import linea.contract.l1.LinethRollupContractVersion
import linea.contract.l1.LinethValidiumContractVersion
import linea.domain.createBlobRecord
import linea.domain.createProofToFinalize
import org.assertj.core.api.Assertions.assertThat
import org.junit.jupiter.api.Test
import org.junit.jupiter.api.assertThrows
import org.web3j.abi.FunctionEncoder
import org.web3j.tx.TransactionManager
import java.math.BigInteger
import kotlin.time.Instant

class FinalizationFunctionBuildersTest {
  private val blob = createBlobRecord(startBlockNumber = 1UL, endBlockNumber = 2UL)
  private val aggregation = createProofToFinalize(firstBlockNumber = 1L, finalBlockNumber = 2L)

  @Test
  fun `builds V6 finalization with a compression proof`() {
    assertThat(
      Web3JLinethRollupFunctionBuilders.buildFinalizeBlocksFunction(
        LinethRollupContractVersion.V6,
        aggregation,
        blob,
        ByteArray(32),
        0L,
      ),
    ).isNotNull()
  }

  @Test
  fun `builds V8 finalization with a compression proof`() {
    assertThat(
      FunctionBuildersV8.buildFinalizeBlocksFunctionV8(
        aggregation,
        blob,
        ByteArray(32),
        0L,
      ),
    ).isNotNull()
  }

  @Test
  fun `builds Validium finalization with a compression proof`() {
    assertThat(
      Web3JLineaValidiumFunctionBuilders.buildFinalizeBlocksFunction(
        LinethValidiumContractVersion.V1,
        aggregation,
        blob,
        ByteArray(32),
        0L,
      ),
    ).isNotNull()
    assertThat(
      Web3JLineaValidiumFunctionBuilders.buildFinalizeBlocksFunction(
        LinethValidiumContractVersion.V2,
        aggregation,
        blob,
        ByteArray(32),
        0L,
      ),
    ).isNotNull()
  }

  @Test
  fun `Validium V2 finalization parameters encode identically to rollup V8`() {
    // Validium V2's FinalizationDataV4 is the same tuple as rollup V8's, so the (positionally
    // encoded) parameter payload must match the battle-tested V8 builder byte for byte. This
    // pins the struct field ORDER, the one thing that can silently corrupt the calldata.
    // Every V4-specific field gets a DISTINCT non-zero value so a swapped or substituted argument
    // (e.g. the two ftx numbers, or the parent vs final ftx rolling hash) changes the encoding.
    val distinctlyPopulatedAggregation = createProofToFinalize(
      firstBlockNumber = 1L,
      finalBlockNumber = 2L,
      parentAggregationFtxNumber = 7UL,
      finalFtxNumber = 9UL,
      parentAggregationFtxRollingHash = ByteArray(32) { 0x0a },
      finalFtxRollingHash = ByteArray(32) { 0x0b },
      filteredAddresses = listOf(ByteArray(20) { 0x0c }, ByteArray(20) { 0x0d }),
    ).copy(
      // createProofToFinalize leaves these zero; make them distinct too so a swap of the adjacent
      // uint256(0) members (l1RollingHashMessageNumber vs l2MerkleTreesDepth) can't pass silently.
      aggregatedVerifierIndex = 1,
      l1RollingHash = ByteArray(32) { 0x0f },
      l1RollingHashMessageNumber = 4L,
      l2MerkleTreesDepth = 5,
    )
    val parentL1RollingHash = ByteArray(32) { 0x0e }
    val parentL1RollingHashMessageNumber = 3L

    val v2 = FunctionEncoder.encode(
      Web3JLineaValidiumFunctionBuilders.buildFinalizeBlockFunctionV2(
        distinctlyPopulatedAggregation,
        blob,
        parentL1RollingHash,
        parentL1RollingHashMessageNumber,
      ),
    )
    val v8 = FunctionEncoder.encode(
      FunctionBuildersV8.buildFinalizeBlocksFunctionV8(
        distinctlyPopulatedAggregation,
        blob,
        parentL1RollingHash,
        parentL1RollingHashMessageNumber,
      ),
    )
    // strip the 4-byte selectors ("0x" + 8 hex chars); the parameter encoding must be identical
    assertThat(v2.substring(10)).isEqualTo(v8.substring(10))
  }

  @Test
  fun `Validium acceptShnarfData is unchanged between V1 and V2`() {
    // We reuse the V1 encoding for V2 because acceptShnarfData is identical in both ABIs. The wrapper
    // FUNC_ constants only carry the function NAME, so comparing them would pass even if the argument
    // lists diverged; compare full encoded calldata instead, using the independently-generated V1 and
    // V2 wrappers as the reference encoders (encodeFunctionCall builds calldata without a connection).
    val prevShnarf = ByteArray(32) { 0x0a }
    val expectedShnarf = ByteArray(32) { 0x0b }
    val finalStateRootHash = ByteArray(32) { 0x0c }

    val zeroAddress = "0x0000000000000000000000000000000000000000"
    val v1Reference = ValidiumV1.load(zeroAddress, null, null as TransactionManager?, null)
      .acceptShnarfData(prevShnarf, expectedShnarf, finalStateRootHash)
      .encodeFunctionCall()
    val v2Reference = ValidiumV2.load(zeroAddress, null, null as TransactionManager?, null)
      .acceptShnarfData(prevShnarf, expectedShnarf, finalStateRootHash)
      .encodeFunctionCall()
    // The two generated wrappers must agree (name, argument types and order), and our shared builder
    // must produce those exact bytes for both versions.
    assertThat(v2Reference).isEqualTo(v1Reference)

    val blobWithDistinctShnarfData = blob.copy(
      blobCompressionProof = blob.blobCompressionProof!!.copy(
        prevShnarf = prevShnarf,
        expectedShnarf = expectedShnarf,
        finalStateRootHash = finalStateRootHash,
      ),
    )
    listOf(LinethValidiumContractVersion.V1, LinethValidiumContractVersion.V2).forEach { version ->
      val encoded = FunctionEncoder.encode(
        Web3JLineaValidiumFunctionBuilders.buildAcceptShnarfDataFunction(version, listOf(blobWithDistinctShnarfData)),
      )
      assertThat(encoded).isEqualTo(v1Reference)
    }
  }

  @Test
  fun `rejects finalization without a compression proof`() {
    val unprovenBlob = blob.copy(blobCompressionProof = null)

    listOf<() -> Unit>(
      {
        Web3JLinethRollupFunctionBuilders.buildFinalizeBlocksFunction(
          LinethRollupContractVersion.V6,
          aggregation,
          unprovenBlob,
          ByteArray(32),
          0L,
        )
      },
      {
        FunctionBuildersV8.buildFinalizeBlocksFunctionV8(
          aggregation,
          unprovenBlob,
          ByteArray(32),
          0L,
        )
      },
      {
        Web3JLineaValidiumFunctionBuilders.buildFinalizeBlocksFunction(
          LinethValidiumContractVersion.V1,
          aggregation,
          unprovenBlob,
          ByteArray(32),
          0L,
        )
      },
      {
        Web3JLineaValidiumFunctionBuilders.buildFinalizeBlocksFunction(
          LinethValidiumContractVersion.V2,
          aggregation,
          unprovenBlob,
          ByteArray(32),
          0L,
        )
      },
    ).forEach { buildFunction ->
      val exception = assertThrows<IllegalArgumentException> { buildFunction() }
      assertThat(exception)
        .hasMessage(
          "aggregationLastBlob.blobCompressionProof must be set when building the finalization function",
        )
    }
  }

  // Every field gets a DISTINCT value so a swapped or misplaced argument (the two timestamps, the two tail bytes,
  // parentDataRollingHash vs endDataRollingHash, ...) changes the encoding or fails an assertion.
  private fun distinctlyPopulatedFinalizationV5() = FinalizationDataV5(
    aggregatedProof = ByteArray(8) { 0x01 },
    verifierHash = ByteArray(32) { 0x11 },
    parentBlockHash = ByteArray(32) { 0x02 },
    endBlockNumber = 200UL,
    lastFinalizedTimestamp = Instant.fromEpochSeconds(1_000),
    finalTimestamp = Instant.fromEpochSeconds(2_000),
    lastFinalizedL1RollingHashMessageNumber = 10UL,
    l1RollingHashMessageNumber = 11UL,
    l2MerkleTreesDepth = 5u,
    lastFinalizedForcedTransactionNumber = 12UL,
    finalForcedTransactionNumber = 13UL,
    finalBlockHash = ByteArray(32) { 0x06 },
    parentDataRollingHash = ByteArray(32) { 0x07 },
    endDataRollingHash = ByteArray(32) { 0x08 },
    parentDataTailTakeBytes = 14UL,
    finalDataTailDiscardBytes = 15UL,
    aggregationProgramKey = ByteArray(32) { 0x10 },
    l2MerkleRoots = listOf(ByteArray(32) { 0x09 }, ByteArray(32) { 0x0a }),
    filteredAddresses = listOf(ByteArray(20) { 0x0b }),
    programKeys = listOf(ByteArray(32) { 0x0c }, ByteArray(32) { 0x0d }),
    l2MessagingBlocksOffsets = byteArrayOf(0x00, 0x01, 0x00, 0x02),
  )

  @Test
  fun `builds V9 finalization with the domain data mapped onto the contract struct`() {
    val finalization = distinctlyPopulatedFinalizationV5()

    val function = FunctionBuildersV9.buildFinalizeBlocksFunctionV9(finalization)

    val struct = function.inputParameters[2] as LinethRollupV9.FinalizationDataV5
    assertThat(struct.parentBlockHash).isEqualTo(finalization.parentBlockHash)
    assertThat(struct.endBlockNumber).isEqualTo(BigInteger.valueOf(200))
    assertThat(struct.lastFinalizedTimestamp).isEqualTo(BigInteger.valueOf(1_000))
    assertThat(struct.finalTimestamp).isEqualTo(BigInteger.valueOf(2_000))
    assertThat(struct.lastFinalizedL1RollingHashMessageNumber).isEqualTo(BigInteger.valueOf(10))
    assertThat(struct.l1RollingHashMessageNumber).isEqualTo(BigInteger.valueOf(11))
    assertThat(struct.l2MerkleTreesDepth).isEqualTo(BigInteger.valueOf(5))
    assertThat(struct.lastFinalizedForcedTransactionNumber).isEqualTo(BigInteger.valueOf(12))
    assertThat(struct.finalForcedTransactionNumber).isEqualTo(BigInteger.valueOf(13))
    assertThat(struct.finalBlockHash).isEqualTo(finalization.finalBlockHash)
    assertThat(struct.parentDataRollingHash).isEqualTo(finalization.parentDataRollingHash)
    assertThat(struct.endDataRollingHash).isEqualTo(finalization.endDataRollingHash)
    assertThat(struct.parentDataTailTakeBytes).isEqualTo(BigInteger.valueOf(14))
    assertThat(struct.finalDataTailDiscardBytes).isEqualTo(BigInteger.valueOf(15))
    assertThat(struct.aggregationProgramKey).isEqualTo(finalization.aggregationProgramKey)
    assertThat(struct.l2MerkleRoots).containsExactlyElementsOf(finalization.l2MerkleRoots)
    assertThat(struct.filteredAddresses).containsExactly("0x" + "0b".repeat(20))
    assertThat(struct.programKeys).containsExactlyElementsOf(finalization.programKeys)
    assertThat(struct.l2MessagingBlocksOffsets).isEqualTo(finalization.l2MessagingBlocksOffsets)

    // The function name and parameter types must be the ones of the generated wrapper (i.e. the ABI):
    // encodeFunctionCall builds the calldata without a connection.
    val zeroAddress = "0x0000000000000000000000000000000000000000"
    val reference = LinethRollupV9.load(zeroAddress, null, null as TransactionManager?, null)
      .finalizeBlocks(finalization.aggregatedProof, finalization.verifierHash, struct)
      .encodeFunctionCall()
    assertThat(FunctionEncoder.encode(function)).isEqualTo(reference)
  }

  @Test
  fun `Validium V3 finalization parameters encode identically to rollup V9`() {
    // Validium V3's FinalizationDataV5 is the same tuple as rollup V9's, so the (positionally encoded)
    // parameter payload must match byte for byte. This pins the struct field ORDER of the Validium builder.
    val finalization = distinctlyPopulatedFinalizationV5()

    val v3 = FunctionEncoder.encode(Web3JLineaValidiumFunctionBuilders.buildFinalizeBlocksFunctionV3(finalization))
    val v9 = FunctionEncoder.encode(FunctionBuildersV9.buildFinalizeBlocksFunctionV9(finalization))

    // strip the 4-byte selectors ("0x" + 8 hex chars); the parameter encoding must be identical
    assertThat(v3.substring(10)).isEqualTo(v9.substring(10))
  }

  @Test
  fun `V9 and Validium V3 finalization reject filtered addresses that are not 20 bytes`() {
    val finalization = distinctlyPopulatedFinalizationV5().copy(filteredAddresses = listOf(ByteArray(32)))

    listOf<() -> Unit>(
      { FunctionBuildersV9.buildFinalizeBlocksFunctionV9(finalization) },
      { Web3JLineaValidiumFunctionBuilders.buildFinalizeBlocksFunctionV3(finalization) },
    ).forEach { buildFunction ->
      assertThat(assertThrows<IllegalArgumentException> { buildFunction() })
        .hasMessage("filteredAddresses[0] must be 20 bytes (address), got 32")
    }
  }
}
