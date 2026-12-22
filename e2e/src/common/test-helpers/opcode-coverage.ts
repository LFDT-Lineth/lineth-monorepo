import {
  type Abi,
  type Address,
  type Hash,
  type Hex,
  type PrivateKeyAccount,
  type PublicClient,
  type TransactionReceipt,
  type WalletClient,
  encodeDeployData,
  getAddress,
  isAddress,
} from "viem";

import {
  OpcodeOsakaTesterAbiBytecode,
  OpcodeTesterAbi,
  OpcodeTesterAbiBytecode,
  YulBasedOpcodeTestingAbiBytecode,
} from "../../generated";
import { estimateLineaGas, sendTransactionWithRetry } from "../utils";

/**
 * The 150 opcodes of the Osaka fork, as debug_traceTransaction names them.
 * 0x44 is named PREVRANDAO since the Merge; see normalizeOpcodeName for the aliases some clients still use.
 */
export const OSAKA_OPCODES: readonly string[] = [
  // 0x00 - 0x0B
  "STOP", "ADD", "MUL", "SUB", "DIV", "SDIV", "MOD", "SMOD", "ADDMOD", "MULMOD", "EXP", "SIGNEXTEND",
  // 0x10 - 0x1E
  "LT", "GT", "SLT", "SGT", "EQ", "ISZERO", "AND", "OR", "XOR", "NOT", "BYTE", "SHL", "SHR", "SAR", "CLZ",
  // 0x20
  "KECCAK256",
  // 0x30 - 0x3F
  "ADDRESS", "BALANCE", "ORIGIN", "CALLER", "CALLVALUE", "CALLDATALOAD", "CALLDATASIZE", "CALLDATACOPY",
  "CODESIZE", "CODECOPY", "GASPRICE", "EXTCODESIZE", "EXTCODECOPY", "RETURNDATASIZE", "RETURNDATACOPY", "EXTCODEHASH",
  // 0x40 - 0x4A
  "BLOCKHASH", "COINBASE", "TIMESTAMP", "NUMBER", "PREVRANDAO", "GASLIMIT", "CHAINID", "SELFBALANCE", "BASEFEE",
  "BLOBHASH", "BLOBBASEFEE",
  // 0x50 - 0x5F
  "POP", "MLOAD", "MSTORE", "MSTORE8", "SLOAD", "SSTORE", "JUMP", "JUMPI", "PC", "MSIZE", "GAS", "JUMPDEST",
  "TLOAD", "TSTORE", "MCOPY", "PUSH0",
  // 0x60 - 0x9F
  ...Array.from({ length: 32 }, (_, i) => `PUSH${i + 1}`),
  ...Array.from({ length: 16 }, (_, i) => `DUP${i + 1}`),
  ...Array.from({ length: 16 }, (_, i) => `SWAP${i + 1}`),
  // 0xA0 - 0xA4
  "LOG0", "LOG1", "LOG2", "LOG3", "LOG4",
  // 0xF0 - 0xFF
  "CREATE", "CALL", "CALLCODE", "RETURN", "DELEGATECALL", "CREATE2", "STATICCALL", "REVERT", "INVALID", "SELFDESTRUCT",
]; // prettier-ignore

/** The precompiles of the Osaka fork: 0x01 - 0x11 and P256VERIFY (0x100). */
export const OSAKA_PRECOMPILES: readonly bigint[] = [...Array.from({ length: 0x11 }, (_, i) => BigInt(i + 1)), 0x100n];

/** The precompiles the zkEVM stack rejects: RIPEMD-160 (0x03) and BLAKE2f (0x09). */
export const ZKEVM_EXCLUDED_PRECOMPILES: readonly bigint[] = [0x03n, 0x09n];

const OPCODE_ALIASES: Record<string, string> = {
  SHA3: "KECCAK256",
  DIFFICULTY: "PREVRANDAO",
};

const CALL_OPCODES = new Set(["CALL", "CALLCODE", "DELEGATECALL", "STATICCALL"]);

type StructLog = {
  op: string;
  stack?: Hex[];
};

type DebugTraceTransactionRpc = {
  Method: "debug_traceTransaction";
  Parameters: [Hash, { disableStack?: boolean; disableMemory?: boolean; disableStorage?: boolean }];
  ReturnType: { structLogs: StructLog[] };
};

export type OpcodeCoverage = {
  executedOpcodes: Set<string>;
  calledPrecompiles: Set<bigint>;
};

export function normalizeOpcodeName(op: string): string {
  const upper = op.toUpperCase();
  return OPCODE_ALIASES[upper] ?? upper;
}

/**
 * Traces the transactions with debug_traceTransaction (struct logs, with the stack, without memory or storage) and
 * returns the opcodes they executed and the precompiles they called with CALL, CALLCODE, DELEGATECALL or STATICCALL.
 * The call target is the second item from the top of the stack, which is the last item of the struct log stack.
 */
export async function traceOpcodeCoverage(client: PublicClient, txHashes: readonly Hash[]): Promise<OpcodeCoverage> {
  const precompiles = new Set(OSAKA_PRECOMPILES);
  const coverage: OpcodeCoverage = { executedOpcodes: new Set(), calledPrecompiles: new Set() };

  for (const hash of txHashes) {
    const { structLogs } = await (
      client as unknown as PublicClient<never, never, never, [DebugTraceTransactionRpc]>
    ).request({
      method: "debug_traceTransaction",
      params: [hash, { disableStack: false, disableMemory: true, disableStorage: true }],
    });

    logger.debug(`Traced transaction. hash=${hash} steps=${structLogs.length}`);

    for (const { op, stack } of structLogs) {
      const opcode = normalizeOpcodeName(op);
      coverage.executedOpcodes.add(opcode);

      if (CALL_OPCODES.has(opcode) && stack && stack.length >= 2) {
        const target = BigInt(stack[stack.length - 2]);
        if (precompiles.has(target)) {
          coverage.calledPrecompiles.add(target);
        }
      }
    }
  }

  return coverage;
}

/** Returns the Osaka opcodes and precompiles that the coverage misses. */
export function getMissingOsakaCoverage(coverage: OpcodeCoverage): {
  missingOpcodes: string[];
  missingPrecompiles: string[];
} {
  return {
    missingOpcodes: OSAKA_OPCODES.filter((opcode) => !coverage.executedOpcodes.has(opcode)),
    missingPrecompiles: OSAKA_PRECOMPILES.filter((address) => !coverage.calledPrecompiles.has(address)).map(
      (address) => `0x${address.toString(16).padStart(2, "0")}`,
    ),
  };
}

export async function deployOpcodeOsakaTester(
  l2PublicClient: PublicClient,
  deployerWalletClient: WalletClient,
  deployer: PrivateKeyAccount,
): Promise<Address> {
  return deployFromBytecode(l2PublicClient, deployerWalletClient, deployer, OpcodeOsakaTesterAbiBytecode);
}

/**
 * Deploys a YulBasedOpcodeTesting and an OpcodeTester that calls it, for the caller's use only.
 * @dev The Yul contract runs CREATE2 with block.timestamp as the salt, so a second executeAllOpcodes in the same block
 * on the same Yul contract hits an address collision, which burns the sub-call's gas and ends out of gas. A private
 * pair keeps such a test from colliding with opcodes.spec.ts, which uses the shared OpcodeTester.
 */
export async function deployIsolatedOpcodeTester(
  l2PublicClient: PublicClient,
  deployerWalletClient: WalletClient,
  deployer: PrivateKeyAccount,
): Promise<Address> {
  const yulContractAddress = await deployFromBytecode(
    l2PublicClient,
    deployerWalletClient,
    deployer,
    YulBasedOpcodeTestingAbiBytecode,
  );

  return deployFromBytecode(
    l2PublicClient,
    deployerWalletClient,
    deployer,
    encodeDeployData({ abi: OpcodeTesterAbi, bytecode: OpcodeTesterAbiBytecode, args: [yulContractAddress] }),
  );
}

async function deployFromBytecode(
  l2PublicClient: PublicClient,
  deployerWalletClient: WalletClient,
  deployer: PrivateKeyAccount,
  data: Hex,
): Promise<Address> {
  const nonce = await l2PublicClient.getTransactionCount({ address: deployer.address });
  const deployEstimate = await estimateLineaGas(l2PublicClient, { account: deployer, data });

  const { receipt } = await sendTransactionWithRetry(l2PublicClient, (fees) =>
    deployerWalletClient.sendTransaction({
      account: deployer,
      chain: deployerWalletClient.chain,
      data,
      nonce,
      ...deployEstimate,
      ...fees,
    }),
  );

  if (receipt.status !== "success" || !receipt.contractAddress || !isAddress(receipt.contractAddress)) {
    throw new Error(`deployFromBytecode: deploy failed status=${receipt.status}`);
  }

  return getAddress(receipt.contractAddress);
}

/** Sends a contract call with Linea gas estimation and the e2e fee retry, and returns the hash and receipt. */
export async function sendContractCall(
  l2PublicClient: PublicClient,
  walletClient: WalletClient,
  account: PrivateKeyAccount,
  to: Address,
  data: Hex,
  abi?: Abi,
): Promise<{ hash: Hash; receipt: TransactionReceipt }> {
  const estimate = await estimateLineaGas(l2PublicClient, { account, to, data });
  const nonce = await l2PublicClient.getTransactionCount({ address: account.address });

  return sendTransactionWithRetry(
    l2PublicClient,
    (fees) =>
      walletClient.sendTransaction({
        account,
        chain: walletClient.chain,
        to,
        data,
        nonce,
        ...estimate,
        ...fees,
      }),
    abi ? { abi } : {},
  );
}
