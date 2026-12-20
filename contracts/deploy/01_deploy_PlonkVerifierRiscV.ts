import { getAddress, toBeHex, zeroPadValue } from "ethers";
import { ethers } from "hardhat";
import { HardhatRuntimeEnvironment } from "hardhat/types";
import { DeployFunction } from "hardhat-deploy/types";

import {
  assertVerifierHash,
  getRequiredEnvVar,
  requireAddressFromRegistryOrEnv,
  setHandoffAddress,
  LogContractDeployment,
  tryVerifyContractWithConstructorArgs,
} from "../common/helpers";
import { getUiSigner, withSignerUiSession } from "../scripts/hardhat/signer-ui-bridge";
import { deployFromFactoryWithOpts } from "../scripts/hardhat/utils";

const RISCV_VERIFIER_CONTRACT_NAMES = [
  "PlonkVerifierDevRiscV",
  "PlonkVerifierForDataAggregationRiscV",
  "PlonkVerifierFullRiscV",
];

/**
 * Deploys a RISC-V PlonkVerifier variant.
 *
 * The RISC-V verifiers keep the dynamic constructor of the legacy ones (a list of named 32-byte values, hashed in
 * the order supplied) but hash with a plain keccak256, without the legacy 128-bit split of high-bit values.
 * This script supplies the four values of the RISC-V guest program's dynamic chain configuration, in its order:
 * chainId, coinbase, l2MessageService, baseFee. There is no isAllowedCircuitId.
 */
const func: DeployFunction = withSignerUiSession(
  "01_deploy_PlonkVerifierRiscV.ts",
  async function (hre: HardhatRuntimeEnvironment) {
    const signer = await getUiSigner(hre);
    const contractName = getRequiredEnvVar("VERIFIER_CONTRACT_NAME");
    if (!RISCV_VERIFIER_CONTRACT_NAMES.includes(contractName)) {
      throw new Error(
        `VERIFIER_CONTRACT_NAME=${contractName} is not a RISC-V verifier. Expected one of: ${RISCV_VERIFIER_CONTRACT_NAMES.join(", ")}. ` +
          "Use the PlonkVerifier tag for the legacy verifiers.",
      );
    }

    const verifierHash = getRequiredEnvVar("VERIFIER_HASH");
    const chainId = getRequiredEnvVar("VERIFIER_CHAIN_ID");
    const baseFee = getRequiredEnvVar("VERIFIER_BASE_FEE");
    const coinbase = getRequiredEnvVar("VERIFIER_COINBASE");
    const l2MessageServiceAddress = requireAddressFromRegistryOrEnv(
      hre.network.name,
      "L2MessageService",
      "L2_MESSAGE_SERVICE_ADDRESS",
    );

    // The hash follows this order, so it must match the order the RISC-V guest program hashes in.
    // Every value is a full 32-byte word: integers are big-endian and addresses are left-padded with 12 zero bytes,
    // so the hashed payload equals abi.encode(uint256 chainId, address coinbase, address l2MessageService, uint256 baseFee).
    const constructorArgs = [
      [
        { value: toBeHex(chainId, 32), name: "chainId" },
        { value: zeroPadValue(getAddress(coinbase), 32), name: "coinbase" },
        { value: zeroPadValue(getAddress(l2MessageServiceAddress), 32), name: "l2MessageServiceAddress" },
        { value: toBeHex(baseFee, 32), name: "baseFee" },
      ],
    ];

    const contract = await deployFromFactoryWithOpts(contractName, signer, {}, ...constructorArgs);

    await LogContractDeployment(contractName, contract);
    const contractAddress = await contract.getAddress();

    await assertVerifierHash(contract, verifierHash);

    setHandoffAddress("VERIFIER_ADDRESS", contractAddress);

    const setVerifierAddress = ethers.concat([
      "0x39689817",
      ethers.AbiCoder.defaultAbiCoder().encode(["address", "bytes32"], [contractAddress, verifierHash]),
    ]);

    console.log("setVerifierAddress calldata:", setVerifierAddress);

    await tryVerifyContractWithConstructorArgs(contractAddress, contractName, constructorArgs);
  },
);
export default func;
func.tags = ["PlonkVerifierRiscV"];
