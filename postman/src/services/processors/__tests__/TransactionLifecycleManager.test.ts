import { describe, it, beforeEach, expect, jest } from "@jest/globals";
import { mock } from "jest-mock-extended";

import { ITransactionCountProvider, ITransactionProvider } from "../../../core/clients/blockchain/IProvider";
import { Message, MessageProps } from "../../../core/entities/Message";
import { MessageStatus, OnChainMessageStatus } from "../../../core/enums";
import { IMessageRepository } from "../../../core/persistence/IMessageRepository";
import { IMessageStatusReader } from "../../../core/services/contracts/IMessageServiceContract";
import { IReceiptPoller } from "../../../core/services/IReceiptPoller";
import { ITransactionRetrier } from "../../../core/services/ITransactionRetrier";
import { TEST_ADDRESS_1, TEST_TRANSACTION_HASH, testPendingMessage } from "../../../utils/testing/constants";
import { TestLogger, generateReceipt, generateSubmission } from "../../../utils/testing/helpers";
import { TransactionLifecycleManager } from "../TransactionLifecycleManager";

const CANCEL_TX_HASH = "0xcacecacecacecacecacecacecacecacecacecacecacecacecacecacecacecace" as const;
const BUMP_TX_HASH = "0xbumpbumpbumpbumpbumpbumpbumpbumpbumpbumpbumpbumpbumpbumpbumpbump" as const;

function makePendingMessage(overrides: Partial<MessageProps> = {}): Message {
  return testPendingMessage({
    updatedAt: undefined,
    claimNumberOfRetry: 2,
    claimCycleCount: 1,
    claimTxNonce: 42,
    claimTxMaxFeePerGas: 100_000_000_000n,
    claimTxMaxPriorityFeePerGas: 1_000_000_000n,
    ...overrides,
  });
}

function createManager() {
  const messageServiceContract = mock<IMessageStatusReader>();
  const provider = mock<ITransactionProvider & ITransactionCountProvider>();
  // Default: the stuck nonce (42) is still pending, so cancels are sent.
  provider.getTransactionCount.mockResolvedValue(42);
  const transactionRetrier = mock<ITransactionRetrier>();
  const receiptPoller = mock<IReceiptPoller>();
  const messageRepository = mock<IMessageRepository>();
  const logger = new TestLogger(TransactionLifecycleManager.name);

  const manager = new TransactionLifecycleManager(
    messageServiceContract,
    provider,
    transactionRetrier,
    receiptPoller,
    messageRepository,
    { signerAddress: TEST_ADDRESS_1, receiptPollingTimeout: 120_000, receiptPollingInterval: 0 },
    logger,
  );

  return { manager, messageServiceContract, provider, transactionRetrier, receiptPoller, messageRepository };
}

describe("TransactionLifecycleManager", () => {
  let manager: TransactionLifecycleManager;
  let messageServiceContract: ReturnType<typeof mock<IMessageStatusReader>>;
  let provider: ReturnType<typeof mock<ITransactionProvider & ITransactionCountProvider>>;
  let transactionRetrier: ReturnType<typeof mock<ITransactionRetrier>>;
  let receiptPoller: ReturnType<typeof mock<IReceiptPoller>>;
  let messageRepository: ReturnType<typeof mock<IMessageRepository>>;

  beforeEach(() => {
    jest.resetAllMocks();
    ({ manager, messageServiceContract, provider, transactionRetrier, receiptPoller, messageRepository } =
      createManager());
  });

  // ---------------------------------------------------------------------------
  // retryWithBump
  // ---------------------------------------------------------------------------
  describe("retryWithBump", () => {
    it("should return the receipt when the message is already claimed on-chain", async () => {
      const message = makePendingMessage();
      const receipt = generateReceipt();

      messageServiceContract.getMessageStatus.mockResolvedValue(OnChainMessageStatus.CLAIMED);
      provider.getTransactionReceipt.mockResolvedValue(receipt);

      const result = await manager.retryWithBump(message);

      expect(result).toEqual(receipt);
      expect(provider.getTransactionReceipt).toHaveBeenCalledWith(TEST_TRANSACTION_HASH);
    });

    it("should return null and log a warning when already claimed but receipt unavailable", async () => {
      const message = makePendingMessage();

      messageServiceContract.getMessageStatus.mockResolvedValue(OnChainMessageStatus.CLAIMED);
      provider.getTransactionReceipt.mockResolvedValue(null);

      const result = await manager.retryWithBump(message);

      expect(result).toBeNull();
    });

    it("should bump the fee, update the message, and poll for the receipt", async () => {
      const message = makePendingMessage();
      const submission = generateSubmission({ hash: BUMP_TX_HASH });
      const receipt = generateReceipt({ hash: BUMP_TX_HASH });

      messageServiceContract.getMessageStatus.mockResolvedValue(OnChainMessageStatus.UNKNOWN);
      transactionRetrier.retryWithHigherFee.mockResolvedValue(submission);
      receiptPoller.poll.mockResolvedValue(receipt);
      const loggerInfoSpy = jest.spyOn(TestLogger.prototype, "info") as jest.Mock;

      const result = await manager.retryWithBump(message);

      expect(loggerInfoSpy).toHaveBeenCalledWith("Bumping fee for claim transaction.", expect.anything());
      expect(transactionRetrier.retryWithHigherFee).toHaveBeenCalledWith(TEST_TRANSACTION_HASH, 3); // claimNumberOfRetry+1
      expect(messageRepository.updateMessage).toHaveBeenCalledTimes(1);
      expect(message.claimTxHash).toBe(BUMP_TX_HASH);
      expect(message.claimTxNonce).toBe(42);
      expect(message.claimNumberOfRetry).toBe(3);
      expect(receiptPoller.poll).toHaveBeenCalledWith(BUMP_TX_HASH, 120_000, 0);
      expect(result).toEqual(receipt);
    });

    it("should update message fields from the bumped transaction", async () => {
      const message = makePendingMessage({ claimNumberOfRetry: 0 });
      const submission = generateSubmission({
        hash: BUMP_TX_HASH,
        nonce: 99,
        gasLimit: 75_000n,
        maxFeePerGas: 300_000_000_000n,
        maxPriorityFeePerGas: 3_000_000_000n,
      });

      messageServiceContract.getMessageStatus.mockResolvedValue(OnChainMessageStatus.UNKNOWN);
      transactionRetrier.retryWithHigherFee.mockResolvedValue(submission);
      receiptPoller.poll.mockResolvedValue(generateReceipt({ hash: BUMP_TX_HASH }));

      await manager.retryWithBump(message);

      expect(messageRepository.updateMessage).toHaveBeenCalledWith(
        expect.objectContaining({
          claimTxHash: BUMP_TX_HASH,
          claimTxNonce: 99,
          claimTxGasLimit: 75_000,
          claimTxMaxFeePerGas: 300_000_000_000n,
          claimTxMaxPriorityFeePerGas: 3_000_000_000n,
          claimNumberOfRetry: 1,
        }),
      );
    });

    it("should return null and count the attempt when retryWithHigherFee rejects", async () => {
      const message = makePendingMessage();

      messageServiceContract.getMessageStatus.mockResolvedValue(OnChainMessageStatus.UNKNOWN);
      transactionRetrier.retryWithHigherFee.mockRejectedValue(new Error("replacement underpriced"));
      const retriesBefore = message.claimNumberOfRetry;

      const result = await manager.retryWithBump(message);

      expect(result).toBeNull();
      expect(messageRepository.updateMessage).toHaveBeenCalledTimes(1);
      expect(message.claimNumberOfRetry).toBe(retriesBefore + 1);
    });

    it("should return null and not throw when getMessageStatus rejects", async () => {
      const message = makePendingMessage();

      messageServiceContract.getMessageStatus.mockRejectedValue(new Error("rpc error"));

      const result = await manager.retryWithBump(message);

      expect(result).toBeNull();
    });

    it("should still poll the new tx and return the receipt when the DB update fails after fee bump", async () => {
      const message = makePendingMessage();
      const submission = generateSubmission({ hash: BUMP_TX_HASH });
      const receipt = generateReceipt({ hash: BUMP_TX_HASH });

      messageServiceContract.getMessageStatus.mockResolvedValue(OnChainMessageStatus.UNKNOWN);
      transactionRetrier.retryWithHigherFee.mockResolvedValue(submission);
      messageRepository.updateMessage.mockRejectedValue(new Error("DB connection lost"));
      receiptPoller.poll.mockResolvedValue(receipt);

      const result = await manager.retryWithBump(message);

      // Must poll the bumped tx hash — not return null — so the persister can recover state
      expect(receiptPoller.poll).toHaveBeenCalledWith(BUMP_TX_HASH, 120_000, 0);
      expect(result).toEqual(receipt);
    });
  });

  // ---------------------------------------------------------------------------
  // cancelAndResetMessage
  // ---------------------------------------------------------------------------
  describe("cancelAndResetMessage", () => {
    it("should return the receipt when the message is already claimed on-chain", async () => {
      const message = makePendingMessage();
      const receipt = generateReceipt();

      messageServiceContract.getMessageStatus.mockResolvedValue(OnChainMessageStatus.CLAIMED);
      provider.getTransactionReceipt.mockResolvedValue(receipt);

      const result = await manager.cancelAndResetMessage(message);

      expect(result).toEqual(receipt);
    });

    it("should return null when already claimed but receipt unavailable", async () => {
      const message = makePendingMessage();

      messageServiceContract.getMessageStatus.mockResolvedValue(OnChainMessageStatus.CLAIMED);
      provider.getTransactionReceipt.mockResolvedValue(null);

      const result = await manager.cancelAndResetMessage(message);

      expect(result).toBeNull();
    });

    it("should cancel the stuck tx, poll for the cancel receipt, reset the message, and update the DB", async () => {
      const message = makePendingMessage();

      messageServiceContract.getMessageStatus.mockResolvedValue(OnChainMessageStatus.UNKNOWN);
      transactionRetrier.cancelTransaction.mockResolvedValue(CANCEL_TX_HASH);
      receiptPoller.poll.mockResolvedValue(generateReceipt({ hash: CANCEL_TX_HASH }));
      const loggerInfoSpy = jest.spyOn(TestLogger.prototype, "info") as jest.Mock;
      const stuckClaimTxHash = message.claimTxHash;

      const result = await manager.cancelAndResetMessage(message);

      expect(loggerInfoSpy).toHaveBeenCalledWith("Cancel transaction submitted.", {
        messageHash: message.messageHash,
        claimTxHash: stuckClaimTxHash,
        claimTxNonce: 42,
        cancelTxHash: CANCEL_TX_HASH,
      });
      expect(transactionRetrier.cancelTransaction).toHaveBeenCalledWith(42, {
        maxFeePerGas: 100_000_000_000n,
        maxPriorityFeePerGas: 1_000_000_000n,
      });
      expect(receiptPoller.poll).toHaveBeenCalledWith(CANCEL_TX_HASH, 120_000, 0);
      expect(message.claimTxHash).toBeUndefined();
      expect(message.claimTxNonce).toBeUndefined();
      expect(message.status).toBe(MessageStatus.SENT);
      expect(message.claimNumberOfRetry).toBe(0);
      expect(message.claimCycleCount).toBe(2); // incremented
      expect(messageRepository.updateMessage).toHaveBeenCalledWith(
        expect.objectContaining({ status: MessageStatus.SENT }),
      );
      expect(result).toBeNull();
    });

    it("should pass undefined stuckFees when message has no gas price recorded", async () => {
      const message = makePendingMessage({
        claimTxMaxFeePerGas: undefined,
        claimTxMaxPriorityFeePerGas: undefined,
      });

      messageServiceContract.getMessageStatus.mockResolvedValue(OnChainMessageStatus.UNKNOWN);
      transactionRetrier.cancelTransaction.mockResolvedValue(CANCEL_TX_HASH);
      receiptPoller.poll.mockResolvedValue(generateReceipt({ hash: CANCEL_TX_HASH }));

      await manager.cancelAndResetMessage(message);

      expect(transactionRetrier.cancelTransaction).toHaveBeenCalledWith(42, undefined);
    });

    it("should skip cancelTransaction when claimTxNonce is undefined", async () => {
      const message = makePendingMessage({ claimTxNonce: undefined });

      messageServiceContract.getMessageStatus.mockResolvedValue(OnChainMessageStatus.UNKNOWN);

      const result = await manager.cancelAndResetMessage(message);

      expect(transactionRetrier.cancelTransaction).not.toHaveBeenCalled();
      expect(receiptPoller.poll).not.toHaveBeenCalled();
      expect(message.status).toBe(MessageStatus.SENT);
      expect(messageRepository.updateMessage).toHaveBeenCalledTimes(1);
      expect(result).toBeNull();
    });

    it("should reset without cancelling when the stuck nonce was already consumed", async () => {
      const message = makePendingMessage();

      messageServiceContract.getMessageStatus.mockResolvedValue(OnChainMessageStatus.UNKNOWN);
      provider.getTransactionCount.mockResolvedValue(43);

      const result = await manager.cancelAndResetMessage(message);

      expect(provider.getTransactionCount).toHaveBeenCalledWith(TEST_ADDRESS_1, "latest");
      expect(transactionRetrier.cancelTransaction).not.toHaveBeenCalled();
      expect(receiptPoller.poll).not.toHaveBeenCalled();
      expect(message.status).toBe(MessageStatus.SENT);
      expect(message.claimTxNonce).toBeUndefined();
      expect(message.claimCycleCount).toBe(2);
      expect(result).toBeNull();
    });

    it("should return null and count the cycle when cancelTransaction rejects", async () => {
      const message = makePendingMessage();

      messageServiceContract.getMessageStatus.mockResolvedValue(OnChainMessageStatus.UNKNOWN);
      transactionRetrier.cancelTransaction.mockRejectedValue(new Error("nonce too low"));
      const cyclesBefore = message.claimCycleCount;

      const result = await manager.cancelAndResetMessage(message);

      expect(result).toBeNull();
      expect(messageRepository.updateMessage).toHaveBeenCalledTimes(1);
      expect(message.claimCycleCount).toBe(cyclesBefore + 1);
      expect(message.status).toBe(MessageStatus.PENDING);
    });

    it("should count the cycle and refresh updatedAt when the cancel receipt poll times out", async () => {
      const message = makePendingMessage();
      const staleUpdatedAt = new Date(0);
      message.updatedAt = staleUpdatedAt;

      messageServiceContract.getMessageStatus.mockResolvedValue(OnChainMessageStatus.UNKNOWN);
      transactionRetrier.cancelTransaction.mockResolvedValue(CANCEL_TX_HASH);
      receiptPoller.poll.mockRejectedValue(new Error("Transaction receipt not found after polling."));
      const cyclesBefore = message.claimCycleCount;

      const result = await manager.cancelAndResetMessage(message);

      expect(result).toBeNull();
      expect(messageRepository.updateMessage).toHaveBeenCalledTimes(1);
      expect(message.claimCycleCount).toBe(cyclesBefore + 1);
      expect(message.status).toBe(MessageStatus.PENDING);
      expect(message.updatedAt!.getTime()).toBeGreaterThan(staleUpdatedAt.getTime());
    });

    it("should return null and not throw when getMessageStatus rejects", async () => {
      const message = makePendingMessage();

      messageServiceContract.getMessageStatus.mockRejectedValue(new Error("network error"));

      const result = await manager.cancelAndResetMessage(message);

      expect(result).toBeNull();
    });
  });
});
