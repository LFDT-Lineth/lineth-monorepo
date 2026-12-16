import { Address, Hash, Block, TransactionReceipt, TransactionRequest, TransactionSubmission } from "../../types";

export interface ITransactionCountProvider {
  getTransactionCount(address: Address, blockTag: string | number | bigint): Promise<number>;
}

export interface IBlockProvider {
  getBlockNumber(): Promise<number>;
  getBlock(blockNumber: number | bigint | string): Promise<Block | null>;
}

export interface ITransactionProvider {
  getTransactionReceipt(txHash: Hash): Promise<TransactionReceipt | null>;
  getTransaction(transactionHash: Hash): Promise<TransactionSubmission | null>;
}

export interface IGasEstimator {
  estimateGas(transactionRequest: TransactionRequest): Promise<bigint>;
}

export interface IProvider extends ITransactionCountProvider, IBlockProvider, ITransactionProvider, IGasEstimator {}
