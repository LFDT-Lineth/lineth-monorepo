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
   * @notice DEPRECATED in favor of `blockHashes`. The L2 state root hash mapped by block number, for blocks
   *   finalized before the block-hash anchoring upgrade only.
   * @dev CONSUMER NOTICE: this mapping is no longer written. Finalizations from the block-hash anchoring upgrade
   *   onwards store the final L2 block hash in `blockHashes[endBlockNumber]` and leave this mapping at EMPTY_HASH
   *   for the finalized block number. Integrations reading `stateRootHashes(blockNumber)` to track finalization
   *   must migrate to `blockHashes(blockNumber)` (or the `DataFinalizedV4` event's `finalBlockHash`).
   * @dev Retained in its original storage slot, with its public getter, so historical values remain readable.
   *   The getter may be removed in a future version. Do not use for new logic.
   */
  mapping(uint256 blockNumber => bytes32 stateRootHash) public stateRootHashes;

  /// @notice The verifier address to use for a proof type when proving.
  mapping(uint256 proofType => address verifierAddress) public verifiers;

  /// @dev Total contract storage is 54 slots with the gap below.
  /// @dev Keep 50 free storage slots for future implementation updates to avoid storage collision.
  uint256[50] private __gap;
}
