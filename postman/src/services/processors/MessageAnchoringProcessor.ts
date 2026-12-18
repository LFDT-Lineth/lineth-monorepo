import { ILogger } from "@lfdt-lineth/shared-utils";

import { OnChainMessageStatus, MessageStatus } from "../../core/enums";
import { IMessageRepository } from "../../core/persistence/IMessageRepository";
import { IMessageStatusReader } from "../../core/services/contracts/IMessageServiceContract";
import {
  IMessageAnchoringProcessor,
  MessageAnchoringProcessorConfig,
} from "../../core/services/processors/IMessageAnchoringProcessor";

export class MessageAnchoringProcessor implements IMessageAnchoringProcessor {
  private readonly maxFetchMessagesFromDb: number;

  /**
   * Constructs a new instance of the `MessageAnchoringProcessor`.
   *
   * @param {IMessageStatusReader} contractClient - Used to check on-chain message status.
   * @param {IMessageRepository} messageRepository - An instance of a class implementing the `IMessageRepository` interface, used for storing and retrieving message data.
   * @param {MessageAnchoringProcessorConfig} config - Configuration settings for the processor, including the maximum number of messages to fetch from the database for processing.
   * @param {ILogger} logger - An instance of a class implementing the `ILogger` interface, used for logging messages.
   * @param {() => Promise<bigint>} [getLastClaimableBlockNumber] - Optional. Messages sent above this block are skipped without an RPC lookup (L2→L1: the last L2 block finalized on L1).
   */
  constructor(
    private readonly contractClient: IMessageStatusReader,
    private readonly messageRepository: IMessageRepository,
    private readonly config: MessageAnchoringProcessorConfig,
    private readonly logger: ILogger,
    private readonly getLastClaimableBlockNumber?: () => Promise<bigint>,
  ) {
    this.maxFetchMessagesFromDb = Math.max(config.maxFetchMessagesFromDb, 0);
  }

  /**
   * Fetches a set number of messages from the database and updates their status based on the latest anchoring information from the blockchain.
   *
   * @returns {Promise<void>} A promise that resolves when the processing is complete.
   */
  public async process(): Promise<void> {
    try {
      const messages = await this.messageRepository.getNFirstMessagesByStatus(
        MessageStatus.SENT,
        this.config.direction,
        this.maxFetchMessagesFromDb,
        this.config.originContractAddress,
      );

      if (messages.length === 0) {
        this.logger.debug("No messages to process for anchoring.");
        return;
      }

      this.logger.debug("Fetched messages for anchoring.", { count: messages.length });

      const lastClaimableBlockNumber = await this.getLastClaimableBlockNumber?.();
      let cutByClaimableBlock = false;

      for (const message of messages) {
        // Messages are sorted by sentBlockNumber, so every later one is above the limit too.
        if (lastClaimableBlockNumber !== undefined && BigInt(message.sentBlockNumber) > lastClaimableBlockNumber) {
          this.logger.debug("Remaining messages are not finalized yet.", {
            fromBlockNumber: message.sentBlockNumber,
            lastClaimableBlockNumber,
          });
          cutByClaimableBlock = true;
          break;
        }

        this.logger.debug("Checking on-chain status.", { messageHash: message.messageHash });

        let messageStatus: OnChainMessageStatus;
        try {
          messageStatus = await this.contractClient.getMessageStatus({
            messageHash: message.messageHash,
            messageBlockNumber: message.sentBlockNumber,
          });
        } catch (e) {
          // One failing message must not discard the statuses already resolved in this batch.
          this.logger.error("Error fetching on-chain message status.", { messageHash: message.messageHash, error: e });
          continue;
        }

        this.logger.debug("Fetched on-chain message status.", {
          messageHash: message.messageHash,
          status: messageStatus,
        });

        if (messageStatus === OnChainMessageStatus.CLAIMABLE) {
          message.edit({ status: MessageStatus.ANCHORED });
        }

        if (messageStatus === OnChainMessageStatus.CLAIMED) {
          message.edit({ status: MessageStatus.CLAIMED_SUCCESS });
        }
      }

      await this.messageRepository.saveMessages(messages);
      // Every fetched message was SENT, so any other status is a change saved just above.
      for (const message of messages) {
        if (message.status === MessageStatus.SENT) continue;
        const text =
          message.status === MessageStatus.ANCHORED
            ? "Message has been anchored."
            : "Message has already been claimed.";
        this.logger.info(text, {
          messageHash: message.messageHash,
          fromStatus: MessageStatus.SENT,
          toStatus: message.status,
        });
      }

      // A full batch that was cut by the finalization window is only waiting, not backlogged.
      if (messages.length === this.maxFetchMessagesFromDb && !cutByClaimableBlock) {
        this.logger.warn("Limit of messages sent to listen reached.", { limit: this.maxFetchMessagesFromDb });
      }
    } catch (e) {
      this.logger.error("Error processing message anchoring.", { error: e });
    }
  }
}
