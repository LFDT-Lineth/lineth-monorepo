// SPDX-License-Identifier: Apache-2.0

/**
 * @title Library for computing the last finalized state on L1.
 * @author Consensys Incorporated
 * @custom:security-contact security-report@linea.build
 */
pragma solidity ^0.8.33;

library FinalizedStateHashing {
  /**
   * @notice LEGACY, THROWAWAY: computes the hash-based finalization state used before the three-variable representation.
   * @dev Retained only for the zero-downtime migration fallback, where the slot shared by the `currentFinalized*`
   *   variables may still hold the legacy hash until the first finalization on the new version. Delete (with the
   *   whole library) once all networks have finalized once on the new version.
   * @dev Using assembly this way is cheaper gas wise.
   * @param _messageNumber Is the last L2 computed L1 message number in the finalization.
   * @param _messageRollingHash Is the last L2 computed L1 rolling hash in the finalization.
   * @param _forcedTransactionNumber Is the last processed forced transaction on L2's number.
   * @param _forcedTransactionRollingHash Is the last processed forced transaction on L2's rolling hash.
   * @param _timestamp The final timestamp in the finalization.
   * @return hashedFinalizationState The hashed finalization state.
   */
  function _computeLastFinalizedState(
    uint256 _messageNumber,
    bytes32 _messageRollingHash,
    uint256 _forcedTransactionNumber,
    bytes32 _forcedTransactionRollingHash,
    uint256 _timestamp
  ) internal pure returns (bytes32 hashedFinalizationState) {
    assembly {
      let mPtr := mload(0x40)
      mstore(mPtr, _messageNumber)
      mstore(add(mPtr, 0x20), _messageRollingHash)
      mstore(add(mPtr, 0x40), _forcedTransactionNumber)
      mstore(add(mPtr, 0x60), _forcedTransactionRollingHash)
      mstore(add(mPtr, 0x80), _timestamp)
      hashedFinalizationState := keccak256(mPtr, 0xa0)
    }
  }
}
