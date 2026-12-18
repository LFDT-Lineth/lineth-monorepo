import * as dotenv from "dotenv";
import { ethers } from "ethers";
import path from "path";

import { abi as ValidiumV3Abi, bytecode as ValidiumV3Bytecode } from "./dynamic-artifacts/ValidiumV3.json";
import {
  contractName as AddressFilterContractName,
  abi as AddressFilterAbi,
  bytecode as AddressFilterBytecode,
} from "./static-artifacts/AddressFilter.json";
import {
  abi as ForcedTransactionGatewayAbi,
  bytecode as ForcedTransactionGatewayBytecode,
} from "./static-artifacts/ForcedTransactionGateway.json";
import {
  contractName as ProxyAdminContractName,
  abi as ProxyAdminAbi,
  bytecode as ProxyAdminBytecode,
} from "./static-artifacts/ProxyAdmin.json";
import {
  abi as TransparentUpgradeableProxyAbi,
  bytecode as TransparentUpgradeableProxyBytecode,
} from "./static-artifacts/TransparentUpgradeableProxy.json";
import {
  VALIDIUM_PAUSE_TYPES_ROLES,
  VALIDIUM_UNPAUSE_TYPES_ROLES,
  VALIDIUM_ROLES,
  OPERATOR_ROLE,
  YIELD_PROVIDER_STAKING_ROLE,
  ADDRESS_ZERO,
  PRECOMPILES_ADDRESSES,
  FORCED_TRANSACTION_SENDER_ROLE,
} from "../common/constants";
import {
  assertVerifierHash,
  deployContractFromArtifacts,
  getDeployNonceFromEnv,
  getInitializerData,
  loadArtifactFromDirectory,
} from "../common/helpers/deployments";
import { getBooleanEnvVarOrDefault, getEnvVarOrDefault, getRequiredEnvVar } from "../common/helpers/environment";
import { resolveOneModelFeeOverrides } from "../common/helpers/feeOverrides";
import {
  getDeploymentNetworkName,
  requireAddressesFromRegistryOrEnv,
  requireAddressFromRegistryOrEnv,
} from "../common/helpers/readAddress";
import { generateRoleAssignments } from "../common/helpers/roles";

dotenv.config();

async function main() {
  const networkName = getDeploymentNetworkName();
  const verifierName = getRequiredEnvVar("VERIFIER_CONTRACT_NAME");
  const verifierHash = getRequiredEnvVar("VERIFIER_HASH");
  const validiumInitialBlockHash = getRequiredEnvVar("INITIAL_L2_BLOCK_HASH");
  const validiumInitialL2BlockNumber = getRequiredEnvVar("INITIAL_L2_BLOCK_NUMBER");
  const validiumSecurityCouncil = requireAddressFromRegistryOrEnv(
    networkName,
    "L1_SECURITY_COUNCIL",
    "L1_SECURITY_COUNCIL",
  );
  const validiumOperators = requireAddressesFromRegistryOrEnv(networkName, "VALIDIUM_OPERATORS", "VALIDIUM_OPERATORS");
  const validiumRateLimitPeriodInSeconds = getRequiredEnvVar("VALIDIUM_RATE_LIMIT_PERIOD");
  const validiumRateLimitAmountInWei = getRequiredEnvVar("VALIDIUM_RATE_LIMIT_AMOUNT");
  const validiumGenesisTimestamp = getRequiredEnvVar("L2_GENESIS_TIMESTAMP");

  // The default true preserves existing local deploy behavior; the quickstart opts into false to skip the gateway.
  const deployForcedTransactionGateway = getBooleanEnvVarOrDefault("DEPLOY_FORCED_TRANSACTION_GATEWAY", true);

  const validiumName = "ValidiumV3";
  const validiumImplementationName = "ValidiumV3Implementation";
  const forcedTransactionGatewayName = "ForcedTransactionGateway";

  const pauseTypeRoles = getEnvVarOrDefault("VALIDIUM_PAUSE_TYPES_ROLES", VALIDIUM_PAUSE_TYPES_ROLES);
  const unpauseTypeRoles = getEnvVarOrDefault("VALIDIUM_UNPAUSE_TYPES_ROLES", VALIDIUM_UNPAUSE_TYPES_ROLES);

  // Use random hardcoded address until we introduce YieldManager E2E tests
  const automationServiceAddress = "0x3A9f0c2b8e7D4F6e1b5a9C2e0Fd7a4B6C8e9F1A2";
  const defaultRoleAddresses = [
    ...generateRoleAssignments(VALIDIUM_ROLES, validiumSecurityCouncil, [
      { role: OPERATOR_ROLE, addresses: validiumOperators },
    ]),
    { role: YIELD_PROVIDER_STAKING_ROLE, addressWithRole: automationServiceAddress },
  ];
  const roleAddresses = getEnvVarOrDefault("VALIDIUM_ROLE_ADDRESSES", defaultRoleAddresses);

  // No real RISC-V guest-program keys exist yet and no local stack finalizes against this deployment, so a
  // randomly generated placeholder is enough to satisfy initialization.
  const programKeys = [ethers.hexlify(ethers.randomBytes(32))];

  const verifierArtifacts = loadArtifactFromDirectory(path.join(__dirname, "./dynamic-artifacts"), verifierName);

  const provider = new ethers.JsonRpcProvider(process.env.RPC_URL);

  const wallet = new ethers.Wallet(process.env.DEPLOYER_PRIVATE_KEY!, provider);

  // The public quickstart can pin local L1 deploy gas for deterministic boot
  // behavior via L1_DEPLOY_GAS_PRICE_WEI; otherwise the provider's fee data is
  // used. resolveOneModelFeeOverrides guarantees a single, complete fee model.
  const feeOverrides = await resolveOneModelFeeOverrides(provider, "L1_DEPLOY_GAS_PRICE_WEI");

  const walletNonce = await getDeployNonceFromEnv(wallet, "L1_NONCE");

  const [verifier, validiumImplementation, proxyAdmin, addressFilter] = await Promise.all([
    deployContractFromArtifacts(verifierName, verifierArtifacts.abi, verifierArtifacts.bytecode, wallet, {
      nonce: walletNonce,
      ...feeOverrides,
    }),
    deployContractFromArtifacts(validiumImplementationName, ValidiumV3Abi, ValidiumV3Bytecode, wallet, {
      nonce: walletNonce + 1,
      ...feeOverrides,
    }),
    deployContractFromArtifacts(ProxyAdminContractName, ProxyAdminAbi, ProxyAdminBytecode, wallet, {
      nonce: walletNonce + 2,
      ...feeOverrides,
    }),
    deployContractFromArtifacts(
      AddressFilterContractName,
      AddressFilterAbi,
      AddressFilterBytecode,
      wallet,
      validiumSecurityCouncil,
      PRECOMPILES_ADDRESSES,
      {
        nonce: walletNonce + 3,
        ...feeOverrides,
      },
    ),
  ]);

  const [proxyAdminAddress, verifierAddress, validiumImplementationAddress, addressFilterAddress] = await Promise.all([
    proxyAdmin.getAddress(),
    verifier.getAddress(),
    validiumImplementation.getAddress(),
    addressFilter.getAddress(),
  ]);

  await assertVerifierHash(verifier, verifierHash);

  const initializer = getInitializerData(ValidiumV3Abi, "initialize", [
    {
      initialBlockHash: validiumInitialBlockHash,
      initialL2BlockNumber: validiumInitialL2BlockNumber,
      genesisTimestamp: validiumGenesisTimestamp,
      defaultVerifier: verifierAddress,
      defaultVerifierHash: verifierHash,
      rateLimitPeriodInSeconds: validiumRateLimitPeriodInSeconds,
      rateLimitAmountInWei: validiumRateLimitAmountInWei,
      roleAddresses,
      pauseTypeRoles,
      unpauseTypeRoles,
      programKeys,
      defaultAdmin: validiumSecurityCouncil,
      dataRollingHashProvider: ADDRESS_ZERO,
      addressFilter: addressFilterAddress,
    },
  ]);

  const validiumContract = await deployContractFromArtifacts(
    validiumName,
    TransparentUpgradeableProxyAbi,
    TransparentUpgradeableProxyBytecode,
    wallet,
    validiumImplementationAddress,
    proxyAdminAddress,
    initializer,
    {
      nonce: walletNonce + 4,
      ...feeOverrides,
    },
  );

  const validiumAddress = await validiumContract.getAddress();

  if (deployForcedTransactionGateway) {
    const destinationChainId = getRequiredEnvVar("FORCED_TRANSACTION_GATEWAY_L2_CHAIN_ID");
    const l2BlockBuffer = getRequiredEnvVar("FORCED_TRANSACTION_GATEWAY_L2_BLOCK_BUFFER");
    const minGasLimit = getRequiredEnvVar("FORCED_TRANSACTION_GATEWAY_MIN_GAS_LIMIT");
    const maxGasLimit = getRequiredEnvVar("FORCED_TRANSACTION_GATEWAY_MAX_GAS_LIMIT");
    const maxInputLengthBuffer = getRequiredEnvVar("FORCED_TRANSACTION_GATEWAY_MAX_INPUT_LENGTH_BUFFER");
    const l2BlockDurationSeconds = getRequiredEnvVar("FORCED_TRANSACTION_L2_BLOCK_DURATION_SECONDS");
    const blockNumberDeadlineBuffer = getRequiredEnvVar("FORCED_TRANSACTION_BLOCK_NUMBER_DEADLINE_BUFFER");
    const securityCouncilPrivateKey = getRequiredEnvVar("SECURITY_COUNCIL_PRIVATE_KEY");

    const args = [
      validiumAddress,
      destinationChainId,
      l2BlockBuffer,
      minGasLimit,
      maxGasLimit,
      maxInputLengthBuffer,
      validiumSecurityCouncil,
      addressFilterAddress,
      l2BlockDurationSeconds,
      blockNumberDeadlineBuffer,
    ];

    const forcedTransactionGateway = await deployContractFromArtifacts(
      forcedTransactionGatewayName,
      ForcedTransactionGatewayAbi,
      ForcedTransactionGatewayBytecode,
      wallet,
      ...args,
      {
        nonce: walletNonce + 5,
        ...feeOverrides,
      },
    );

    const forcedTransactionGatewayAddress = await forcedTransactionGateway.getAddress();
    const securityCouncilWallet = new ethers.Wallet(securityCouncilPrivateKey, provider);
    const validium = new ethers.Contract(validiumAddress, ValidiumV3Abi, securityCouncilWallet);

    console.log(
      `Granting FORCED_TRANSACTION_SENDER_ROLE to ForcedTransactionGateway at ${forcedTransactionGatewayAddress}...`,
    );
    const grantRoleTx = await validium.grantRole(
      FORCED_TRANSACTION_SENDER_ROLE,
      forcedTransactionGatewayAddress,
      feeOverrides,
    );
    await grantRoleTx.wait();
    console.log(`FORCED_TRANSACTION_SENDER_ROLE granted to ForcedTransactionGateway`);
  } else {
    console.log(
      "DEPLOY_FORCED_TRANSACTION_GATEWAY=false; skipping ForcedTransactionGateway deploy. " +
        "The next L1 deploy starts after the Validium proxy nonce.",
    );
  }
}

main().catch((error) => {
  console.error(error);
  process.exit(1);
});
