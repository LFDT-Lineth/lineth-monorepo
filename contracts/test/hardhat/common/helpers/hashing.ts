import { BytesLike, ethers } from "ethers";

import { encodeData } from "./encoding";

export const generateKeccak256BytesDirectly = (data: BytesLike) => ethers.keccak256(data);

export const generateKeccak256Hash = (str: string) => generateKeccak256(["string"], [str], true);

export const generateKeccak256 = (types: string[], values: unknown[], packed?: boolean) =>
  ethers.keccak256(encodeData(types, values, packed));

export const generateNKeccak256Hashes = (str: string, numberOfHashToGenerate: number): string[] => {
  let arr: string[] = [];
  for (let i = 1; i < numberOfHashToGenerate + 1; i++) {
    arr = [...arr, generateKeccak256(["string"], [`${str}${i}`], true)];
  }
  return arr;
};

/**
 * Expected raw storage word shared by `currentFinalizedTimestamp` (bits 0-63), `currentFinalizedL1RollingHashMessageNumber`
 * (bits 64-127) and `currentFinalizedForcedTransactionNumber` (bits 128-191), each a uint64. The top 64 bits are zero.
 */
export function packedFinalizedStateSlot(
  timestamp: bigint | number,
  messageNumber: bigint | number,
  forcedTransactionNumber: bigint | number,
): string {
  return ethers.toBeHex(
    BigInt(timestamp) | (BigInt(messageNumber) << 64n) | (BigInt(forcedTransactionNumber) << 128n),
    32,
  );
}

/** LEGACY 5-field keccak finalized state; only for zero-downtime migration (fallback) tests. */
export function calculateLastFinalizedState(
  l1RollingHashMessageNumber: bigint,
  l1RollingHash: string,
  forcedTransactionNumber: bigint,
  forcedTransactionRollingHash: string,
  finalTimestamp: bigint,
): string {
  return generateKeccak256(
    ["uint256", "bytes32", "uint256", "bytes32", "uint256"],
    [l1RollingHashMessageNumber, l1RollingHash, forcedTransactionNumber, forcedTransactionRollingHash, finalTimestamp],
  );
}

export function calculateRollingHash(existingRollingHash: string, messageHash: string) {
  return generateKeccak256(["bytes32", "bytes32"], [existingRollingHash, messageHash]);
}

export function calculateRollingHashFromCollection(existingRollingHash: string, messageHashes: string[]) {
  return messageHashes.reduce((rollingHash, hash) => calculateRollingHash(rollingHash, hash), existingRollingHash);
}
