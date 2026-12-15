import { ILogger } from "@lfdt-lineth/shared-utils";

import { IL2MessageServiceClient } from "../../core/clients/blockchain/linea/IL2MessageServiceClient";
import { Message } from "../../core/entities/Message";
import { MessageStatus } from "../../core/enums";
import { IErrorParser } from "../../core/errors/IErrorParser";
import { IMessageRepository } from "../../core/persistence/IMessageRepository";
import {
  IL2ClaimMessageTransactionSizeProcessor,
  L2ClaimMessageTransactionSizeProcessorConfig,
} from "../../core/services/processors/IL2ClaimMessageTransactionSizeProcessor";
import { IL2ClaimTransactionSizeCalculator } from "../../core/services/processors/IL2ClaimTransactionSizeCalculator";

export class L2ClaimMessageTransactionSizeProcessor implements IL2ClaimMessageTransactionSizeProcessor {
  private readonly maxFetchMessagesFromDb: number;

  /**
   * Constructs a new instance of the `L2ClaimMessageTransactionSizeProcessor`.
   *
   * @param {IMessageRepository} messageRepository - The message repository for interacting with message data.
   * @param {IL2MessageServiceClient} l2MessageServiceClient - The L2 message service client for estimating gas fees.
   * @param {IL2ClaimTransactionSizeCalculator} transactionSizeCalculator - The calculator for determining the transaction size.
   * @param {L2ClaimMessageTransactionSizeProcessorConfig} config - Configuration settings for the processor, including the direction and origin contract address.
   * @param {ILogger} logger - The logger for logging information and errors.
   */
  constructor(
    private readonly messageRepository: IMessageRepository,
    private readonly l2MessageServiceClient: IL2MessageServiceClient,
    private readonly transactionSizeCalculator: IL2ClaimTransactionSizeCalculator,
    private readonly config: L2ClaimMessageTransactionSizeProcessorConfig,
    private readonly logger: ILogger,
    private readonly errorParser: IErrorParser,
  ) {
    this.maxFetchMessagesFromDb = Math.max(config.maxFetchMessagesFromDb, 0);
  }

  /**
   * Computes the transaction size and gas limit for a batch of anchored L2 claim messages.
   * A failure on one message is handled on its own and does not stop the rest of the batch.
   *
   * @returns {Promise<void>} A promise that resolves when the processing is complete.
   */
  public async process(): Promise<void> {
    let messages: Message[];
    try {
      messages = await this.messageRepository.getNFirstMessagesByStatus(
        MessageStatus.ANCHORED,
        this.config.direction,
        this.maxFetchMessagesFromDb,
        this.config.originContractAddress,
      );
    } catch (e) {
      await this.handleProcessingError(e, null);
      return;
    }

    if (messages.length === 0) {
      this.logger.debug("No anchored messages found to compute transaction size.");
      return;
    }

    for (const message of messages) {
      try {
        await this.computeTransactionSize(message);
      } catch (e) {
        await this.handleProcessingError(e, message);
      }
    }
  }

  private async computeTransactionSize(message: Message): Promise<void> {
    this.logger.debug("Computing transaction size.", { messageHash: message.messageHash });

    const { gasLimit, maxPriorityFeePerGas, maxFeePerGas } =
      await this.l2MessageServiceClient.estimateClaimGasFees(message);

    const transactionSize = await this.transactionSizeCalculator.calculateTransactionSize(message, {
      maxPriorityFeePerGas,
      maxFeePerGas,
      gasLimit,
    });

    const fromStatus = message.status;
    message.edit({
      claimTxGasLimit: Number(gasLimit),
      compressedTransactionSize: transactionSize,
      status: MessageStatus.TRANSACTION_SIZE_COMPUTED,
    });

    await this.messageRepository.updateMessage(message);
    this.logger.info("Message transaction size and gas limit have been computed.", {
      messageHash: message.messageHash,
      fromStatus,
      toStatus: MessageStatus.TRANSACTION_SIZE_COMPUTED,
      transactionSize,
      gasLimit,
    });
  }

  /**
   * Handles error that occur during the processing.
   *
   * @param {unknown} e - The error that occurred.
   * @param {Message | null} message - The message object being processed when the error occurred.
   * @returns {Promise<void>} A promise that resolves when the error has been handled.
   */
  private async handleProcessingError(e: unknown, message: Message | null): Promise<void> {
    const { retryable } = this.errorParser.parse(e);

    if (!retryable && message) {
      const fromStatus = message.status;
      message.edit({ status: MessageStatus.NON_EXECUTABLE });
      try {
        await this.messageRepository.updateMessage(message);
        this.logger.warn("Non-retryable error computing transaction size. Message marked as non-executable.", {
          messageHash: message.messageHash,
          fromStatus,
          toStatus: MessageStatus.NON_EXECUTABLE,
          error: e,
        });
      } catch (updateError) {
        // Must not escape: the rest of the batch still has to be processed.
        this.logger.error("Failed to mark message as non-executable.", {
          messageHash: message.messageHash,
          error: updateError,
        });
      }
      return;
    }

    // Stays error even when retryable: the parser marks every non-viem error (DB down, code bug) retryable.
    this.logger.error("Error computing transaction size.", {
      ...(message ? { messageHash: message.messageHash } : {}),
      retryable,
      error: e,
    });
  }
}
