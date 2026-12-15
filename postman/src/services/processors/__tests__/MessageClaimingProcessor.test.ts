import { describe, it, beforeEach } from "@jest/globals";
import { mock } from "jest-mock-extended";

import { ILinethRollupClient } from "../../../core/clients/blockchain/ethereum/ILinethRollupClient";
import { IEthereumGasProvider } from "../../../core/clients/blockchain/IGasProvider";
import {
  DEFAULT_ENABLE_POSTMAN_SPONSORING,
  DEFAULT_MAX_CLAIM_GAS_LIMIT,
  DEFAULT_MAX_NUMBER_OF_RETRIES,
  DEFAULT_MAX_POSTMAN_SPONSOR_GAS_LIMIT,
  DEFAULT_PROFIT_MARGIN,
  DEFAULT_RETRY_DELAY_IN_SECONDS,
} from "../../../core/constants";
import { Message } from "../../../core/entities/Message";
import { Direction, MessageStatus, OnChainMessageStatus } from "../../../core/enums";
import { IErrorParser } from "../../../core/errors/IErrorParser";
import { IMessageRepository } from "../../../core/persistence/IMessageRepository";
import { INonceManager } from "../../../core/services/INonceManager";
import { IMessageClaimingProcessor } from "../../../core/services/processors/IMessageClaimingProcessor";
import { ViemErrorParser } from "../../../infrastructure/blockchain/viem";
import {
  DEFAULT_MAX_FEE_PER_GAS,
  TEST_ADDRESS_2,
  TEST_CONTRACT_ADDRESS_2,
  TEST_TRANSACTION_HASH,
  testAnchoredMessage,
  testClaimedMessage,
  testL2NetworkConfig,
  testUnderpricedAnchoredMessage,
  testZeroFeeAnchoredMessage,
} from "../../../utils/testing/constants";
import { TestLogger } from "../../../utils/testing/helpers";
import { EthereumTransactionValidationService } from "../../EthereumTransactionValidationService";
import { MessageClaimingProcessor } from "../MessageClaimingProcessor";

describe("TestMessageClaimingProcessor", () => {
  let messageClaimingProcessor: IMessageClaimingProcessor;
  let gasProvider: IEthereumGasProvider;
  let messageRepository: ReturnType<typeof mock<IMessageRepository>>;
  let getNextMessageToClaim: jest.Mock<Promise<Message | null>, []>;
  let transactionValidationService: EthereumTransactionValidationService;
  let mockedDate: Date;
  const linethRollupContractMock = mock<ILinethRollupClient>();
  const nonceManager = mock<INonceManager>();
  const errorParser = new ViemErrorParser();

  const logger = new TestLogger(MessageClaimingProcessor.name);

  beforeEach(() => {
    gasProvider = mock<IEthereumGasProvider>();
    messageRepository = mock<IMessageRepository>();
    getNextMessageToClaim = jest.fn();
    transactionValidationService = new EthereumTransactionValidationService(
      linethRollupContractMock,
      gasProvider,
      {
        profitMargin: DEFAULT_PROFIT_MARGIN,
        maxClaimGasLimit: DEFAULT_MAX_CLAIM_GAS_LIMIT,
        isPostmanSponsorshipEnabled: DEFAULT_ENABLE_POSTMAN_SPONSORING,
        maxPostmanSponsorGasLimit: DEFAULT_MAX_POSTMAN_SPONSOR_GAS_LIMIT,
      },
      logger,
    );
    messageClaimingProcessor = new MessageClaimingProcessor(
      linethRollupContractMock,
      nonceManager,
      messageRepository,
      getNextMessageToClaim,
      transactionValidationService,
      errorParser,
      {
        profitMargin: DEFAULT_PROFIT_MARGIN,
        maxNumberOfRetries: DEFAULT_MAX_NUMBER_OF_RETRIES,
        retryDelayInSeconds: DEFAULT_RETRY_DELAY_IN_SECONDS,
        maxClaimGasLimit: DEFAULT_MAX_CLAIM_GAS_LIMIT,
        direction: Direction.L2_TO_L1,
        originContractAddress: TEST_CONTRACT_ADDRESS_2,
      },
      logger,
    );

    mockedDate = new Date();
    jest.useFakeTimers();
    jest.setSystemTime(mockedDate);
  });

  afterEach(() => {
    jest.resetAllMocks();
  });

  describe("process", () => {
    it("Should return without calling any get message status if getFirstMessageToClaim return null", async () => {
      const linethRollupContractMsgStatusSpy = jest.spyOn(linethRollupContractMock, "getMessageStatus");
      getNextMessageToClaim.mockResolvedValue(null);

      await messageClaimingProcessor.process();

      expect(linethRollupContractMsgStatusSpy).toHaveBeenCalledTimes(0);
    });

    it("Should log as warning and save message as zero fee if message has zero fee", async () => {
      const loggerWarnSpy = jest.spyOn(logger, "warn");
      const linethRollupContractMsgStatusSpy = jest.spyOn(linethRollupContractMock, "getMessageStatus");
      const messageRepositorySaveSpy = jest.spyOn(messageRepository, "updateMessage");
      jest
        .spyOn(gasProvider, "getGasFees")
        .mockResolvedValue({ maxFeePerGas: 1000000000n, maxPriorityFeePerGas: 1000000000n });
      getNextMessageToClaim.mockResolvedValue(testZeroFeeAnchoredMessage());
      jest.spyOn(transactionValidationService, "evaluateTransaction").mockResolvedValueOnce({
        hasZeroFee: true,
        isRateLimitExceeded: false,
        isUnderPriced: false,
        isForSponsorship: false,
        estimatedGasLimit: 50_000n,
        threshold: 5,
        maxPriorityFeePerGas: DEFAULT_MAX_FEE_PER_GAS,
        maxFeePerGas: DEFAULT_MAX_FEE_PER_GAS,
      });

      const expectedLoggingMessage = testZeroFeeAnchoredMessage();
      const expectedSavedMessage = testZeroFeeAnchoredMessage({
        status: MessageStatus.ZERO_FEE,
        updatedAt: mockedDate,
      });

      await messageClaimingProcessor.process();

      expect(linethRollupContractMsgStatusSpy).toHaveBeenCalledTimes(1);
      expect(loggerWarnSpy).toHaveBeenCalledTimes(1);
      expect(loggerWarnSpy).toHaveBeenCalledWith("Found message with zero fee. This message will not be processed.", {
        messageHash: expectedLoggingMessage.messageHash,
        fromStatus: MessageStatus.ANCHORED,
        toStatus: MessageStatus.ZERO_FEE,
      });
      expect(messageRepositorySaveSpy).toHaveBeenCalledTimes(1);
      expect(messageRepositorySaveSpy).toHaveBeenCalledWith(expectedSavedMessage);
    });

    it("Should log as info and save message as claimed if message was claimed", async () => {
      const loggerInfoSpy = jest.spyOn(logger, "info");
      const linethRollupContractMsgStatusSpy = jest.spyOn(linethRollupContractMock, "getMessageStatus");
      const messageRepositorySaveSpy = jest.spyOn(messageRepository, "updateMessage");
      jest
        .spyOn(gasProvider, "getGasFees")
        .mockResolvedValue({ maxFeePerGas: 1000000000n, maxPriorityFeePerGas: 1000000000n });
      getNextMessageToClaim.mockResolvedValue(testClaimedMessage({ status: MessageStatus.ANCHORED }));
      jest.spyOn(linethRollupContractMock, "getMessageStatus").mockResolvedValue(OnChainMessageStatus.CLAIMED);
      const expectedLoggingMessage = testClaimedMessage();
      const expectedSavedMessage = testClaimedMessage({ updatedAt: mockedDate });

      await messageClaimingProcessor.process();

      expect(linethRollupContractMsgStatusSpy).toHaveBeenCalledTimes(1);
      expect(loggerInfoSpy).toHaveBeenCalledTimes(2);
      expect(loggerInfoSpy).toHaveBeenCalledWith("Found already claimed message.", {
        messageHash: expectedLoggingMessage.messageHash,
        fromStatus: MessageStatus.ANCHORED,
        toStatus: MessageStatus.CLAIMED_SUCCESS,
      });
      expect(messageRepositorySaveSpy).toHaveBeenCalledTimes(1);
      expect(messageRepositorySaveSpy).toHaveBeenCalledWith(expectedSavedMessage);
    });

    it("Should log as warning and save message as non-executable if message gas limit was above max gas limit", async () => {
      const loggerWarnSpy = jest.spyOn(logger, "warn");
      const linethRollupContractMsgStatusSpy = jest.spyOn(linethRollupContractMock, "getMessageStatus");
      const messageRepositorySaveSpy = jest.spyOn(messageRepository, "updateMessage");
      jest
        .spyOn(gasProvider, "getGasFees")
        .mockResolvedValue({ maxFeePerGas: 1000000000n, maxPriorityFeePerGas: 1000000000n });
      getNextMessageToClaim.mockResolvedValue(testAnchoredMessage());
      jest.spyOn(linethRollupContractMock, "getMessageStatus").mockResolvedValue(OnChainMessageStatus.CLAIMABLE);
      jest.spyOn(linethRollupContractMock, "estimateClaimGas").mockResolvedValue(DEFAULT_MAX_CLAIM_GAS_LIMIT * 2n);
      const expectedLoggingMessage = testAnchoredMessage();
      const expectedSavedMessage = testAnchoredMessage({ status: MessageStatus.NON_EXECUTABLE, updatedAt: mockedDate });

      await messageClaimingProcessor.process();

      expect(linethRollupContractMsgStatusSpy).toHaveBeenCalledTimes(1);
      expect(loggerWarnSpy).toHaveBeenCalledTimes(1);
      expect(loggerWarnSpy).toHaveBeenCalledWith(
        "Estimated gas limit is higher than the max allowed gas limit for this message.",
        {
          messageHash: expectedLoggingMessage.messageHash,
          fromStatus: MessageStatus.ANCHORED,
          toStatus: MessageStatus.NON_EXECUTABLE,
          maxAllowedGasLimit: testL2NetworkConfig.claiming.maxClaimGasLimit,
          fee: expectedLoggingMessage.fee,
          value: expectedLoggingMessage.value,
          destination: expectedLoggingMessage.destination,
        },
      );
      expect(messageRepositorySaveSpy).toHaveBeenCalledTimes(1);
      expect(messageRepositorySaveSpy).toHaveBeenCalledWith(expectedSavedMessage);
    });

    it("Should log as warning and save message as fee underpriced if message fee was underpriced", async () => {
      const loggerWarnSpy = jest.spyOn(logger, "warn");
      const linethRollupContractMsgStatusSpy = jest.spyOn(linethRollupContractMock, "getMessageStatus");
      const messageRepositorySaveSpy = jest.spyOn(messageRepository, "updateMessage");
      jest
        .spyOn(gasProvider, "getGasFees")
        .mockResolvedValue({ maxFeePerGas: 1000000000n, maxPriorityFeePerGas: 1000000000n });
      getNextMessageToClaim.mockResolvedValue(testUnderpricedAnchoredMessage());
      jest.spyOn(linethRollupContractMock, "getMessageStatus").mockResolvedValue(OnChainMessageStatus.CLAIMABLE);
      jest.spyOn(linethRollupContractMock, "estimateClaimGas").mockResolvedValue(100_000n);
      const expectedLoggingMessage = testUnderpricedAnchoredMessage({
        claimGasEstimationThreshold: 10,
        updatedAt: mockedDate,
      });
      const expectedSavedMessage = testUnderpricedAnchoredMessage({
        claimGasEstimationThreshold: 10,
        status: MessageStatus.FEE_UNDERPRICED,
        claimLastRetriedAt: mockedDate,
        updatedAt: mockedDate,
      });

      await messageClaimingProcessor.process();

      expect(linethRollupContractMsgStatusSpy).toHaveBeenCalledTimes(1);
      expect(loggerWarnSpy).toHaveBeenCalledTimes(1);
      expect(loggerWarnSpy).toHaveBeenCalledWith("Fee underpriced found in this message.", {
        messageHash: expectedLoggingMessage.messageHash,
        fromStatus: MessageStatus.ANCHORED,
        toStatus: MessageStatus.FEE_UNDERPRICED,
        transactionGasLimit: 100_000n,
        maxFeePerGas: 1_000_000_000n,
        fee: expectedLoggingMessage.fee,
        value: expectedLoggingMessage.value,
        destination: expectedLoggingMessage.destination,
      });
      expect(messageRepositorySaveSpy).toHaveBeenCalledTimes(2);
      expect(messageRepositorySaveSpy).toHaveBeenNthCalledWith(2, expectedSavedMessage);
    });

    it("Should log as warning and save message with reset claimGasEstimationThreshold if rate limit exceeded on L1", async () => {
      const loggerWarnSpy = jest.spyOn(logger, "warn");
      const linethRollupContractMsgStatusSpy = jest.spyOn(linethRollupContractMock, "getMessageStatus");
      const messageRepositorySaveSpy = jest.spyOn(messageRepository, "updateMessage");
      jest
        .spyOn(gasProvider, "getGasFees")
        .mockResolvedValue({ maxFeePerGas: 1000000000n, maxPriorityFeePerGas: 1000000000n });
      getNextMessageToClaim.mockResolvedValue(testAnchoredMessage());
      jest.spyOn(linethRollupContractMock, "getMessageStatus").mockResolvedValue(OnChainMessageStatus.CLAIMABLE);
      jest.spyOn(linethRollupContractMock, "estimateClaimGas").mockResolvedValue(100_000n);
      jest.spyOn(linethRollupContractMock, "isRateLimitExceeded").mockResolvedValue(true);
      const expectedLoggingMessage = testAnchoredMessage({
        claimGasEstimationThreshold: 10000000000,
        claimLastRetriedAt: mockedDate,
        updatedAt: mockedDate,
      });

      await messageClaimingProcessor.process();

      expect(linethRollupContractMsgStatusSpy).toHaveBeenCalledTimes(1);
      // Second save sets claimLastRetriedAt so the next poll skips this message for retryDelay.
      expect(messageRepositorySaveSpy).toHaveBeenCalledTimes(2);
      expect(messageRepositorySaveSpy).toHaveBeenLastCalledWith(expectedLoggingMessage);
      expect(loggerWarnSpy).toHaveBeenCalledTimes(1);
      expect(loggerWarnSpy).toHaveBeenCalledWith(
        "Rate limit exceeded for this message. It will be reprocessed later.",
        { messageHash: expectedLoggingMessage.messageHash },
      );
    });

    it("Should update message if successful", async () => {
      const linethRollupContractMsgStatusSpy = jest.spyOn(linethRollupContractMock, "getMessageStatus");
      const messageRepositorySaveSpy = jest.spyOn(messageRepository, "updateMessage");
      jest.spyOn(nonceManager, "acquireNonce").mockResolvedValue(101);
      jest
        .spyOn(gasProvider, "getGasFees")
        .mockResolvedValue({ maxFeePerGas: 1000000000n, maxPriorityFeePerGas: 1000000000n });
      getNextMessageToClaim.mockResolvedValue(testAnchoredMessage());
      jest.spyOn(linethRollupContractMock, "getMessageStatus").mockResolvedValue(OnChainMessageStatus.CLAIMABLE);
      jest.spyOn(linethRollupContractMock, "estimateClaimGas").mockResolvedValue(100_000n);
      jest.spyOn(linethRollupContractMock, "isRateLimitExceeded").mockResolvedValue(false);
      jest.spyOn(linethRollupContractMock, "claim").mockResolvedValue({
        hash: TEST_TRANSACTION_HASH,
        nonce: 101,
        gasLimit: 100_000n,
        maxFeePerGas: 1000000000n,
        maxPriorityFeePerGas: 1000000000n,
      });
      const expectedFinalMessage = testAnchoredMessage({
        claimGasEstimationThreshold: 10000000000,
        isForSponsorship: false,
        claimTxNonce: 101,
        status: MessageStatus.PENDING,
        claimTxCreationDate: mockedDate,
        claimTxGasLimit: 100000,
        claimTxMaxFeePerGas: 1000000000n,
        claimTxMaxPriorityFeePerGas: 1000000000n,
        claimTxHash: TEST_TRANSACTION_HASH,
        updatedAt: mockedDate,
      });

      await messageClaimingProcessor.process();

      expect(linethRollupContractMsgStatusSpy).toHaveBeenCalledTimes(1);
      expect(messageRepositorySaveSpy).toHaveBeenCalledTimes(2);
      expect(messageRepositorySaveSpy).toHaveBeenCalledWith(expectedFinalMessage);
      expect(nonceManager.commitNonce).toHaveBeenCalledWith(101);
    });

    it("Should rollback nonce without touching DB when chain claim() call fails", async () => {
      const localAnchoredMessage = testAnchoredMessage();
      jest.spyOn(nonceManager, "acquireNonce").mockResolvedValue(101);
      jest
        .spyOn(gasProvider, "getGasFees")
        .mockResolvedValue({ maxFeePerGas: 1000000000n, maxPriorityFeePerGas: 1000000000n });
      getNextMessageToClaim.mockResolvedValue(localAnchoredMessage);
      jest.spyOn(linethRollupContractMock, "getMessageStatus").mockResolvedValue(OnChainMessageStatus.CLAIMABLE);
      jest.spyOn(linethRollupContractMock, "estimateClaimGas").mockResolvedValue(100_000n);
      jest.spyOn(linethRollupContractMock, "isRateLimitExceeded").mockResolvedValue(false);
      jest.spyOn(linethRollupContractMock, "claim").mockRejectedValue(new Error("chain call failed"));

      await messageClaimingProcessor.process();

      // Nonce must be rolled back when claim throws, regardless of DB state.
      expect(nonceManager.rollbackNonce).toHaveBeenCalledWith(101);
    });

    it("Should not acquire a nonce or submit a claim when the message cannot move to PENDING", async () => {
      const message = testAnchoredMessage();
      message.status = MessageStatus.PENDING;
      jest
        .spyOn(gasProvider, "getGasFees")
        .mockResolvedValue({ maxFeePerGas: 1000000000n, maxPriorityFeePerGas: 1000000000n });
      getNextMessageToClaim.mockResolvedValue(message);
      jest.spyOn(linethRollupContractMock, "getMessageStatus").mockResolvedValue(OnChainMessageStatus.CLAIMABLE);
      jest.spyOn(linethRollupContractMock, "estimateClaimGas").mockResolvedValue(100_000n);
      jest.spyOn(linethRollupContractMock, "isRateLimitExceeded").mockResolvedValue(false);
      const loggerErrorSpy = jest.spyOn(logger, "error");

      await messageClaimingProcessor.process();

      expect(nonceManager.acquireNonce).not.toHaveBeenCalled();
      expect(linethRollupContractMock.claim).not.toHaveBeenCalled();
      expect(message.status).toBe(MessageStatus.PENDING);
      expect(loggerErrorSpy).toHaveBeenCalledWith("Error processing message claim.", expect.anything());
    });

    it("Should log 'underpriced will retry later' when message is already FEE_UNDERPRICED", async () => {
      const loggerWarnSpy = jest.spyOn(logger, "warn");
      jest
        .spyOn(gasProvider, "getGasFees")
        .mockResolvedValue({ maxFeePerGas: 1000000000n, maxPriorityFeePerGas: 1000000000n });
      const underpricedMsg = testUnderpricedAnchoredMessage({ status: MessageStatus.FEE_UNDERPRICED });
      getNextMessageToClaim.mockResolvedValue(underpricedMsg);
      jest.spyOn(linethRollupContractMock, "getMessageStatus").mockResolvedValue(OnChainMessageStatus.CLAIMABLE);
      jest.spyOn(linethRollupContractMock, "estimateClaimGas").mockResolvedValue(100_000n);
      jest.spyOn(transactionValidationService, "evaluateTransaction").mockResolvedValueOnce({
        hasZeroFee: false,
        isRateLimitExceeded: false,
        isUnderPriced: true,
        isForSponsorship: false,
        estimatedGasLimit: 100_000n,
        threshold: 10,
        maxPriorityFeePerGas: 1000000000n,
        maxFeePerGas: 1000000000n,
      });

      await messageClaimingProcessor.process();

      expect(loggerWarnSpy).toHaveBeenCalledWith("Message is underpriced, will retry later.", {
        messageHash: underpricedMsg.messageHash,
      });
      expect(messageRepository.updateMessage).toHaveBeenLastCalledWith(
        expect.objectContaining({ status: MessageStatus.FEE_UNDERPRICED, claimLastRetriedAt: mockedDate }),
      );
    });

    it("Should set message as NON_EXECUTABLE when error is not retryable", async () => {
      const mockErrorParser = mock<IErrorParser>();
      mockErrorParser.parse.mockReturnValue({ retryable: false, message: "non-retryable" });
      const localRepo = mock<IMessageRepository>();
      const localGetNext = jest.fn();
      const localAnchoredMessage = testAnchoredMessage();

      const localProcessor = new MessageClaimingProcessor(
        linethRollupContractMock,
        nonceManager,
        localRepo,
        localGetNext,
        transactionValidationService,
        mockErrorParser,
        {
          profitMargin: DEFAULT_PROFIT_MARGIN,
          maxNumberOfRetries: DEFAULT_MAX_NUMBER_OF_RETRIES,
          retryDelayInSeconds: DEFAULT_RETRY_DELAY_IN_SECONDS,
          maxClaimGasLimit: DEFAULT_MAX_CLAIM_GAS_LIMIT,
          direction: Direction.L2_TO_L1,
          originContractAddress: TEST_CONTRACT_ADDRESS_2,
        },
        logger,
      );

      jest
        .spyOn(gasProvider, "getGasFees")
        .mockResolvedValue({ maxFeePerGas: 1000000000n, maxPriorityFeePerGas: 1000000000n });
      localGetNext.mockResolvedValue(localAnchoredMessage);
      jest.spyOn(linethRollupContractMock, "getMessageStatus").mockRejectedValue(new Error("non-retryable"));

      await localProcessor.process();

      expect(localRepo.updateMessage).toHaveBeenCalledWith(
        expect.objectContaining({ status: MessageStatus.NON_EXECUTABLE }),
      );
    });

    it("Should rollback nonce and log an error if the claim write fails", async () => {
      const loggerErrorSpy = jest.spyOn(logger, "error");
      const loggerInfoSpy = jest.spyOn(logger, "info");
      const linethRollupContractMsgStatusSpy = jest.spyOn(linethRollupContractMock, "getMessageStatus");
      const actionRejectedError = {
        code: "ACTION_REJECTED",
        shortMessage: "action rejected error for testing",
      };

      const messageRepositorySaveSpy = jest
        .spyOn(messageRepository, "updateMessage")
        .mockResolvedValueOnce()
        .mockRejectedValue(actionRejectedError);
      const rollbackSpy = jest.spyOn(nonceManager, "rollbackNonce");

      jest.spyOn(nonceManager, "acquireNonce").mockResolvedValue(101);
      jest
        .spyOn(gasProvider, "getGasFees")
        .mockResolvedValue({ maxFeePerGas: 1000000000n, maxPriorityFeePerGas: 1000000000n });
      getNextMessageToClaim.mockResolvedValue(testAnchoredMessage());
      jest.spyOn(linethRollupContractMock, "getMessageStatus").mockResolvedValue(OnChainMessageStatus.CLAIMABLE);
      jest.spyOn(linethRollupContractMock, "estimateClaimGas").mockResolvedValue(100_000n);
      jest.spyOn(linethRollupContractMock, "isRateLimitExceeded").mockResolvedValue(false);
      // claim() succeeds; the subsequent DB write is what fails
      jest.spyOn(linethRollupContractMock, "claim").mockResolvedValue({
        hash: TEST_TRANSACTION_HASH,
        nonce: 101,
        gasLimit: 100_000n,
        maxFeePerGas: 1000000000n,
        maxPriorityFeePerGas: 1000000000n,
      });
      await messageClaimingProcessor.process();

      expect(linethRollupContractMsgStatusSpy).toHaveBeenCalledTimes(1);
      expect(messageRepositorySaveSpy).toHaveBeenCalledTimes(2);
      expect(messageRepositorySaveSpy).toHaveBeenLastCalledWith(
        expect.objectContaining({
          status: MessageStatus.PENDING,
          claimTxHash: TEST_TRANSACTION_HASH,
          claimGasEstimationThreshold: 10000000000,
        }),
      );
      expect(rollbackSpy).toHaveBeenCalledWith(101);
      // The tx hash is logged even though the PENDING write failed; the status change is not.
      expect(loggerInfoSpy).toHaveBeenCalledWith(
        "Claim transaction submitted.",
        expect.objectContaining({ claimTxHash: TEST_TRANSACTION_HASH }),
      );
      expect(loggerInfoSpy).not.toHaveBeenCalledWith("Message claim transaction is pending.", expect.anything());
      expect(loggerErrorSpy).toHaveBeenCalledTimes(1);
      expect(loggerErrorSpy).toHaveBeenCalledWith("Error processing message claim.", {
        error: actionRejectedError,
        retryable: errorParser.parse(actionRejectedError).retryable,
        messageHash: testAnchoredMessage().messageHash,
      });
    });
  });

  describe("edge cases", () => {
    it("Should handle null maxFeePerGas and maxPriorityFeePerGas from claim transaction", async () => {
      const freshMessage = testAnchoredMessage();
      const messageRepositorySaveSpy = jest.spyOn(messageRepository, "updateMessage");
      jest.spyOn(nonceManager, "acquireNonce").mockResolvedValue(101);
      jest
        .spyOn(gasProvider, "getGasFees")
        .mockResolvedValue({ maxFeePerGas: 1000000000n, maxPriorityFeePerGas: 1000000000n });
      getNextMessageToClaim.mockResolvedValue(freshMessage);
      jest.spyOn(linethRollupContractMock, "getMessageStatus").mockResolvedValue(OnChainMessageStatus.CLAIMABLE);
      jest.spyOn(linethRollupContractMock, "estimateClaimGas").mockResolvedValue(100_000n);
      jest.spyOn(linethRollupContractMock, "isRateLimitExceeded").mockResolvedValue(false);
      jest.spyOn(linethRollupContractMock, "claim").mockResolvedValue({
        hash: TEST_TRANSACTION_HASH,
        nonce: 101,
        gasLimit: 100_000n,
        maxFeePerGas: null as unknown as bigint,
        maxPriorityFeePerGas: null as unknown as bigint,
      });

      await messageClaimingProcessor.process();

      // null ?? undefined = undefined, and edit() skips undefined values,
      // so claimTxMaxFeePerGas remains undefined (fresh message has no prior value)
      const lastUpdateCall = messageRepositorySaveSpy.mock.calls[messageRepositorySaveSpy.mock.calls.length - 1][0];
      expect(lastUpdateCall.claimTxMaxFeePerGas).toBeUndefined();
      expect(lastUpdateCall.claimTxMaxPriorityFeePerGas).toBeUndefined();
      expect(lastUpdateCall.claimTxHash).toBe(TEST_TRANSACTION_HASH);
      expect(nonceManager.commitNonce).toHaveBeenCalledWith(101);
    });

    it("Should log an error without messageHash when getNextMessageToClaim throws", async () => {
      const loggerErrorSpy = jest.spyOn(logger, "error");
      const fetchError = new Error("failed to fetch next message");
      getNextMessageToClaim.mockRejectedValue(fetchError);

      await messageClaimingProcessor.process();

      expect(loggerErrorSpy).toHaveBeenCalledTimes(1);
      expect(loggerErrorSpy).toHaveBeenCalledWith("Error processing message claim.", {
        error: fetchError,
        retryable: errorParser.parse(fetchError).retryable,
      });
    });
  });

  describe("process with sponsorship", () => {
    beforeEach(() => {
      transactionValidationService = new EthereumTransactionValidationService(
        linethRollupContractMock,
        gasProvider,
        {
          profitMargin: DEFAULT_PROFIT_MARGIN,
          maxClaimGasLimit: DEFAULT_MAX_CLAIM_GAS_LIMIT,
          isPostmanSponsorshipEnabled: true,
          maxPostmanSponsorGasLimit: DEFAULT_MAX_POSTMAN_SPONSOR_GAS_LIMIT,
        },
        logger,
      );
      messageClaimingProcessor = new MessageClaimingProcessor(
        linethRollupContractMock,
        nonceManager,
        messageRepository,
        getNextMessageToClaim,
        transactionValidationService,
        errorParser,
        {
          profitMargin: DEFAULT_PROFIT_MARGIN,
          maxNumberOfRetries: DEFAULT_MAX_NUMBER_OF_RETRIES,
          retryDelayInSeconds: DEFAULT_RETRY_DELAY_IN_SECONDS,
          maxClaimGasLimit: DEFAULT_MAX_CLAIM_GAS_LIMIT,
          direction: Direction.L2_TO_L1,
          originContractAddress: TEST_CONTRACT_ADDRESS_2,
        },
        logger,
      );
    });

    it("Should successfully claim message with fee", async () => {
      const linethRollupContractMsgStatusSpy = jest.spyOn(linethRollupContractMock, "getMessageStatus");
      const messageRepositorySaveSpy = jest.spyOn(messageRepository, "updateMessage");
      jest.spyOn(nonceManager, "acquireNonce").mockResolvedValue(101);
      jest
        .spyOn(gasProvider, "getGasFees")
        .mockResolvedValue({ maxFeePerGas: 1000000000n, maxPriorityFeePerGas: 1000000000n });
      getNextMessageToClaim.mockResolvedValue(testAnchoredMessage());
      jest.spyOn(linethRollupContractMock, "getMessageStatus").mockResolvedValue(OnChainMessageStatus.CLAIMABLE);
      jest.spyOn(linethRollupContractMock, "estimateClaimGas").mockResolvedValue(100_000n);
      jest.spyOn(linethRollupContractMock, "isRateLimitExceeded").mockResolvedValue(false);
      const expectedLoggingMessage = testAnchoredMessage({
        claimGasEstimationThreshold: 10000000000,
        updatedAt: mockedDate,
        isForSponsorship: false,
      });
      await messageClaimingProcessor.process();

      expect(linethRollupContractMsgStatusSpy).toHaveBeenCalledTimes(1);
      expect(messageRepositorySaveSpy).toHaveBeenCalledTimes(1);
      expect(messageRepositorySaveSpy).toHaveBeenCalledWith(expectedLoggingMessage);
    });

    it("Should successfully claim message with zero fee", async () => {
      const linethRollupContractMsgStatusSpy = jest.spyOn(linethRollupContractMock, "getMessageStatus");
      const messageRepositorySaveSpy = jest.spyOn(messageRepository, "updateMessage");
      jest.spyOn(nonceManager, "acquireNonce").mockResolvedValue(101);
      jest
        .spyOn(gasProvider, "getGasFees")
        .mockResolvedValue({ maxFeePerGas: 1000000000n, maxPriorityFeePerGas: 1000000000n });
      getNextMessageToClaim.mockResolvedValue(testZeroFeeAnchoredMessage());
      jest.spyOn(linethRollupContractMock, "getMessageStatus").mockResolvedValue(OnChainMessageStatus.CLAIMABLE);
      jest.spyOn(linethRollupContractMock, "estimateClaimGas").mockResolvedValue(100_000n);
      jest.spyOn(linethRollupContractMock, "isRateLimitExceeded").mockResolvedValue(false);
      jest.spyOn(linethRollupContractMock, "claim").mockResolvedValue({
        hash: TEST_TRANSACTION_HASH,
        nonce: 101,
        gasLimit: 100_000n,
        maxFeePerGas: 1000000000n,
        maxPriorityFeePerGas: 1000000000n,
      });
      const expectedFinalMessage = testZeroFeeAnchoredMessage({
        claimGasEstimationThreshold: 0,
        isForSponsorship: true,
        claimTxNonce: 101,
        status: MessageStatus.PENDING,
        claimTxCreationDate: mockedDate,
        claimTxGasLimit: 100000,
        claimTxMaxFeePerGas: 1000000000n,
        claimTxMaxPriorityFeePerGas: 1000000000n,
        claimTxHash: TEST_TRANSACTION_HASH,
        updatedAt: mockedDate,
      });

      await messageClaimingProcessor.process();

      expect(linethRollupContractMsgStatusSpy).toHaveBeenCalledTimes(1);
      expect(messageRepositorySaveSpy).toHaveBeenCalledTimes(2);
      expect(messageRepositorySaveSpy).toHaveBeenCalledWith(expectedFinalMessage);
      expect(nonceManager.commitNonce).toHaveBeenCalledWith(101);
    });

    it("Should successfully claim message with underpriced fee", async () => {
      const linethRollupContractMsgStatusSpy = jest.spyOn(linethRollupContractMock, "getMessageStatus");
      const messageRepositorySaveSpy = jest.spyOn(messageRepository, "updateMessage");
      jest.spyOn(nonceManager, "acquireNonce").mockResolvedValue(101);
      jest
        .spyOn(gasProvider, "getGasFees")
        .mockResolvedValue({ maxFeePerGas: 1000000000n, maxPriorityFeePerGas: 1000000000n });
      getNextMessageToClaim.mockResolvedValue(testUnderpricedAnchoredMessage());
      jest.spyOn(linethRollupContractMock, "getMessageStatus").mockResolvedValue(OnChainMessageStatus.CLAIMABLE);
      jest.spyOn(linethRollupContractMock, "estimateClaimGas").mockResolvedValue(100_000n);
      jest.spyOn(linethRollupContractMock, "claim").mockResolvedValue({
        hash: TEST_TRANSACTION_HASH,
        nonce: 101,
        gasLimit: 100_000n,
        maxFeePerGas: 1000000000n,
        maxPriorityFeePerGas: 1000000000n,
      });
      await messageClaimingProcessor.process();

      expect(linethRollupContractMsgStatusSpy).toHaveBeenCalledTimes(1);
      expect(messageRepositorySaveSpy).toHaveBeenCalledTimes(2);
      expect(messageRepositorySaveSpy).toHaveBeenCalledWith(
        expect.objectContaining({
          claimGasEstimationThreshold: 10,
          isForSponsorship: true,
          claimTxNonce: 101,
          status: MessageStatus.PENDING,
          claimTxGasLimit: 100000,
          claimTxMaxFeePerGas: 1000000000n,
          claimTxMaxPriorityFeePerGas: 1000000000n,
          claimTxHash: TEST_TRANSACTION_HASH,
        }),
      );
      expect(nonceManager.commitNonce).toHaveBeenCalledWith(101);
    });

    it("Should successfully claim message on a specified contract address if specified", async () => {
      const linethRollupContractMsgStatusSpy = jest.spyOn(linethRollupContractMock, "getMessageStatus");
      const messageRepositorySaveSpy = jest.spyOn(messageRepository, "updateMessage");
      jest.spyOn(nonceManager, "acquireNonce").mockResolvedValue(101);
      jest
        .spyOn(gasProvider, "getGasFees")
        .mockResolvedValue({ maxFeePerGas: 1000000000n, maxPriorityFeePerGas: 1000000000n });
      getNextMessageToClaim.mockResolvedValue(testAnchoredMessage());
      jest.spyOn(linethRollupContractMock, "getMessageStatus").mockResolvedValue(OnChainMessageStatus.CLAIMABLE);
      jest.spyOn(linethRollupContractMock, "estimateClaimGas").mockResolvedValue(100_000n);
      jest.spyOn(linethRollupContractMock, "isRateLimitExceeded").mockResolvedValue(false);
      const expectedLoggingMessage = testAnchoredMessage({
        claimGasEstimationThreshold: 10000000000,
        updatedAt: mockedDate,
        isForSponsorship: false,
      });

      const messageClaimingProcessorWithSpecifiedClaimAddress = new MessageClaimingProcessor(
        linethRollupContractMock,
        nonceManager,
        messageRepository,
        getNextMessageToClaim,
        transactionValidationService,
        errorParser,
        {
          claimViaAddress: TEST_ADDRESS_2,
          profitMargin: DEFAULT_PROFIT_MARGIN,
          maxNumberOfRetries: DEFAULT_MAX_NUMBER_OF_RETRIES,
          retryDelayInSeconds: DEFAULT_RETRY_DELAY_IN_SECONDS,
          maxClaimGasLimit: DEFAULT_MAX_CLAIM_GAS_LIMIT,
          direction: Direction.L2_TO_L1,
          originContractAddress: TEST_CONTRACT_ADDRESS_2,
        },
        logger,
      );
      await messageClaimingProcessorWithSpecifiedClaimAddress.process();

      expect(linethRollupContractMsgStatusSpy).toHaveBeenCalledTimes(1);
      expect(messageRepositorySaveSpy).toHaveBeenCalledTimes(1);
      expect(messageRepositorySaveSpy).toHaveBeenCalledWith(expectedLoggingMessage);
    });
  });
});
