import { AccessListEntryInput, Eip1559Transaction, ForcedTransaction } from "../types";

// eslint-disable-next-line @typescript-eslint/no-explicit-any
export function buildEip1559Transaction(data: any): Eip1559Transaction {
  const accessList: AccessListEntryInput[] = data.accessList;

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
 * Builds the ForcedTransactionGateway transaction struct. Access lists are not supported by the gateway
 * (always RLP encoded as the empty list), so any access list on the source data is dropped.
 */
// eslint-disable-next-line @typescript-eslint/no-explicit-any
export function buildForcedTransaction(data: any): ForcedTransaction {
  return {
    nonce: data.nonce,
    maxPriorityFeePerGas: data.maxPriorityFeePerGas,
    maxFeePerGas: data.maxFeePerGas,
    gasLimit: data.gas,
    to: data.to,
    value: data.value,
    input: data.input,
    yParity: data.yParity,
    r: data.r,
    s: data.s,
  };
}
