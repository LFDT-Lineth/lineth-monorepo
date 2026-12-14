package lineth.coordinator.clients.prover

import linea.clients.ConflationWitness
import linea.clients.ExecutionInfo
import linea.clients.ForcedTransaction
import linea.clients.L2ExecutionProofRequestV1
import linea.clients.RollupAggregationProofRequestV1
import linea.clients.RollupProofRequestV1
import linea.domain.BlockIntervalProofIndex
import linea.domain.ExecutionPayload
import linea.domain.Withdrawal
import linea.ethapi.ExecutionWitness
import linea.forcedtx.ForcedTransactionInclusionResult
import linea.kotlin.encodeHex
import linea.kotlin.toHexString
import lineth.coordinator.clients.prover.serialization.JsonSerialization
import lineth.coordinator.config.v2.GuestForkConfig
import org.assertj.core.api.Assertions.assertThat
import org.assertj.core.api.Assertions.assertThatThrownBy
import org.junit.jupiter.api.Test
import java.math.BigInteger
import kotlin.time.Duration.Companion.seconds
import kotlin.time.Instant

/**
 * Verifies that the RISC-V proof-request mappers encode every field of a domain request into its request DTO
 * (domain `ByteArray` -> DTO `String` (hex), domain `ULong` -> DTO `Long`) and assemble the request envelope
 * (`guestProgramId`, `provingSystem`, `metadata` block range, params) correctly. Covers the transport-free mappers; the file-based
 * mappers (which resolve inlined proofs through a transport) are exercised by the file-based client tests.
 */
class RiscvProofRequestDtoMapperTest {
  private val chainId = 59144L
  private val forkName = "Amsterdam"
  private val l2MessageServiceAddress = "0x508ca82df566dcd1b0019d2dedf7e3d6f7ad6dde"
  private val coinbase = RiscvProverClientTestFixtures.COINBASE

  @Test
  fun `serialized payload includes slot zero and omits absent slot`() {
    val mapper = JsonSerialization.proofResponseMapperV1
    val dto = executionPayload().copy(slotNumber = 0UL).toDto()
    val json = mapper.readTree(mapper.writeValueAsString(dto))
    assertThat(json.get("slotNumber").longValue()).isZero()

    val oldPayload = executionPayload().copy(slotNumber = null).toDto()
    assertThat(mapper.readTree(mapper.writeValueAsString(oldPayload)).has("slotNumber")).isFalse()
  }

  @Test
  fun `L2ExecutionProofRequestDtoMapper encodes every field`() {
    val request = l2Request()
    val execution = request.executions.first()

    val dto = L2ExecutionProofRequestDtoMapper(
      RiscvProverClientTestFixtures.L2_EXECUTION_PROGRAM_ID,
      RiscvProverClientTestFixtures.PROVING_SYSTEM_VERSION,
      l2MessageServiceAddress,
      forkName,
    ).invoke(request).get()

    assertThat(dto).isEqualTo(
      L2ExecutionProofRequestDto(
        guestProgramId = RiscvProverClientTestFixtures.L2_EXECUTION_PROGRAM_ID,
        provingSystem = RiscvProverClientTestFixtures.PROVING_SYSTEM_VERSION,
        proofRequest = L2ExecutionProofRequestParamsDto(
          parentFtxRollingHash = request.parentFtxRollingHash.encodeHex(),
          parentFtxNumber = request.parentFtxNumber.toLong(),
          payloads = listOf(
            PayloadInputDto(
              statelessInput = StatelessInputDto(
                newPayloadRequest = NewPayloadRequestDto(
                  executionPayload = expectedExecutionPayloadDto(execution.executionPayload),
                  versionedHashes = emptyList(),
                  parentBeaconBlockRoot = execution.parentBeaconBlockRoot.encodeHex(),
                  executionRequests = execution.executionRequests.map { it.encodeHex() },
                ),
                executionWitness = ExecutionWitnessDto(
                  state = execution.executionWitness.state.map { it.encodeHex() },
                  codes = execution.executionWitness.codes.map { it.encodeHex() },
                  headers = execution.executionWitness.headers.map { it.encodeHex() },
                ),
              ),
              rollupExtension = RollupExtensionDto(
                forcedTransactions = listOf(
                  ForcedTransactionDto(
                    number = 17,
                    deadline = 1000600,
                    signedTxRlp = byteArrayOf(0x02).encodeHex(),
                    acceptance = ForcedTransactionAcceptance.INCLUDED,
                  ),
                ),
              ),
            ),
          ),
          chainConfig = ChainConfigDto(
            l2MessageServiceAddress = l2MessageServiceAddress,
            coinbase = coinbase,
            chainId = chainId,
            forkName = forkName,
            systemContracts = SystemContractsDto(
              beaconRoots = "0x000f3df6d732807ef1319fb7b8bb8522d0beac02",
              historyStorage = "0x0000f90827f1c53a10cb7a02335b175320002935",
              deposit = "0x94d4a7449b968b839dcbc64a61f195ca300986ae",
              withdrawalRequest = "0x66355689a9f067eeb9dc9d899e4192676988279c",
              consolidationRequest = "0xf0e003f0de2d583ae28fa8cbf66aa096cdace3ff",
              builderDepositRequest = "0x0000bff46984e3725691fa540a8c7589300d8282",
              builderExitRequest = "0x000064d678505ad48f8ccb093bc65613800e8282",
            ),
          ),
        ),
        metadata = MetaDataDto(
          startBlockNumber = 1000501,
          endBlockNumber = 1000501,
          startBlockTimestamp = request.startBlockTimestamp.epochSeconds,
          endBlockTimestamp = request.endBlockTimestamp.epochSeconds,
          transactionsCount = execution.executionPayload.transactions.size.toLong(),
          totalGasUsed = execution.executionPayload.gasUsed.toLong(),
        ),
      ),
    )
  }

  @Test
  fun `L2ExecutionProofRequestDtoMapper names the fork in effect at the first block and its guest`() {
    val request = l2Request()
    val firstBlockTimestamp = request.startBlockTimestamp
    fun guestOf(vararg laterForks: GuestForkConfig): Pair<String, String> =
      L2ExecutionProofRequestDtoMapper(
        "0x05a",
        RiscvProverClientTestFixtures.PROVING_SYSTEM_VERSION,
        l2MessageServiceAddress,
        "Osaka",
        laterForks.toList(),
      ).invoke(request).get().let { it.proofRequest.chainConfig.forkName to it.guestProgramId }

    assertThat(guestOf()).isEqualTo("Osaka" to "0x05a")
    assertThat(guestOf(GuestForkConfig("Amsterdam", firstBlockTimestamp + 1.seconds, "0x0a3")))
      .isEqualTo("Osaka" to "0x05a")
    assertThat(guestOf(GuestForkConfig("Amsterdam", firstBlockTimestamp, "0x0a3")))
      .isEqualTo("Amsterdam" to "0x0a3")
    assertThat(
      guestOf(
        GuestForkConfig("Amsterdam", firstBlockTimestamp - 10.seconds, "0x0a3"),
        GuestForkConfig("Bogota", firstBlockTimestamp, "0x0b0"),
      ),
    ).isEqualTo("Bogota" to "0x0b0")
  }

  @Test
  fun `L2ExecutionProofRequestDtoMapper rejects a conflation that spans a fork`() {
    val request = l2Request()
    val execution = request.executions.single()
    val nextBlockTimestamp = execution.executionPayload.timestamp + 12UL
    val spanningRequest = request.copy(
      executions = listOf(
        execution,
        execution.copy(
          blockNumber = execution.blockNumber + 1UL,
          executionPayload = execution.executionPayload.copy(
            blockNumber = execution.blockNumber + 1UL,
            timestamp = nextBlockTimestamp,
          ),
        ),
      ),
    )
    val mapper = L2ExecutionProofRequestDtoMapper(
      "0x05a",
      RiscvProverClientTestFixtures.PROVING_SYSTEM_VERSION,
      l2MessageServiceAddress,
      "Osaka",
      listOf(GuestForkConfig("Amsterdam", Instant.fromEpochSeconds(nextBlockTimestamp.toLong()), "0x0a3")),
    )

    assertThatThrownBy { mapper.invoke(spanningRequest).get() }
      .hasStackTraceContaining("conflation 1000501..1000502 spans the activation of fork Amsterdam")
  }

  @Test
  fun `L2ExecutionProofRequestDtoMapper throws on unsupported forced-transaction inclusion result`() {
    val badRequest = l2Request(acceptance = ForcedTransactionInclusionResult.BadPrecompile)

    assertThatThrownBy {
      L2ExecutionProofRequestDtoMapper(
        RiscvProverClientTestFixtures.L2_EXECUTION_PROGRAM_ID,
        RiscvProverClientTestFixtures.PROVING_SYSTEM_VERSION,
        l2MessageServiceAddress,
        forkName,
      ).invoke(badRequest)
    }
      .isInstanceOf(IllegalArgumentException::class.java)
      .hasMessageContaining("Unsupported FTX inclusion result")
  }

  @Test
  fun `FileBasedRollupProofRequestDtoMapper inlines transport-resolved l2-execution proofs`() {
    val l2Executions = listOf(
      blockIntervalProofIndex(1000501UL, 1000510UL),
      blockIntervalProofIndex(1000511UL, 1000520UL),
    )
    val conflation = ConflationWitness(
      blockRlps = listOf(byteArrayOf(0x0c), byteArrayOf(0x0d)),
    )
    val chunks = listOf(RiscvProverClientTestFixtures.blobChunkWitness(0x1e))
    val request = RollupProofRequestV1(
      conflations = listOf(conflation),
      l2Executions = l2Executions,
      chunks = chunks,
      parentDataRollingHash = ByteArray(32) { 0x1c },
      parentSharedBlobCarryOverTailBytes = 0u,
    )
    val l2ExecutionProofTransport = FakeL2ExecutionProofTransport()

    val dto = RollupProofRequestDtoMapper(
      RiscvProverClientTestFixtures.ROLLUP_PROGRAM_ID,
      RiscvProverClientTestFixtures.PROVING_SYSTEM_VERSION,
      chainId,
      l2ExecutionProofTransport::findResponse,
    ).invoke(request).get()

    assertThat(dto).isEqualTo(
      FileBasedRollupProofRequestDto(
        guestProgramId = RiscvProverClientTestFixtures.ROLLUP_PROGRAM_ID,
        provingSystem = RiscvProverClientTestFixtures.PROVING_SYSTEM_VERSION,
        proofRequest = RollupProofRequestParamsDto(
          chainId = chainId,
          conflations = listOf(
            ConflationWitnessDto(
              blockRlps = conflation.blockRlps.map { it.encodeHex() },
            ),
          ),
          l2ExecutionProofs = l2Executions.map { proofIndex ->
            val resolved = l2ExecutionProofTransport.findResponse(proofIndex).get()!!
            L2ExecutionProofResponseDto(
              proof = resolved.proof,
              startBlockNumber = resolved.startBlockNumber,
              guestOutput = resolved.guestOutput,
              programVk = resolved.programVk,
            )
          },
          chunks = chunks.map {
            ChunkWitnessDto(
              chunkHash = it.chunkHash.encodeHex(),
              isCalldata = false,
              blobBytes = it.blobBytes.encodeHex(),
              calldataBytes = "0x",
              kzgCommitment = "0x" + "1f".repeat(48),
              kzgProof = "0x" + "20".repeat(48),
            )
          },
          parentDataRollingHash = request.parentDataRollingHash.encodeHex(),
          parentSharedBlobCarryOverTailBytes = 0,
        ),
        metadata = MetaDataDto(
          startBlockNumber = 1000501,
          endBlockNumber = 1000520,
          startBlockTimestamp = request.startBlockTimestamp.epochSeconds,
        ),
      ),
    )
  }

  @Test
  fun `FileBasedRollupProofRequestDtoMapper reports a missing l2-execution proof`() {
    val proofIndex = blockIntervalProofIndex(1000501UL, 1000510UL)
    val request = RollupProofRequestV1(
      conflations = listOf(ConflationWitness(blockRlps = emptyList())),
      l2Executions = listOf(proofIndex),
      chunks = listOf(RiscvProverClientTestFixtures.blobChunkWitness()),
      parentDataRollingHash = ByteArray(32),
      parentSharedBlobCarryOverTailBytes = 0u,
    )
    val transport = FakeL2ExecutionProofTransport(responseProvider = { null })

    assertThatThrownBy {
      RollupProofRequestDtoMapper(
        RiscvProverClientTestFixtures.ROLLUP_PROGRAM_ID,
        RiscvProverClientTestFixtures.PROVING_SYSTEM_VERSION,
        chainId,
        transport::findResponse,
      ).invoke(request).get()
    }
      .hasRootCauseInstanceOf(IllegalArgumentException::class.java)
      .hasRootCauseMessage("L2 execution proof response was not found for proofIndex=$proofIndex")
  }

  @Test
  fun `FileBasedRollupAggregationProofRequestDtoMapper inlines transport-resolved rollup proofs`() {
    val rollupProofs = listOf(
      blockIntervalProofIndex(1000501UL, 1000520UL),
      blockIntervalProofIndex(1000521UL, 1000567UL),
    )
    val request = RollupAggregationProofRequestV1(rollupProofs = rollupProofs)
    val rollupProofTransport = FakeRollupProofTransport()

    val dto = RollupAggregationProofRequestDtoMapper(
      RiscvProverClientTestFixtures.ROLLUP_AGGREGATION_PROGRAM_ID,
      RiscvProverClientTestFixtures.PROVING_SYSTEM_VERSION,
      rollupProofTransport::findResponse,
    ).invoke(request).get()

    assertThat(dto).isEqualTo(
      FileBasedRollupAggregationProofRequestDto(
        guestProgramId = RiscvProverClientTestFixtures.ROLLUP_AGGREGATION_PROGRAM_ID,
        provingSystem = RiscvProverClientTestFixtures.PROVING_SYSTEM_VERSION,
        proofRequest = FileBasedRollupAggregationProofRequestParamsDto(
          rollupProofs = rollupProofs.map { proofIndex ->
            val resolved = rollupProofTransport.findResponse(proofIndex).get()!!
            RollupProofResponseDto(
              proof = resolved.proof,
              startBlockNumber = resolved.startBlockNumber,
              guestOutput = resolved.guestOutput,
              programVk = resolved.programVk,
            )
          },
        ),
        metadata = MetaDataDto(
          startBlockNumber = 1000501,
          endBlockNumber = 1000567,
          startBlockTimestamp = request.startBlockTimestamp.epochSeconds,
        ),
      ),
    )
  }

  @Test
  fun `FileBasedRollupAggregationProofRequestDtoMapper reports a missing rollup proof`() {
    val proofIndex = blockIntervalProofIndex(1000501UL, 1000520UL)
    val request = RollupAggregationProofRequestV1(rollupProofs = listOf(proofIndex))
    val transport = FakeRollupProofTransport(responseProvider = { null })

    assertThatThrownBy {
      RollupAggregationProofRequestDtoMapper(
        RiscvProverClientTestFixtures.ROLLUP_AGGREGATION_PROGRAM_ID,
        RiscvProverClientTestFixtures.PROVING_SYSTEM_VERSION,
        transport::findResponse,
      ).invoke(request).get()
    }
      .hasRootCauseInstanceOf(IllegalArgumentException::class.java)
      .hasRootCauseMessage("Rollup proof response was not found for proofIndex=$proofIndex")
  }

  private fun l2Request(
    acceptance: ForcedTransactionInclusionResult = ForcedTransactionInclusionResult.Included,
  ): L2ExecutionProofRequestV1 = L2ExecutionProofRequestV1(
    executions = listOf(
      ExecutionInfo(
        blockNumber = 1000501UL,
        parentBeaconBlockRoot = ByteArray(32) { 0x42 },
        executionPayload = executionPayload(),
        executionWitness = ExecutionWitness(
          state = listOf(byteArrayOf(0x11)),
          codes = listOf(byteArrayOf(0x22)),
          headers = listOf(byteArrayOf(0x33)),
        ),
        executionRequests = emptyList(),
        forcedTransactions = listOf(
          ForcedTransaction(
            ftxNumber = 17UL,
            deadlineBlockNumber = 1000600UL,
            signedTxRlp = byteArrayOf(0x02),
            acceptance = acceptance,
          ),
        ),
      ),
    ),
    chainId = chainId.toULong(),
    coinbase = coinbase,
    systemContracts = RiscvProverClientTestFixtures.SYSTEM_CONTRACTS,
    parentFtxRollingHash = ByteArray(32) { 0x1a },
    parentFtxNumber = 8UL,
  )

  private fun executionPayload(): ExecutionPayload = ExecutionPayload(
    parentHash = ByteArray(32) { 0x1a },
    feeRecipient = ByteArray(20) { 0x1b },
    stateRoot = ByteArray(32) { 0x1c },
    receiptsRoot = ByteArray(32) { 0x1d },
    logsBloom = ByteArray(256) { 0x1e },
    prevRandao = ByteArray(32) { 0x1f },
    blockNumber = 1000501UL,
    gasLimit = 60_000_000UL,
    gasUsed = 30_000_000UL,
    timestamp = 1763000123UL,
    extraData = byteArrayOf(0x01),
    baseFeePerGas = BigInteger.valueOf(7),
    blockHash = ByteArray(32) { 0x2a },
    transactions = listOf(byteArrayOf(0xde.toByte(), 0xad.toByte())),
    withdrawals = listOf(
      Withdrawal(index = 1UL, validatorIndex = 7UL, address = ByteArray(20) { 0x2b }, amount = 32UL),
    ),
    blobGasUsed = 0UL,
    excessBlobGas = 0UL,
    blockAccessList = byteArrayOf(0xc0.toByte()),
    slotNumber = 42UL,
  )

  private fun expectedExecutionPayloadDto(payload: ExecutionPayload): ExecutionPayloadDto = ExecutionPayloadDto(
    parentHash = payload.parentHash.encodeHex(),
    feeRecipient = payload.feeRecipient.encodeHex(),
    stateRoot = payload.stateRoot.encodeHex(),
    receiptsRoot = payload.receiptsRoot.encodeHex(),
    logsBloom = payload.logsBloom.encodeHex(),
    prevRandao = payload.prevRandao.encodeHex(),
    blockNumber = payload.blockNumber.toLong(),
    gasLimit = payload.gasLimit.toLong(),
    gasUsed = payload.gasUsed.toLong(),
    timestamp = payload.timestamp.toLong(),
    extraData = payload.extraData.encodeHex(),
    baseFeePerGas = payload.baseFeePerGas.toHexString(),
    blockHash = payload.blockHash.encodeHex(),
    transactions = payload.transactions.map { it.encodeHex() },
    withdrawals = payload.withdrawals.map {
      WithdrawalDto(
        index = it.index.toLong(),
        validatorIndex = it.validatorIndex.toLong(),
        address = it.address.encodeHex(),
        amount = it.amount.toLong(),
      )
    },
    blobGasUsed = payload.blobGasUsed.toLong(),
    excessBlobGas = payload.excessBlobGas.toLong(),
    blockAccessList = payload.blockAccessList.encodeHex(),
    slotNumber = payload.slotNumber?.toLong(),
  )

  private fun blockIntervalProofIndex(start: ULong, end: ULong): BlockIntervalProofIndex = BlockIntervalProofIndex(
    startBlockNumber = start,
    endBlockNumber = end,
    startBlockTimestamp = Instant.fromEpochSeconds(1763000000),
    hash = ByteArray(32) { 1 },
  )
}
