import { describe, it, beforeEach } from "@jest/globals";
import { mock } from "jest-mock-extended";

import { IL2MessageServiceClient } from "../../../core/clients/blockchain/linea/IL2MessageServiceClient";
import { Direction, MessageStatus } from "../../../core/enums";
import { IMessageRepository } from "../../../core/persistence/IMessageRepository";
import { ITransactionSigner } from "../../../core/services/ITransactionSigner";
import { L2ClaimTransactionSizeCalculator } from "../../../infrastructure/blockchain/L2ClaimTransactionSizeCalculator";
import { testL1NetworkConfig, testMessage, DEFAULT_MAX_FEE_PER_GAS } from "../../../utils/testing/constants";
import { generateMessage, TestLogger } from "../../../utils/testing/helpers";
import { L2ClaimMessageTransactionSizeProcessor } from "../L2ClaimMessageTransactionSizeProcessor";

describe("L2ClaimMessageTransactionSizeProcessor", () => {
  let transactionSizeProcessor: L2ClaimMessageTransactionSizeProcessor;
  let transactionSizeCalculator: L2ClaimTransactionSizeCalculator;

  const databaseService = mock<IMessageRepository>();
  const l2ContractClientMock = mock<IL2MessageServiceClient>();
  const transactionSignerMock = mock<ITransactionSigner>();
  const logger = new TestLogger(L2ClaimMessageTransactionSizeProcessor.name);
  const errorParser = { parse: jest.fn() };

  beforeEach(() => {
    errorParser.parse.mockReturnValue({ retryable: false, message: "" });
    transactionSizeCalculator = new L2ClaimTransactionSizeCalculator(l2ContractClientMock, transactionSignerMock);

    transactionSizeProcessor = new L2ClaimMessageTransactionSizeProcessor(
      databaseService,
      l2ContractClientMock,
      transactionSizeCalculator,
      {
        direction: Direction.L1_TO_L2,
        originContractAddress: testL1NetworkConfig.messageServiceContractAddress,
        maxFetchMessagesFromDb: 10,
      },
      logger,
      errorParser,
    );
  });

  afterEach(() => {
    jest.resetAllMocks();
  });

  describe("process", () => {
    it("Should return if getNFirstMessagesByStatus returns empty list", async () => {
      const transactionSizeCalculatorSpy = jest.spyOn(transactionSizeCalculator, "calculateTransactionSize");
      jest.spyOn(databaseService, "getNFirstMessagesByStatus").mockResolvedValue([]);

      await transactionSizeProcessor.process();

      expect(transactionSizeCalculatorSpy).toHaveBeenCalledTimes(0);
    });

    it("Should log a NON_EXECUTABLE status change when calculateTransactionSize failed", async () => {
      const testGasLimit = 50_000n;

      const loggerWarnSpy = jest.spyOn(logger, "warn");
      jest
        .spyOn(databaseService, "getNFirstMessagesByStatus")
        .mockResolvedValue([testMessage({ status: MessageStatus.ANCHORED })]);
      jest.spyOn(l2ContractClientMock, "estimateClaimGasFees").mockResolvedValue({
        gasLimit: testGasLimit,
        maxPriorityFeePerGas: DEFAULT_MAX_FEE_PER_GAS,
        maxFeePerGas: DEFAULT_MAX_FEE_PER_GAS,
      });
      jest
        .spyOn(transactionSizeCalculator, "calculateTransactionSize")
        .mockRejectedValueOnce(new Error("calculation failed."));

      await transactionSizeProcessor.process();

      expect(loggerWarnSpy).toHaveBeenCalledTimes(1);
      expect(loggerWarnSpy).toHaveBeenCalledWith(
        "Non-retryable error computing transaction size. Message marked as non-executable.",
        {
          messageHash: testMessage().messageHash,
          fromStatus: MessageStatus.ANCHORED,
          toStatus: MessageStatus.NON_EXECUTABLE,
          error: new Error("calculation failed."),
        },
      );
    });

    it("Should log a NON_EXECUTABLE status change when estimateClaimGasFees failed", async () => {
      const loggerWarnSpy = jest.spyOn(logger, "warn");
      jest
        .spyOn(databaseService, "getNFirstMessagesByStatus")
        .mockResolvedValue([testMessage({ status: MessageStatus.ANCHORED })]);
      const error = new Error("could not coalesce error");
      jest.spyOn(l2ContractClientMock, "estimateClaimGasFees").mockRejectedValue(error);

      await transactionSizeProcessor.process();

      expect(loggerWarnSpy).toHaveBeenCalledTimes(1);
      expect(loggerWarnSpy).toHaveBeenCalledWith(
        "Non-retryable error computing transaction size. Message marked as non-executable.",
        {
          messageHash: testMessage().messageHash,
          fromStatus: MessageStatus.ANCHORED,
          toStatus: MessageStatus.NON_EXECUTABLE,
          error,
        },
      );
    });

    it("Should log an error when the error is retryable", async () => {
      errorParser.parse.mockReturnValue({ retryable: true, message: "rate limited" });
      const loggerErrorSpy = jest.spyOn(logger, "error");
      const error = new Error("rate limit hit");
      jest
        .spyOn(databaseService, "getNFirstMessagesByStatus")
        .mockResolvedValue([testMessage({ status: MessageStatus.ANCHORED })]);
      jest.spyOn(l2ContractClientMock, "estimateClaimGasFees").mockRejectedValue(error);

      await transactionSizeProcessor.process();

      expect(loggerErrorSpy).toHaveBeenCalledTimes(1);
      expect(loggerErrorSpy).toHaveBeenCalledWith("Error computing transaction size.", {
        messageHash: testMessage().messageHash,
        error,
        retryable: true,
      });
    });

    it("Should compute the rest of the batch when one message fails", async () => {
      errorParser.parse.mockReturnValue({ retryable: true, message: "rpc down" });
      const messages = [1, 2, 3].map((id) => generateMessage({ id, status: MessageStatus.ANCHORED }));
      jest.spyOn(databaseService, "getNFirstMessagesByStatus").mockResolvedValue(messages);
      const fees = {
        gasLimit: 50_000n,
        maxPriorityFeePerGas: DEFAULT_MAX_FEE_PER_GAS,
        maxFeePerGas: DEFAULT_MAX_FEE_PER_GAS,
      };
      jest
        .spyOn(l2ContractClientMock, "estimateClaimGasFees")
        .mockResolvedValueOnce(fees)
        .mockRejectedValueOnce(new Error("rpc down"))
        .mockResolvedValueOnce(fees);
      jest.spyOn(transactionSizeCalculator, "calculateTransactionSize").mockResolvedValue(100);

      await transactionSizeProcessor.process();

      expect(databaseService.updateMessage).toHaveBeenCalledTimes(2);
      expect(messages.map((m) => m.status)).toEqual([
        MessageStatus.TRANSACTION_SIZE_COMPUTED,
        MessageStatus.ANCHORED,
        MessageStatus.TRANSACTION_SIZE_COMPUTED,
      ]);
    });

    it("Should compute the rest of the batch when marking a message non-executable fails", async () => {
      errorParser.parse.mockReturnValue({ retryable: false, message: "" });
      const loggerErrorSpy = jest.spyOn(logger, "error");
      const loggerWarnSpy = jest.spyOn(logger, "warn");
      const messages = [1, 2].map((id) => generateMessage({ id, status: MessageStatus.ANCHORED }));
      jest.spyOn(databaseService, "getNFirstMessagesByStatus").mockResolvedValue(messages);
      jest
        .spyOn(l2ContractClientMock, "estimateClaimGasFees")
        .mockRejectedValueOnce(new Error("revert"))
        .mockResolvedValueOnce({
          gasLimit: 50_000n,
          maxPriorityFeePerGas: DEFAULT_MAX_FEE_PER_GAS,
          maxFeePerGas: DEFAULT_MAX_FEE_PER_GAS,
        });
      jest.spyOn(transactionSizeCalculator, "calculateTransactionSize").mockResolvedValue(100);
      const updateError = new Error("db down");
      jest.spyOn(databaseService, "updateMessage").mockRejectedValueOnce(updateError).mockResolvedValueOnce(undefined);

      await transactionSizeProcessor.process();

      expect(loggerErrorSpy).toHaveBeenCalledWith("Failed to mark message as non-executable.", {
        messageHash: messages[0].messageHash,
        error: updateError,
      });
      expect(loggerWarnSpy).not.toHaveBeenCalledWith(
        "Non-retryable error computing transaction size. Message marked as non-executable.",
        expect.objectContaining({ messageHash: messages[0].messageHash }),
      );
      expect(databaseService.updateMessage).toHaveBeenCalledTimes(2);
      expect(messages.map((m) => m.status)).toEqual([
        MessageStatus.NON_EXECUTABLE,
        MessageStatus.TRANSACTION_SIZE_COMPUTED,
      ]);
    });

    it("Should log generic error when message is null (error before message assignment)", async () => {
      errorParser.parse.mockReturnValue({ retryable: false, message: "" });
      const loggerErrorSpy = jest.spyOn(logger, "error");
      const error = new Error("db failure");
      jest.spyOn(databaseService, "getNFirstMessagesByStatus").mockRejectedValue(error);

      await transactionSizeProcessor.process();

      expect(loggerErrorSpy).toHaveBeenCalledTimes(1);
      expect(loggerErrorSpy).toHaveBeenCalledWith("Error computing transaction size.", {
        error,
        retryable: false,
      });
    });

    it("Should log as info and call updateMessage if the transaction size calculation succeed", async () => {
      const testGasLimit = 50_000n;
      const testTransactionSize = 100;

      const loggerInfoSpy = jest.spyOn(logger, "info");
      const anchoredMessage = testMessage({ status: MessageStatus.ANCHORED });
      jest.spyOn(databaseService, "getNFirstMessagesByStatus").mockResolvedValue([anchoredMessage]);
      jest.spyOn(databaseService, "updateMessage").mockImplementationOnce(jest.fn());
      jest.spyOn(l2ContractClientMock, "estimateClaimGasFees").mockResolvedValue({
        gasLimit: testGasLimit,
        maxPriorityFeePerGas: DEFAULT_MAX_FEE_PER_GAS,
        maxFeePerGas: DEFAULT_MAX_FEE_PER_GAS,
      });
      jest.spyOn(transactionSizeCalculator, "calculateTransactionSize").mockResolvedValue(testTransactionSize);

      const testMessageEditSpy = jest.spyOn(anchoredMessage, "edit");
      const databaseServiceMockUpdateSpy = jest.spyOn(databaseService, "updateMessage");

      await transactionSizeProcessor.process();

      expect(loggerInfoSpy).toHaveBeenCalledTimes(1);
      expect(loggerInfoSpy).toHaveBeenCalledWith("Message transaction size and gas limit have been computed.", {
        messageHash: testMessage().messageHash,
        fromStatus: MessageStatus.ANCHORED,
        toStatus: MessageStatus.TRANSACTION_SIZE_COMPUTED,
        transactionSize: testTransactionSize,
        gasLimit: testGasLimit,
      });
      expect(testMessageEditSpy).toHaveBeenCalledTimes(1);
      expect(testMessageEditSpy).toHaveBeenCalledWith({
        claimTxGasLimit: Number(testGasLimit),
        compressedTransactionSize: testTransactionSize,
        status: MessageStatus.TRANSACTION_SIZE_COMPUTED,
      });
      expect(databaseServiceMockUpdateSpy).toHaveBeenCalledTimes(1);
      expect(databaseServiceMockUpdateSpy).toHaveBeenCalledWith(anchoredMessage);
    });
  });
});
