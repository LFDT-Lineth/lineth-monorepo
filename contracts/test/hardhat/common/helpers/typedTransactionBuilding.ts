import { AccessListEntryInput, Eip1559Transaction, ForcedTransaction } from "../types";

/**
 * Builds the full EIP-1559 transaction struct, including the access list. This is the struct taken by the
 * Eip1559RlpEncoder library and by the legacy (V8) ForcedTransactionGateway.
 */
// eslint-disable-next-line @typescript-eslint/no-explicit-any
export function buildEip1559Transaction(data: any): Eip1559Transaction {
  const accessList: AccessListEntryInput[] = data.accessList ?? [];

  return {
    nonce: data.nonce,
    maxPriorityFeePerGas: data.maxPriorityFeePerGas,
    maxFeePerGas: data.maxFeePerGas,
    gasLimit: data.gas,
    to: data.to,
    value: data.value,
    input: data.input,
    accessList: accessList.map(({ address, storageKeys }) => ({
      contractAddress: address,
      storageKeys,
    })),
    yParity: data.yParity,
    r: data.r,
    s: data.s,
  };
}

/**
 * Builds the (V9) ForcedTransactionGateway transaction struct. Access lists are not supported by the gateway
 * (always RLP encoded as the empty list), so any access list on the source data is dropped.
 */
// eslint-disable-next-line @typescript-eslint/no-explicit-any
export function buildForcedTransaction(data: any): ForcedTransaction {
  const transaction: Partial<Eip1559Transaction> = buildEip1559Transaction(data);
  delete transaction.accessList;
  return transaction as ForcedTransaction;
}
