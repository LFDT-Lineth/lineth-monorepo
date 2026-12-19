// SPDX-License-Identifier: Apache-2.0
pragma solidity ^0.8.33;

/**
 * @title ZkEvm rollup interface for pre-existing functions, events and errors.
 * @author Consensys Incorporated
 * @custom:security-contact security-report@linea.build
 */
interface IZkEvmV2 {
  /**
   * @dev DEPRECATED in favor of `StartingBlockHashDoesNotMatch`. No longer thrown: finalization continuity is
   *   checked against `blockHashes` rather than `stateRootHashes`. Retained for ABI compatibility only.
   * @dev Thrown when the starting rootHash does not match the existing state.
   */
  error StartingRootHashDoesNotMatch();

  /**
   * @dev Thrown when zk proof is empty bytes.
   */
  error ProofIsEmpty();

  /**
   * @dev Thrown when no verifier is set for the verifier hash.
   */
  error InvalidVerifierHash();

  /**
   * @dev Thrown when zk proof is invalid.
   */
  error InvalidProof();

  /**
   * @dev Thrown when the call to the verifier runs out of gas or reverts internally.
   */
  error InvalidProofOrProofVerificationRanOutOfGas(string errorReason);
}
