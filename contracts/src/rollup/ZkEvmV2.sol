// SPDX-License-Identifier: AGPL-3.0
pragma solidity ^0.8.33;

import { AccessControlUpgradeable } from "@openzeppelin/contracts-upgradeable/access/AccessControlUpgradeable.sol";
import { L1MessageServiceBase } from "../messaging/l1/L1MessageServiceBase.sol";
import { IZkEvmV2 } from "./interfaces/IZkEvmV2.sol";

/**
 * @title Contract to manage cross-chain L1 rollup proving.
 * @author Consensys Incorporated
 * @custom:security-contact security-report@linea.build
 */
abstract contract ZkEvmV2 is AccessControlUpgradeable, L1MessageServiceBase, IZkEvmV2 {
  uint256 internal constant MODULO_R = 21888242871839275222246405745257275088548364400416034343698204186575808495617;
  bytes32 public constant OPERATOR_ROLE = keccak256("OPERATOR_ROLE");

  /// @dev DEPRECATED in favor of currentFinalizedTimestamp.
  uint256 private currentTimestamp_DEPRECATED;

  /// @notice The most recent finalized L2 block number.
  uint256 public currentL2BlockNumber;

  /**
   * @notice DEPRECATED in favor of `blockHashes`. L2 state root hashes for blocks finalized before the block-hash
   *   anchoring upgrade; no longer written.
   * @dev Integrations must migrate to `blockHashes` or `DataFinalizedV4.finalBlockHash`. The getter is kept for
   *   historical values and may be removed in a future version.
   */
  mapping(uint256 blockNumber => bytes32 stateRootHash) public stateRootHashes;

  /// @notice The verifier address to use for a verifier hash (as uint256) when proving.
  /// @dev Keyed by verifier hash (as uint256) before verifier hashes; legacy entries can be removed with `unsetVerifierAddress`.
  mapping(uint256 verifierHash => address verifierAddress) public verifiers;

  /// @dev Total contract storage is 54 slots with the gap below.
  /// @dev Keep 50 free storage slots for future implementation updates to avoid storage collision.
  uint256[50] private __gap;
}
