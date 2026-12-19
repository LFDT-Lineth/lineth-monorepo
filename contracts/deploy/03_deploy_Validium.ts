import { ethers, network } from "hardhat";
import { DeployFunction } from "hardhat-deploy/types";

import {
  VALIDIUM_INITIALIZE_SIGNATURE,
  VALIDIUM_PAUSE_TYPES_ROLES,
  VALIDIUM_ROLES,
  VALIDIUM_UNPAUSE_TYPES_ROLES,
  OPERATOR_ROLE,
  ADDRESS_ZERO,
} from "../common/constants";
import {
  assertVerifierHash,
  generateRoleAssignments,
  getEnvVarOrDefault,
  getOptionalEnvVarList,
  getRequiredEnvVar,
  requireAddressFromRegistryOrEnv,
  requireAddressesFromRegistryOrEnv,
  tryVerifyContract,
  LogContractDeployment,
} from "../common/helpers";
import { withSignerUiSession } from "../scripts/hardhat/signer-ui-bridge";
import { deployUpgradableFromFactory } from "../scripts/hardhat/utils";

const func: DeployFunction = withSignerUiSession("03_deploy_Validium.ts", async function () {
  const contractName = "Validium";

  // Validium DEPLOYED AS UPGRADEABLE PROXY
  const verifierAddress = requireAddressFromRegistryOrEnv(network.name, "PlonkVerifier", "VERIFIER_ADDRESS");
  const verifierHash = getRequiredEnvVar("VERIFIER_HASH");
  // Initialization does not check the hash. Also reverts for a verifier without VERIFIER_HASH(), such as a legacy one.
  await assertVerifierHash(await ethers.getContractAt("IPlonkVerifierRiscV", verifierAddress), verifierHash);
  const validiumInitialBlockHash = getRequiredEnvVar("INITIAL_L2_BLOCK_HASH");
  const validiumInitialL2BlockNumber = getRequiredEnvVar("INITIAL_L2_BLOCK_NUMBER");
  const validiumSecurityCouncil = requireAddressFromRegistryOrEnv(
    network.name,
    "L1_SECURITY_COUNCIL",
    "L1_SECURITY_COUNCIL",
  );
  const validiumOperators = requireAddressesFromRegistryOrEnv(network.name, "VALIDIUM_OPERATORS", "VALIDIUM_OPERATORS");
  const validiumRateLimitPeriodInSeconds = getRequiredEnvVar("VALIDIUM_RATE_LIMIT_PERIOD");
  const validiumRateLimitAmountInWei = getRequiredEnvVar("VALIDIUM_RATE_LIMIT_AMOUNT");
  const validiumGenesisTimestamp = getRequiredEnvVar("L2_GENESIS_TIMESTAMP");

  const pauseTypeRoles = getEnvVarOrDefault("VALIDIUM_PAUSE_TYPES_ROLES", VALIDIUM_PAUSE_TYPES_ROLES);
  const unpauseTypeRoles = getEnvVarOrDefault("VALIDIUM_UNPAUSE_TYPES_ROLES", VALIDIUM_UNPAUSE_TYPES_ROLES);
  const defaultRoleAddresses = generateRoleAssignments(VALIDIUM_ROLES, validiumSecurityCouncil, [
    { role: OPERATOR_ROLE, addresses: validiumOperators },
  ]);
  const roleAddresses = getEnvVarOrDefault("VALIDIUM_ROLE_ADDRESSES", defaultRoleAddresses);
  const addressFilter = requireAddressFromRegistryOrEnv(network.name, "AddressFilter", "LINETH_ROLLUP_ADDRESS_FILTER");
  const programKeys = getOptionalEnvVarList("VALIDIUM_PROGRAM_KEYS");

  const contract = await deployUpgradableFromFactory(
    "Validium",
    [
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
        addressFilter,
      },
    ],
    {
      initializer: VALIDIUM_INITIALIZE_SIGNATURE,
      unsafeAllow: ["constructor", "incorrect-initializer-order"],
    },
  );

  await LogContractDeployment(contractName, contract);
  const contractAddress = await contract.getAddress();

  await tryVerifyContract(contractAddress);
});

export default func;
func.tags = ["Validium"];
