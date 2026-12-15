import { describe, it, beforeEach } from "@jest/globals";
import { mock } from "jest-mock-extended";

import { Direction, OnChainMessageStatus, MessageStatus } from "../../../core/enums";
import { IMessageRepository } from "../../../core/persistence/IMessageRepository";
import { IMessageStatusReader } from "../../../core/services/contracts/IMessageServiceContract";
import { IMessageAnchoringProcessor } from "../../../core/services/processors/IMessageAnchoringProcessor";
import { testL1NetworkConfig, testL2NetworkConfig, testMessage } from "../../../utils/testing/constants";
import { generateMessage, TestLogger } from "../../../utils/testing/helpers";
import { MessageAnchoringProcessor } from "../MessageAnchoringProcessor";

describe("TestMessageAnchoringProcessor", () => {
  let anchoringProcessor: IMessageAnchoringProcessor;
  const messageRepository = mock<IMessageRepository>();
  const l2ContractClientMock = mock<IMessageStatusReader>();
  const logger = new TestLogger(MessageAnchoringProcessor.name);
  beforeEach(() => {
    anchoringProcessor = new MessageAnchoringProcessor(
      l2ContractClientMock,
      messageRepository,
      {
        direction: Direction.L1_TO_L2,
        maxFetchMessagesFromDb: testL2NetworkConfig.listener.maxFetchMessagesFromDb,
        originContractAddress: testL1NetworkConfig.messageServiceContractAddress,
      },
      logger,
    );
  });

  afterEach(() => {
    jest.resetAllMocks();
  });

  describe("process", () => {
    it("Should return if getNFirstMessageSent returns empty list", async () => {
      const loggerWarnSpy = jest.spyOn(logger, "warn");
      jest.spyOn(messageRepository, "getNFirstMessagesByStatus").mockResolvedValue([]);

      await anchoringProcessor.process();

      expect(loggerWarnSpy).toHaveBeenCalledTimes(0);
    });

    it("Should log as warning if getNFirstMessageSent returns a list longer than maxFetchMessagesFromDb", async () => {
      const loggerWarnSpy = jest.spyOn(logger, "warn");
      const maxFetchMessagesFromDb = testL2NetworkConfig.listener.maxFetchMessagesFromDb;
      jest
        .spyOn(messageRepository, "getNFirstMessagesByStatus")
        .mockResolvedValue(
          Array.from({ length: maxFetchMessagesFromDb }, (_, i) =>
            generateMessage({ id: i + 1, status: MessageStatus.SENT }),
          ),
        );
      jest.spyOn(l2ContractClientMock, "getMessageStatus").mockResolvedValue(OnChainMessageStatus.UNKNOWN);

      await anchoringProcessor.process();

      expect(loggerWarnSpy).toHaveBeenCalledTimes(1);
      expect(loggerWarnSpy).toHaveBeenCalledWith("Limit of messages sent to listen reached.", {
        limit: maxFetchMessagesFromDb,
      });
    });

    it("Should log as info and call saveMessages if returned messageStatus is CLAIMABLE", async () => {
      const loggerInfoSpy = jest.spyOn(logger, "info");
      const message = testMessage();
      jest.spyOn(messageRepository, "getNFirstMessagesByStatus").mockResolvedValue([message]);
      jest.spyOn(l2ContractClientMock, "getMessageStatus").mockResolvedValue(OnChainMessageStatus.CLAIMABLE);
      const messageEditSpy = jest.spyOn(message, "edit");
      const messageRepositoryMockSaveSpy = jest.spyOn(messageRepository, "saveMessages");

      await anchoringProcessor.process();

      expect(loggerInfoSpy).toHaveBeenCalledTimes(1);
      expect(loggerInfoSpy).toHaveBeenCalledWith("Message has been anchored.", {
        messageHash: message.messageHash,
        fromStatus: MessageStatus.SENT,
        toStatus: MessageStatus.ANCHORED,
      });
      expect(messageEditSpy).toHaveBeenCalledTimes(1);
      expect(messageEditSpy).toHaveBeenCalledWith({ status: MessageStatus.ANCHORED });
      expect(messageRepositoryMockSaveSpy).toHaveBeenCalledTimes(1);
      expect(messageRepositoryMockSaveSpy).toHaveBeenCalledWith([message]);
    });

    it("Should log as info and call saveMessages if returned messageStatus is CLAIMED", async () => {
      const loggerInfoSpy = jest.spyOn(logger, "info");
      const message = testMessage();
      jest.spyOn(messageRepository, "getNFirstMessagesByStatus").mockResolvedValue([message]);
      jest.spyOn(l2ContractClientMock, "getMessageStatus").mockResolvedValue(OnChainMessageStatus.CLAIMED);
      const messageEditSpy = jest.spyOn(message, "edit");
      const messageRepositoryMockSaveSpy = jest.spyOn(messageRepository, "saveMessages");

      await anchoringProcessor.process();

      expect(loggerInfoSpy).toHaveBeenCalledTimes(1);
      expect(loggerInfoSpy).toHaveBeenCalledWith("Message has already been claimed.", {
        messageHash: message.messageHash,
        fromStatus: MessageStatus.SENT,
        toStatus: MessageStatus.CLAIMED_SUCCESS,
      });
      expect(messageEditSpy).toHaveBeenCalledTimes(1);
      expect(messageEditSpy).toHaveBeenCalledWith({ status: MessageStatus.CLAIMED_SUCCESS });
      expect(messageRepositoryMockSaveSpy).toHaveBeenCalledTimes(1);
      expect(messageRepositoryMockSaveSpy).toHaveBeenCalledWith([message]);
    });

    it("Should only look up messages at or below the last claimable block", async () => {
      const loggerWarnSpy = jest.spyOn(logger, "warn");
      const processor = new MessageAnchoringProcessor(
        l2ContractClientMock,
        messageRepository,
        {
          direction: Direction.L2_TO_L1,
          maxFetchMessagesFromDb: 4,
          originContractAddress: testL2NetworkConfig.messageServiceContractAddress,
        },
        logger,
        async () => 20n,
      );
      const messages = [10, 20, 21, 30].map((sentBlockNumber, i) =>
        generateMessage({ id: i + 1, sentBlockNumber, status: MessageStatus.SENT }),
      );
      jest.spyOn(messageRepository, "getNFirstMessagesByStatus").mockResolvedValue(messages);
      jest.spyOn(l2ContractClientMock, "getMessageStatus").mockResolvedValue(OnChainMessageStatus.CLAIMABLE);

      await processor.process();

      expect(l2ContractClientMock.getMessageStatus).toHaveBeenCalledTimes(2);
      expect(messages.map((m) => m.status)).toEqual([
        MessageStatus.ANCHORED,
        MessageStatus.ANCHORED,
        MessageStatus.SENT,
        MessageStatus.SENT,
      ]);
      // A full batch cut by the finalization window is not a backlog.
      expect(loggerWarnSpy).not.toHaveBeenCalled();
    });

    it("Should save the rest of the batch when one status lookup throws", async () => {
      const messages = [1, 2, 3].map((id) => generateMessage({ id, status: MessageStatus.SENT }));
      jest.spyOn(messageRepository, "getNFirstMessagesByStatus").mockResolvedValue(messages);
      jest
        .spyOn(l2ContractClientMock, "getMessageStatus")
        .mockResolvedValueOnce(OnChainMessageStatus.CLAIMABLE)
        .mockRejectedValueOnce(new Error("rpc down"))
        .mockResolvedValueOnce(OnChainMessageStatus.CLAIMED);

      await anchoringProcessor.process();

      expect(messageRepository.saveMessages).toHaveBeenCalledTimes(1);
      expect(messages.map((m) => m.status)).toEqual([
        MessageStatus.ANCHORED,
        MessageStatus.SENT,
        MessageStatus.CLAIMED_SUCCESS,
      ]);
    });
  });
});
