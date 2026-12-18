// SPDX-License-Identifier: Apache-2.0
pragma solidity ^0.8.33;

import { IPlonkVerifier } from "./IPlonkVerifier.sol";

/**
 * @title Interface declaring RISC-V verifier functions.
 * @author Consensys Incorporated
 * @custom:security-contact security-report@linea.build
 */
interface IPlonkVerifierRiscV is IPlonkVerifier {
  /**
   * @notice Get the verifier hash identifying this verifier's verifying key.
   * @dev The rollup maps each verifier under this hash.
   * @return verifierHash The verifier hash.
   */
  function VERIFIER_HASH() external view returns (bytes32 verifierHash);
}
