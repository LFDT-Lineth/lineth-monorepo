import { ILogger } from "@lfdt-lineth/shared-utils";
import { compileExpression, useDotAccessOperator } from "filtrex";

import { IMessageSentEventLogClient } from "../../core/clients/blockchain/ILogClient";
import { IBlockProvider } from "../../core/clients/blockchain/IProvider";
import { DEFAULT_INITIAL_FROM_BLOCK } from "../../core/constants";
import { Message } from "../../core/entities/Message";
import { MessageStatus } from "../../core/enums";
import { DatabaseAccessError } from "../../core/errors/DatabaseErrors";
import { IMessageRepository } from "../../core/persistence/IMessageRepository";
import { ICalldataDecoder } from "../../core/services/ICalldataDecoder";
import {
  IMessageSentEventProcessor,
  MessageSentEventProcessorConfig,
} from "../../core/services/processors/IMessageSentEventProcessor";
import { MessageSent } from "../../core/types";
import { isEmptyBytes } from "../../core/utils/shared";

type Cursor = { fromBlock: number; fromBlockLogIndex: number };

export class MessageSentEventProcessor implements IMessageSentEventProcessor {
  private readonly maxBlocksToFetchLogs: number;
  private readonly compiledFilter?: (context: unknown) => unknown;
  private cursor: Cursor | null = null;

  /**
   * Initializes a new instance of the `MessageSentEventProcessor`.
   *
   * @param {IMessageRepository} messageRepository - Used for storing and retrieving message data.
   * @param {IMessageSentEventLogClient} logClient - For fetching message sent events from the blockchain.
   * @param {IProvider} provider - Used to query blockchain data.
   * @param {ICalldataDecoder} calldataDecoder - Decodes function calldata for filter evaluation.
   * @param {MessageSentEventProcessorConfig} config - Network-specific settings including listener parameters and feature flags.
   * @param {ILogger} logger - Used for logging messages.
   */
  constructor(
    private readonly messageRepository: IMessageRepository,
    private readonly logClient: IMessageSentEventLogClient,
    private readonly provider: IBlockProvider,
    private readonly calldataDecoder: ICalldataDecoder,
    protected readonly config: MessageSentEventProcessorConfig,
    private readonly logger: ILogger,
  ) {
    this.maxBlocksToFetchLogs = Math.max(config.maxBlocksToFetchLogs, 0);

    const criteriaExpression = config.eventFilters?.calldataFilter?.criteriaExpression;
    if (criteriaExpression) {
      try {
        this.compiledFilter = compileExpression(criteriaExpression, { customProp: useDotAccessOperator });
      } catch (error) {
        // getConfig rejects invalid expressions; if one gets here, no message matches.
        this.logger.error("Invalid calldata filter expression, all calldata messages will be excluded.", {
          criteriaExpression,
          error,
        });
        this.compiledFilter = () => false;
      }
    }
  }

  /**
   * Fetches the next range of `MessageSent` events and stores them, advancing the in-memory cursor.
   * The cursor starts from the latest stored message (or `initialFromBlock`) on the first call.
   */
  public async process(): Promise<void> {
    if (!this.cursor) {
      try {
        this.cursor = await this.getInitialCursor();
      } catch (e) {
        this.logger.error("Failed to get initial block number.", { error: e });
        return;
      }
    }

    try {
      this.cursor = await this.fetchAndStoreEvents(this.cursor.fromBlock, this.cursor.fromBlockLogIndex);
    } catch (e) {
      if (e instanceof DatabaseAccessError) {
        const rejected = e.rejectedEntity as Message & { logIndex: number };
        this.cursor = { fromBlock: rejected.sentBlockNumber, fromBlockLogIndex: rejected.logIndex };
        this.logger.warn("Something went wrong with database access. Restarting.", {
          fromBlock: this.cursor.fromBlock,
          fromBlockLogIndex: this.cursor.fromBlockLogIndex,
          messageHash: rejected.messageHash,
          error: e.cause,
        });
      } else {
        this.logger.error("Unexpected error processing events.", { error: e });
      }
    }
  }

  private async getInitialCursor(): Promise<Cursor> {
    if (this.config.initialFromBlock > DEFAULT_INITIAL_FROM_BLOCK) {
      return { fromBlock: this.config.initialFromBlock, fromBlockLogIndex: 0 };
    }
    const lastMessageSent = await this.messageRepository.getLatestMessageSent(
      this.config.direction,
      this.config.originContractAddress,
    );
    const fromBlock = lastMessageSent?.sentBlockNumber || (await this.provider.getBlockNumber());
    return { fromBlock, fromBlockLogIndex: 0 };
  }

  private async fetchAndStoreEvents(fromBlock: number, fromBlockLogIndex: number): Promise<Cursor> {
    const latestBlockNumber = Math.max((await this.provider.getBlockNumber()) - this.config.blockConfirmation, 0);
    const toBlock = Math.min(latestBlockNumber, fromBlock + this.maxBlocksToFetchLogs);

    if (fromBlock > toBlock) {
      this.logger.debug("No new confirmed blocks.", { fromBlock, toBlock });
      return { fromBlock, fromBlockLogIndex };
    }

    this.logger.debug("Fetching events.", { fromBlock, toBlock });

    const events = await this.logClient.getMessageSentEvents({
      filters: {
        from: this.config.eventFilters?.fromAddressFilter,
        to: this.config.eventFilters?.toAddressFilter,
      },
      fromBlock: BigInt(fromBlock),
      toBlock: BigInt(toBlock),
      fromBlockLogIndex,
    });

    let sentCount = 0;
    let excludedCount = 0;

    for (const event of events) {
      const shouldBeProcessed = this.shouldProcessMessage(event, event.messageHash);
      const messageStatusToInsert = shouldBeProcessed ? MessageStatus.SENT : MessageStatus.EXCLUDED;

      const message = new Message({
        ...event,
        sentBlockNumber: event.blockNumber,
        direction: this.config.direction,
        status: messageStatusToInsert,
        claimNumberOfRetry: 0,
        claimCycleCount: 0,
      });

      await this.messageRepository.insertMessage(message);

      if (shouldBeProcessed) {
        sentCount++;
        // Per-event line: keeps full message-hash traceability without
        // emitting a multi-MB single line for the whole batch.
        this.logger.info("MessageSent event stored.", {
          messageHash: event.messageHash,
          toStatus: MessageStatus.SENT,
          blockNumber: event.blockNumber,
          sentTxHash: event.transactionHash,
        });
      } else {
        excludedCount++;
      }
    }

    this.logger[events.length === 0 ? "debug" : "info"]("Fetched and stored MessageSent events.", {
      total: events.length,
      sentCount,
      excludedCount,
    });

    return { fromBlock: toBlock + 1, fromBlockLogIndex: 0 };
  }

  /**
   * Determines whether a message should be processed based on its calldata and the configuration.
   */
  protected shouldProcessMessage(event: MessageSent, messageHash: string): boolean {
    const hasEmptyCalldata = isEmptyBytes(event.calldata);
    let basicProcess = false;

    if (hasEmptyCalldata) {
      basicProcess = this.config.isEOAEnabled;
    } else {
      basicProcess = this.config.isCalldataEnabled;
    }

    if (!basicProcess) {
      this.logger.debug("Message has been excluded because target address is not an EOA or calldata is not empty.", {
        messageHash,
      });
      return false;
    }

    if (!hasEmptyCalldata && this.config.isCalldataEnabled && !this.isMessageMatchingCriteria(event)) {
      return false;
    }

    return true;
  }

  private isMessageMatchingCriteria(event: MessageSent) {
    const filters = this.config.eventFilters?.calldataFilter;
    if (!filters) {
      return true;
    }

    const decodedCalldata = this.calldataDecoder.decode(filters.calldataFunctionInterface, event.calldata);
    const context = {
      calldata: {
        funcSignature: event.calldata.slice(0, 10),
        ...this.convertBigInts(decodedCalldata),
      },
    };

    const passesFilter = this.evaluateFilter(context);

    if (!passesFilter) {
      this.logger.debug("Message has been excluded because it does not match the criteria.", {
        criteria: filters.criteriaExpression,
        messageHash: event.messageHash,
        sentTxHash: event.transactionHash,
      });
      return false;
    }

    return true;
  }

  // filtrex returns runtime errors (e.g. UnknownPropertyError) instead of throwing them; those count as no match.
  private evaluateFilter(context: unknown): boolean {
    return this.compiledFilter?.(context) === true;
  }

  // eslint-disable-next-line @typescript-eslint/no-explicit-any
  private convertBigInts(data: any): any {
    if (typeof data === "bigint") {
      return Number(data);
    }

    if (Array.isArray(data)) {
      return data.map((item) => this.convertBigInts(item));
    }

    if (data !== null && typeof data === "object") {
      // eslint-disable-next-line @typescript-eslint/no-explicit-any
      const result: Record<string, any> = {};
      for (const key in data) {
        if (Object.prototype.hasOwnProperty.call(data, key)) {
          result[key] = this.convertBigInts(data[key]);
        }
      }
      return result;
    }

    return data;
  }
}
