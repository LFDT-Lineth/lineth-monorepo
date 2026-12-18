import { Message } from "../../entities/Message";
import { Address, TransactionReceipt } from "../../types";

export interface ITransactionLifecycleManager {
  retryWithBump(message: Message): Promise<TransactionReceipt | null>;
  cancelAndResetMessage(message: Message): Promise<TransactionReceipt | null>;
}

export type TransactionLifecycleConfig = {
  signerAddress: Address;
  receiptPollingTimeout: number;
  receiptPollingInterval: number;
};
