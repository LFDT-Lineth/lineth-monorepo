/* eslint-disable @typescript-eslint/no-explicit-any */
import { Brackets, DataSource, Repository } from "typeorm";

import { Message } from "../../../core/entities/Message";
import { Direction, DatabaseErrorType, DatabaseRepoName, MessageStatus } from "../../../core/enums";
import { DatabaseAccessError } from "../../../core/errors";
import { IMessageRepository } from "../../../core/persistence/IMessageRepository";
import { subtractSeconds } from "../../../core/utils/shared";
import { MessageEntity } from "../entities/Message.entity";
import { mapMessageEntityToMessage, mapMessageToMessageEntity } from "../mappers/messageMappers";

export class TypeOrmMessageRepository implements IMessageRepository {
  private readonly repository: Repository<MessageEntity>;

  constructor(dataSource: DataSource) {
    this.repository = dataSource.getRepository(MessageEntity);
  }

  async insertMessage(message: Message): Promise<void> {
    try {
      const messageInDb = await this.repository.findOneBy({
        messageHash: message.messageHash,
        direction: message.direction,
      });
      if (!messageInDb) {
        await this.repository.save(mapMessageToMessageEntity(message));
      }
    } catch (err: any) {
      throw new DatabaseAccessError(DatabaseRepoName.MessageRepository, DatabaseErrorType.Insert, err, message);
    }
  }

  async updateMessage(message: Message): Promise<void> {
    try {
      const messageInDb = await this.repository.findOneBy({
        messageHash: message.messageHash,
        direction: message.direction,
      });
      if (messageInDb) {
        await this.repository.save(mapMessageToMessageEntity(message));
      }
    } catch (err: any) {
      throw new DatabaseAccessError(DatabaseRepoName.MessageRepository, DatabaseErrorType.Update, err, message);
    }
  }

  async saveMessages(messages: Message[]): Promise<void> {
    try {
      await this.repository.save(messages.map(mapMessageToMessageEntity));
    } catch (err: any) {
      throw new DatabaseAccessError(DatabaseRepoName.MessageRepository, DatabaseErrorType.Insert, err);
    }
  }

  async deleteMessages(msBeforeNowToDelete: number): Promise<number> {
    try {
      const d = new Date();
      d.setTime(d.getTime() - msBeforeNowToDelete);
      const formattedDateStr = d.toISOString().replace("T", " ").replace("Z", "");
      const deleteResult = await this.repository
        .createQueryBuilder("message")
        .delete()
        .where("message.status IN(:...statuses)", {
          statuses: [
            MessageStatus.CLAIMED_SUCCESS,
            MessageStatus.CLAIMED_REVERTED,
            MessageStatus.EXCLUDED,
            MessageStatus.ZERO_FEE,
            MessageStatus.NEEDS_MANUAL_INTERVENTION,
          ],
        })
        .andWhere("message.updated_at < :updated_before", { updated_before: formattedDateStr })
        .execute();
      return deleteResult.affected ?? 0;
    } catch (err: any) {
      throw new DatabaseAccessError(DatabaseRepoName.MessageRepository, DatabaseErrorType.Delete, err);
    }
  }

  async getFirstMessageToClaimOnL1(
    direction: Direction,
    contractAddress: string,
    currentGasPrice: bigint,
    gasEstimationMargin: number,
    maxRetry: number,
    retryDelay: number,
  ): Promise<Message | null> {
    try {
      const message = await this.repository
        .createQueryBuilder("message")
        .where("message.direction = :direction", { direction })
        .andWhere("message.messageContractAddress = :contractAddress", { contractAddress })
        .andWhere("message.status IN(:...statuses)", {
          statuses: [MessageStatus.ANCHORED, MessageStatus.FEE_UNDERPRICED],
        })
        .andWhere("message.claimNumberOfRetry < :maxRetry", { maxRetry })
        .andWhere(
          new Brackets((qb) => {
            qb.where("message.claimLastRetriedAt IS NULL").orWhere("message.claimLastRetriedAt < :lastRetriedDate", {
              lastRetriedDate: subtractSeconds(new Date(), retryDelay).toISOString(),
            });
          }),
        )
        .andWhere(
          new Brackets((qb) => {
            qb.where("message.claimGasEstimationThreshold > :threshold", {
              threshold: parseFloat(currentGasPrice.toString()) * gasEstimationMargin,
            }).orWhere("message.claimGasEstimationThreshold IS NULL");
          }),
        )
        .orderBy("CAST(message.status as CHAR)", "ASC")
        .addOrderBy("message.claimGasEstimationThreshold", "DESC")
        .addOrderBy("message.sentBlockNumber", "ASC")
        .getOne();

      return message ? mapMessageEntityToMessage(message) : null;
    } catch (err: any) {
      throw new DatabaseAccessError(DatabaseRepoName.MessageRepository, DatabaseErrorType.Read, err);
    }
  }

  async getFirstMessageToClaimOnL2(
    direction: Direction,
    contractAddress: string,
    messageStatuses: MessageStatus[],
    maxRetry: number,
    retryDelay: number,
  ): Promise<Message | null> {
    try {
      const message = await this.repository
        .createQueryBuilder("message")
        .where("message.direction = :direction", { direction })
        .andWhere("message.messageContractAddress = :contractAddress", { contractAddress })
        .andWhere("message.status IN(:...statuses)", {
          statuses: messageStatuses,
        })
        .andWhere("message.claimNumberOfRetry < :maxRetry", { maxRetry })
        .andWhere(
          new Brackets((qb) => {
            qb.where("message.claimLastRetriedAt IS NULL").orWhere("message.claimLastRetriedAt < :lastRetriedDate", {
              lastRetriedDate: subtractSeconds(new Date(), retryDelay).toISOString(),
            });
          }),
        )
        .orderBy("CAST(message.status as CHAR)", "DESC")
        .addOrderBy("CAST(message.fee AS numeric)", "DESC")
        .addOrderBy("message.sentBlockNumber", "ASC")
        .getOne();

      return message ? mapMessageEntityToMessage(message) : null;
    } catch (err: any) {
      throw new DatabaseAccessError(DatabaseRepoName.MessageRepository, DatabaseErrorType.Read, err);
    }
  }

  async getLatestMessageSent(direction: Direction, contractAddress: string): Promise<Message | null> {
    try {
      const pendingMessages = await this.repository.find({
        where: {
          direction,
          messageContractAddress: contractAddress,
        },
        take: 1,
        order: {
          createdAt: "DESC",
        },
      });

      if (pendingMessages.length === 0) return null;

      return mapMessageEntityToMessage(pendingMessages[0]);
    } catch (err: any) {
      throw new DatabaseAccessError(DatabaseRepoName.MessageRepository, DatabaseErrorType.Read, err);
    }
  }

  async getNFirstMessagesByStatus(
    status: MessageStatus,
    direction: Direction,
    limit: number,
    contractAddress: string,
  ): Promise<Message[]> {
    try {
      const messages = await this.repository.find({
        where: {
          direction,
          status,
          messageContractAddress: contractAddress,
        },
        take: limit,
        order: {
          sentBlockNumber: "ASC",
        },
      });
      return messages.map(mapMessageEntityToMessage);
    } catch (err: any) {
      throw new DatabaseAccessError(DatabaseRepoName.MessageRepository, DatabaseErrorType.Read, err);
    }
  }

  async getFirstPendingMessage(direction: Direction): Promise<Message | null> {
    try {
      const message = await this.repository
        .createQueryBuilder("message")
        .where("message.direction = :direction", { direction })
        .andWhere("message.status = :status", { status: MessageStatus.PENDING })
        .orderBy("message.claimTxNonce", "ASC")
        .getOne();

      return message ? mapMessageEntityToMessage(message) : null;
    } catch (err: any) {
      throw new DatabaseAccessError(DatabaseRepoName.MessageRepository, DatabaseErrorType.Read, err);
    }
  }

  async getMaxPendingNonce(direction: Direction): Promise<number | null> {
    try {
      const result = await this.repository
        .createQueryBuilder("message")
        .select("MAX(message.claimTxNonce)", "maxNonce")
        .where("message.direction = :direction", { direction })
        .andWhere("message.status = :status", { status: MessageStatus.PENDING })
        .getRawOne();

      return result?.maxNonce ?? null;
    } catch (err: any) {
      throw new DatabaseAccessError(DatabaseRepoName.MessageRepository, DatabaseErrorType.Read, err);
    }
  }
}
