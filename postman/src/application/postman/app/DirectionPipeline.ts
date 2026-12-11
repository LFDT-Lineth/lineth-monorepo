import { WinstonLogger } from "@lfdt-lineth/shared-utils";
import { type LoggerOptions } from "winston";

import { L1NetworkConfig } from "./config/config";
import { IMessageSentEventLogClient } from "../../../core/clients/blockchain/ILogClient";
import { IBlockProvider, IProvider } from "../../../core/clients/blockchain/IProvider";
import { IL2MessageServiceClient } from "../../../core/clients/blockchain/linea/IL2MessageServiceClient";
import { Message } from "../../../core/entities/Message";
import { Direction } from "../../../core/enums";
import { IErrorParser } from "../../../core/errors/IErrorParser";
import { ISponsorshipMetricsUpdater, ITransactionMetricsUpdater } from "../../../core/metrics";
import { IMessageRepository } from "../../../core/persistence/IMessageRepository";
import {
  IMessageClaimer,
  IMessageStatusReader,
  IRateLimitChecker,
} from "../../../core/services/contracts/IMessageServiceContract";
import { ICalldataDecoder } from "../../../core/services/ICalldataDecoder";
import { INonceManager } from "../../../core/services/INonceManager";
import { IReceiptPoller } from "../../../core/services/IReceiptPoller";
import { ITransactionRetrier } from "../../../core/services/ITransactionRetrier";
import { ITransactionValidationService } from "../../../core/services/ITransactionValidationService";
import { IPoller } from "../../../core/services/pollers/IPoller";
import { IL2ClaimTransactionSizeCalculator } from "../../../core/services/processors/IL2ClaimTransactionSizeCalculator";
import { Address } from "../../../core/types";
import { IntervalPoller } from "../../../services/pollers";
import {
  L2ClaimMessageTransactionSizeProcessor,
  MessageAnchoringProcessor,
  MessageClaimingPersister,
  MessageClaimingProcessor,
  MessageSentEventProcessor,
  ReceiptStatusResolver,
  TransactionLifecycleManager,
} from "../../../services/processors";

type Layer = "L1" | "L2";
type ClaimClient = IMessageStatusReader & IMessageClaimer & IRateLimitChecker;

type Target<TClient extends ClaimClient> = {
  layer: Layer;
  config: L1NetworkConfig;
  messageServiceClient: TClient;
  provider: IProvider;
  signerAddress: Address;
  nonceManager: INonceManager;
  transactionRetrier: ITransactionRetrier;
  receiptPoller: IReceiptPoller;
};

export type DirectionPipelineDeps = {
  direction: Direction;
  // L2NetworkConfig extends L1NetworkConfig, so either side's config fits.
  source: {
    layer: Layer;
    config: L1NetworkConfig;
    logClient: IMessageSentEventLogClient;
    provider: IBlockProvider;
  };
  messageRepository: IMessageRepository;
  calldataDecoder: ICalldataDecoder;
  transactionValidationService: ITransactionValidationService;
  sponsorshipMetricsUpdater: ISponsorshipMetricsUpdater;
  transactionMetricsUpdater: ITransactionMetricsUpdater;
  errorParser: IErrorParser;
  getNextMessageToClaim: () => Promise<Message | null>;
  // Anchoring reads the L1 config in both directions, so it is neither always source nor always target.
  anchoringMaxFetchMessagesFromDb: number;
  // L2 → L1 only: messages above the last finalized L2 block are not claimable yet.
  getLastClaimableBlockNumber?: () => Promise<bigint>;
  loggerOptions?: LoggerOptions;
} &
  // L1 → L2 only: the size step computes the claim tx size before claiming, and needs the L2 client as target.
  (
    | { target: Target<IL2MessageServiceClient>; transactionSizeCalculator: IL2ClaimTransactionSizeCalculator }
    | { target: Target<ClaimClient>; transactionSizeCalculator?: undefined }
  );

export type DirectionPipeline = {
  pollers: IPoller[];
  start(): void;
  stop(): Promise<void>;
};

export function buildDirectionPipeline(deps: DirectionPipelineDeps): DirectionPipeline {
  const { direction, source, target, messageRepository, errorParser, loggerOptions } = deps;
  const originContractAddress = source.config.messageServiceContractAddress;

  const log = (name: string) => new WinstonLogger(name, loggerOptions).child({ direction });
  const poll = (processor: { process(): Promise<void> }, pollingInterval: number, name: string) =>
    new IntervalPoller(processor, { pollingInterval }, log(name));

  const sentEventProcessor = new MessageSentEventProcessor(
    messageRepository,
    source.logClient,
    source.provider,
    deps.calldataDecoder,
    {
      direction,
      initialFromBlock: source.config.listener.initialFromBlock,
      originContractAddress,
      maxBlocksToFetchLogs: source.config.listener.maxBlocksToFetchLogs,
      blockConfirmation: source.config.listener.blockConfirmation,
      isEOAEnabled: source.config.isEOAEnabled,
      isCalldataEnabled: source.config.isCalldataEnabled,
      eventFilters: source.config.listener.eventFilters,
    },
    log(`${source.layer}${MessageSentEventProcessor.name}`),
  );

  const anchoringProcessor = new MessageAnchoringProcessor(
    target.messageServiceClient,
    messageRepository,
    {
      direction,
      maxFetchMessagesFromDb: deps.anchoringMaxFetchMessagesFromDb,
      originContractAddress,
    },
    log(`${target.layer}${MessageAnchoringProcessor.name}`),
    deps.getLastClaimableBlockNumber,
  );

  const claimingProcessor = new MessageClaimingProcessor(
    target.messageServiceClient,
    target.nonceManager,
    messageRepository,
    deps.getNextMessageToClaim,
    deps.transactionValidationService,
    errorParser,
    {
      direction,
      originContractAddress,
      feeRecipientAddress: target.config.claiming.feeRecipientAddress,
      profitMargin: target.config.claiming.profitMargin,
      maxNumberOfRetries: target.config.claiming.maxNumberOfRetries,
      retryDelayInSeconds: target.config.claiming.retryDelayInSeconds,
      maxClaimGasLimit: target.config.claiming.maxClaimGasLimit,
      claimViaAddress: target.config.claiming.claimViaAddress,
    },
    log(`${target.layer}${MessageClaimingProcessor.name}`),
  );

  const transactionLifecycleManager = new TransactionLifecycleManager(
    target.messageServiceClient,
    target.provider,
    target.transactionRetrier,
    target.receiptPoller,
    messageRepository,
    {
      signerAddress: target.signerAddress,
      receiptPollingTimeout: target.config.claiming.messageSubmissionTimeout,
      receiptPollingInterval: target.config.listener.receiptPollingInterval,
    },
    log(`${target.layer}${TransactionLifecycleManager.name}`),
  );

  const receiptStatusResolver = new ReceiptStatusResolver(
    messageRepository,
    target.messageServiceClient,
    target.provider,
    deps.sponsorshipMetricsUpdater,
    deps.transactionMetricsUpdater,
    { direction },
    log(`${target.layer}${ReceiptStatusResolver.name}`),
  );

  const claimingPersister = new MessageClaimingPersister(
    messageRepository,
    target.provider,
    transactionLifecycleManager,
    receiptStatusResolver,
    {
      direction,
      messageSubmissionTimeout: target.config.claiming.messageSubmissionTimeout,
      maxBumpsPerCycle: target.config.claiming.maxBumpsPerCycle,
      maxCycles: target.config.claiming.maxRetryCycles,
    },
    log(`${target.layer}${MessageClaimingPersister.name}`),
  );

  const { pollingInterval, receiptPollingInterval } = target.config.listener;
  const pollers: IPoller[] = [
    poll(sentEventProcessor, source.config.listener.pollingInterval, `${source.layer}MessageSentEventPoller`),
    poll(anchoringProcessor, pollingInterval, `${target.layer}MessageAnchoringPoller`),
    poll(claimingProcessor, pollingInterval, `${target.layer}MessageClaimingPoller`),
    poll(claimingPersister, receiptPollingInterval, `${target.layer}MessagePersistingPoller`),
  ];

  if (deps.transactionSizeCalculator) {
    const sizeProcessor = new L2ClaimMessageTransactionSizeProcessor(
      messageRepository,
      deps.target.messageServiceClient,
      deps.transactionSizeCalculator,
      {
        direction,
        originContractAddress,
        maxFetchMessagesFromDb: target.config.listener.maxFetchMessagesFromDb,
      },
      log(L2ClaimMessageTransactionSizeProcessor.name),
      errorParser,
    );
    pollers.push(poll(sizeProcessor, pollingInterval, "L2ClaimMessageTransactionSizePoller"));
  }

  return {
    pollers,
    start: () => pollers.forEach((p) => p.start()),
    stop: async () => {
      await Promise.all(pollers.map((p) => p.stop()));
    },
  };
}
