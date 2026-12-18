import { task } from "hardhat/config";

import { assertVerifierHash } from "../../../common/helpers/deployments";
import { getTaskCliOrEnvValue } from "../../../common/helpers/environmentHelper";
import { getUiSigner, runWithSignerUiSession } from "../../../scripts/hardhat/signer-ui-bridge";

/*
    *******************************************************************************************
    1. Deploy the verifier and get the address
    2. Run this script matching the verifier's VERIFIER_HASH
    *******************************************************************************************

    *******************************************************************************************
    DEPLOYER_PRIVATE_KEY=<key> \
    INFURA_API_KEY=<key> \
    pnpm exec hardhat setVerifierAddress \
    --verifier-hash <bytes32> \
    --proxy-address <address> \
    --verifier-address <address> \
    --verifier-name <string> \
    --network sepolia
    *******************************************************************************************
*/

task("setVerifierAddress", "Sets the verifier address on a Message Service contract")
  .addOptionalParam("verifierHash")
  .addOptionalParam("proxyAddress")
  .addOptionalParam("verifierAddress")
  .addOptionalParam("verifierName")
  .setAction(async (taskArgs, hre) => {
    return runWithSignerUiSession(hre, "task:setVerifierAddress", async () => {
      const ethers = hre.ethers;

      const { deployments } = hre;
      const { get } = deployments;

      const verifierHash = getTaskCliOrEnvValue(taskArgs, "verifierHash", "VERIFIER_HASH");
      let LinethRollupAddress = getTaskCliOrEnvValue(taskArgs, "proxyAddress", "LINETH_ROLLUP_ADDRESS");
      const verifierName = getTaskCliOrEnvValue(taskArgs, "verifierContractName", "VERIFIER_CONTRACT_NAME");

      if (LinethRollupAddress === undefined) {
        LinethRollupAddress = (await get("LinethRollup")).address;
      }

      let verifierAddress = getTaskCliOrEnvValue(taskArgs, "verifierAddress", "VERIFIER_ADDRESS");
      if (verifierAddress === undefined) {
        if (verifierName === undefined) {
          throw "Please specify a verifier name e.g. --verifier-contract-name PlonkVerifierDev";
        }
        verifierAddress = (await get(verifierName)).address;
      }

      if (!verifierHash) {
        throw "Please specify a verifierHash";
      }

      await assertVerifierHash(await ethers.getContractAt("IPlonkVerifierRiscV", verifierAddress), verifierHash);

      const signer = await getUiSigner(hre);
      const LinethRollup = await ethers.getContractAt("LinethRollup", LinethRollupAddress, signer);

      console.log(`Setting verifier address ${verifierAddress} with verifier hash ${verifierHash}`);
      const tx = await LinethRollup.setVerifierAddress(verifierAddress, verifierHash);

      console.log("Waiting for transaction to process");
      await tx.wait();

      const checkVerifierIsSet = await LinethRollup.verifiers(verifierHash);
      console.log(`Lineth Rollup implementation added ${checkVerifierIsSet} as new verifier`);
    });
  });
