/**
 * sendForcedTransaction.ts
 *
 * Submits a forced transaction to the ForcedTransactionGateway contract on L1.
 * The script automatically resolves the current LastFinalizedState ({ timestamp, messageNumber,
 * forcedTransactionNumber }, each uint64) from on-chain data and supports two modes for providing the L2
 * EIP-1559 transaction.
 *
 * Both gateway versions are supported and detected on-chain:
 *   - V9 gateway (LinethRollup 9.0+): 10-field transaction struct, gas floor read from MIN_GAS_LIMIT().
 *   - Legacy gateway (LinethRollup 8.0, the default local stack): 11-field struct carrying an (empty) access
 *     list, gas floor fixed at 21000.
 * In both cases the L2 transaction must be signed over an empty access list.
 *
 * ──────────────────────────────────────────────────────────────────────────────
 * REQUIRED ENVIRONMENT VARIABLES
 * ──────────────────────────────────────────────────────────────────────────────
 *   L1_RPC_URL                          L1 JSON-RPC endpoint
 *   PRIVATE_KEY                         Private key for the L1 sender wallet
 *   FORCED_TRANSACTION_GATEWAY_ADDRESS  Deployed ForcedTransactionGateway address
 *   LINETH_ROLLUP_ADDRESS               Deployed LinethRollup proxy address
 *
 * ──────────────────────────────────────────────────────────────────────────────
 * OPTIONAL ENVIRONMENT VARIABLES
 * ──────────────────────────────────────────────────────────────────────────────
 *   L2_PRIVATE_KEY                      Separate key for signing the L2 tx
 *                                       (defaults to PRIVATE_KEY)
 *
 * ──────────────────────────────────────────────────────────────────────────────
 * MODE A — FROM FILE  (set TX_DATA_FILE)
 * ──────────────────────────────────────────────────────────────────────────────
 *   TX_DATA_FILE          Path to a JSON file with a signed EIP-1559 transaction.
 *                         Expected fields: nonce, maxPriorityFeePerGas, maxFeePerGas,
 *                         gasLimit (or gas), to, value, input (or data),
 *                         yParity (or v), r, s
 *                         Access lists are not supported by the gateway: the transaction
 *                         must be signed over an empty access list. If the file has a
 *                         "from" field it is checked against the recovered signer.
 *
 * ──────────────────────────────────────────────────────────────────────────────
 * MODE B — FROM PARAMS  (omit TX_DATA_FILE, set the vars below)
 * ──────────────────────────────────────────────────────────────────────────────
 *   TX_TO                               Destination address on L2
 *   TX_GAS_LIMIT                        Gas limit, between the gateway's MIN_GAS_LIMIT and MAX_GAS_LIMIT.
 *                                       The minimum is set per deployment on V9 gateways (70000 on the
 *                                       local stack) and is 21000 on legacy gateways; the script reads both
 *                                       bounds from the gateway and fails early if the limit is outside them.
 *   TX_MAX_FEE_PER_GAS                  Max fee per gas (must be > 0)
 *   TX_MAX_PRIORITY_FEE_PER_GAS         Max priority fee per gas (must be <= max fee)
 *   TX_NONCE                            L2 nonce for the signer
 *   TX_VALUE                            Wei to transfer (optional, default "0")
 *   TX_DATA                             Calldata hex (optional, default "0x")
 *
 * ──────────────────────────────────────────────────────────────────────────────
 * USAGE EXAMPLES
 * ──────────────────────────────────────────────────────────────────────────────
 *
 *   # Mode B — sign a simple ETH transfer on the fly (local dev)
 *   L1_RPC_URL=http://localhost:8445 \
 *   PRIVATE_KEY=0x7c852118294e51e653712a81e05800f419141751be58f605c371e15141b007a6 \
 *   FORCED_TRANSACTION_GATEWAY_ADDRESS=0x0165878A594ca255338adfa4d48449f69242Eb8F \
 *   LINETH_ROLLUP_ADDRESS=0xDc64a140Aa3E981100a9becA4E685f962f0cF6C9 \
 *   TX_TO=0x70997970C51812dc3A010C7d01b50e0d17dc79C8 \
 *   TX_GAS_LIMIT=70000 \
 *   TX_MAX_FEE_PER_GAS=1000000000 \
 *   TX_MAX_PRIORITY_FEE_PER_GAS=100000000 \
 *   TX_NONCE=0 \
 *   npx ts-node scripts/operational/forcedTransactions/sendForcedTransaction.ts
 *
 *   # Mode A — submit a pre-signed transaction from a JSON file
 *   L1_RPC_URL=http://localhost:8445 \
 *   PRIVATE_KEY=0x7c852118294e51e653712a81e05800f419141751be58f605c371e15141b007a6 \
 *   FORCED_TRANSACTION_GATEWAY_ADDRESS=0x0165878A594ca255338adfa4d48449f69242Eb8F \
 *   LINETH_ROLLUP_ADDRESS=0xDc64a140Aa3E981100a9becA4E685f962f0cF6C9 \
 *   TX_DATA_FILE=./my-signed-tx.json \
 *   npx ts-node scripts/operational/forcedTransactions/sendForcedTransaction.ts
 */

import * as dotenv from "dotenv";
import { ethers } from "ethers";
import fs from "fs";
import path from "path";

import { getRequiredEnvVar } from "../../../common/helpers/environment";
import { abi as LinethRollupV8Abi } from "../../../local-deployments-artifacts/dynamic-artifacts/LinethRollupV8.json";
import { abi as ForcedTransactionGatewayAbi } from "../../../local-deployments-artifacts/static-artifacts/ForcedTransactionGateway.json";
import { abi as LegacyForcedTransactionGatewayAbi } from "../../../local-deployments-artifacts/static-artifacts/ForcedTransactionGatewayMimc.json";

dotenv.config();

// The legacy (LinethRollup 8.0) rollup is driven through the V8 ABI: it stores the finalized state as a hash
// (currentFinalizedState) and getRequiredForcedTransactionFields() takes no arguments.
// The current (9.0+) rollup stores the state in three uint64 getters and validates the state tuple itself in
// getRequiredForcedTransactionFields(timestamp, messageNumber, forcedTransactionNumber), reverting with
// FinalizationStateIncorrect if it is not the current one. The events used here (FinalizedStateUpdated,
// ForcedTransactionAdded) and currentL2BlockNumber are identical in both, so the V8 ABI is also used for those.
const CurrentRollupAbi = [
  "function currentFinalizedTimestamp() view returns (uint64)",
  "function currentFinalizedL1RollingHashMessageNumber() view returns (uint64)",
  "function currentFinalizedForcedTransactionNumber() view returns (uint64)",
  "function getRequiredForcedTransactionFields(uint64 lastFinalizedTimestamp, uint64 lastFinalizedL1RollingHashMessageNumber, uint64 lastFinalizedForcedTransactionNumber) view returns (bytes32 previousForcedTransactionRollingHash, uint256 previousForcedTransactionBlockDeadline, uint256 currentFinalizedL2BlockNumber, uint256 forcedTransactionFeeAmount)",
  "function currentL2BlockNumber() view returns (uint256)",
];

// The gas floor hardcoded in the legacy (LinethRollup 8.0) ForcedTransactionGateway.
const LEGACY_GATEWAY_MIN_GAS_LIMIT = 21000n;

// Default finalized state used on fresh deployments (genesis).
// This timestamp is specific to the local dev stack. Real-world deployments
// will have a different genesis timestamp — always verify against the chain's
// genesis configuration file before using this value.
const DEFAULT_LAST_FINALIZED_TIMESTAMP = 1770394477n;
const DEFAULT_FINALIZED_STATE = {
  timestamp: DEFAULT_LAST_FINALIZED_TIMESTAMP,
  messageNumber: 0n,
  forcedTransactionNumber: 0n,
};

type LastFinalizedState = {
  timestamp: bigint;
  messageNumber: bigint;
  forcedTransactionNumber: bigint;
};

// The frozen legacy gateway (LinethRollup 8.0) still takes the 5-field state, whose hash the rollup stores.
type LegacyLastFinalizedState = LastFinalizedState & {
  messageRollingHash: string;
  forcedTransactionRollingHash: string;
};

type Eip1559TransactionStruct = {
  nonce: bigint;
  maxPriorityFeePerGas: bigint;
  maxFeePerGas: bigint;
  gasLimit: bigint;
  to: string;
  value: bigint;
  input: string;
  yParity: number;
  r: bigint;
  s: bigint;
};

type GatewayInfo = {
  gateway: ethers.Contract;
  isLegacy: boolean;
  minGasLimit: bigint;
  maxGasLimit: bigint;
  maxInputLength: bigint;
};

/**
 * Detects which ForcedTransactionGateway version is deployed and reads its limits.
 * Only the V9 gateway exposes MIN_GAS_LIMIT(); the legacy gateway reverts on that selector.
 */
async function resolveGateway(gatewayAddress: string, l1Wallet: ethers.Wallet): Promise<GatewayInfo> {
  if ((await l1Wallet.provider!.getCode(gatewayAddress)) === "0x") {
    throw new Error(`No contract deployed at FORCED_TRANSACTION_GATEWAY_ADDRESS=${gatewayAddress}.`);
  }

  const v9Gateway = new ethers.Contract(gatewayAddress, ForcedTransactionGatewayAbi, l1Wallet);

  let minGasLimit: bigint;
  let isLegacy = false;
  try {
    minGasLimit = await v9Gateway.MIN_GAS_LIMIT();
  } catch (error) {
    if (!ethers.isCallException(error)) {
      throw error;
    }
    isLegacy = true;
    minGasLimit = LEGACY_GATEWAY_MIN_GAS_LIMIT;
  }

  const gateway = isLegacy
    ? new ethers.Contract(gatewayAddress, LegacyForcedTransactionGatewayAbi, l1Wallet)
    : v9Gateway;
  const [maxGasLimit, maxInputLength]: [bigint, bigint] = await Promise.all([
    gateway.MAX_GAS_LIMIT(),
    gateway.MAX_INPUT_LENGTH_LIMIT(),
  ]);

  return { gateway, isLegacy, minGasLimit, maxGasLimit, maxInputLength };
}

/**
 * Fails early, with the gateway's actual limits, instead of letting the submission revert on-chain.
 */
function assertWithinGatewayLimits(tx: Eip1559TransactionStruct, info: GatewayInfo) {
  if (tx.gasLimit < info.minGasLimit || tx.gasLimit > info.maxGasLimit) {
    throw new Error(
      `gasLimit ${tx.gasLimit} is outside the gateway limits (MIN_GAS_LIMIT=${info.minGasLimit}, MAX_GAS_LIMIT=${info.maxGasLimit}).`,
    );
  }

  const inputLength = BigInt(ethers.dataLength(tx.input));
  if (inputLength > info.maxInputLength) {
    throw new Error(`Input length ${inputLength} exceeds the gateway MAX_INPUT_LENGTH_LIMIT=${info.maxInputLength}.`);
  }
}

/**
 * Recovers the L2 signer exactly as the gateway does: over the transaction encoded with an empty access list.
 */
function recoverSigner(tx: Eip1559TransactionStruct, chainId: bigint): string {
  let from: string | null;
  try {
    from = ethers.Transaction.from({
      type: 2,
      chainId,
      nonce: Number(tx.nonce),
      maxPriorityFeePerGas: tx.maxPriorityFeePerGas,
      maxFeePerGas: tx.maxFeePerGas,
      gasLimit: tx.gasLimit,
      to: tx.to === ethers.ZeroAddress ? null : tx.to,
      value: tx.value,
      data: tx.input,
      accessList: [],
      signature: ethers.Signature.from({
        r: ethers.toBeHex(tx.r, 32),
        s: ethers.toBeHex(tx.s, 32),
        yParity: tx.yParity as 0 | 1,
      }),
    }).from;
  } catch (error) {
    throw new Error(`The transaction signature (r, s, yParity) is not a valid signature: ${(error as Error).message}`);
  }

  if (!from) {
    throw new Error("Failed to recover the L2 signer from the transaction signature.");
  }
  return from;
}

/**
 * Computes the legacy finalized state hash identical to FinalizedStateHashing._computeLastFinalizedState in
 * Solidity. Only used for the legacy (LinethRollup 8.0) gateway and rollup.
 */
function computeLegacyFinalizedStateHash(state: LegacyLastFinalizedState): string {
  return ethers.keccak256(
    ethers.AbiCoder.defaultAbiCoder().encode(
      ["uint256", "bytes32", "uint256", "bytes32", "uint256"],
      [
        state.messageNumber,
        state.messageRollingHash,
        state.forcedTransactionNumber,
        state.forcedTransactionRollingHash,
        state.timestamp,
      ],
    ),
  );
}

async function toLegacyState(rollup: ethers.Contract, state: LastFinalizedState): Promise<LegacyLastFinalizedState> {
  const [messageRollingHash, forcedTransactionRollingHash]: [string, string] = await Promise.all([
    rollup.rollingHashes(state.messageNumber),
    rollup.forcedTransactionRollingHashes(state.forcedTransactionNumber),
  ]);
  return { ...state, messageRollingHash, forcedTransactionRollingHash };
}

/**
 * Reads the latest FinalizedStateUpdated event (emitted for the current L2 block number) as a candidate state.
 */
async function readLastFinalizedStateFromEvent(
  rollup: ethers.Contract,
  provider: ethers.JsonRpcProvider,
): Promise<LastFinalizedState> {
  const currentL2BlockNumber: bigint = await rollup.currentL2BlockNumber();
  console.log(`currentL2BlockNumber: ${currentL2BlockNumber}`);

  const eventSignature = "FinalizedStateUpdated(uint256,uint256,uint256,uint256)";
  const eventTopic = ethers.id(eventSignature);
  const blockNumberTopic = ethers.AbiCoder.defaultAbiCoder().encode(["uint256"], [currentL2BlockNumber]);

  const logs = await provider.getLogs({
    address: await rollup.getAddress(),
    topics: [eventTopic, blockNumberTopic],
    fromBlock: 0,
    toBlock: "latest",
  });

  if (logs.length === 0) {
    throw new Error(
      `No FinalizedStateUpdated event found for blockNumber=${currentL2BlockNumber}. ` +
        `Cannot reconstruct the last finalized state.`,
    );
  }

  const latestLog = logs[logs.length - 1];
  const iface = new ethers.Interface(LinethRollupV8Abi);
  const parsed = iface.parseLog({ topics: latestLog.topics as string[], data: latestLog.data });

  if (!parsed) {
    throw new Error("Failed to parse FinalizedStateUpdated event.");
  }

  const timestamp: bigint = parsed.args.timestamp;
  const messageNumber: bigint = parsed.args.messageNumber;
  const forcedTransactionNumber: bigint = parsed.args.forcedTransactionNumber;

  console.log(
    `Event data — timestamp=${timestamp}, messageNumber=${messageNumber}, forcedTransactionNumber=${forcedTransactionNumber}`,
  );
  return { timestamp, messageNumber, forcedTransactionNumber };
}

function formatState(state: LastFinalizedState): string {
  return `timestamp=${state.timestamp}, messageNumber=${state.messageNumber}, forcedTransactionNumber=${state.forcedTransactionNumber}`;
}

/**
 * Resolves the current LastFinalizedState of a legacy (LinethRollup 8.0) rollup, which stores a hash of it.
 *
 * 1. Checks if the on-chain hash matches the default (genesis) state.
 * 2. If not, reconstructs the state from the FinalizedStateUpdated event and the rollingHashes /
 *    forcedTransactionRollingHashes mappings, and validates it against the on-chain hash.
 */
async function resolveLegacyLastFinalizedState(
  rollup: ethers.Contract,
  provider: ethers.JsonRpcProvider,
): Promise<LastFinalizedState> {
  const onChainStateHash: string = await rollup.currentFinalizedState();
  console.log(`On-chain currentFinalizedState: ${onChainStateHash}`);

  const matches = async (state: LastFinalizedState) =>
    computeLegacyFinalizedStateHash(await toLegacyState(rollup, state)) === onChainStateHash;

  if (await matches(DEFAULT_FINALIZED_STATE)) {
    console.log("Finalized state matches default genesis state.");
    return { ...DEFAULT_FINALIZED_STATE };
  }

  console.log("Finalized state differs from default — reconstructing from on-chain events...");
  const reconstructed = await readLastFinalizedStateFromEvent(rollup, provider);

  if (!(await matches(reconstructed))) {
    throw new Error(
      `Reconstructed state (${formatState(reconstructed)}) does not match on-chain hash (${onChainStateHash}). ` +
        `State reconstruction failed.`,
    );
  }

  console.log("Reconstructed state validated successfully.");
  return reconstructed;
}

/**
 * Resolves the current LastFinalizedState of a current (9.0+) rollup and returns it with the forced transaction fee.
 *
 * The state is simply read from the three getters. The rollup authenticates the tuple itself, so it is validated
 * by calling getRequiredForcedTransactionFields. Until the first finalization after an in-place upgrade the slot
 * still holds the legacy hash and the getters return meaningless fragments of it (the rollup rejects those); the
 * script then reconstructs the state from the FinalizedStateUpdated event, which the rollup accepts against the
 * legacy hash.
 */
async function resolveCurrentLastFinalizedState(
  rollup: ethers.Contract,
  provider: ethers.JsonRpcProvider,
): Promise<{ state: LastFinalizedState; feeAmount: bigint }> {
  const tryState = async (state: LastFinalizedState): Promise<bigint | undefined> => {
    try {
      const fields = await rollup.getRequiredForcedTransactionFields(
        state.timestamp,
        state.messageNumber,
        state.forcedTransactionNumber,
      );
      return fields.forcedTransactionFeeAmount;
    } catch (error) {
      if (ethers.isCallException(error)) {
        return undefined;
      }
      throw error;
    }
  };

  const [timestamp, messageNumber, forcedTransactionNumber]: [bigint, bigint, bigint] = await Promise.all([
    rollup.currentFinalizedTimestamp(),
    rollup.currentFinalizedL1RollingHashMessageNumber(),
    rollup.currentFinalizedForcedTransactionNumber(),
  ]);
  const fromGetters: LastFinalizedState = { timestamp, messageNumber, forcedTransactionNumber };
  console.log(`On-chain finalized state getters — ${formatState(fromGetters)}`);

  const feeFromGetters = await tryState(fromGetters);
  if (feeFromGetters !== undefined) {
    return { state: fromGetters, feeAmount: feeFromGetters };
  }

  console.log(
    "Rollup rejected the getter values (slot may still hold the legacy hash) — reconstructing from on-chain events...",
  );
  const reconstructed = await readLastFinalizedStateFromEvent(rollup, provider);
  const feeFromEvent = await tryState(reconstructed);
  if (feeFromEvent === undefined) {
    throw new Error(`The rollup rejected the reconstructed last finalized state (${formatState(reconstructed)}).`);
  }
  console.log("Reconstructed state validated successfully.");
  return { state: reconstructed, feeAmount: feeFromEvent };
}

/**
 * Builds an Eip1559TransactionStruct from a JSON file.
 * Expects the file to contain a signed EIP-1559 transaction object.
 */
function buildTransactionFromFile(filePath: string, chainId: bigint): Eip1559TransactionStruct {
  const absolutePath = path.resolve(filePath);
  console.log(`Reading transaction data from: ${absolutePath}`);

  const raw = JSON.parse(fs.readFileSync(absolutePath, "utf-8"));

  // Anything other than an absent or empty access list is rejected: the gateway always encodes an empty one,
  // so a signature made over any other value recovers an unrelated signer.
  const hasEmptyAccessList = raw.accessList == null || (Array.isArray(raw.accessList) && raw.accessList.length === 0);
  if (!hasEmptyAccessList) {
    throw new Error(
      "Access lists are not supported by the ForcedTransactionGateway. Sign the transaction over an empty access list.",
    );
  }

  const transaction: Eip1559TransactionStruct = {
    nonce: BigInt(raw.nonce),
    maxPriorityFeePerGas: BigInt(raw.maxPriorityFeePerGas),
    maxFeePerGas: BigInt(raw.maxFeePerGas),
    gasLimit: BigInt(raw.gasLimit ?? raw.gas),
    to: raw.to,
    value: BigInt(raw.value ?? 0),
    input: raw.input ?? raw.data ?? "0x",
    yParity: Number(raw.yParity ?? raw.v),
    r: BigInt(raw.r),
    s: BigInt(raw.s),
  };

  // The gateway cannot tell a wrongly-signed transaction from a valid one: it would take the fee and store the
  // transaction under whatever address the signature recovers to. Catch that here when the file names its sender.
  if (raw.from != null) {
    const recovered = recoverSigner(transaction, chainId);
    if (recovered !== ethers.getAddress(raw.from)) {
      throw new Error(
        `The signature recovers to ${recovered}, not the file's "from" ${raw.from}. Check that the transaction was ` +
          `signed for chainId=${chainId} over an empty access list.`,
      );
    }
  }

  return transaction;
}

/**
 * Builds an Eip1559TransactionStruct by signing a transaction with the provided wallet.
 */
async function buildTransactionFromParams(wallet: ethers.Wallet, chainId: bigint): Promise<Eip1559TransactionStruct> {
  const to = getRequiredEnvVar("TX_TO");
  const gasLimit = BigInt(getRequiredEnvVar("TX_GAS_LIMIT"));
  const maxFeePerGas = BigInt(getRequiredEnvVar("TX_MAX_FEE_PER_GAS"));
  const maxPriorityFeePerGas = BigInt(getRequiredEnvVar("TX_MAX_PRIORITY_FEE_PER_GAS"));
  const nonce = BigInt(getRequiredEnvVar("TX_NONCE"));
  const data = process.env.TX_DATA ?? "0x";
  const value = BigInt(process.env.TX_VALUE ?? "0");

  console.log(
    `Signing L2 transaction — to=${to}, nonce=${nonce}, gasLimit=${gasLimit}, maxFeePerGas=${maxFeePerGas}, maxPriorityFeePerGas=${maxPriorityFeePerGas}, value=${value}, data=${data}, chainId=${chainId}`,
  );

  const tx: ethers.TransactionLike = {
    type: 2,
    chainId,
    nonce: Number(nonce),
    maxPriorityFeePerGas,
    maxFeePerGas,
    gasLimit,
    to,
    value,
    data,
    accessList: [],
  };

  const signedTxHex = await wallet.signTransaction(tx);
  const parsed = ethers.Transaction.from(signedTxHex);

  if (!parsed.signature) {
    throw new Error("Failed to extract signature from signed transaction.");
  }

  return {
    nonce: BigInt(parsed.nonce),
    maxPriorityFeePerGas: parsed.maxPriorityFeePerGas!,
    maxFeePerGas: parsed.maxFeePerGas!,
    gasLimit: BigInt(parsed.gasLimit),
    to: parsed.to!,
    value: parsed.value,
    input: parsed.data,
    yParity: parsed.signature.yParity,
    r: BigInt(parsed.signature.r),
    s: BigInt(parsed.signature.s),
  };
}

async function main() {
  // --- Configuration ---
  const l1RpcUrl = getRequiredEnvVar("L1_RPC_URL");
  const privateKey = getRequiredEnvVar("PRIVATE_KEY");
  const gatewayAddress = getRequiredEnvVar("FORCED_TRANSACTION_GATEWAY_ADDRESS");
  const rollupAddress = getRequiredEnvVar("LINETH_ROLLUP_ADDRESS");

  const l2PrivateKey = process.env.L2_PRIVATE_KEY ?? privateKey;
  const txDataFile = process.env.TX_DATA_FILE;

  // --- Provider & Wallets ---
  const provider = new ethers.JsonRpcProvider(l1RpcUrl);
  const { chainId } = await provider.getNetwork();
  const l1Wallet = new ethers.Wallet(privateKey, provider);
  console.log(`Connected — l1RpcUrl=${l1RpcUrl}, chainId=${chainId}, l1Sender=${l1Wallet.address}`);

  // --- Contract Instances ---
  const rollup = new ethers.Contract(rollupAddress, LinethRollupV8Abi, l1Wallet);
  // The same rollup address through the current (9.0+) ABI, used when the gateway is not the legacy one.
  const currentRollup = new ethers.Contract(rollupAddress, CurrentRollupAbi, l1Wallet);
  const gatewayInfo = await resolveGateway(gatewayAddress, l1Wallet);
  const { gateway } = gatewayInfo;
  console.log(
    `Gateway — version=${gatewayInfo.isLegacy ? "legacy (LinethRollup 8.0)" : "V9"}, minGasLimit=${gatewayInfo.minGasLimit}, maxGasLimit=${gatewayInfo.maxGasLimit}, maxInputLength=${gatewayInfo.maxInputLength}`,
  );

  // --- Resolve Last Finalized State ---
  console.log("\n--- Resolving last finalized state ---");
  let lastFinalizedState: LastFinalizedState;
  let feeAmount: bigint;
  if (gatewayInfo.isLegacy) {
    lastFinalizedState = await resolveLegacyLastFinalizedState(rollup, provider);
    [, , , , feeAmount] = await rollup.getRequiredForcedTransactionFields();
  } else {
    ({ state: lastFinalizedState, feeAmount } = await resolveCurrentLastFinalizedState(currentRollup, provider));
  }
  console.log(`Last finalized state — ${formatState(lastFinalizedState)}`);

  // --- Build EIP-1559 Transaction ---
  console.log("\n--- Building EIP-1559 transaction ---");
  let forcedTransaction: Eip1559TransactionStruct;
  const destinationChainId: bigint = await gateway.DESTINATION_CHAIN_ID();

  if (txDataFile) {
    forcedTransaction = buildTransactionFromFile(txDataFile, destinationChainId);
  } else {
    const l2Wallet = new ethers.Wallet(l2PrivateKey);
    console.log(`Building from params — destinationChainId=${destinationChainId}, l2Signer=${l2Wallet.address}`);

    forcedTransaction = await buildTransactionFromParams(l2Wallet, destinationChainId);
  }

  console.log(
    `Transaction struct — nonce=${forcedTransaction.nonce}, to=${forcedTransaction.to}, value=${forcedTransaction.value}, gasLimit=${forcedTransaction.gasLimit}, maxFeePerGas=${forcedTransaction.maxFeePerGas}, maxPriorityFeePerGas=${forcedTransaction.maxPriorityFeePerGas}, inputLength=${forcedTransaction.input.length}, yParity=${forcedTransaction.yParity}`,
  );

  assertWithinGatewayLimits(forcedTransaction, gatewayInfo);
  console.log(`Recovered L2 signer: ${recoverSigner(forcedTransaction, destinationChainId)}`);

  // --- Read Fee & Submit ---
  console.log("\n--- Submitting forced transaction ---");

  // get1559Fees uses truthiness checks, so 0n values are omitted.
  // Query fee data directly to handle zero priority fees on local chains.
  const {
    maxFeePerGas: l1MaxFee,
    maxPriorityFeePerGas: l1PriorityFee,
    gasPrice: l1GasPrice,
  } = await provider.getFeeData();

  // Prefer EIP-1559 fields; only fall back to gasPrice for legacy chains
  const l1GasOverrides =
    l1MaxFee != null && l1PriorityFee != null
      ? { maxFeePerGas: l1MaxFee * 2n, maxPriorityFeePerGas: l1PriorityFee == 0n ? l1MaxFee * 2n : l1PriorityFee * 2n }
      : { gasPrice: l1GasPrice };

  console.log(
    `forcedTransactionFee=${feeAmount}, l1MaxFeePerGas=${l1GasOverrides.maxFeePerGas}, l1MaxPriorityFeePerGas=${l1GasOverrides.maxPriorityFeePerGas}, l1GasPrice=${l1GasPrice}, gasPrice=${l1GasOverrides.gasPrice}`,
  );

  // The legacy gateway's struct carries the access list, which must be empty to match the signature.
  const gatewayTransaction = gatewayInfo.isLegacy ? { ...forcedTransaction, accessList: [] } : forcedTransaction;

  const gatewayLastFinalizedState = gatewayInfo.isLegacy
    ? await toLegacyState(rollup, lastFinalizedState)
    : lastFinalizedState;

  const tx = await gateway.submitForcedTransaction(gatewayTransaction, gatewayLastFinalizedState, {
    value: feeAmount,
    ...l1GasOverrides,
  });

  console.log(`Transaction submitted — txHash=${tx.hash}`);
  console.log("Waiting for confirmation...");

  const receipt = await tx.wait();
  console.log(`Transaction confirmed — block=${receipt!.blockNumber}, gasUsed=${receipt!.gasUsed}`);

  // Decode ForcedTransactionAdded events from the rollup
  const rollupInterface = new ethers.Interface(LinethRollupV8Abi);
  for (const log of receipt!.logs) {
    try {
      const parsed = rollupInterface.parseLog({ topics: log.topics as string[], data: log.data });
      if (parsed && parsed.name === "ForcedTransactionAdded") {
        console.log(
          `ForcedTransactionAdded — forcedTransactionNumber=${parsed.args.forcedTransactionNumber}, from=${parsed.args.from}, blockNumberDeadline=${parsed.args.blockNumberDeadline}, forcedTransactionRollingHash=${parsed.args.forcedTransactionRollingHash}, rlpEncodedSignedTransaction=${parsed.args.rlpEncodedSignedTransaction}`,
        );
      }
    } catch {
      // Skip logs from other contracts
    }
  }

  console.log("\nDone.");
}

main().catch((error) => {
  console.error(error);
  process.exit(1);
});
