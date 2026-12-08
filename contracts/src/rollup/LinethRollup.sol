// SPDX-License-Identifier: AGPL-3.0
pragma solidity 0.8.33;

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
   * @dev Should be called using an upgradeAndCall transaction to the ProxyAdmin for live-chain
   *   (in-place) upgrades. `reinitializer(10)` is the OpenZeppelin initializer version (not the
   *   contract version) and guarantees this runs exactly once per proxy; a proxy created with
   *   `initialize` (which also consumes initializer version 10) can never call it.
   * @dev Sets `currentDataRollingHash` to the still-live legacy finalized shnarf and anchors it so the first
   *   post-upgrade submission and finalization chain directly from it. `currentDataTailBytes` stays 0 (legacy
   *   finalizations always ended on a chunk boundary). The deprecated slot is then wiped.
   * @dev Trusts the on-chain `currentFinalizedShnarf_DEPRECATED` value directly: it was itself the proven output of
   *   the prior contract version's `finalizeBlocks` (or its genesis seed).
   * @dev On any real in-place upgrade the legacy shnarf is never EMPTY_HASH (prior versions seed a genesis shnarf at
   *   initialization). The zero check guards against running the migration on a proxy that never held a legacy
   *   shnarf, which would otherwise anchor EMPTY_HASH as a valid parent.
   * @dev The migration is deliberately inlined here rather than shared via the base contract: it is one-time
   *   upgrade code for this deployment only, and fresh deployments or other top-level contracts must not carry it.
   */
  function reinitializeLineaRollupV10() external reinitializer(10) {
    bytes32 migratedDataRollingHash = currentFinalizedShnarf_DEPRECATED;
    ErrorUtils.revertIfZeroHash(migratedDataRollingHash);

    currentDataRollingHash = migratedDataRollingHash;
    _dataRollingHashExists[migratedDataRollingHash] = DATA_ROLLING_HASH_EXISTS_DEFAULT_VALUE;
    currentFinalizedShnarf_DEPRECATED = EMPTY_HASH;

    emit LegacyShnarfMigrated(migratedDataRollingHash);

    emit LineaRollupVersionChanged(bytes8("8.0"), bytes8(bytes(CONTRACT_VERSION())));
  }
}
