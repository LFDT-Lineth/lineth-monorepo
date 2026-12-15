import { describe, it, beforeEach } from "@jest/globals";
import { ILogger } from "@lfdt-lineth/shared-utils";
import * as filtrex from "filtrex";
import { mock } from "jest-mock-extended";

import { IMessageSentEventLogClient } from "../../../core/clients/blockchain/ILogClient";
import { IBlockProvider } from "../../../core/clients/blockchain/IProvider";
import { DEFAULT_INITIAL_FROM_BLOCK } from "../../../core/constants";
import { Message } from "../../../core/entities/Message";
import { DatabaseErrorType, DatabaseRepoName, Direction, MessageStatus } from "../../../core/enums";
import { DatabaseAccessError } from "../../../core/errors/DatabaseErrors";
import { IMessageRepository } from "../../../core/persistence/IMessageRepository";
import { ICalldataDecoder } from "../../../core/services/ICalldataDecoder";
import { MessageSentEventProcessorConfig } from "../../../core/services/processors/IMessageSentEventProcessor";
import { MessageSent } from "../../../core/types";
import {
  TEST_ADDRESS_1,
  TEST_ADDRESS_2,
  testL1NetworkConfig,
  testMessage,
  testMessageSentEvent,
  testMessageSentEventWithCallData,
} from "../../../utils/testing/constants";
import { TestLogger } from "../../../utils/testing/helpers";
import { MessageSentEventProcessor } from "../MessageSentEventProcessor";

class TestMessageSentEventProcessor extends MessageSentEventProcessor {
  constructor(
    databaseService: IMessageRepository,
    logClient: IMessageSentEventLogClient,
    provider: IBlockProvider,
    calldataDecoder: ICalldataDecoder,
    public readonly config: MessageSentEventProcessorConfig,
    logger: ILogger,
  ) {
    super(databaseService, logClient, provider, calldataDecoder, config, logger);
  }

  public shouldProcessMessage(message: MessageSent, messageHash: string): boolean {
    return super.shouldProcessMessage(message, messageHash);
  }
}

describe("TestMessageSentEventProcessor", () => {
  let messageSentEventProcessor: TestMessageSentEventProcessor;
  const databaseService = mock<IMessageRepository>();
  const l1LogClientMock = mock<IMessageSentEventLogClient>();
  const provider = mock<IBlockProvider>();
  const calldataDecoder = mock<ICalldataDecoder>();
  const logger = new TestLogger(MessageSentEventProcessor.name);

  // Encoded calldata for: receiveFromOtherLayer(address, uint256)
  // selector: 0x26dfbc20, recipient: 0x5eeea0e70ffe4f5419477056023c4b0aca016562, amount: 100000
  const funcFragment = "function receiveFromOtherLayer(address recipient, uint256 amount)";
  const encodedCalldata =
    "0x26dfbc200000000000000000000000005eeea0e70ffe4f5419477056023c4b0aca01656200000000000000000000000000000000000000000000000000000000000186a0" as const;

  beforeEach(() => {
    messageSentEventProcessor = new TestMessageSentEventProcessor(
      databaseService,
      l1LogClientMock,
      provider,
      calldataDecoder,
      {
        direction: Direction.L1_TO_L2,
        initialFromBlock: 50,
        originContractAddress: testL1NetworkConfig.messageServiceContractAddress,
        maxBlocksToFetchLogs: testL1NetworkConfig.listener.maxBlocksToFetchLogs,
        blockConfirmation: testL1NetworkConfig.listener.blockConfirmation,
        isEOAEnabled: testL1NetworkConfig.isEOAEnabled,
        isCalldataEnabled: testL1NetworkConfig.isCalldataEnabled,
      },
      logger,
    );
  });

  afterEach(() => {
    jest.resetAllMocks();
  });

  describe("process", () => {
    it("Should insert message with status as sent into repository if the message is not excluded", async () => {
      const loggerInfoSpy = jest.spyOn(logger, "info");
      const messageRepositoryInsertSpy = jest.spyOn(databaseService, "insertMessage");
      jest.spyOn(provider, "getBlockNumber").mockResolvedValue(100);
      jest.spyOn(l1LogClientMock, "getMessageSentEvents").mockResolvedValue([testMessageSentEvent]);
      const expectedMessageToInsert = new Message({
        ...testMessageSentEvent,
        sentBlockNumber: testMessageSentEvent.blockNumber,
        direction: Direction.L1_TO_L2,
        status: MessageStatus.SENT,
        claimNumberOfRetry: 0,
        claimCycleCount: 0,
      });

      await messageSentEventProcessor.process();

      expect(loggerInfoSpy).toHaveBeenCalledTimes(2);
      expect(loggerInfoSpy).toHaveBeenCalledWith("MessageSent event stored.", {
        messageHash: testMessageSentEvent.messageHash,
        toStatus: MessageStatus.SENT,
        blockNumber: testMessageSentEvent.blockNumber,
        sentTxHash: testMessageSentEvent.transactionHash,
      });
      expect(loggerInfoSpy).toHaveBeenCalledWith("Fetched and stored MessageSent events.", {
        total: 1,
        sentCount: 1,
        excludedCount: 0,
      });
      expect(messageRepositoryInsertSpy).toHaveBeenCalledTimes(1);
      expect(messageRepositoryInsertSpy).toHaveBeenCalledWith(expectedMessageToInsert);
    });

    it("Should insert message with status as excluded into repository if the message is excluded", async () => {
      messageSentEventProcessor = new TestMessageSentEventProcessor(
        databaseService,
        l1LogClientMock,
        provider,
        calldataDecoder,
        {
          direction: Direction.L1_TO_L2,
          initialFromBlock: 0,
          originContractAddress: testL1NetworkConfig.messageServiceContractAddress,
          maxBlocksToFetchLogs: testL1NetworkConfig.listener.maxBlocksToFetchLogs,
          blockConfirmation: testL1NetworkConfig.listener.blockConfirmation,
          isEOAEnabled: !testL1NetworkConfig.isEOAEnabled,
          isCalldataEnabled: testL1NetworkConfig.isCalldataEnabled,
        },
        logger,
      );
      const loggerInfoSpy = jest.spyOn(logger, "info");
      const messageRepositoryInsertSpy = jest.spyOn(databaseService, "insertMessage");
      jest.spyOn(provider, "getBlockNumber").mockResolvedValue(100);
      jest.spyOn(l1LogClientMock, "getMessageSentEvents").mockResolvedValue([testMessageSentEvent]);
      const expectedMessageToInsert = new Message({
        ...testMessageSentEvent,
        sentBlockNumber: testMessageSentEvent.blockNumber,
        direction: Direction.L1_TO_L2,
        status: MessageStatus.EXCLUDED,
        claimNumberOfRetry: 0,
        claimCycleCount: 0,
      });

      await messageSentEventProcessor.process();

      expect(loggerInfoSpy).toHaveBeenCalledTimes(1);
      expect(loggerInfoSpy).not.toHaveBeenCalledWith("MessageSent event stored.", expect.anything());
      expect(loggerInfoSpy).toHaveBeenCalledWith("Fetched and stored MessageSent events.", {
        total: 1,
        sentCount: 0,
        excludedCount: 1,
      });
      expect(messageRepositoryInsertSpy).toHaveBeenCalledTimes(1);
      expect(messageRepositoryInsertSpy).toHaveBeenCalledWith(expectedMessageToInsert);
    });

    it("Should insert message with status as excluded into repository if the message is excluded becuase of events filters", async () => {
      messageSentEventProcessor = new TestMessageSentEventProcessor(
        databaseService,
        l1LogClientMock,
        provider,
        calldataDecoder,
        {
          direction: Direction.L1_TO_L2,
          initialFromBlock: 0,
          originContractAddress: testL1NetworkConfig.messageServiceContractAddress,
          maxBlocksToFetchLogs: testL1NetworkConfig.listener.maxBlocksToFetchLogs,
          blockConfirmation: testL1NetworkConfig.listener.blockConfirmation,
          isEOAEnabled: testL1NetworkConfig.isEOAEnabled,
          isCalldataEnabled: true,
          eventFilters: {
            fromAddressFilter: TEST_ADDRESS_1,
            toAddressFilter: TEST_ADDRESS_2,
            calldataFilter: {
              criteriaExpression: `calldata.funcSignature == "0x26dfbc20" and calldata.amount == 0`,
              calldataFunctionInterface: "function receiveFromOtherLayer(address recipient, uint256 amount)",
            },
          },
        },
        logger,
      );
      // decoder returns amount=100000 which does NOT satisfy `amount == 0`
      calldataDecoder.decode.mockReturnValue({
        recipient: "0x5eeea0e70ffe4f5419477056023c4b0aca016562",
        amount: 100000n,
      });

      const loggerInfoSpy = jest.spyOn(logger, "info");
      const messageRepositoryInsertSpy = jest.spyOn(databaseService, "insertMessage");
      jest.spyOn(provider, "getBlockNumber").mockResolvedValue(100);
      jest.spyOn(l1LogClientMock, "getMessageSentEvents").mockResolvedValue([
        testMessageSentEvent,
        {
          ...testMessageSentEvent,
          calldata: encodedCalldata,
        },
      ]);
      const expectedMessage1ToInsert = new Message({
        ...testMessageSentEvent,
        sentBlockNumber: testMessageSentEvent.blockNumber,
        direction: Direction.L1_TO_L2,
        status: MessageStatus.SENT,
        claimNumberOfRetry: 0,
        claimCycleCount: 0,
      });

      const expectedMessage2ToInsert = new Message({
        ...{
          ...testMessageSentEvent,
          calldata: encodedCalldata,
        },
        sentBlockNumber: testMessageSentEvent.blockNumber,
        direction: Direction.L1_TO_L2,
        status: MessageStatus.EXCLUDED,
        claimNumberOfRetry: 0,
        claimCycleCount: 0,
      });

      await messageSentEventProcessor.process();

      // 1 per-event log (only the sent one) + 1 summary; "Fetching events." is debug
      expect(loggerInfoSpy).toHaveBeenCalledTimes(2);
      expect(loggerInfoSpy).toHaveBeenCalledWith("MessageSent event stored.", {
        messageHash: testMessageSentEvent.messageHash,
        toStatus: MessageStatus.SENT,
        blockNumber: testMessageSentEvent.blockNumber,
        sentTxHash: testMessageSentEvent.transactionHash,
      });
      expect(loggerInfoSpy).toHaveBeenCalledWith("Fetched and stored MessageSent events.", {
        total: 2,
        sentCount: 1,
        excludedCount: 1,
      });
      expect(messageRepositoryInsertSpy).toHaveBeenCalledTimes(2);
      expect(messageRepositoryInsertSpy).toHaveBeenNthCalledWith(1, expectedMessage1ToInsert);
      expect(messageRepositoryInsertSpy).toHaveBeenNthCalledWith(2, expectedMessage2ToInsert);
    });

    it("Should insert message with calldata with status as sent into repository if calldata is enabled", async () => {
      messageSentEventProcessor = new TestMessageSentEventProcessor(
        databaseService,
        l1LogClientMock,
        provider,
        calldataDecoder,
        {
          direction: Direction.L1_TO_L2,
          initialFromBlock: 0,
          originContractAddress: testL1NetworkConfig.messageServiceContractAddress,
          maxBlocksToFetchLogs: testL1NetworkConfig.listener.maxBlocksToFetchLogs,
          blockConfirmation: testL1NetworkConfig.listener.blockConfirmation,
          isEOAEnabled: testL1NetworkConfig.isEOAEnabled,
          isCalldataEnabled: !testL1NetworkConfig.isCalldataEnabled,
        },
        logger,
      );
      const loggerInfoSpy = jest.spyOn(logger, "info");
      const messageRepositoryInsertSpy = jest.spyOn(databaseService, "insertMessage");
      jest.spyOn(provider, "getBlockNumber").mockResolvedValue(100);
      jest.spyOn(l1LogClientMock, "getMessageSentEvents").mockResolvedValue([testMessageSentEventWithCallData]);
      const expectedMessageToInsert = new Message({
        ...testMessageSentEventWithCallData,
        sentBlockNumber: testMessageSentEventWithCallData.blockNumber,
        direction: Direction.L1_TO_L2,
        status: MessageStatus.SENT,
        claimNumberOfRetry: 0,
        claimCycleCount: 0,
      });

      await messageSentEventProcessor.process();

      expect(loggerInfoSpy).toHaveBeenCalledTimes(2);
      expect(loggerInfoSpy).toHaveBeenCalledWith("MessageSent event stored.", {
        messageHash: testMessageSentEventWithCallData.messageHash,
        toStatus: MessageStatus.SENT,
        blockNumber: testMessageSentEventWithCallData.blockNumber,
        sentTxHash: testMessageSentEventWithCallData.transactionHash,
      });
      expect(messageRepositoryInsertSpy).toHaveBeenCalledTimes(1);
      expect(messageRepositoryInsertSpy).toHaveBeenCalledWith(expectedMessageToInsert);
    });
  });

  describe("cursor", () => {
    const fromBlockOf = (call: number) => Number(l1LogClientMock.getMessageSentEvents.mock.calls[call][0].fromBlock);

    const newProcessor = (initialFromBlock: number) =>
      new TestMessageSentEventProcessor(
        databaseService,
        l1LogClientMock,
        provider,
        calldataDecoder,
        {
          direction: Direction.L1_TO_L2,
          initialFromBlock,
          originContractAddress: testL1NetworkConfig.messageServiceContractAddress,
          maxBlocksToFetchLogs: 10,
          blockConfirmation: 0,
          isEOAEnabled: true,
          isCalldataEnabled: false,
        },
        logger,
      );

    it("Should start from the latest stored message, then continue after the last fetched block", async () => {
      const processor = newProcessor(DEFAULT_INITIAL_FROM_BLOCK);
      databaseService.getLatestMessageSent.mockResolvedValue(testMessage({ sentBlockNumber: 50 }));
      provider.getBlockNumber.mockResolvedValue(1000);
      l1LogClientMock.getMessageSentEvents.mockResolvedValue([]);
      const loggerInfoSpy = jest.spyOn(logger, "info");
      const loggerDebugSpy = jest.spyOn(logger, "debug");

      await processor.process();
      await processor.process();

      expect(loggerInfoSpy).not.toHaveBeenCalledWith("Fetched and stored MessageSent events.", expect.anything());
      expect(loggerDebugSpy).toHaveBeenCalledWith("Fetched and stored MessageSent events.", {
        total: 0,
        sentCount: 0,
        excludedCount: 0,
      });
      expect(fromBlockOf(0)).toBe(50);
      expect(fromBlockOf(1)).toBe(61); // 50 + maxBlocksToFetchLogs + 1
    });

    it("Should start from the current block when no message is stored", async () => {
      const processor = newProcessor(DEFAULT_INITIAL_FROM_BLOCK);
      databaseService.getLatestMessageSent.mockResolvedValue(null);
      provider.getBlockNumber.mockResolvedValue(1000);
      l1LogClientMock.getMessageSentEvents.mockResolvedValue([]);

      await processor.process();

      expect(fromBlockOf(0)).toBe(1000);
    });

    it("Should restart from the rejected message block after a database error", async () => {
      const processor = newProcessor(100);
      provider.getBlockNumber.mockResolvedValue(1000);
      l1LogClientMock.getMessageSentEvents.mockResolvedValue([testMessageSentEvent]);
      const rejected = testMessage({ sentBlockNumber: 105 });
      databaseService.insertMessage.mockRejectedValueOnce(
        new DatabaseAccessError(
          DatabaseRepoName.MessageRepository,
          DatabaseErrorType.Insert,
          new Error("db"),
          rejected,
        ),
      );

      await processor.process();
      await processor.process();

      expect(fromBlockOf(0)).toBe(100);
      expect(fromBlockOf(1)).toBe(105);
    });

    it("Should log and retry the same range when fetching events fails", async () => {
      const processor = newProcessor(100);
      const loggerErrorSpy = jest.spyOn(logger, "error");
      const rpcError = new Error("rpc down");
      provider.getBlockNumber.mockResolvedValue(1000);
      l1LogClientMock.getMessageSentEvents.mockRejectedValueOnce(rpcError).mockResolvedValue([]);

      await processor.process();
      await processor.process();

      expect(loggerErrorSpy).toHaveBeenCalledWith("Unexpected error processing events.", { error: rpcError });
      expect(fromBlockOf(0)).toBe(100);
      expect(fromBlockOf(1)).toBe(100);
    });

    it("Should not fetch and keep the cursor when no new block is confirmed", async () => {
      const processor = newProcessor(100);
      l1LogClientMock.getMessageSentEvents.mockResolvedValue([testMessageSentEvent]);
      provider.getBlockNumber.mockResolvedValueOnce(1000).mockResolvedValueOnce(104).mockResolvedValueOnce(1000);
      const rejected = Object.assign(testMessage({ sentBlockNumber: 105 }), { logIndex: 7 });
      databaseService.insertMessage.mockRejectedValueOnce(
        new DatabaseAccessError(
          DatabaseRepoName.MessageRepository,
          DatabaseErrorType.Insert,
          new Error("db"),
          rejected,
        ),
      );

      await processor.process(); // insert fails, cursor -> block 105, log index 7
      await processor.process(); // head 104 < 105: no fetch
      await processor.process();

      expect(l1LogClientMock.getMessageSentEvents).toHaveBeenCalledTimes(2);
      expect(fromBlockOf(1)).toBe(105);
      expect(l1LogClientMock.getMessageSentEvents.mock.calls[1][0].fromBlockLogIndex).toBe(7);
    });

    it("Should retry the initial block lookup on the next call when it fails", async () => {
      const processor = newProcessor(DEFAULT_INITIAL_FROM_BLOCK);
      const loggerErrorSpy = jest.spyOn(logger, "error");
      databaseService.getLatestMessageSent.mockRejectedValueOnce(new Error("db down")).mockResolvedValue(null);
      provider.getBlockNumber.mockResolvedValue(1000);
      l1LogClientMock.getMessageSentEvents.mockResolvedValue([]);

      await processor.process();
      await processor.process();

      expect(loggerErrorSpy).toHaveBeenCalledWith("Failed to get initial block number.", expect.anything());
      expect(l1LogClientMock.getMessageSentEvents).toHaveBeenCalledTimes(1);
      expect(fromBlockOf(0)).toBe(1000);
    });
  });

  describe("shouldProcessMessage", () => {
    const withCalldataFilter = (criteriaExpression: string) =>
      new TestMessageSentEventProcessor(
        databaseService,
        l1LogClientMock,
        provider,
        calldataDecoder,
        {
          ...messageSentEventProcessor.config,
          isCalldataEnabled: true,
          eventFilters: { calldataFilter: { criteriaExpression, calldataFunctionInterface: funcFragment } },
        },
        logger,
      );

    it("Should return true if calldata is empty and EOA is enabled", () => {
      const result = messageSentEventProcessor.shouldProcessMessage(
        testMessageSentEvent,
        testMessageSentEvent.messageHash,
      );
      expect(result).toBeTruthy();
    });

    it("Should return false if calldata is empty and EOA is disabled", () => {
      messageSentEventProcessor.config.isEOAEnabled = false;
      const result = messageSentEventProcessor.shouldProcessMessage(
        testMessageSentEvent,
        testMessageSentEvent.messageHash,
      );
      expect(result).toBeFalsy();
    });

    it("Should return true if calldata is not empty and calldata option is enabled", () => {
      messageSentEventProcessor.config.isCalldataEnabled = true;
      const result = messageSentEventProcessor.shouldProcessMessage(
        { ...testMessageSentEvent, calldata: "0x1111111111" },
        testMessageSentEvent.messageHash,
      );
      expect(result).toBeTruthy();
    });

    it("Should return false if calldata is not empty and calldata option is disabled", () => {
      const result = messageSentEventProcessor.shouldProcessMessage(
        { ...testMessageSentEvent, calldata: "0x1111111111" },
        testMessageSentEvent.messageHash,
      );
      expect(result).toBeFalsy();
    });

    it("Should return false if EOA and calldata options are disabled", () => {
      messageSentEventProcessor.config.isEOAEnabled = false;
      const result = messageSentEventProcessor.shouldProcessMessage(
        { ...testMessageSentEvent, calldata: "0x1111111111" },
        testMessageSentEvent.messageHash,
      );
      expect(result).toBeFalsy();
    });

    it("Should return false if event filter criteria is not correctly formatted", () => {
      messageSentEventProcessor.config.isCalldataEnabled = true;
      calldataDecoder.decode.mockReturnValue({
        recipient: "0x5eeea0e70ffe4f5419477056023c4b0aca016562",
        amount: 100000n,
      });
      const loggerErrorSpy = jest.spyOn(logger, "error");

      const result = withCalldataFilter(
        `calldata.funcSignature == 0x26dfbc20 and calldata.amount > 0`,
      ).shouldProcessMessage(
        {
          ...testMessageSentEvent,
          calldata: encodedCalldata,
        },
        testMessageSentEvent.messageHash,
      );
      expect(result).toBeFalsy();
      expect(loggerErrorSpy).toHaveBeenCalledWith(
        "Invalid calldata filter expression, all calldata messages will be excluded.",
        expect.objectContaining({ criteriaExpression: `calldata.funcSignature == 0x26dfbc20 and calldata.amount > 0` }),
      );
    });

    it("Should return false if event filter criteria is false", () => {
      messageSentEventProcessor.config.isCalldataEnabled = true;
      calldataDecoder.decode.mockReturnValue({
        recipient: "0x5eeea0e70ffe4f5419477056023c4b0aca016562",
        amount: 100000n,
      });

      const result = withCalldataFilter(
        `calldata.funcSignature == "0x26dfbc20" and calldata.amount == 0`,
      ).shouldProcessMessage(
        {
          ...testMessageSentEvent,
          calldata: encodedCalldata,
        },
        testMessageSentEvent.messageHash,
      );
      expect(result).toBeFalsy();
    });

    it("Should compile the calldata filter once, not per message", () => {
      const compileSpy = jest.spyOn(filtrex, "compileExpression");
      calldataDecoder.decode.mockReturnValue({ amount: 100000n });
      const processor = withCalldataFilter(`calldata.funcSignature == "0x26dfbc20"`);
      const event = { ...testMessageSentEvent, calldata: encodedCalldata };

      expect(processor.shouldProcessMessage(event, event.messageHash)).toBeTruthy();
      expect(processor.shouldProcessMessage(event, event.messageHash)).toBeTruthy();
      expect(compileSpy).toHaveBeenCalledTimes(1);
      compileSpy.mockRestore();
    });

    it("Should handle array values in decoded calldata through convertBigInts", () => {
      messageSentEventProcessor.config.isCalldataEnabled = true;
      calldataDecoder.decode.mockReturnValue({
        recipients: ["0x5eeea0e70ffe4f5419477056023c4b0aca016562", "0x1234567890abcdef1234567890abcdef12345678"],
        amounts: [100000n, 200000n],
      });

      const result = withCalldataFilter(`calldata.funcSignature == "0x26dfbc20"`).shouldProcessMessage(
        {
          ...testMessageSentEvent,
          calldata: encodedCalldata,
        },
        testMessageSentEvent.messageHash,
      );
      expect(result).toBeTruthy();
    });

    it("Should skip inherited properties in decoded calldata during convertBigInts", () => {
      messageSentEventProcessor.config.isCalldataEnabled = true;
      const decoded = Object.create({ inherited: 999n });
      decoded.amount = 100000n;
      calldataDecoder.decode.mockReturnValue(decoded);

      const result = withCalldataFilter(
        `calldata.funcSignature == "0x26dfbc20" and calldata.amount > 0`,
      ).shouldProcessMessage(
        {
          ...testMessageSentEvent,
          calldata: encodedCalldata,
        },
        testMessageSentEvent.messageHash,
      );
      expect(result).toBeTruthy();
    });

    it("Should return true if event filter criteria is true", () => {
      messageSentEventProcessor.config.isCalldataEnabled = true;
      calldataDecoder.decode.mockReturnValue({
        recipient: "0x5eeea0e70ffe4f5419477056023c4b0aca016562",
        amount: 100000n,
      });

      const result = withCalldataFilter(
        `calldata.funcSignature == "0x26dfbc20" and calldata.amount > 0`,
      ).shouldProcessMessage(
        {
          ...testMessageSentEvent,
          calldata: encodedCalldata,
        },
        testMessageSentEvent.messageHash,
      );
      expect(result).toBeTruthy();
    });
  });
});
