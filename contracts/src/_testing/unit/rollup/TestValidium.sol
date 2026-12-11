// SPDX-License-Identifier: AGPL-3.0
pragma solidity 0.8.39;

import { LinethRollupBase } from "../../../rollup/LinethRollupBase.sol";
import { Validium } from "../../../rollup/Validium.sol";
import { FinalizedStateHashing } from "../../../libraries/FinalizedStateHashing.sol";
import { AccessControlUpgradeable } from "@openzeppelin/contracts-upgradeable/access/AccessControlUpgradeable.sol";

/// @custom:oz-upgrades-unsafe-allow missing-initializer
contract TestValidium is Validium {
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

  function setCurrentDataPosition(bytes32 _dataRollingHash, uint256 _dataTailBytes) external {
    currentDataRollingHash = _dataRollingHash;
    currentDataTailBytes = _dataTailBytes;
  }

  function setSlotValue(uint256 _slot, uint256 _value) external {
    assembly {
      sstore(_slot, _value)
    }
  }

  function setLegacyFinalizedShnarf(bytes32 _legacyShnarf) external {
    currentFinalizedShnarf_DEPRECATED = _legacyShnarf;
  }

  function setDataRollingHashExistenceValue(bytes32 _dataRollingHash, uint256 _value) external {
    _dataRollingHashExists[_dataRollingHash] = _value;
  }

  function setForcedTransactionRollingHash(uint256 _forcedTransactionNumber, bytes32 _rollingHash) external {
    forcedTransactionRollingHashes[_forcedTransactionNumber] = _rollingHash;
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
}
