// SPDX-License-Identifier: AGPL-3.0
pragma solidity ^0.8.33;

import { IPlonkVerifier } from "../../verifiers/interfaces/IPlonkVerifier.sol";

contract IntegrationTestTrueVerifier is IPlonkVerifier {
  /// @dev This contract is used for integration testing. Chain configuration is not set.
  bytes32 public constant VERIFIER_HASH = keccak256("IntegrationTestTrueVerifier");

  function getChainConfiguration() external pure returns (bytes32) {
    return bytes32(0);
  }

  /// @dev Always returns true for quick turnaround testing.
  function Verify(bytes calldata, uint256[] calldata) external pure returns (bool) {
    return true;
  }
}
