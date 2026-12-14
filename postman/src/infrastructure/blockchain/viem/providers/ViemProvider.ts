import { ILogger } from "@lfdt-lineth/shared-utils";
import {
  BlockNotFoundError,
  BlockNumber,
  type BlockTag,
  type PublicClient,
  TransactionNotFoundError,
  TransactionReceiptNotFoundError,
} from "viem";

import { IProvider } from "../../../../core/clients/blockchain/IProvider";
import {
  Address,
  Hash,
  Block,
  TransactionReceipt,
  TransactionRequest,
  TransactionSubmission,
} from "../../../../core/types";
import { mapViemBlockToCoreBlock, mapViemReceiptToCoreReceipt, mapViemTransactionToCoreSubmission } from "../mappers";

export class ViemProvider implements IProvider {
  constructor(
    protected readonly client: PublicClient,
    protected readonly logger: ILogger,
  ) {}

  public async getTransactionCount(address: Address, blockTag: BlockTag): Promise<number> {
    return this.client.getTransactionCount({
      address,
      blockTag,
    });
  }

  public async getBlockNumber(): Promise<number> {
    const blockNumber = await this.client.getBlockNumber();
    return Number(blockNumber);
  }

  public async getTransactionReceipt(txHash: Hash): Promise<TransactionReceipt | null> {
    try {
      const receipt = await this.client.getTransactionReceipt({ hash: txHash });
      return mapViemReceiptToCoreReceipt(receipt);
    } catch (error) {
      this.logFetchError("Failed to fetch transaction receipt.", { claimTxHash: txHash }, error);
      return null;
    }
  }

  public async getBlock(blockNumber: BlockNumber | BlockTag): Promise<Block | null> {
    try {
      let block;
      if (typeof blockNumber === "string") {
        block = await this.client.getBlock({ blockTag: blockNumber });
      } else {
        block = await this.client.getBlock({ blockNumber: blockNumber });
      }
      return mapViemBlockToCoreBlock(block);
    } catch (error) {
      this.logFetchError("Failed to fetch block.", { blockNumber }, error);
      return null;
    }
  }

  public async estimateGas(transactionRequest: TransactionRequest): Promise<bigint> {
    return this.client.estimateGas({
      account: transactionRequest.from,
      to: transactionRequest.to,
      data: transactionRequest.data,
      value: transactionRequest.value,
      gas: transactionRequest.gasLimit,
      maxFeePerGas: transactionRequest.maxFeePerGas,
      maxPriorityFeePerGas: transactionRequest.maxPriorityFeePerGas,
    });
  }

  public async getTransaction(transactionHash: Hash): Promise<TransactionSubmission | null> {
    try {
      const tx = await this.client.getTransaction({ hash: transactionHash });
      return mapViemTransactionToCoreSubmission(tx);
    } catch (error) {
      this.logFetchError("Failed to fetch transaction.", { transactionHash }, error);
      return null;
    }
  }

  // Not-found is expected while a tx is in flight; anything else (RPC down, timeout) is worth seeing.
  private logFetchError(message: string, meta: Record<string, unknown>, error: unknown): void {
    const notFound =
      error instanceof TransactionReceiptNotFoundError ||
      error instanceof BlockNotFoundError ||
      error instanceof TransactionNotFoundError;
    this.logger[notFound ? "debug" : "warn"](message, { ...meta, error });
  }
}
