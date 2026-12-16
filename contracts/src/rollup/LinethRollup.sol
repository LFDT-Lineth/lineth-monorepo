// SPDX-License-Identifier: AGPL-3.0
pragma solidity 0.8.39;

import { LinethRollupBase } from "./LinethRollupBase.sol";
import { Eip4844BlobAcceptor } from "./dataAvailability/Eip4844BlobAcceptor.sol";
import { ClaimMessageV1 } from "../messaging/l1/v1/ClaimMessageV1.sol";
import { AccessControlUpgradeable } from "@openzeppelin/contracts-upgradeable/access/AccessControlUpgradeable.sol";
import { LivenessRecovery } from "./LivenessRecovery.sol";
import { LinethRollupYieldExtension } from "./LinethRollupYieldExtension.sol";
import { InitializationVersionCheck } from "../common/InitializationVersionCheck.sol";
import { ErrorUtils } from "../libraries/ErrorUtils.sol";

/**
 * @title Contract to manage cross-chain messaging on L1, L2 data submission, and rollup proof verification.
 * @author Consensys Incorporated
 * @custom:security-contact security-report@linea.build
 */
contract LinethRollup is
  InitializationVersionCheck,
  LinethRollupBase,
  LinethRollupYieldExtension,
  LivenessRecovery,
  Eip4844BlobAcceptor,
  ClaimMessageV1
{
  /// @custom:oz-upgrades-unsafe-allow constructor
  constructor() {
    _disableInitializers();
  }

  /**
   * @notice Initializes LinethRollup and underlying service dependencies - used for new networks only.
   * @dev DEFAULT_ADMIN_ROLE is set for the security council.
   * @dev OPERATOR_ROLE is set for operators.
   * @dev Note: This is used for new testnets and local/CI testing, and will not replace existing proxy based contracts.
   * @param _initializationData The initial data used for contract initialization.
   * @param _livenessRecoveryOperator The liveness recovery operator address.
   * @param _yieldManager The yield manager address.
   */
  function initialize(
    BaseInitializationData calldata _initializationData,
    address _livenessRecoveryOperator,
    address _yieldManager
  ) external onlyInitializedVersion(0) reinitializer(10) {
    __LinethRollup_init(_initializationData);
    __LivenessRecovery_init(_livenessRecoveryOperator);
    __LinethRollupYieldExtension_init(_yieldManager);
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
  ) public virtual override(AccessControlUpgradeable, LivenessRecovery) {
    super.renounceRole(_role, _account);
  }

  /**
   * @notice Reinitializer for contract version 9.0: migrates the legacy shnarf into the blob-spanning
   *   dataRollingHash model.
   * @dev Call via upgradeAndCall on the ProxyAdmin. `reinitializer(10)` is also consumed by `initialize`, so this
   *   runs at most once and never on a freshly initialized proxy.
   * @dev Sets and anchors the legacy finalized shnarf (a proven value) as `currentDataRollingHash`, then wipes the
   *   deprecated slot. `currentDataTailBytes` stays 0, as legacy finalizations ended on chunk boundaries.
   * @dev The zero check prevents anchoring EMPTY_HASH as a valid parent; legacy shnarfs are never zero.
   * @dev Anchors `_lastFinalizedBlockHash` as the block hash of `currentL2BlockNumber`, the last block finalized
   *   before the upgrade, which the previous version did not store. The next finalization must start from it.
   * @param _lastFinalizedBlockHash The L2 block hash of `currentL2BlockNumber`.
   */
  function reinitializeLineaRollupV10(bytes32 _lastFinalizedBlockHash) external reinitializer(10) {
    bytes32 migratedDataRollingHash = currentFinalizedShnarf_DEPRECATED;
    ErrorUtils.revertIfZeroHash(migratedDataRollingHash);
    ErrorUtils.revertIfZeroHash(_lastFinalizedBlockHash);

    blockHashes[currentL2BlockNumber] = _lastFinalizedBlockHash;

    currentDataRollingHash = migratedDataRollingHash;
    _dataRollingHashExists[migratedDataRollingHash] = DATA_ROLLING_HASH_EXISTS_DEFAULT_VALUE;
    currentFinalizedShnarf_DEPRECATED = EMPTY_HASH;

    emit LegacyShnarfMigrated(migratedDataRollingHash);

    emit LineaRollupVersionChanged(bytes8("8.0"), bytes8(bytes(CONTRACT_VERSION())));
  }
}
