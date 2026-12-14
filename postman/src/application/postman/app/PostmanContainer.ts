import { ILogger, WinstonLogger } from "@lfdt-lineth/shared-utils";
import { DataSource } from "typeorm";

import { PostmanConfig, L1NetworkConfig, L2NetworkConfig } from "./config/config";
import { buildDirectionPipeline, DirectionPipeline } from "./DirectionPipeline";
import { Direction, MessageStatus } from "../../../core/enums";
import { ISponsorshipMetricsUpdater, ITransactionMetricsUpdater } from "../../../core/metrics";
import { IPoller } from "../../../core/services/pollers/IPoller";
import { L2ClaimTransactionSizeCalculator } from "../../../infrastructure/blockchain/L2ClaimTransactionSizeCalculator";
import {
  ViemCalldataDecoder,
  ViemEthereumGasProvider,
  ViemL2MessageServiceClient,
  ViemLineaGasProvider,
  ViemLineaProvider,
  ViemLinethRollupClient,
  ViemLinethRollupLogClient,
  ViemL2MessageServiceLogClient,
  ViemProvider,
  ViemTransactionSigner,
  NonceManager,
  createChainContext,
  ViemTransactionRetrier,
  ViemReceiptPoller,
} from "../../../infrastructure/blockchain/viem";
import { ViemErrorParser } from "../../../infrastructure/blockchain/viem";
import { TypeOrmMessageRepository } from "../../../infrastructure/persistence/repositories/TypeOrmMessageRepository";
import { EthereumTransactionValidationService } from "../../../services/EthereumTransactionValidationService";
import { LineaTransactionValidationService } from "../../../services/LineaTransactionValidationService";
import { IntervalPoller } from "../../../services/pollers";
import { DatabaseCleanerProcessor } from "../../../services/processors/DatabaseCleanerProcessor";

export type PostmanServices = {
  l1ToL2App?: DirectionPipeline;
  l2ToL1App?: DirectionPipeline;
  databaseCleaningPoller?: IPoller;
};

type SharedInfrastructure = {
  l1: Awaited<ReturnType<typeof createChainContext>>;
  l2: Awaited<ReturnType<typeof createChainContext>>;
  messageRepository: TypeOrmMessageRepository;
  calldataDecoder: ViemCalldataDecoder;
  errorParser: ViemErrorParser;
  linethRollupClient: ViemLinethRollupClient;
  l2MessageServiceClient: ViemL2MessageServiceClient;
  l1Provider: ViemProvider;
  l2Provider: ViemProvider;
  l1GasProvider: ViemEthereumGasProvider;
  l2GasProvider: ViemLineaGasProvider;
};

async function buildSharedInfrastructure(
  config: PostmanConfig,
  db: DataSource,
  logger: ILogger,
): Promise<SharedInfrastructure> {
  const { l1Config, l2Config, loggerOptions } = config;

  const [l1, l2] = await Promise.all([
    createChainContext(l1Config.rpcUrl, l1Config.claiming.signer, logger),
    createChainContext(l2Config.rpcUrl, l2Config.claiming.signer, logger),
  ]);

  const l1GasProvider = new ViemEthereumGasProvider(
    l1.publicClient,
    {
      maxFeePerGasCap: l1Config.claiming.maxFeePerGasCap,
      gasEstimationPercentile: l1Config.claiming.gasEstimationPercentile,
      enforceMaxGasFee: l1Config.claiming.isMaxGasFeeEnforced,
    },
    new WinstonLogger("L1GasProvider", loggerOptions),
  );
  const l2GasProvider = new ViemLineaGasProvider(
    l2.publicClient,
    {
      maxFeePerGasCap: l2Config.claiming.maxFeePerGasCap,
      gasEstimationPercentile: l2Config.claiming.gasEstimationPercentile,
      enforceMaxGasFee: l2Config.claiming.isMaxGasFeeEnforced,
      enableLineaEstimateGas: l2Config.enableLineaEstimateGas,
    },
    new WinstonLogger("L2GasProvider", loggerOptions),
  );

  const linethRollupClient = new ViemLinethRollupClient(
    l1.publicClient,
    l1.walletClient,
    l1Config.messageServiceContractAddress,
    l2.publicClient,
    l2Config.messageServiceContractAddress,
    l1GasProvider,
  );
  const l2MessageServiceClient = new ViemL2MessageServiceClient(
    l2.publicClient,
    l2.walletClient,
    l2Config.messageServiceContractAddress,
    l2GasProvider,
    l2.account.address,
  );

  return {
    l1,
    l2,
    messageRepository: new TypeOrmMessageRepository(db),
    calldataDecoder: new ViemCalldataDecoder(new WinstonLogger("ViemCalldataDecoder", loggerOptions)),
    errorParser: new ViemErrorParser(),
    linethRollupClient,
    l2MessageServiceClient,
    l1Provider: new ViemProvider(l1.publicClient, new WinstonLogger("L1Provider", loggerOptions)),
    l2Provider: new ViemProvider(l2.publicClient, new WinstonLogger("L2Provider", loggerOptions)),
    l1GasProvider,
    l2GasProvider,
  };
}

function buildTarget(
  layer: "L1" | "L2",
  chain: SharedInfrastructure["l1"],
  provider: ViemProvider,
  config: L1NetworkConfig,
  direction: Direction,
  messageRepository: TypeOrmMessageRepository,
  loggerOptions: PostmanConfig["loggerOptions"],
) {
  const signerAddress = chain.account.address;
  const nonceManager = new NonceManager(
    provider,
    { getMaxPendingNonce: () => messageRepository.getMaxPendingNonce(direction) },
    signerAddress,
    config.claiming.maxNonceDiff,
    new WinstonLogger(`${layer}NonceManager`, loggerOptions).child({ direction, signerAddress }),
  );

  return {
    layer,
    config,
    signerAddress,
    nonceManager,
    transactionRetrier: new ViemTransactionRetrier(
      chain.publicClient,
      chain.walletClient,
      chain.account,
      config.claiming.maxFeePerGasCap,
      new WinstonLogger(`${layer}TransactionRetrier`, loggerOptions),
    ),
    receiptPoller: new ViemReceiptPoller(provider, new WinstonLogger(`${layer}ReceiptPoller`, loggerOptions)),
  };
}

async function buildL1ToL2Pipeline(
  infra: SharedInfrastructure,
  l1Config: L1NetworkConfig,
  l2Config: L2NetworkConfig,
  loggerOptions: PostmanConfig["loggerOptions"],
  sponsorshipMetricsUpdater: ISponsorshipMetricsUpdater,
  transactionMetricsUpdater: ITransactionMetricsUpdater,
): Promise<DirectionPipeline> {
  const { l1, l2, messageRepository, l2MessageServiceClient } = infra;
  const direction = Direction.L1_TO_L2;

  const target = buildTarget("L2", l2, infra.l2Provider, l2Config, direction, messageRepository, loggerOptions);
  await target.nonceManager.initialize();

  const l2LineaProvider = new ViemLineaProvider(l2.publicClient, new WinstonLogger("L2LineaProvider", loggerOptions));

  return buildDirectionPipeline({
    direction,
    source: {
      layer: "L1",
      config: l1Config,
      logClient: new ViemLinethRollupLogClient(l1.publicClient, l1Config.messageServiceContractAddress),
      provider: infra.l1Provider,
    },
    target: { ...target, messageServiceClient: l2MessageServiceClient, provider: l2LineaProvider },
    messageRepository,
    calldataDecoder: infra.calldataDecoder,
    transactionValidationService: new LineaTransactionValidationService(
      {
        profitMargin: l2Config.claiming.profitMargin,
        maxClaimGasLimit: l2Config.claiming.maxClaimGasLimit,
        isPostmanSponsorshipEnabled: l2Config.claiming.isPostmanSponsorshipEnabled,
        maxPostmanSponsorGasLimit: l2Config.claiming.maxPostmanSponsorGasLimit,
      },
      l2LineaProvider,
      l2MessageServiceClient,
      new WinstonLogger("LineaTransactionValidationService", loggerOptions),
    ),
    sponsorshipMetricsUpdater,
    transactionMetricsUpdater,
    errorParser: infra.errorParser,
    getNextMessageToClaim: () =>
      messageRepository.getFirstMessageToClaimOnL2(
        direction,
        l1Config.messageServiceContractAddress,
        [MessageStatus.TRANSACTION_SIZE_COMPUTED, MessageStatus.FEE_UNDERPRICED],
        l2Config.claiming.maxNumberOfRetries,
        l2Config.claiming.retryDelayInSeconds,
      ),
    anchoringMaxFetchMessagesFromDb: l1Config.listener.maxFetchMessagesFromDb,
    transactionSizeCalculator: new L2ClaimTransactionSizeCalculator(
      l2MessageServiceClient,
      new ViemTransactionSigner(l2.signer, l2.chainId),
    ),
    loggerOptions,
  });
}

async function buildL2ToL1Pipeline(
  infra: SharedInfrastructure,
  l1Config: L1NetworkConfig,
  l2Config: L2NetworkConfig,
  loggerOptions: PostmanConfig["loggerOptions"],
  sponsorshipMetricsUpdater: ISponsorshipMetricsUpdater,
  transactionMetricsUpdater: ITransactionMetricsUpdater,
): Promise<DirectionPipeline> {
  const { l1, l2, messageRepository, linethRollupClient, l1GasProvider } = infra;
  const direction = Direction.L2_TO_L1;

  const target = buildTarget("L1", l1, infra.l1Provider, l1Config, direction, messageRepository, loggerOptions);
  await target.nonceManager.initialize();

  return buildDirectionPipeline({
    direction,
    source: {
      layer: "L2",
      config: l2Config,
      logClient: new ViemL2MessageServiceLogClient(l2.publicClient, l2Config.messageServiceContractAddress),
      provider: infra.l2Provider,
    },
    target: { ...target, messageServiceClient: linethRollupClient, provider: infra.l1Provider },
    messageRepository,
    calldataDecoder: infra.calldataDecoder,
    transactionValidationService: new EthereumTransactionValidationService(
      linethRollupClient,
      l1GasProvider,
      {
        profitMargin: l1Config.claiming.profitMargin,
        maxClaimGasLimit: l1Config.claiming.maxClaimGasLimit,
        isPostmanSponsorshipEnabled: l1Config.claiming.isPostmanSponsorshipEnabled,
        maxPostmanSponsorGasLimit: l1Config.claiming.maxPostmanSponsorGasLimit,
      },
      new WinstonLogger("EthereumTransactionValidationService", loggerOptions),
    ),
    sponsorshipMetricsUpdater,
    transactionMetricsUpdater,
    errorParser: infra.errorParser,
    getNextMessageToClaim: async () => {
      const { maxFeePerGas } = await l1GasProvider.getGasFees();
      return messageRepository.getFirstMessageToClaimOnL1(
        direction,
        l2Config.messageServiceContractAddress,
        maxFeePerGas,
        l1Config.claiming.profitMargin,
        l1Config.claiming.maxNumberOfRetries,
        l1Config.claiming.retryDelayInSeconds,
      );
    },
    anchoringMaxFetchMessagesFromDb: l1Config.listener.maxFetchMessagesFromDb,
    getLastClaimableBlockNumber: () => linethRollupClient.getCurrentL2BlockNumber(),
    loggerOptions,
  });
}

function buildDatabaseCleaningPoller(
  config: PostmanConfig,
  messageRepository: TypeOrmMessageRepository,
  loggerOptions: PostmanConfig["loggerOptions"],
): IPoller {
  const databaseCleanerProcessor = new DatabaseCleanerProcessor(
    messageRepository,
    { daysBeforeNowToDelete: config.databaseCleanerConfig.daysBeforeNowToDelete },
    new WinstonLogger(DatabaseCleanerProcessor.name, loggerOptions),
  );

  return new IntervalPoller(
    databaseCleanerProcessor,
    { pollingInterval: config.databaseCleanerConfig.cleaningInterval },
    new WinstonLogger("DatabaseCleaningPoller", loggerOptions),
  );
}

export async function buildPostmanServices(
  config: PostmanConfig,
  db: DataSource,
  sponsorshipMetricsUpdater: ISponsorshipMetricsUpdater,
  transactionMetricsUpdater: ITransactionMetricsUpdater,
  logger: ILogger,
): Promise<PostmanServices> {
  const { l1Config, l2Config, loggerOptions } = config;
  const infra = await buildSharedInfrastructure(config, db, logger);
  const services: PostmanServices = {};

  // Fields picked one by one: the config also holds RPC URLs and signer secrets, which must not be logged.
  logger.info("Postman starting.", {
    l1L2AutoClaimEnabled: config.l1L2AutoClaimEnabled,
    l2L1AutoClaimEnabled: config.l2L1AutoClaimEnabled,
    l1ChainId: infra.l1.chainId,
    l2ChainId: infra.l2.chainId,
    l1MessageServiceAddress: l1Config.messageServiceContractAddress,
    l2MessageServiceAddress: l2Config.messageServiceContractAddress,
    l1SignerAddress: infra.l1.account.address,
    l2SignerAddress: infra.l2.account.address,
    l1PollingInterval: l1Config.listener.pollingInterval,
    l2PollingInterval: l2Config.listener.pollingInterval,
    logLevel: config.loggerOptions?.level ?? "info",
  });

  if (config.l1L2AutoClaimEnabled) {
    services.l1ToL2App = await buildL1ToL2Pipeline(
      infra,
      l1Config,
      l2Config,
      loggerOptions,
      sponsorshipMetricsUpdater,
      transactionMetricsUpdater,
    );
  }

  if (config.l2L1AutoClaimEnabled) {
    services.l2ToL1App = await buildL2ToL1Pipeline(
      infra,
      l1Config,
      l2Config,
      loggerOptions,
      sponsorshipMetricsUpdater,
      transactionMetricsUpdater,
    );
  }

  if (config.databaseCleanerConfig.enabled) {
    services.databaseCleaningPoller = buildDatabaseCleaningPoller(config, infra.messageRepository, loggerOptions);
  }

  return services;
}
