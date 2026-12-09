import { compileExpression, useDotAccessOperator } from "filtrex";
import { isAddress, parseAbi } from "viem";
import { isHex, size } from "viem/utils";
import { z } from "zod";

import {
  DEFAULT_API_PORT,
  DEFAULT_CALLDATA_ENABLED,
  DEFAULT_DB_CLEANER_ENABLED,
  DEFAULT_DB_CLEANING_INTERVAL,
  DEFAULT_DB_DAYS_BEFORE_NOW_TO_DELETE,
  DEFAULT_ENABLE_LINEA_ESTIMATE_GAS,
  DEFAULT_ENABLE_POSTMAN_SPONSORING,
  DEFAULT_ENFORCE_MAX_GAS_FEE,
  DEFAULT_EOA_ENABLED,
  DEFAULT_GAS_ESTIMATION_PERCENTILE,
  DEFAULT_INITIAL_FROM_BLOCK,
  DEFAULT_L2_MESSAGE_TREE_DEPTH,
  DEFAULT_LISTENER_BLOCK_CONFIRMATIONS,
  DEFAULT_LISTENER_INTERVAL,
  DEFAULT_MAX_BLOCKS_TO_FETCH_LOGS,
  DEFAULT_MAX_BUMPS_PER_CYCLE,
  DEFAULT_MAX_CLAIM_GAS_LIMIT,
  DEFAULT_MAX_FEE_PER_GAS_CAP,
  DEFAULT_MAX_FETCH_MESSAGES_FROM_DB,
  DEFAULT_MAX_NONCE_DIFF,
  DEFAULT_MAX_NUMBER_OF_RETRIES,
  DEFAULT_MAX_POSTMAN_SPONSOR_GAS_LIMIT,
  DEFAULT_MAX_RETRY_CYCLES,
  DEFAULT_MESSAGE_SUBMISSION_TIMEOUT,
  DEFAULT_PROFIT_MARGIN,
  DEFAULT_RETRY_DELAY_IN_SECONDS,
} from "../../../../core/constants";

import type { Address } from "../../../../core/types/primitives";

const hexString = z
  .string()
  .regex(/^0x[0-9a-fA-F]+$/, "Must be a hex string starting with 0x")
  .describe("Hex string starting with 0x") as z.ZodType<`0x${string}`>;

const privateKeySchema = z
  .custom<`0x${string}`>((val) => {
    return isHex(val) && size(val) === 32;
  }, "Invalid private key")
  .describe("Hex-encoded 32-byte private key used to sign transactions");

const ethAddress = z
  .string()
  .regex(/^0x[0-9a-fA-F]{40}$/, "Must be a valid Ethereum address")
  .describe("Ethereum address (0x-prefixed, 20 bytes)") as z.ZodType<Address>;

export function isFunctionInterfaceValid(functionInterface: string): boolean {
  try {
    const abi = parseAbi([functionInterface] as readonly string[]);
    return (abi as unknown[]).length !== 0;
  } catch {
    return false;
  }
}

export function isValidFiltrexExpression(expression: string): boolean {
  try {
    compileExpression(expression, { customProp: useDotAccessOperator });
    return true;
  } catch {
    return false;
  }
}

// Filter addresses also get viem's mixed-case checksum check, as they did before it moved into the schema.
const filterAddress = ethAddress.refine((value) => isAddress(value), "Invalid address checksum");

const web3SignerTlsConfigSchema = z.object({
  keyStorePath: z.string().min(1).describe("Path to the PKCS12 client keystore used for mTLS with Web3Signer"),
  keyStorePassword: z.string().min(1).describe("Password for the Web3Signer client keystore"),
  trustStorePath: z.string().min(1).describe("Path to the PKCS12 truststore used to verify the Web3Signer server"),
  trustStorePassword: z.string().min(1).describe("Password for the Web3Signer truststore"),
});

const signerConfigSchema = z.discriminatedUnion("type", [
  z.object({
    type: z.literal("private-key").describe('Signer type: local private key ("private-key")'),
    privateKey: privateKeySchema,
  }),
  z.object({
    type: z.literal("web3signer").describe('Signer type: remote Web3Signer ("web3signer")'),
    endpoint: z.string().min(1).describe("Web3Signer HTTP(S) endpoint URL"),
    publicKey: hexString.describe("Public key of the Web3Signer signing account"),
    tls: web3SignerTlsConfigSchema.optional().describe("Optional mTLS settings for connecting to Web3Signer"),
  }),
  z.object({
    type: z.literal("aws-kms").describe('Signer type: AWS KMS ("aws-kms")'),
    kmsKeyId: z.string().min(1).describe("AWS KMS key ID or ARN used for signing"),
    region: z.string().min(1).optional().describe("AWS region of the KMS key (falls back to default SDK region)"),
  }),
]);

const calldataFilterSchema = z.object({
  criteriaExpression: z
    .string()
    .min(1)
    .refine(isValidFiltrexExpression, "Invalid filtrex expression")
    .describe("Filtrex expression used to filter MessageSent events by decoded calldata"),
  calldataFunctionInterface: z
    .string()
    .min(1)
    .refine(isFunctionInterfaceValid, "Invalid Solidity function interface")
    .describe(
      'Solidity function interface used to decode calldata (e.g. "function transfer(address to, uint256 amount)")',
    ),
});

const eventFiltersSchema = z.object({
  fromAddressFilter: filterAddress.optional().describe("Only process MessageSent events with this from address"),
  toAddressFilter: filterAddress.optional().describe("Only process MessageSent events with this to address"),
  calldataFilter: calldataFilterSchema.optional().describe("Optional calldata-based MessageSent event filter"),
});

export const listenerOptionsSchema = z.object({
  pollingInterval: z
    .number()
    .positive()
    .default(DEFAULT_LISTENER_INTERVAL)
    .describe("Interval in ms between block/event polling cycles"),
  receiptPollingInterval: z
    .number()
    .positive()
    .default(DEFAULT_LISTENER_INTERVAL)
    .describe("Interval in ms between transaction receipt polling attempts"),
  initialFromBlock: z
    .number()
    .default(DEFAULT_INITIAL_FROM_BLOCK)
    .describe(
      "Starting block for event listening (-1 = latest/resume from DB, 0 = genesis, or a specific block number)",
    ),
  blockConfirmation: z
    .number()
    .nonnegative()
    .default(DEFAULT_LISTENER_BLOCK_CONFIRMATIONS)
    .describe("Number of block confirmations required before processing an event"),
  maxFetchMessagesFromDb: z
    .number()
    .positive()
    .default(DEFAULT_MAX_FETCH_MESSAGES_FROM_DB)
    .describe("Maximum number of messages to fetch from the database per batch"),
  maxBlocksToFetchLogs: z
    .number()
    .positive()
    .default(DEFAULT_MAX_BLOCKS_TO_FETCH_LOGS)
    .describe("Maximum number of blocks to request logs for in a single eth_getLogs call"),
  eventFilters: eventFiltersSchema.optional().describe("Optional filters applied to MessageSent events"),
});

export const claimingOptionsSchema = z.object({
  signer: signerConfigSchema.describe("Signer configuration used to submit claim transactions"),
  messageSubmissionTimeout: z
    .number()
    .positive()
    .default(DEFAULT_MESSAGE_SUBMISSION_TIMEOUT)
    .describe("Timeout in ms waiting for a submitted claim transaction to be mined"),
  feeRecipientAddress: ethAddress
    .optional()
    .describe("Address that receives claim fees; defaults to the signer address when omitted"),
  maxNonceDiff: z
    .number()
    .positive()
    .default(DEFAULT_MAX_NONCE_DIFF)
    .describe("Maximum allowed difference between the database nonce and the on-chain nonce"),
  maxFeePerGasCap: z
    .bigint()
    .positive()
    .default(DEFAULT_MAX_FEE_PER_GAS_CAP)
    .describe("Maximum maxFeePerGas (wei) allowed for claim transactions"),
  gasEstimationPercentile: z
    .number()
    .min(0)
    .max(100)
    .default(DEFAULT_GAS_ESTIMATION_PERCENTILE)
    .describe("Percentile (0–100) used when estimating gas fees from recent blocks"),
  isMaxGasFeeEnforced: z
    .boolean()
    .default(DEFAULT_ENFORCE_MAX_GAS_FEE)
    .describe("When true, the L2 gas provider caps estimated maxFeePerGas at maxFeePerGasCap (L1 always caps)"),
  profitMargin: z
    .number()
    .nonnegative()
    .default(DEFAULT_PROFIT_MARGIN)
    .describe("Minimum profit margin required before claiming a fee-paying message"),
  maxNumberOfRetries: z
    .number()
    .nonnegative()
    .default(DEFAULT_MAX_NUMBER_OF_RETRIES)
    .describe("Maximum number of claim submission retries before giving up a cycle"),
  retryDelayInSeconds: z
    .number()
    .positive()
    .default(DEFAULT_RETRY_DELAY_IN_SECONDS)
    .describe("Delay in seconds between claim retry attempts"),
  maxClaimGasLimit: z
    .bigint()
    .positive()
    .default(DEFAULT_MAX_CLAIM_GAS_LIMIT)
    .describe("Maximum gas limit allowed for a claim transaction"),
  maxBumpsPerCycle: z
    .number()
    .nonnegative()
    .default(DEFAULT_MAX_BUMPS_PER_CYCLE)
    .describe("Maximum number of gas-fee bumps allowed within a single retry cycle"),
  maxRetryCycles: z
    .number()
    .nonnegative()
    .default(DEFAULT_MAX_RETRY_CYCLES)
    .describe("Maximum number of full claim retry cycles before marking the message as failed"),
  isPostmanSponsorshipEnabled: z
    .boolean()
    .default(DEFAULT_ENABLE_POSTMAN_SPONSORING)
    .describe("When true, the Postman sponsors gas for eligible zero-fee claim transactions"),
  maxPostmanSponsorGasLimit: z
    .bigint()
    .positive()
    .default(DEFAULT_MAX_POSTMAN_SPONSOR_GAS_LIMIT)
    .describe("Maximum gas limit for Postman-sponsored claim transactions"),
  claimViaAddress: ethAddress
    .optional()
    .describe("Optional proxy/router address to call when submitting claim transactions"),
});

export const networkOptionsSchema = z.object({
  claiming: claimingOptionsSchema.describe("Claiming and signer options for this network"),
  listener: listenerOptionsSchema.describe("Event listener and polling options for this network"),
  rpcUrl: z.string().url().describe("JSON-RPC endpoint URL for the network node"),
  messageServiceContractAddress: ethAddress.describe("Address of the message service contract on this network"),
  isEOAEnabled: z
    .boolean()
    .default(DEFAULT_EOA_ENABLED)
    .describe("When true, process and claim EOA (empty calldata) messages"),
  isCalldataEnabled: z
    .boolean()
    .default(DEFAULT_CALLDATA_ENABLED)
    .describe("When true, process and claim messages that carry calldata"),
});

export const l2NetworkOptionsSchema = networkOptionsSchema.extend({
  l2MessageTreeDepth: z
    .number()
    .positive()
    .default(DEFAULT_L2_MESSAGE_TREE_DEPTH)
    .describe("Depth of the L2 message Merkle tree"),
  enableLineaEstimateGas: z
    .boolean()
    .default(DEFAULT_ENABLE_LINEA_ESTIMATE_GAS)
    .describe("When true, use Linea's linea_estimateGas endpoint for L2 gas fee estimation"),
});

const dbOptionsSchema = z
  .object({
    type: z.literal("postgres").describe('Database type (currently only "postgres" is supported)'),
  })
  .passthrough()
  .describe("PostgreSQL connection options (host, port, credentials, SSL, etc.)");

export const dbCleanerOptionsSchema = z.object({
  enabled: z.boolean().describe("When true, periodically delete old claimed/finalized messages from the database"),
  cleaningInterval: z
    .number()
    .positive()
    .default(DEFAULT_DB_CLEANING_INTERVAL)
    .describe("Interval in ms between database cleaning runs"),
  daysBeforeNowToDelete: z
    .number()
    .positive()
    .default(DEFAULT_DB_DAYS_BEFORE_NOW_TO_DELETE)
    .describe("Retain finalized messages for this many days before deleting them"),
});

export const apiOptionsSchema = z.object({
  port: z
    .number()
    .int()
    .positive()
    .max(65535)
    .default(DEFAULT_API_PORT)
    .describe("TCP port for the Express API exposing metrics and health endpoints"),
});

export const postmanOptionsSchema = z.object({
  l1Options: networkOptionsSchema.describe("L1 (Ethereum) network, listener, and claiming configuration"),
  l2Options: l2NetworkOptionsSchema.describe("L2 (Linea) network, listener, and claiming configuration"),
  l1L2AutoClaimEnabled: z.boolean().describe("When true, automatically claim L1→L2 messages"),
  l2L1AutoClaimEnabled: z.boolean().describe("When true, automatically claim L2→L1 messages"),
  databaseOptions: dbOptionsSchema.describe("PostgreSQL persistence configuration"),
  databaseCleanerOptions: dbCleanerOptionsSchema
    .prefault({ enabled: DEFAULT_DB_CLEANER_ENABLED })
    .describe("Optional settings for cleaning old finalized messages from the database"),
  loggerOptions: z.any().optional().describe("Winston logger options (e.g. log level)"),
  apiOptions: apiOptionsSchema.prefault({}).describe("Optional HTTP API (metrics/health) settings"),
});
