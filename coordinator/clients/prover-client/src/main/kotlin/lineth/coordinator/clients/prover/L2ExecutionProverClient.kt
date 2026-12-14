package lineth.coordinator.clients.prover

import linea.clients.L2ExecutionProofRequestV1
import linea.clients.L2ExecutionProofResponseV1
import linea.clients.L2ExecutionProverClientV1
import linea.clients.ProverProofTransport
import linea.crypto.HashFunction
import linea.crypto.Sha256HashFunction
import linea.domain.BlockIntervalProofIndex
import linea.ethapi.SystemContracts
import linea.kotlin.decodeHex
import linea.kotlin.encodeHex
import lineth.coordinator.config.v2.GuestForkConfig
import org.apache.logging.log4j.LogManager
import org.apache.logging.log4j.Logger
import tech.pegasys.teku.infrastructure.async.SafeFuture
import kotlin.time.Instant

/**
 * Maps a [L2ExecutionProofRequestV1] domain request to the RISC-V l2-execution proof request DTO described by
 * `rollup_spec/src/rollup_spec/prover_io/schemas/getZkL2ExecutionProofV1.request.schema.json`.
 *
 * The request names the fork in effect at its first block and that fork's guest: [forkName] and [guestProgramId]
 * until the first of [laterForks] activates.
 */
internal class L2ExecutionProofRequestDtoMapper(
  guestProgramId: String,
  private val provingSystem: String,
  private val l2MessageServiceAddress: String,
  forkName: String,
  private val laterForks: List<GuestForkConfig> = emptyList(),
) : (L2ExecutionProofRequestV1) -> SafeFuture<L2ExecutionProofRequestDto> {
  private val firstFork =
    GuestForkConfig(forkName = forkName, activationTimestamp = Instant.DISTANT_PAST, programId = guestProgramId)

  private fun forkAt(timestamp: Instant): GuestForkConfig =
    laterForks.lastOrNull { it.activationTimestamp <= timestamp } ?: firstFork

  override fun invoke(request: L2ExecutionProofRequestV1): SafeFuture<L2ExecutionProofRequestDto> {
    val fork = forkAt(request.startBlockTimestamp)
    val endBlockFork = forkAt(request.endBlockTimestamp)
    if (endBlockFork != fork) {
      return SafeFuture.failedFuture(
        IllegalArgumentException(
          "conflation ${request.startBlockNumber}..${request.endBlockNumber} spans the activation of fork " +
            "${endBlockFork.forkName} at ${endBlockFork.activationTimestamp}",
        ),
      )
    }
    val payloads = request.executions.map { executionInfo ->
      val statelessInputDto = StatelessInputDto(
        newPayloadRequest = NewPayloadRequestDto(
          executionPayload = executionInfo.executionPayload.toDto(),
          versionedHashes = emptyList(),
          parentBeaconBlockRoot = executionInfo.parentBeaconBlockRoot.encodeHex(),
          executionRequests = executionInfo.executionRequests.map { it.encodeHex() },
        ),
        executionWitness = executionInfo.executionWitness.toDto(),
      )
      PayloadInputDto(
        statelessInput = statelessInputDto,
        rollupExtension = RollupExtensionDto(
          forcedTransactions = executionInfo.forcedTransactions.map { it.toDto() },
        ),
      )
    }

    val dto = L2ExecutionProofRequestDto(
      guestProgramId = fork.programId,
      provingSystem = provingSystem,
      proofRequest = L2ExecutionProofRequestParamsDto(
        parentFtxRollingHash = request.parentFtxRollingHash.encodeHex(),
        parentFtxNumber = request.parentFtxNumber.toLong(),
        chainConfig = ChainConfigDto(
          l2MessageServiceAddress = l2MessageServiceAddress,
          coinbase = request.coinbase,
          chainId = request.chainId.toLong(),
          forkName = fork.forkName,
          systemContracts = request.systemContracts.toDto(),
        ),
        payloads = payloads,
      ),
      metadata = MetaDataDto(
        startBlockNumber = request.startBlockNumber.toLong(),
        endBlockNumber = request.endBlockNumber.toLong(),
        startBlockTimestamp = request.startBlockTimestamp.epochSeconds,
        endBlockTimestamp = request.endBlockTimestamp.epochSeconds,
        transactionsCount = request.transactionsCount,
        totalGasUsed = request.totalGasUsed,
      ),
    )

    return SafeFuture.completedFuture(dto)
  }
}

internal fun SystemContracts.toDto() = SystemContractsDto(
  beaconRoots = beaconRoots,
  historyStorage = historyStorage,
  deposit = deposit,
  withdrawalRequest = withdrawalRequest,
  consolidationRequest = consolidationRequest,
  builderDepositRequest = builderDepositRequest,
  builderExitRequest = builderExitRequest,
)

/**
 * Maps the deserialized l2-execution proof response DTO onto the domain [L2ExecutionProofResponseV1]
 * described by `rollup_spec/src/rollup_spec/prover_io/schemas/getZkL2ExecutionProofV1.response.schema.json`.
 * The transport is responsible for parsing the JSON (read from a file or returned by a REST call)
 * into [L2ExecutionProofResponseDto] before this mapper runs.
 */
internal object L2ExecutionProofResponseDtoMapper : (
  L2ExecutionProofResponseDto,
) -> L2ExecutionProofResponseV1 {
  override fun invoke(
    responseDto: L2ExecutionProofResponseDto,
  ): L2ExecutionProofResponseV1 {
    return L2ExecutionProofResponseV1(
      startBlockNumber = responseDto.startBlockNumber.toULong(),
      proof = responseDto.proof.decodeHex(),
      guestOutput = responseDto.guestOutput.decodeHex(),
      programVk = responseDto.programVk.decodeHex(),
    )
  }
}

typealias L2ExecutionProofTransport =
  ProverProofTransport<L2ExecutionProofRequestDto, L2ExecutionProofResponseDto, BlockIntervalProofIndex>

/**
 * RISC-V execution prover client. The request/response transport is injected
 * via [transport], so the same client works whether requests are written as JSON files or sent over REST.
 */
class L2ExecutionProverClient(
  transport: L2ExecutionProofTransport,
  guestProgramId: String,
  provingSystem: String,
  l2MessageServiceAddress: String,
  forkName: String,
  laterForks: List<GuestForkConfig> = emptyList(),
  proofRequestDtoMapper: (L2ExecutionProofRequestV1) -> SafeFuture<L2ExecutionProofRequestDto> =
    L2ExecutionProofRequestDtoMapper(guestProgramId, provingSystem, l2MessageServiceAddress, forkName, laterForks),
  proofResponseDtoMapper: (L2ExecutionProofResponseDto) -> L2ExecutionProofResponseV1 =
    L2ExecutionProofResponseDtoMapper,
  hashFunction: HashFunction = Sha256HashFunction(),
  log: Logger = LOG,
) : GenericProverClient<
  L2ExecutionProofRequestV1,
  L2ExecutionProofResponseV1,
  L2ExecutionProofRequestDto,
  L2ExecutionProofResponseDto,
  BlockIntervalProofIndex,
  >(
  transport = transport,
  proofIndexProvider = BlockIntervalProofIndexProvider<L2ExecutionProofRequestV1>(hashFunction),
  requestMapper = proofRequestDtoMapper,
  responseMapper = proofResponseDtoMapper,
  proofTypeLabel = "l2-execution",
  log = log,
),
  L2ExecutionProverClientV1 {
  init {
    require(l2MessageServiceAddress.isNotEmpty()) {
      "l2MessageServiceAddress must be configured for L2ExecutionProverClient"
    }
  }
  companion object {
    val LOG: Logger = LogManager.getLogger(L2ExecutionProverClient::class.java)
  }
}
