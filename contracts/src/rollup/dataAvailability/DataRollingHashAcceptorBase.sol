// SPDX-License-Identifier: AGPL-3.0
pragma solidity ^0.8.39;

import { IDataRollingHashAcceptorBase } from "./interfaces/IDataRollingHashAcceptorBase.sol";
import { LinethRollupBase } from "../LinethRollupBase.sol";

/**
 * @title Contract to manage shared functions for dataRollingHash accepting and anchoring.
 * @author Consensys Incorporated
 * @custom:security-contact security-report@linea.build
 */
abstract contract DataRollingHashAcceptorBase is LinethRollupBase, IDataRollingHashAcceptorBase {
  /**
   * @notice Accepts and anchors that a dataRollingHash exists.
   * @dev Only the final dataRollingHash of a submission is anchored; any anchored hash can be a parent. The first
   *   parent is EMPTY_HASH (fresh networks) or the migrated legacy shnarf (in-place upgrades).
   * @param _parentDataRollingHash The parent dataRollingHash.
   * @param _storedDataRollingHash The dataRollingHash to anchor.
   */
  function _acceptDataRollingHash(bytes32 _parentDataRollingHash, bytes32 _storedDataRollingHash) internal virtual {
    require(
      _dataRollingHashExists[_parentDataRollingHash] != 0,
      ParentDataRollingHashNotAnchored(_parentDataRollingHash)
    );
    require(
      _dataRollingHashExists[_storedDataRollingHash] == 0,
      DataRollingHashAlreadyAnchored(_storedDataRollingHash)
    );

    _dataRollingHashExists[_storedDataRollingHash] = DATA_ROLLING_HASH_EXISTS_DEFAULT_VALUE;

    emit DataSubmittedV4(_parentDataRollingHash, _storedDataRollingHash);
  }
}
