// SPDX-License-Identifier: AGPL-3.0
pragma solidity 0.8.33;

import { LinethRollup } from "../../../rollup/LinethRollup.sol";
import { FinalizedStateHashing } from "../../../libraries/FinalizedStateHashing.sol";
import { CalldataBlobAcceptor } from "../../../rollup/dataAvailability/CalldataBlobAcceptor.sol";
import { AccessControlUpgradeable } from "@openzeppelin/contracts-upgradeable/access/AccessControlUpgradeable.sol";
import { EfficientLeftRightKeccak } from "../../../libraries/EfficientLeftRightKeccak.sol";
/// @custom:oz-upgrades-unsafe-allow missing-initializer
contract TestLinethRollup is LinethRollup, CalldataBlobAcceptor {
  function setLivenessRecoveryOperatorAddress(address _livenessRecoveryOperator) external {
    livenessRecoveryOperator = _livenessRecoveryOperator;
  }

  function addRollingHash(uint256 _messageNumber, bytes32 _messageHash) external {
    _addRollingHash(_messageNumber, _messageHash);
  }

  function setRollingHash(uint256 _messageNumber, bytes32 _rollingHash) external {
    rollingHashes[_messageNumber] = _rollingHash;
  }

  function validateAndGetL1RollingHash(
    uint64 _rollingHashMessageNumber,
    uint64 _lastFinalizedRollingHashMessageNumber
  ) external view returns (bytes32) {
    return _validateAndGetL1RollingHash(_rollingHashMessageNumber, _lastFinalizedRollingHashMessageNumber);
  }

  function validateLastFinalizedState(
    uint64 _timestamp,
    uint64 _messageNumber,
    uint64 _forcedTransactionNumber
  ) external view {
    _validateLastFinalizedState(_timestamp, _messageNumber, _forcedTransactionNumber);
  }

  function setupParentDataRollingHash(bytes32 _dataRollingHash) external {
    _dataRollingHashExists[_dataRollingHash] = DATA_ROLLING_HASH_EXISTS_DEFAULT_VALUE;
  }

  function setLastFinalizedBlock(uint256 _blockNumber) external {
    currentL2BlockNumber = _blockNumber;
  }

  function setStateRootHash(uint256 _blockNumber, bytes32 _stateRootHash) external {
    stateRootHashes[_blockNumber] = _stateRootHash;
  }

  function setBlockHash(uint256 _blockNumber, bytes32 _blockHash) external {
    blockHashes[_blockNumber] = _blockHash;
  }

  function setLegacyFinalizedShnarf(bytes32 _legacyShnarf) external {
    currentFinalizedShnarf_DEPRECATED = _legacyShnarf;
  }

  function setCurrentDataPosition(bytes32 _dataRollingHash, uint256 _dataTailBytes) external {
    currentDataRollingHash = _dataRollingHash;
    currentDataTailBytes = _dataTailBytes;
  }

  function setDataRollingHashExistenceValue(bytes32 _dataRollingHash, uint256 _value) external {
    _dataRollingHashExists[_dataRollingHash] = _value;
  }

  function computeDataRollingHash(bytes32 _parentDataRollingHash, bytes32 _chunkHash) external pure returns (bytes32) {
    return EfficientLeftRightKeccak._efficientKeccak(_parentDataRollingHash, _chunkHash);
  }

  function setLastFinalizedState(uint64 _timestamp, uint64 _messageNumber, uint64 _forcedTransactionNumber) external {
    currentFinalizedTimestamp = _timestamp;
    currentFinalizedL1RollingHashMessageNumber = _messageNumber;
    currentFinalizedForcedTransactionNumber = _forcedTransactionNumber;
  }

  function getRawFinalizedStateSlot() external view returns (bytes32 rawSlot) {
    assembly {
      rawSlot := sload(currentFinalizedTimestamp.slot)
    }
  }

  function setLegacyLastFinalizedState(
    uint256 _messageNumber,
    bytes32 _rollingHash,
    uint256 _forcedTransactionNumber,
    bytes32 _forcedTransactionRollingHash,
    uint256 _timestamp
  ) external {
    bytes32 legacyState = FinalizedStateHashing._computeLastFinalizedState(
      _messageNumber,
      _rollingHash,
      _forcedTransactionNumber,
      _forcedTransactionRollingHash,
      _timestamp
    );
    assembly {
      sstore(currentFinalizedTimestamp.slot, legacyState)
    }
  }

  function setForcedTransactionBlockNumber(uint256 _blockNumber) external {
    uint256 currentForcedTxNumber = nextForcedTransactionNumber++;
    forcedTransactionL2BlockNumbers[currentForcedTxNumber] = _blockNumber;
  }

  function setForcedTransactionRollingHash(uint256 _forcedTransactionNumber, bytes32 _rollingHash) external {
    forcedTransactionRollingHashes[_forcedTransactionNumber] = _rollingHash;
  }

  /**
   * @notice Revokes `role` from the calling account.
   * @dev Liveness recovery operator cannot renounce role. Reverts with OnlyNonLivenessRecoveryOperator.
   * @param _role The role to renounce.
   * @param _account The account to renounce - can only be the _msgSender().
   */
  function renounceRole(
    bytes32 _role,
    address _account
  ) public virtual override(LinethRollup, AccessControlUpgradeable) {
    super.renounceRole(_role, _account);
  }

  function setSlotValue(uint256 _slot, uint256 _value) external {
    assembly {
      sstore(_slot, _value)
    }
  }

  function getSlotValue(uint256 _slot) external view returns (uint256 slotValue) {
    assembly {
      slotValue := sload(_slot)
    }
  }

  function addL2MerkleRoots(bytes32[] calldata _newRoot, uint256 _treeDepth) external onlyRole(DEFAULT_ADMIN_ROLE) {
    _addL2MerkleRoots(_newRoot, _treeDepth);
  }

  function generateMerkleRoot(
    bytes32 _leafHash,
    bytes32[] calldata _proof,
    uint32 _leafIndex
  ) external pure returns (bytes32) {
    require(_leafIndex < uint32((2 ** _proof.length) - 1), "leafIndex out of bounds");

    bytes32 node = _leafHash;

    for (uint256 height; height < _proof.length; ++height) {
      if (((_leafIndex >> height) & 1) == 1) {
        node = EfficientLeftRightKeccak._efficientKeccak(_proof[height], node);
      } else {
        node = EfficientLeftRightKeccak._efficientKeccak(node, _proof[height]);
      }
    }

    return node;
  }
}
