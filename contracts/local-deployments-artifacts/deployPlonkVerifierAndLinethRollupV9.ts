import * as dotenv from "dotenv";
import { ethers } from "ethers";
import path from "path";

import { abi as LinethRollupV9Abi, bytecode as LinethRollupV9Bytecode } from "./dynamic-artifacts/LinethRollupV9.json";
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
  LINETH_ROLLUP_V8_PAUSE_TYPES_ROLES,
  LINETH_ROLLUP_V8_UNPAUSE_TYPES_ROLES,
  LINETH_ROLLUP_V8_ROLES,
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
import {
  getBooleanEnvVarOrDefault,
  getEnvVarOrDefault,
  getOptionalEnvVarList,
  getRequiredEnvVar,
} from "../common/helpers/environment";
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
  const linethRollupInitialBlockHash = getRequiredEnvVar("INITIAL_L2_BLOCK_HASH");
  const linethRollupInitialL2BlockNumber = getRequiredEnvVar("INITIAL_L2_BLOCK_NUMBER");
  const linethRollupSecurityCouncil = requireAddressFromRegistryOrEnv(
    networkName,
    "L1_SECURITY_COUNCIL",
    "L1_SECURITY_COUNCIL",
  );
  const linethRollupOperators = requireAddressesFromRegistryOrEnv(
    networkName,
    "LINETH_ROLLUP_OPERATORS",
    "LINETH_ROLLUP_OPERATORS",
  );
  const linethRollupRateLimitPeriodInSeconds = getRequiredEnvVar("LINETH_ROLLUP_RATE_LIMIT_PERIOD");
  const linethRollupRateLimitAmountInWei = getRequiredEnvVar("LINETH_ROLLUP_RATE_LIMIT_AMOUNT");
  const linethRollupGenesisTimestamp = getRequiredEnvVar("L2_GENESIS_TIMESTAMP");

  // The default true preserves existing local deploy behavior; the quickstart opts into false to skip the gateway.
  const deployForcedTransactionGateway = getBooleanEnvVarOrDefault("DEPLOY_FORCED_TRANSACTION_GATEWAY", true);

  const multiCallAddress = "0xcA11bde05977b3631167028862bE2a173976CA11";
  const linethRollupName = "LinethRollupV9";
  const linethRollupImplementationName = "LinethRollupV9Implementation";
  const forcedTransactionGatewayName = "ForcedTransactionGateway";

  const pauseTypeRoles = getEnvVarOrDefault("LINETH_ROLLUP_PAUSE_TYPES_ROLES", LINETH_ROLLUP_V8_PAUSE_TYPES_ROLES);
  const unpauseTypeRoles = getEnvVarOrDefault(
    "LINETH_ROLLUP_UNPAUSE_TYPES_ROLES",
    LINETH_ROLLUP_V8_UNPAUSE_TYPES_ROLES,
  );

  // Use random hardcoded address until we introduce YieldManager E2E tests
  const automationServiceAddress = "0x3A9f0c2b8e7D4F6e1b5a9C2e0Fd7a4B6C8e9F1A2";
  const defaultRoleAddresses = [
    ...generateRoleAssignments(LINETH_ROLLUP_V8_ROLES, linethRollupSecurityCouncil, [
      { role: OPERATOR_ROLE, addresses: linethRollupOperators },
    ]),
    { role: YIELD_PROVIDER_STAKING_ROLE, addressWithRole: automationServiceAddress },
  ];
  const roleAddresses = getEnvVarOrDefault("LINETH_ROLLUP_ROLE_ADDRESSES", defaultRoleAddresses);

  // The guests' program VKs when the local RISC-V stack proves with dev-zkvm, otherwise a placeholder.
  const providedProgramKeys = getOptionalEnvVarList("LINETH_ROLLUP_PROGRAM_KEYS");
  const programKeys = providedProgramKeys.length > 0 ? providedProgramKeys : [ethers.hexlify(ethers.randomBytes(32))];

  const verifierArtifacts = loadArtifactFromDirectory(path.join(__dirname, "./dynamic-artifacts"), verifierName);

  const provider = new ethers.JsonRpcProvider(process.env.RPC_URL);

  const wallet = new ethers.Wallet(process.env.DEPLOYER_PRIVATE_KEY!, provider);

  // The public quickstart can pin local L1 deploy gas for deterministic boot
  // behavior via L1_DEPLOY_GAS_PRICE_WEI; otherwise the provider's fee data is
  // used. resolveOneModelFeeOverrides guarantees a single, complete fee model.
  const feeOverrides = await resolveOneModelFeeOverrides(provider, "L1_DEPLOY_GAS_PRICE_WEI");

  const walletNonce = await getDeployNonceFromEnv(wallet, "L1_NONCE");

  const [verifier, linethRollupImplementation, proxyAdmin, addressFilter] = await Promise.all([
    deployContractFromArtifacts(verifierName, verifierArtifacts.abi, verifierArtifacts.bytecode, wallet, {
      nonce: walletNonce,
      ...feeOverrides,
    }),
    deployContractFromArtifacts(linethRollupImplementationName, LinethRollupV9Abi, LinethRollupV9Bytecode, wallet, {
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
      linethRollupSecurityCouncil,
      PRECOMPILES_ADDRESSES,
      {
        nonce: walletNonce + 3,
        ...feeOverrides,
      },
    ),
  ]);

  const [proxyAdminAddress, verifierAddress, linethRollupImplementationAddress, addressFilterAddress] =
    await Promise.all([
      proxyAdmin.getAddress(),
      verifier.getAddress(),
      linethRollupImplementation.getAddress(),
      addressFilter.getAddress(),
    ]);

  await assertVerifierHash(verifier, verifierHash);

  const initializer = getInitializerData(LinethRollupV9Abi, "initialize", [
    {
      initialBlockHash: linethRollupInitialBlockHash,
      initialL2BlockNumber: linethRollupInitialL2BlockNumber,
      genesisTimestamp: linethRollupGenesisTimestamp,
      defaultVerifier: verifierAddress,
      defaultVerifierHash: verifierHash,
      rateLimitPeriodInSeconds: linethRollupRateLimitPeriodInSeconds,
      rateLimitAmountInWei: linethRollupRateLimitAmountInWei,
      roleAddresses,
      pauseTypeRoles,
      unpauseTypeRoles,
      programKeys,
      defaultAdmin: linethRollupSecurityCouncil,
      dataRollingHashProvider: ADDRESS_ZERO,
      addressFilter: addressFilterAddress,
    },
    // Liveness recovery operator
    multiCallAddress,
    // Use random hardcoded address temporarily until we introduce YieldManager to E2E tests
    "0xB7De4A2cf9E1c6a0B5f8d3e7a9C4B1a2e6d0f5C8",
  ]);

  const linethRollupContract = await deployContractFromArtifacts(
    linethRollupName,
    TransparentUpgradeableProxyAbi,
    TransparentUpgradeableProxyBytecode,
    wallet,
    linethRollupImplementationAddress,
    proxyAdminAddress,
    initializer,
    {
      nonce: walletNonce + 4,
      ...feeOverrides,
    },
  );

  const linethRollupAddress = await linethRollupContract.getAddress();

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
      linethRollupAddress,
      destinationChainId,
      l2BlockBuffer,
      minGasLimit,
      maxGasLimit,
      maxInputLengthBuffer,
      linethRollupSecurityCouncil,
      addressFilterAddress,
      l2BlockDurationSeconds,
      blockNumberDeadlineBuffer,
    ];

    // V8 deploys its Mimc library at nonce 5. Filling it keeps the token bridge and test ERC20 deploys, which run in
    // parallel from nonce 7, unblocked and at their V8 addresses.
    await wallet.sendTransaction({ to: wallet.address, nonce: walletNonce + 5, ...feeOverrides });

    const forcedTransactionGateway = await deployContractFromArtifacts(
      forcedTransactionGatewayName,
      ForcedTransactionGatewayAbi,
      ForcedTransactionGatewayBytecode,
      wallet,
      ...args,
      {
        nonce: walletNonce + 6,
        ...feeOverrides,
      },
    );

    const forcedTransactionGatewayAddress = await forcedTransactionGateway.getAddress();
    const securityCouncilWallet = new ethers.Wallet(securityCouncilPrivateKey, provider);
    const linethRollup = new ethers.Contract(linethRollupAddress, LinethRollupV9Abi, securityCouncilWallet);

    console.log(
      `Granting FORCED_TRANSACTION_SENDER_ROLE to ForcedTransactionGateway at ${forcedTransactionGatewayAddress}...`,
    );
    const grantRoleTx = await linethRollup.grantRole(
      FORCED_TRANSACTION_SENDER_ROLE,
      forcedTransactionGatewayAddress,
      feeOverrides,
    );
    await grantRoleTx.wait();
    console.log(`FORCED_TRANSACTION_SENDER_ROLE granted to ForcedTransactionGateway`);
  } else {
    console.log(
      "DEPLOY_FORCED_TRANSACTION_GATEWAY=false; skipping ForcedTransactionGateway deploy. " +
        "The next L1 deploy starts after the LinethRollup proxy nonce.",
    );
  }
}

main().catch((error) => {
  console.error(error);
  process.exit(1);
});
