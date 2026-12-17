import { ethers } from "hardhat";
import { HardhatRuntimeEnvironment } from "hardhat/types";
import { DeployFunction } from "hardhat-deploy/types";

import {
  LogContractDeployment,
  getRequiredEnvVar,
  requireAddressFromRegistryOrEnv,
  tryVerifyContractWithConstructorArgs,
} from "../common/helpers";
import { getUiSigner, withSignerUiSession } from "../scripts/hardhat/signer-ui-bridge";

const func: DeployFunction = withSignerUiSession(
  "22_deploy_ForcedTransactionGateway.ts",
  async function (hre: HardhatRuntimeEnvironment) {
    const contractName = "ForcedTransactionGateway";
    const signer = await getUiSigner(hre);

    const linethRollupAddress = requireAddressFromRegistryOrEnv(
      hre.network.name,
      "LinethRollup",
      "LINETH_ROLLUP_ADDRESS",
    );
    const destinationChainId = getRequiredEnvVar("FORCED_TRANSACTION_GATEWAY_L2_CHAIN_ID");
    const l2BlockBuffer = getRequiredEnvVar("FORCED_TRANSACTION_GATEWAY_L2_BLOCK_BUFFER");
    // The minimum gas limit is a flat floor and must cover the worst-case intrinsic gas of an accepted transaction.
    // With L = FORCED_TRANSACTION_GATEWAY_MAX_INPUT_LENGTH_BUFFER, use at least the larger of:
    //   contract creation: 21000 + 32000 + 16 * L + 2 * ceil(L / 32)
    //   EIP-7623 floor:    21000 + 40 * L
    // See docs/deployment/l1/forced-transaction-gateway.md ("Sizing the minimum gas limit").
    // TODO(Glamsterdam): the L2 account-creation gas cost is expected to rise by ~189k gas under
    // Glamsterdam - set FORCED_TRANSACTION_GATEWAY_MIN_GAS_LIMIT accordingly ahead of that fork
    // (redeploy/point ops at a new gateway) so forced transactions can't underpay for it.
    const minGasLimit = getRequiredEnvVar("FORCED_TRANSACTION_GATEWAY_MIN_GAS_LIMIT");
    const maxGasLimit = getRequiredEnvVar("FORCED_TRANSACTION_GATEWAY_MAX_GAS_LIMIT");
    const maxInputLengthBuffer = getRequiredEnvVar("FORCED_TRANSACTION_GATEWAY_MAX_INPUT_LENGTH_BUFFER");
    const defaultAdmin = requireAddressFromRegistryOrEnv(
      hre.network.name,
      "L1_SECURITY_COUNCIL",
      "L1_SECURITY_COUNCIL",
    );
    const addressFilter = requireAddressFromRegistryOrEnv(
      hre.network.name,
      "AddressFilter",
      "FORCED_TRANSACTION_ADDRESS_FILTER",
    );

    const factory = await ethers.getContractFactory(contractName);
    const l2BlockDurationSeconds = getRequiredEnvVar("FORCED_TRANSACTION_L2_BLOCK_DURATION_SECONDS");
    const blockNumberDeadlineBuffer = getRequiredEnvVar("FORCED_TRANSACTION_BLOCK_NUMBER_DEADLINE_BUFFER");

    const contract = await factory
      .connect(signer)
      .deploy(
        linethRollupAddress,
        destinationChainId,
        l2BlockBuffer,
        minGasLimit,
        maxGasLimit,
        maxInputLengthBuffer,
        defaultAdmin,
        addressFilter,
        l2BlockDurationSeconds,
        blockNumberDeadlineBuffer,
      );

    await LogContractDeployment(contractName, contract);
    const contractAddress = await contract.getAddress();

    const args = [
      linethRollupAddress,
      destinationChainId,
      l2BlockBuffer,
      minGasLimit,
      maxGasLimit,
      maxInputLengthBuffer,
      defaultAdmin,
      addressFilter,
      l2BlockDurationSeconds,
      blockNumberDeadlineBuffer,
    ];
    await tryVerifyContractWithConstructorArgs(
      contractAddress,
      "src/rollup/forcedTransactions/ForcedTransactionGateway.sol:ForcedTransactionGateway",
      args,
    );
  },
);

export default func;
func.tags = ["ForcedTransactionGateway"];
