/**
 * Helpers for tests that deploy from the frozen `local-deployments-artifacts` (the bytecode the local stack and
 * partner networks actually run) rather than from freshly compiled source.
 */
import { SignerWithAddress } from "@nomicfoundation/hardhat-ethers/signers";
import { PRECOMPILES_ADDRESSES } from "contracts/common/constants";
import { deployContractFromArtifacts } from "contracts/common/helpers/deployments";
import { BaseContract, ContractFactory, InterfaceAbi, Transaction, TransactionLike, Wallet } from "ethers";
import { ethers } from "hardhat";

import AddressFilterArtifact from "../../../../local-deployments-artifacts/static-artifacts/AddressFilter.json";
import ForcedTransactionGatewayArtifact from "../../../../local-deployments-artifacts/static-artifacts/ForcedTransactionGateway.json";
import LegacyForcedTransactionGatewayArtifact from "../../../../local-deployments-artifacts/static-artifacts/ForcedTransactionGatewayMimc.json";
import MimcArtifact from "../../../../local-deployments-artifacts/static-artifacts/Mimc.json";
import {
  ADDRESS_ZERO,
  GENESIS_L2_TIMESTAMP,
  HASH_ZERO,
  INITIAL_MIGRATION_BLOCK,
  INITIAL_WITHDRAW_LIMIT,
  LINEA_MAINNET_CHAIN_ID,
  ONE_DAY_IN_SECONDS,
  OPERATOR_ROLE,
  TEST_PUBLIC_VERIFIER_HASH,
} from "../../common/constants";
import { generateRandomBytes } from "../../common/helpers";
import { LastFinalizedState } from "../../common/types";

const PROXY_ADMIN = "src/_testing/integration/ProxyAdmin.sol:ProxyAdmin";
const TRANSPARENT_PROXY = "src/_testing/integration/ProxyAdmin.sol:TransparentUpgradeableProxy";

// eslint-disable-next-line @typescript-eslint/no-explicit-any
export type ArtifactContract = BaseContract & Record<string, any>;

export type ArtifactProxy = {
  proxy: ArtifactContract;
  proxyAdmin: ArtifactContract;
  proxyAddress: string;
  verifier: string;
};

/** Gateway configuration mirroring the local stack defaults in `makefile-contracts.mk`. */
export const LOCAL_STACK_GATEWAY_CONFIG = {
  destinationChainId: LINEA_MAINNET_CHAIN_ID,
  l2BlockBuffer: 2_000n,
  /**
   * Only taken by the V9 gateway; the legacy gateway's floor is fixed in its bytecode.
   * Worst-case intrinsic gas for `maxInputLength` (1000) bytes, rounded up: a contract creation costs
   * 21000 + 32000 + 16 x 1000 + 2 x ceil(1000 / 32) = 69064 (the EIP-7623 floor, 21000 + 40 x 1000 = 61000, is lower).
   */
  minGasLimit: 70_000n,
  maxGasLimit: 300_000n,
  maxInputLength: 1_000n,
  l2BlockDurationSeconds: 2n,
  blockNumberDeadlineBuffer: 10n,
};

/** The gas floor hardcoded in the legacy (V8) ForcedTransactionGateway bytecode. */
export const LEGACY_GATEWAY_MIN_GAS_LIMIT = 21_000n;

/** The finalized state of a proxy initialized with `GENESIS_L2_TIMESTAMP` that has not finalized yet. */
export const GENESIS_FINALIZED_STATE: LastFinalizedState = {
  timestamp: BigInt(GENESIS_L2_TIMESTAMP),
  messageNumber: 0n,
  forcedTransactionNumber: 0n,
};

/** The same genesis state in the legacy (V8 gateway ABI) 5-field shape that carries the rolling hashes. */
export const LEGACY_GENESIS_FINALIZED_STATE = {
  ...GENESIS_FINALIZED_STATE,
  messageRollingHash: HASH_ZERO,
  forcedTransactionRollingHash: HASH_ZERO,
};

/** Initialization data for the legacy (LinethRollup 8.0 / Validium 2.0) implementations. */
export function legacyInitData(verifier: string, operator: string, securityCouncil: string, addressFilter: string) {
  return {
    initialStateRootHash: generateRandomBytes(32),
    initialL2BlockNumber: INITIAL_MIGRATION_BLOCK,
    genesisTimestamp: GENESIS_L2_TIMESTAMP,
    defaultVerifier: verifier,
    rateLimitPeriodInSeconds: ONE_DAY_IN_SECONDS,
    rateLimitAmountInWei: INITIAL_WITHDRAW_LIMIT,
    roleAddresses: [{ addressWithRole: operator, role: OPERATOR_ROLE }],
    pauseTypeRoles: [],
    unpauseTypeRoles: [],
    defaultAdmin: securityCouncil,
    shnarfProvider: ADDRESS_ZERO,
    addressFilter,
  };
}

/** Initialization data for a fresh LinethRollup 9.0 / Validium 3.0 deployment. */
export function v9InitData(verifier: string, operator: string, securityCouncil: string, addressFilter: string) {
  return {
    initialBlockHash: generateRandomBytes(32),
    initialL2BlockNumber: INITIAL_MIGRATION_BLOCK,
    genesisTimestamp: GENESIS_L2_TIMESTAMP,
    defaultVerifier: verifier,
    defaultVerifierHash: TEST_PUBLIC_VERIFIER_HASH,
    rateLimitPeriodInSeconds: ONE_DAY_IN_SECONDS,
    rateLimitAmountInWei: INITIAL_WITHDRAW_LIMIT,
    roleAddresses: [{ addressWithRole: operator, role: OPERATOR_ROLE }],
    pauseTypeRoles: [],
    unpauseTypeRoles: [],
    programKeys: [generateRandomBytes(32)],
    defaultAdmin: securityCouncil,
    dataRollingHashProvider: ADDRESS_ZERO,
    addressFilter,
  };
}

/**
 * Deploys an implementation from an artifact behind a real TransparentUpgradeableProxy + ProxyAdmin and
 * initializes it, exactly as the local deployment scripts do.
 */
export async function deployArtifactProxy(
  artifact: { abi: InterfaceAbi; bytecode: string },
  initializerArgs: (verifier: string) => unknown[],
  admin: SignerWithAddress,
): Promise<ArtifactProxy> {
  const verifier = await (await ethers.getContractFactory("IntegrationTestTrueVerifier")).deploy();
  const verifierAddress = await verifier.getAddress();

  const implementation = await new ContractFactory(artifact.abi, artifact.bytecode, admin).deploy();
  const proxyAdmin = await (await ethers.getContractFactory(PROXY_ADMIN, admin)).deploy();

  const initCalldata = new ethers.Interface(artifact.abi).encodeFunctionData(
    "initialize",
    initializerArgs(verifierAddress),
  );
  const proxyContract = await (
    await ethers.getContractFactory(TRANSPARENT_PROXY, admin)
  ).deploy(await implementation.getAddress(), await proxyAdmin.getAddress(), initCalldata);
  const proxyAddress = await proxyContract.getAddress();

  return {
    proxy: new ethers.Contract(proxyAddress, artifact.abi, admin) as unknown as ArtifactContract,
    proxyAdmin: proxyAdmin as unknown as ArtifactContract,
    proxyAddress,
    verifier: verifierAddress,
  };
}

/** Deploys the AddressFilter from the static artifact both the V8 and V9 local deployments use. */
export async function deployAddressFilterArtifact(admin: SignerWithAddress, defaultAdmin: string): Promise<string> {
  const addressFilter = await deployContractFromArtifacts(
    "AddressFilter",
    AddressFilterArtifact.abi,
    AddressFilterArtifact.bytecode,
    admin,
    defaultAdmin,
    PRECOMPILES_ADDRESSES,
  );
  return addressFilter.getAddress();
}

/**
 * Deploys the legacy ForcedTransactionGateway (Mimc-linked, 11-field transaction struct carrying an access list)
 * as `deployPlonkVerifierAndLinethRollupV8.ts` does.
 */
export async function deployLegacyForcedTransactionGateway(
  admin: SignerWithAddress,
  rollup: string,
  defaultAdmin: string,
  addressFilter: string,
): Promise<ArtifactContract> {
  const mimc = await deployContractFromArtifacts("Mimc", MimcArtifact.abi, MimcArtifact.bytecode, admin);
  const config = LOCAL_STACK_GATEWAY_CONFIG;

  return (await deployContractFromArtifacts(
    "ForcedTransactionGateway",
    LegacyForcedTransactionGatewayArtifact.abi,
    LegacyForcedTransactionGatewayArtifact.bytecode,
    admin,
    { libraries: { "src/libraries/Mimc.sol:Mimc": await mimc.getAddress() } },
    rollup,
    config.destinationChainId,
    config.l2BlockBuffer,
    config.maxGasLimit,
    config.maxInputLength,
    defaultAdmin,
    addressFilter,
    config.l2BlockDurationSeconds,
    config.blockNumberDeadlineBuffer,
  )) as unknown as ArtifactContract;
}

/**
 * Deploys the V9 ForcedTransactionGateway (10-field transaction struct, no access list) from the static artifact
 * as `deployPlonkVerifierAndLinethRollupV9.ts` does.
 */
export async function deployV9ForcedTransactionGateway(
  admin: SignerWithAddress,
  rollup: string,
  defaultAdmin: string,
  addressFilter: string,
): Promise<ArtifactContract> {
  const config = LOCAL_STACK_GATEWAY_CONFIG;

  return (await deployContractFromArtifacts(
    "ForcedTransactionGateway",
    ForcedTransactionGatewayArtifact.abi,
    ForcedTransactionGatewayArtifact.bytecode,
    admin,
    rollup,
    config.destinationChainId,
    config.l2BlockBuffer,
    config.minGasLimit,
    config.maxGasLimit,
    config.maxInputLength,
    defaultAdmin,
    addressFilter,
    config.l2BlockDurationSeconds,
    config.blockNumberDeadlineBuffer,
  )) as unknown as ArtifactContract;
}

/**
 * Signs an L2 EIP-1559 transaction over an empty access list and returns it in the JSON-RPC shape consumed by
 * `buildEip1559Transaction` (legacy gateway struct) and `buildForcedTransaction` (V9 gateway struct).
 */
export async function signForcedTransactionData(wallet: Wallet, overrides: TransactionLike = {}) {
  const signed = Transaction.from(
    await wallet.signTransaction({
      type: 2,
      chainId: LOCAL_STACK_GATEWAY_CONFIG.destinationChainId,
      nonce: 0,
      maxPriorityFeePerGas: 1_000_000n,
      maxFeePerGas: 1_000_000_000n,
      gasLimit: LOCAL_STACK_GATEWAY_CONFIG.minGasLimit,
      to: Wallet.createRandom().address,
      value: 1n,
      data: "0x",
      ...overrides,
      accessList: [],
    }),
  );

  return {
    hash: signed.hash!,
    from: signed.from!,
    nonce: BigInt(signed.nonce),
    maxPriorityFeePerGas: signed.maxPriorityFeePerGas!,
    maxFeePerGas: signed.maxFeePerGas!,
    gas: signed.gasLimit,
    to: signed.to!,
    value: signed.value,
    input: signed.data,
    accessList: [],
    yParity: BigInt(signed.signature!.yParity),
    r: BigInt(signed.signature!.r),
    s: BigInt(signed.signature!.s),
  };
}
