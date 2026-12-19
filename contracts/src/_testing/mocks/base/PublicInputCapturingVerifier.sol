// SPDX-License-Identifier: AGPL-3.0
pragma solidity ^0.8.33;

import { IPlonkVerifier } from "../../../verifiers/interfaces/IPlonkVerifier.sol";

/// @dev Test verifier that accepts any proof and records the public inputs it was asked to verify.
contract PublicInputCapturingVerifier is IPlonkVerifier {
  bytes32 public immutable VERIFIER_HASH;

  uint256[] private lastPublicInputs;

  constructor(bytes32 _verifierHash) {
    VERIFIER_HASH = _verifierHash;
  }

  function getChainConfiguration() external pure returns (bytes32) {
    return bytes32(0);
  }

  function Verify(bytes calldata, uint256[] calldata _publicInputs) external returns (bool) {
    lastPublicInputs = _publicInputs;
    return true;
  }

  function getLastPublicInputs() external view returns (uint256[] memory) {
    return lastPublicInputs;
  }
}
