package lineth.coordinator.app

import io.vertx.core.Vertx
import linea.LongRunningService
import linea.ethapi.EthApiClient
import linea.web3j.ethapi.createEthApiClient
import lineth.coordinator.config.v2.L1SubmissionConfig
import lineth.coordinator.config.v2.isEnabled
import lineth.ethereum.gaspricing.dynamiccap.FeeHistoriesRepositoryImpl
import lineth.ethereum.gaspricing.dynamiccap.FeeHistoriesRepositoryWithCache
import lineth.ethereum.gaspricing.dynamiccap.FeeHistoryCachingService
import lineth.ethereum.gaspricing.dynamiccap.GasPriceCapFeeHistoryFetcherImpl
import lineth.persistence.FeeHistoriesDao
import org.apache.logging.log4j.LogManager
import kotlin.time.Duration

/**
 * The L1 fee histories that the dynamic gas price caps are computed from, shared by [L1RelayingAppV1] and
 * [L1RelayingAppV2]: [service] stores them in [repository] and caches their percentiles in it, which the gas price cap
 * providers of both apps read. It is owned by [L1RelayingAppOrchestrator], so it keeps running, and the cache warm,
 * through the switch from V1 to V2.
 */
class L1FeeHistoryCaching(
  val repository: FeeHistoriesRepositoryWithCache,
  val service: LongRunningService,
) {
  companion object {
    fun create(
      l1SubmissionConfig: L1SubmissionConfig,
      l1BlockTime: Duration,
      feeHistoriesDao: FeeHistoriesDao,
      vertx: Vertx,
      l1EthApiClient: EthApiClient = createEthApiClient(
        rpcUrl = l1SubmissionConfig.dynamicGasPriceCap.feeHistoryFetcher.l1Endpoint.toString(),
        log = LogManager.getLogger("clients.l1.eth.fee-history-caching"),
        vertx = vertx,
        requestRetryConfig = l1SubmissionConfig.dynamicGasPriceCap.feeHistoryFetcher.l1RequestRetries,
      ),
    ): L1FeeHistoryCaching {
      val feeHistoryFetcherConfig = l1SubmissionConfig.dynamicGasPriceCap.feeHistoryFetcher
      val calculation = l1SubmissionConfig.dynamicGasPriceCap.gasPriceCapCalculation
      val repository = FeeHistoriesRepositoryImpl(
        FeeHistoriesRepositoryImpl.Config(
          rewardPercentiles = feeHistoryFetcherConfig.rewardPercentiles.map { it.toDouble() },
          minBaseFeePerBlobGasToCache = calculation.historicBaseFeePerBlobGasLowerBound,
          fixedAverageRewardToCache = calculation.historicAvgRewardConstant,
        ),
        feeHistoriesDao = feeHistoriesDao,
      )
      val service =
        if (l1SubmissionConfig.isEnabled() && l1SubmissionConfig.dynamicGasPriceCap.isEnabled()) {
          FeeHistoryCachingService(
            config = FeeHistoryCachingService.Config(
              pollingInterval = feeHistoryFetcherConfig.fetchInterval,
              feeHistoryMaxBlockCount = feeHistoryFetcherConfig.maxBlockCount,
              gasFeePercentile = calculation.baseFeePerGasPercentile.toDouble(),
              feeHistoryStoragePeriodInBlocks = feeHistoryFetcherConfig.storagePeriod.div(l1BlockTime).toUInt(),
              feeHistoryWindowInBlocks = calculation.baseFeePerGasPercentileWindow.div(l1BlockTime).toUInt(),
              numOfBlocksBeforeLatest = feeHistoryFetcherConfig.numOfBlocksBeforeLatest,
            ),
            vertx = vertx,
            ethApiBlockClient = l1EthApiClient,
            feeHistoryFetcher = GasPriceCapFeeHistoryFetcherImpl(
              ethApiFeeClient = l1EthApiClient,
              config = GasPriceCapFeeHistoryFetcherImpl.Config(
                maxBlockCount = feeHistoryFetcherConfig.maxBlockCount,
                rewardPercentiles = feeHistoryFetcherConfig.rewardPercentiles.map { it.toDouble() },
              ),
            ),
            feeHistoriesRepository = repository,
          )
        } else {
          DisabledLongRunningService
        }
      return L1FeeHistoryCaching(repository, service)
    }
  }
}
