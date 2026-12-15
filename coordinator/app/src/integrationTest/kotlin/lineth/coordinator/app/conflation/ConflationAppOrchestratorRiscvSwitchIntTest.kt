package lineth.coordinator.app.conflation

import io.micrometer.core.instrument.simple.SimpleMeterRegistry
import io.vertx.core.Vertx
import io.vertx.junit5.VertxExtension
import linea.LongRunningService
import linea.clients.FakeRollupAggregationProverClient
import linea.clients.FakeRollupProverClient
import linea.clients.RollupAggregationProofResponseV1
import linea.clients.RollupProofResponseV1
import linea.clients.StateManagerV1JsonRpcClient
import linea.clients.dummyRollupAggregationProofResponse
import linea.clients.dummyRollupProofResponse
import linea.contract.l1.FakeLinethRollupSmartContractClientReadOnly
import linea.domain.AggregationV2
import linea.domain.Batch
import linea.domain.Block
import linea.domain.BlockIntervalProofIndex
import linea.domain.BlockParameter
import linea.domain.ExecutionPayload
import linea.domain.createAggregation
import linea.domain.createBlobRecord
import linea.domain.createRiscvRollupRecord
import linea.domain.toBlockParameter
import linea.domain.toExecutionPayload
import linea.ethapi.EthConfig
import linea.ethapi.EthConfigClient
import linea.ethapi.ExecutionPayloadClient
import linea.ethapi.ExecutionWitness
import linea.ethapi.ExecutionWitnessClient
import linea.ethapi.FakeEthApiClient
import linea.ethapi.ForkConfig
import linea.ethapi.SystemContracts
import linea.persistence.db.DbHelper
import linea.persistence.db.test.CleanDbTestSuiteParallel
import lineth.coordinator.blockcreation.TargetCheckpointPauseController
import lineth.coordinator.clients.prover.FakeL2ExecutionProofTransport
import lineth.coordinator.clients.prover.L2ExecutionProverClient
import lineth.coordinator.clients.prover.ProverClientFactory
import lineth.coordinator.clients.prover.RiscvProverClientTestFixtures
import lineth.coordinator.config.v2.ConflationConfig
import lineth.coordinator.config.v2.CoordinatorConfig
import lineth.coordinator.config.v2.toml.loadConfigs
import lineth.persistence.AggregationsRepository
import lineth.persistence.AggregationsRepositoryV2
import lineth.persistence.BatchesRepository
import lineth.persistence.BlobsRepository
import lineth.persistence.RiscvRollupsDao
import lineth.persistence.conflation.AggregationsRepositoryImpl
import lineth.persistence.conflation.AggregationsRepositoryImplV2
import lineth.persistence.conflation.BatchesPostgresDao
import lineth.persistence.conflation.BlobsPostgresDao
import lineth.persistence.conflation.BlobsRepositoryImpl
import lineth.persistence.conflation.PostgresAggregationsDao
import lineth.persistence.conflation.PostgresAggregationsDaoV2
import lineth.persistence.conflation.PostgresBatchesRepository
import lineth.persistence.conflation.RiscvRollupsPostgresDao
import lineth.persistence.ftx.PostgresForcedTransactionsDao
import net.consensys.linea.jsonrpc.client.VertxHttpJsonRpcClientFactory
import net.consensys.linea.metrics.micrometer.MicrometerMetricsFacade
import org.assertj.core.api.Assertions.assertThat
import org.awaitility.Awaitility.await
import org.junit.jupiter.api.AfterEach
import org.junit.jupiter.api.BeforeEach
import org.junit.jupiter.api.Test
import org.junit.jupiter.api.extension.ExtendWith
import org.mockito.kotlin.any
import org.mockito.kotlin.mock
import tech.pegasys.teku.infrastructure.async.SafeFuture
import java.nio.file.Path
import java.util.concurrent.atomic.AtomicInteger
import kotlin.random.Random
import kotlin.time.Clock
import kotlin.time.Duration.Companion.milliseconds
import kotlin.time.Duration.Companion.seconds
import kotlin.time.Instant
import kotlin.time.toJavaDuration

/**
 * Builds the real [ConflationAppOrchestrator], and with it the real [ConflationAppV2], on a Postgres DB and fake L1,
 * L2 and prover clients, and checks how the coordinator switches to RISC-V at the cutover and resumes after it.
 *
 * The L2 chain has block n at genesis + n seconds and the cutover at block [cutoverBlock]. Batches have 2 blocks,
 * rollups 2 batches and aggregations 2 rollups, so rollups end at cutoverBlock + 3, + 7, … and aggregations at
 * cutoverBlock + 7, + 15, …; blobs are sealed at the rollup ends too, so no blob is shared.
 */
@ExtendWith(VertxExtension::class)
class ConflationAppOrchestratorRiscvSwitchIntTest : CleanDbTestSuiteParallel() {
  init {
    target = "5"
  }

  override val databaseName = DbHelper.generateUniqueDbName("riscv-switch")

  private val genesisTime = Instant.parse("2026-10-01T00:00:00Z")
  private val cutoverBlock = 20UL
  private val cutoverTimestamp = timestampOf(cutoverBlock)
  private val lastChainBlock = 60UL

  // RISC-V conflation cuts a batch every riscvBlocksPerBatch blocks and a rollup every riscvBatchesPerRollup batches;
  // seeded RISC-V rows use the same sizes.
  private val riscvBlocksPerBatch = 2UL
  private val riscvBatchesPerRollup = 2UL
  private val riscvBlocksPerRollup = riscvBlocksPerBatch * riscvBatchesPerRollup
  private val riscvRollupsPerAggregation = 2UL
  private val lastPreRiscvDataRollingHash = Random.nextBytes(32)

  private lateinit var vertx: Vertx
  private lateinit var batchesRepository: BatchesRepository
  private lateinit var blobsRepository: BlobsRepository
  private lateinit var aggregationsRepository: AggregationsRepository
  private lateinit var riscvAggregationsRepository: AggregationsRepositoryV2
  private lateinit var rollupsDao: RiscvRollupsDao
  private lateinit var forcedTransactionsDao: PostgresForcedTransactionsDao
  private lateinit var l2: FakeEthApiClient
  private lateinit var l1: FakeLinethRollupSmartContractClientReadOnly
  private lateinit var rollupProver: FakeRollupProverClient
  private lateinit var aggregationProver: FakeRollupAggregationProverClient

  // How many times the orchestrator started the fake pre-RISC-V app: once while L1 has not finalized the last
  // pre-RISC-V block, never after. The orchestrator's start() completes after starting it.
  private val conflationAppV1Starts = AtomicInteger(0)
  private var orchestrator: ConflationAppOrchestrator? = null

  // ConflationAppV2's real pause controller, recording whether its last tick was paused.
  private lateinit var riscvPause: RecordingPauseController

  @BeforeEach
  fun beforeEach(vertx: Vertx) {
    this.vertx = vertx
    val clock = Clock.System
    batchesRepository = PostgresBatchesRepository(
      BatchesPostgresDao(connection = sqlClient, schemaVersion = target.toInt(), clock = clock),
    )
    blobsRepository = BlobsRepositoryImpl(
      BlobsPostgresDao(
        config = BlobsPostgresDao.Config(maxBlobsToReturn = 10u),
        connection = sqlClient,
        clock = clock,
      ),
    )
    aggregationsRepository = AggregationsRepositoryImpl(PostgresAggregationsDao(connection = sqlClient))
    riscvAggregationsRepository = AggregationsRepositoryImplV2(PostgresAggregationsDaoV2(connection = sqlClient))
    rollupsDao = RiscvRollupsPostgresDao(
      config = RiscvRollupsPostgresDao.Config(maxRollupProofsToReturn = 100u),
      connection = sqlClient,
      clock = clock,
    )
    forcedTransactionsDao = PostgresForcedTransactionsDao(connection = sqlClient, clock = clock)
    l2 = chain()
    l1 = FakeLinethRollupSmartContractClientReadOnly().also { it.currentDataRollingHash = lastPreRiscvDataRollingHash }
    rollupProver = FakeRollupProverClient().also { prover ->
      prover.responseProvider = { proofOnceRequested(prover, it) }
    }
    aggregationProver = FakeRollupAggregationProverClient().also { prover ->
      prover.responseProvider = { aggregationProofOnceRequested(prover, it) }
    }
  }

  @AfterEach
  fun afterEach() {
    orchestrator?.stop()?.get()
  }

  @Test
  fun `switches to RISC-V once L1 finalizes the last pre-RISC-V block`() {
    l2.setLatestBlockTag(cutoverBlock - 5UL)
    startOrchestrator(lastFinalizedBlock = 10UL)

    assertThat(conflationAppV1Starts.get()).isEqualTo(1)

    // L2 passes the cutover: ConflationAppV2 finds the cutover block and starts paused, importing no block until L1
    // finalizes every pre-RISC-V block.
    l2.setLatestBlockTag(lastChainBlock)
    await().atMost(timeout).until { riscvPause.paused }
    assertThat(lastConsecutiveBatchEnd(cutoverBlock)).isNull()
    assertThat(rollupProver.requests).isEmpty()

    finalizeOnL1(cutoverBlock - 1UL)

    await().atMost(timeout).until { (lastConsecutiveBatchEnd(cutoverBlock) ?: 0UL) >= cutoverBlock + 15UL }
    await().atMost(timeout).until { (lastConsecutiveRollupEnd(cutoverBlock) ?: 0UL) >= cutoverBlock + 7UL }
    val firstRollupRequest = rollupProver.requests.first()
    assertThat(firstRollupRequest.startBlockNumber).isEqualTo(cutoverBlock)
    assertThat(firstRollupRequest.parentDataRollingHash).isEqualTo(lastPreRiscvDataRollingHash)
    assertThat(firstRollupRequest.parentSharedBlobCarryOverTailBytes).isEqualTo(0u)
    // Aggregations start at the cutover too, once the rollups they fold are persisted.
    await().atMost(timeout).until { (lastConsecutiveAggregationEnd(cutoverBlock) ?: 0UL) >= cutoverBlock + 7UL }
    assertThat(aggregationProver.requests.first().startBlockNumber).isEqualTo(cutoverBlock)
  }

  @Test
  fun `a restart with every pre-RISC-V block aggregated but not finalized keeps them and switches on finalization`() {
    val lastFinalized = 10UL
    val firstUnfinalized = lastFinalized + 1UL
    val lastPreRiscvBlock = cutoverBlock - 1UL
    savePreRiscvBlocksAggregated(
      startBlockNumber = firstUnfinalized,
      endBlockNumber = lastPreRiscvBlock,
      blocksPerBatch = 3UL,
    )
    l2.setLatestBlockTag(lastChainBlock)
    finalizeOnL1(lastFinalized)

    startOrchestrator(lastFinalizedBlock = lastFinalized)

    // Before L1 finalizes the last pre-RISC-V block, the pre-RISC-V app still runs and resumes after its rows, which
    // startup cleanup keeps; ConflationAppV2 pauses at the cutover block, before any RISC-V batch or rollup.
    assertThat(conflationAppV1Starts.get()).isEqualTo(1)
    await().atMost(timeout).until { riscvPause.paused }
    assertThat(lastConsecutiveBatchEnd(cutoverBlock)).isNull()
    assertThat(rollupProver.requests).isEmpty()
    assertThat(lastConsecutiveBatchEnd(firstUnfinalized)).isEqualTo(lastPreRiscvBlock)
    assertThat(aggregationsRepository.findHighestConsecutiveEndBlockNumber(firstUnfinalized.toLong()).get())
      .isEqualTo(lastPreRiscvBlock.toLong())

    finalizeOnL1(lastPreRiscvBlock)

    // RISC-V batches continue the pre-RISC-V ones, and rollups start from the last pre-RISC-V block's data rolling hash.
    await().atMost(timeout).until { (lastConsecutiveBatchEnd(firstUnfinalized) ?: 0UL) >= cutoverBlock + 15UL }
    await().atMost(timeout).until { (lastConsecutiveRollupEnd(cutoverBlock) ?: 0UL) >= cutoverBlock + 7UL }
    val firstRollupRequest = rollupProver.requests.first()
    assertThat(firstRollupRequest.startBlockNumber).isEqualTo(cutoverBlock)
    assertThat(firstRollupRequest.parentDataRollingHash).isEqualTo(lastPreRiscvDataRollingHash)
    // RISC-V aggregations continue the pre-RISC-V one in the same table.
    await().atMost(timeout).until { (lastConsecutiveAggregationEnd(firstUnfinalized) ?: 0UL) >= cutoverBlock + 7UL }
    assertThat(aggregationProver.requests.first().startBlockNumber).isEqualTo(cutoverBlock)
  }

  @Test
  fun `a restart after L1 finalized the last pre-RISC-V block resumes batches and starts rollups from it`() {
    l2.setLatestBlockTag(lastChainBlock)
    saveBatches(
      startBlockNumber = cutoverBlock,
      endBlockNumber = cutoverBlock + 3UL,
      blocksPerBatch = riscvBlocksPerBatch,
    )
    finalizeOnL1(cutoverBlock - 1UL)

    startOrchestrator(lastFinalizedBlock = cutoverBlock - 1UL)

    assertThat(conflationAppV1Starts.get()).isZero()
    await().atMost(timeout).until { (lastConsecutiveBatchEnd(cutoverBlock) ?: 0UL) >= cutoverBlock + 15UL }
    await().atMost(timeout).until { (lastConsecutiveRollupEnd(cutoverBlock) ?: 0UL) >= cutoverBlock + 7UL }
    val firstRollupRequest = rollupProver.requests.first()
    assertThat(firstRollupRequest.startBlockNumber).isEqualTo(cutoverBlock)
    assertThat(firstRollupRequest.parentDataRollingHash).isEqualTo(lastPreRiscvDataRollingHash)
    await().atMost(timeout).until { (lastConsecutiveAggregationEnd(cutoverBlock) ?: 0UL) >= cutoverBlock + 7UL }
    assertThat(aggregationProver.requests.first().startBlockNumber).isEqualTo(cutoverBlock)
  }

  @Test
  fun `a restart after L1 finalized a RISC-V block continues from the consecutive rollups and aggregations`() {
    l2.setLatestBlockTag(lastChainBlock)
    val lastFinalized = cutoverBlock + 3UL
    saveBatches(
      startBlockNumber = cutoverBlock,
      endBlockNumber = cutoverBlock + 11UL,
      blocksPerBatch = riscvBlocksPerBatch,
    )
    val finalizedRollup = saveRollup(
      startBlockNumber = cutoverBlock,
      endBlockNumber = lastFinalized,
      parentDataRollingHash = lastPreRiscvDataRollingHash,
    )
    val lastRollup = saveRollup(
      startBlockNumber = lastFinalized + 1UL,
      endBlockNumber = cutoverBlock + 7UL,
      parentDataRollingHash = finalizedRollup.dataRollingHash,
    )
    // After a gap: deleted at startup and rebuilt.
    saveRollup(
      startBlockNumber = cutoverBlock + 12UL,
      endBlockNumber = cutoverBlock + 15UL,
      parentDataRollingHash = Random.nextBytes(32),
    )
    // Proven after the finalized block: kept. After a gap: deleted at startup and rebuilt.
    val keptAggregation =
      saveRiscvAggregation(startBlockNumber = lastFinalized + 1UL, endBlockNumber = cutoverBlock + 7UL)
    saveRiscvAggregation(startBlockNumber = cutoverBlock + 16UL, endBlockNumber = cutoverBlock + 23UL)
    finalizeOnL1(lastFinalized)

    startOrchestrator(lastFinalizedBlock = lastFinalized)

    assertThat(conflationAppV1Starts.get()).isZero()
    await().atMost(timeout).until { rollupProver.requests.isNotEmpty() }
    val firstRollupRequest = rollupProver.requests.first()
    assertThat(firstRollupRequest.startBlockNumber).isEqualTo(lastRollup.endBlockNumber + 1UL)
    assertThat(firstRollupRequest.parentDataRollingHash).isEqualTo(lastRollup.dataRollingHash)
    await().atMost(timeout).until { (lastConsecutiveRollupEnd(cutoverBlock) ?: 0UL) >= cutoverBlock + 15UL }
    // The row after the gap was rebuilt on the rollups before it.
    assertThat(rollupsDao.findRollupByStartBlockNumber(cutoverBlock + 12UL).get()!!.parentDataRollingHash)
      .isEqualTo(rollupsDao.findRollupByEndBlockNumber(cutoverBlock + 11UL).get()!!.dataRollingHash)
    // Aggregation resumes after the kept aggregation, and the one after the gap is rebuilt from the rollups.
    await().atMost(timeout).until { (lastConsecutiveAggregationEnd(lastFinalized + 1UL) ?: 0UL) >= cutoverBlock + 23UL }
    assertThat(aggregationProver.requests.first().startBlockNumber).isEqualTo(keptAggregation.endBlockNumber + 1UL)
    assertThat(aggregationProver.requests.map { it.startBlockNumber }).doesNotContain(keptAggregation.startBlockNumber)
  }

  @Test
  fun `a finalized RISC-V block without a rollup row ending at it sends no rollup requests while batches continue`() {
    l2.setLatestBlockTag(lastChainBlock)
    val lastFinalized = cutoverBlock + 3UL
    saveBatches(
      startBlockNumber = cutoverBlock,
      endBlockNumber = cutoverBlock + 11UL,
      blocksPerBatch = riscvBlocksPerBatch,
    )
    finalizeOnL1(lastFinalized)

    startOrchestrator(lastFinalizedBlock = lastFinalized)

    await().atMost(timeout).until { (lastConsecutiveBatchEnd(cutoverBlock) ?: 0UL) >= cutoverBlock + 15UL }
    await().during(1.seconds.toJavaDuration()).atMost(timeout).until { rollupProver.requests.isEmpty() }
    assertThat(lastConsecutiveRollupEnd(cutoverBlock)).isNull()
    assertThat(aggregationProver.requests).isEmpty()
  }

  private val timeout = 30.seconds.toJavaDuration()

  private fun timestampOf(blockNumber: ULong): Instant = genesisTime + blockNumber.toLong().seconds

  /** Every block up to [lastChainBlock], generated in order so each one's parent hash is its parent's hash. */
  private fun chain(): FakeEthApiClient =
    FakeEthApiClient(genesisTimestamp = genesisTime, blockTime = 1.seconds).also { chain ->
      chain.setLatestBlockTag(lastChainBlock)
      (0UL..lastChainBlock).forEach { chain.ethGetBlockByNumberFullTxs(it.toBlockParameter()).get() }
    }

  private fun finalizeOnL1(blockNumber: ULong) {
    l1.setFinalizedBlock(blockNumber, timestamp = timestampOf(blockNumber))
    orchestrator?.updateLatestL1FinalizedBlock(blockNumber.toLong())?.get()
  }

  /** Proven batches of [blocksPerBatch] blocks each, covering exactly [startBlockNumber]..[endBlockNumber]. */
  private fun saveBatches(startBlockNumber: ULong, endBlockNumber: ULong, blocksPerBatch: ULong): ULong {
    val blocksCount = endBlockNumber - startBlockNumber + 1UL
    require(blocksCount % blocksPerBatch == 0UL) { "range must split into $blocksPerBatch-block batches" }
    (startBlockNumber..endBlockNumber step blocksPerBatch.toLong()).forEach { start ->
      batchesRepository.saveNewBatch(
        Batch(start, start + blocksPerBatch - 1UL, proofIndexHash = Random.nextBytes(32)),
      ).get()
    }
    return blocksCount / blocksPerBatch
  }

  /** Proven pre-RISC-V batches of [blocksPerBatch] blocks, one proven blob and one aggregation over the whole range. */
  private fun savePreRiscvBlocksAggregated(startBlockNumber: ULong, endBlockNumber: ULong, blocksPerBatch: ULong) {
    val batchesCount = saveBatches(
      startBlockNumber = startBlockNumber,
      endBlockNumber = endBlockNumber,
      blocksPerBatch = blocksPerBatch,
    )
    blobsRepository.saveNewBlob(
      createBlobRecord(
        startBlockNumber = startBlockNumber,
        endBlockNumber = endBlockNumber,
        startBlockTime = timestampOf(startBlockNumber),
        batchesCount = batchesCount.toUInt(),
      ),
    ).get()
    aggregationsRepository.saveNewAggregation(
      createAggregation(
        startBlockNumber = startBlockNumber.toLong(),
        endBlockNumber = endBlockNumber.toLong(),
        batchCount = batchesCount.toLong(),
      ),
    ).get()
  }

  private fun saveRollup(
    startBlockNumber: ULong,
    endBlockNumber: ULong,
    parentDataRollingHash: ByteArray,
  ) = createRiscvRollupRecord(
    startBlockNumber = startBlockNumber,
    endBlockNumber = endBlockNumber,
    startBlockTimestamp = timestampOf(startBlockNumber),
    endBlockTimestamp = timestampOf(endBlockNumber),
    parentDataRollingHash = parentDataRollingHash,
    totalBatchesCount = ((endBlockNumber - startBlockNumber + 1UL) / riscvBlocksPerBatch).toUInt(),
  ).also { rollupsDao.saveRollupWithBlobs(it).get() }

  /** A proven RISC-V aggregation of [startBlockNumber]..[endBlockNumber]. */
  private fun saveRiscvAggregation(startBlockNumber: ULong, endBlockNumber: ULong): AggregationV2 =
    AggregationV2(
      startBlockNumber = startBlockNumber,
      endBlockNumber = endBlockNumber,
      startBlockTimestamp = timestampOf(startBlockNumber),
      batchCount = (endBlockNumber - startBlockNumber + 1UL) / riscvBlocksPerBatch,
      aggregationProof = dummyRollupAggregationProofResponse(
        BlockIntervalProofIndex(startBlockNumber, endBlockNumber, timestampOf(startBlockNumber), Random.nextBytes(32)),
      ),
    ).also { riscvAggregationsRepository.saveNewAggregation(it).get() }

  private fun lastConsecutiveAggregationEnd(fromBlockNumber: ULong): ULong? =
    riscvAggregationsRepository.findHighestConsecutiveEndBlockNumber(fromBlockNumber.toLong()).get()?.toULong()

  private fun lastConsecutiveBatchEnd(fromBlockNumber: ULong): ULong? =
    batchesRepository.findHighestConsecutiveEndBlockNumberFromBlockNumber(fromBlockNumber.toLong()).get()?.toULong()

  private fun lastConsecutiveRollupEnd(fromBlockNumber: ULong): ULong? =
    rollupsDao.findHighestConsecutiveRollupFromBlockNumber(fromBlockNumber).get()?.endBlockNumber

  private fun startOrchestrator(lastFinalizedBlock: ULong) {
    val metricsFacade = MicrometerMetricsFacade(SimpleMeterRegistry(), "linea")
    orchestrator = ConflationAppOrchestrator(
      vertx = vertx,
      clock = Clock.System,
      batchesRepository = batchesRepository,
      blobsRepository = blobsRepository,
      riscvRollupsDao = rollupsDao,
      aggregationsRepository = aggregationsRepository,
      riscvAggregationsRepository = riscvAggregationsRepository,
      forcedTransactionsDao = forcedTransactionsDao,
      lastFinalizedBlock = lastFinalizedBlock,
      l1ContractClient = l1,
      configs = configs(),
      metricsFacade = metricsFacade,
      httpJsonRpcClientFactory = VertxHttpJsonRpcClientFactory(vertx, metricsFacade),
      l2EthClient = l2,
      zkStateClient = mock<StateManagerV1JsonRpcClient>(),
      tracesClients = mock<TracesClients>(),
      proverClientFactoryBuilder = { _, _, _, _, _ -> TestProverClientFactory(rollupProver, aggregationProver) },
      riscvL2Clients = {
        RiscvL2Clients(
          ethApi = l2,
          executionWitness = EmptyExecutionWitnessClient,
          executionPayload = BlockExecutionPayloadClient,
          ethConfig = FixedEthConfigClient(l2.chainId),
        )
      },
      conflationAppV1Factory = {
        object : LongRunningService {
          override fun start(): SafeFuture<Unit> =
            SafeFuture.completedFuture(Unit).also { conflationAppV1Starts.incrementAndGet() }

          override fun stop(): SafeFuture<Unit> = SafeFuture.completedFuture(Unit)
        }
      },
      riscvTargetCheckpointPauseController = { RecordingPauseController(it).also { riscvPause = it } },
    ).also { it.start().get() }
  }

  private fun configs(): CoordinatorConfig {
    val base = loadConfigs(
      coordinatorConfigFiles = listOf(
        Path.of("../../docker/config/coordinator/coordinator-config-v2.toml"),
        Path.of("../../docker/config/coordinator/coordinator-config-v2-override-local-dev.toml"),
        Path.of("../../docker/config/coordinator/coordinator-config-riscv.toml"),
      ),
      tracesLimitsFileV5 = Path.of("../../docker/config/common/traces-limits-v5.toml"),
      gasPriceCapTimeOfDayMultipliersFile = Path.of(
        "../../docker/config/common/gas-price-cap-time-of-day-multipliers.toml",
      ),
      enforceStrict = true,
    )
    val pollingInterval = 50.milliseconds
    val riscvProver = base.proversConfig.currentProver.riscvConfig!!.let { riscv ->
      riscv.copy(
        l2Execution = riscv.l2Execution.copy(
          pollingInterval = pollingInterval,
          systemContracts = RiscvProverClientTestFixtures.SYSTEM_CONTRACTS,
        ),
        rollup = riscv.rollup.copy(pollingInterval = pollingInterval),
        rollupAggregation = riscv.rollupAggregation.copy(pollingInterval = pollingInterval),
      )
    }
    // Every rollup end closes its blob, so blobs are never shared.
    val firstRollupEnd = cutoverBlock + riscvBlocksPerRollup - 1UL
    val rollupEnds = (firstRollupEnd..lastChainBlock step riscvBlocksPerRollup.toLong()).toSet()
    return base.copy(
      conflation = base.conflation.copy(
        riscvStartingBlockTimestampInclusive = cutoverTimestamp,
        blocksLimit = riscvBlocksPerBatch.toUInt(),
        l2Executions = ConflationConfig.L2Executions(blocksLimit = riscvBlocksPerBatch.toUInt()),
        blocksPollingInterval = pollingInterval,
        proofAggregation = base.conflation.proofAggregation.copy(
          targetEndBlocks = emptyList(),
          timestampBasedHardForks = listOf(cutoverTimestamp),
          waitTargetBlockL1Finalization = true,
        ),
        rollup = base.conflation.rollup!!.copy(
          daCodec = "fake-v1",
          pollingInterval = pollingInterval,
          conflationsLimit = riscvBatchesPerRollup.toUInt(),
          blobTargetEndBlocks = rollupEnds,
          blobDeadline = null,
          deadline = null,
        ),
        rollupAggregation = ConflationConfig.RollupAggregation(
          pollingInterval = pollingInterval,
          rollupsLimit = riscvRollupsPerAggregation.toUInt(),
        ),
      ),
      proversConfig = base.proversConfig.copy(
        currentProver = base.proversConfig.currentProver.copy(riscvConfig = riscvProver),
      ),
    )
  }

  /** A rollup proof, ready only once it was requested, so the rollups the tests check go through the prover. */
  private fun proofOnceRequested(
    prover: FakeRollupProverClient,
    proofIndex: BlockIntervalProofIndex,
  ): RollupProofResponseV1? =
    dummyRollupProofResponse(proofIndex).takeIf {
      prover.requests.any {
        it.startBlockNumber == proofIndex.startBlockNumber && it.endBlockNumber == proofIndex.endBlockNumber
      }
    }

  /** An aggregation proof, ready only once it was requested, so the aggregations the tests check go through the prover. */
  private fun aggregationProofOnceRequested(
    prover: FakeRollupAggregationProverClient,
    proofIndex: BlockIntervalProofIndex,
  ): RollupAggregationProofResponseV1? =
    dummyRollupAggregationProofResponse(proofIndex).takeIf {
      prover.requests.any {
        it.startBlockNumber == proofIndex.startBlockNumber && it.endBlockNumber == proofIndex.endBlockNumber
      }
    }

  private class TestProverClientFactory(
    private val rollupProver: FakeRollupProverClient,
    private val rollupAggregationProver: FakeRollupAggregationProverClient,
  ) : ProverClientFactory {
    private val l2ExecutionProver = L2ExecutionProverClient(
      transport = FakeL2ExecutionProofTransport(),
      guestProgramId = RiscvProverClientTestFixtures.L2_EXECUTION_PROGRAM_ID,
      provingSystem = RiscvProverClientTestFixtures.PROVING_SYSTEM_VERSION,
      l2MessageServiceAddress = RiscvProverClientTestFixtures.L2_MESSAGE_SERVICE_ADDRESS,
      forkName = RiscvProverClientTestFixtures.FORK_NAME,
    )
    override fun preRiscvExecutionProverClient() = error("pre-RISC-V provers are not used")

    override fun preRiscvBlobCompressionProverClient(log: org.apache.logging.log4j.Logger) =
      error("pre-RISC-V provers are not used")

    override fun preRiscvProofAggregationProverClient(log: org.apache.logging.log4j.Logger) =
      error("pre-RISC-V provers are not used")

    override fun l2ExecutionProverClient() = l2ExecutionProver

    override fun rollupProverClient() = rollupProver

    override fun rollupAggregationProverClient() = rollupAggregationProver
  }

  /** Delegates to the real pause controller and records whether the last tick was paused. */
  private class RecordingPauseController(
    private val delegate: TargetCheckpointPauseController,
  ) : TargetCheckpointPauseController by delegate {
    @Volatile
    var paused: Boolean = false
      private set

    override fun shouldPauseConflation(): Boolean = delegate.shouldPauseConflation().also { paused = it }
  }

  private object EmptyExecutionWitnessClient : ExecutionWitnessClient {
    override fun getExecutionWitness(block: BlockParameter): SafeFuture<ExecutionWitness?> =
      SafeFuture.completedFuture(ExecutionWitness(emptyList(), emptyList(), emptyList()))
  }

  private object BlockExecutionPayloadClient : ExecutionPayloadClient {
    override fun getExecutionPayload(block: Block): SafeFuture<ExecutionPayload> =
      SafeFuture.completedFuture(block.toExecutionPayload(ByteArray(0)))
  }

  private class FixedEthConfigClient(private val chainId: ULong) : EthConfigClient {
    override fun ethConfig(): SafeFuture<EthConfig> {
      val contracts = RiscvProverClientTestFixtures.SYSTEM_CONTRACTS
      val addresses = listOf(
        contracts.beaconRoots,
        contracts.historyStorage,
        contracts.deposit,
        contracts.withdrawalRequest,
        contracts.consolidationRequest,
        contracts.builderDepositRequest,
        contracts.builderExitRequest,
      )
      return SafeFuture.completedFuture(
        EthConfig(
          current = ForkConfig(
            activationTime = 0UL,
            chainId = chainId,
            systemContracts = SystemContracts.ETH_CONFIG_KEYS.zip(addresses).toMap(),
          ),
          next = null,
          last = null,
        ),
      )
    }
  }
}
