// SPDX-License-Identifier: Apache-2.0
pragma solidity ^0.8.33;

import { IPauseManager } from "../../security/pausing/interfaces/IPauseManager.sol";
import { IPermissionsManager } from "../../security/access/interfaces/IPermissionsManager.sol";

/**
 * @title LinethRollup interface for current functions, structs, events and errors.
 * @author Consensys Incorporated
 * @custom:security-contact security-report@linea.build
 */
interface ILinethRollupBase {
  /**
   * @notice Initialization data structure for the LinethRollup contract.
   * @param initialBlockHash The initial L2 block hash at initialization used for proof verification.
   * @param initialL2BlockNumber The initial block number at initialization.
   * @param genesisTimestamp The L2 genesis timestamp for first initialization.
   * @param defaultVerifier The default verifier for rollup proofs.
   * @param rateLimitPeriodInSeconds The period in which withdrawal amounts and fees will be accumulated.
   * @param rateLimitAmountInWei The limit allowed for withdrawing in the rate limit period.
   * @param roleAddresses The list of role address and roles to assign permissions to.
   * @param pauseTypeRoles The list of pause types to associate with roles.
   * @param unpauseTypeRoles The list of unpause types to associate with roles.
   * @param verifierKeys The initial set of allowed guest-program verifier keys.
   * @param defaultAdmin The account to be given DEFAULT_ADMIN_ROLE on initialization.
   * @param dataRollingHashProvider The address of the dataRollingHash providing contract. Default is address(this).
   * @param addressFilter The address of the address filter.
   */
  struct BaseInitializationData {
    bytes32 initialBlockHash;
    uint256 initialL2BlockNumber;
    uint256 genesisTimestamp;
    address defaultVerifier;
    uint256 rateLimitPeriodInSeconds;
    uint256 rateLimitAmountInWei;
    IPermissionsManager.RoleAddress[] roleAddresses;
    IPauseManager.PauseTypeRole[] pauseTypeRoles;
    IPauseManager.PauseTypeRole[] unpauseTypeRoles;
    bytes32[] verifierKeys;
    address defaultAdmin;
    address dataRollingHashProvider;
    address addressFilter;
  }

  /**
   * @notice Supporting data for finalization with proof.
   * @dev Dynamic-sized fields are placed last for efficient keccaking on public input.
   * @param parentBlockHash The expected L2 parent block hash at the start of this finalization. Execution-rooting continuity check.
   * @param endBlockNumber is the end block finalizing until.
   * @param lastFinalizedTimestamp is the expected last finalized block's timestamp.
   * @param finalTimestamp is the timestamp of the last block being finalized.
   * @param lastFinalizedL1RollingHash is the last stored L2 computed rolling hash used in finalization.
   * @param l1RollingHash is the calculated rolling hash on L2 that is expected to match L1 at l1RollingHashMessageNumber.
   *   Together with l1RollingHashMessageNumber it MAY be the default (EMPTY_HASH / 0) to signal no L1 rolling hash
   *   transition: the defaults are used as-is in the public input, while the last finalized rolling hash and message
   *   number are kept in the stored finalized state. Supplying only one of the two as a default is invalid.
   * @param lastFinalizedL1RollingHashMessageNumber is the last stored L2 computed message number used in finalization.
   * @param l1RollingHashMessageNumber is the calculated message number on L2 that is expected to match the existing L1 rolling hash.
   * @param l2MerkleTreesDepth is the depth of all l2MerkleRoots.
   * @param lastFinalizedForcedTransactionNumber is the last proven forced transaction number processed on L2.
   * @param finalForcedTransactionNumber is the final forced transaction being finalized.
   * @param lastFinalizedForcedTransactionRollingHash is the last proven forced transaction rolling hash.
   * @param finalBlockHash The L2 final block hash that the current finalization ends on.
   * @param parentDataRollingHash The parent dataRollingHash this finalization range starts from. Must match
   *   the on-chain `currentDataRollingHash`.
   * @param endDataRollingHash The end dataRollingHash this finalization range finishes at. Must have been anchored by a prior submission.
   * @param parentDataTailTakeBytes Bytes taken from the tail of the first chunk's payload to start this
   *   range. Must match the on-chain `currentDataTailBytes` and lie in `[0, MAX_DATA_TAIL_BYTES]`.
   * @param finalDataTailDiscardBytes Bytes left unconsumed at the tail of the last chunk's payload after
   *   this range. Must lie in `[0, MAX_DATA_TAIL_BYTES]`; always 0 for calldata submissions. If
   *   `parentDataRollingHash == endDataRollingHash` (same shared chunk, no new chunk anchored),
   *   `parentDataTailTakeBytes` must be strictly greater than `finalDataTailDiscardBytes`.
   * @param l2MerkleRoots is an array of L2 message Merkle roots of depth l2MerkleTreesDepth between last finalized block and finalSubmissionData.finalBlockNumber.
   * @param filteredAddresses is an array of addresses that are filtered from forced transactions.
   * @param verifierKeys is an array of guest-program verifier keys used in this finalization batch.
   * @param l2MessagingBlocksOffsets indicates by offset from currentL2BlockNumber which L2 blocks contain MessageSent events.
   *   Hashed (like l2MerkleRoots/verifierKeys) into the public input.
   */
  struct FinalizationDataV5 {
    bytes32 parentBlockHash;
    uint256 endBlockNumber;
    uint256 lastFinalizedTimestamp;
    uint256 finalTimestamp;
    bytes32 lastFinalizedL1RollingHash;
    bytes32 l1RollingHash;
    uint256 lastFinalizedL1RollingHashMessageNumber;
    uint256 l1RollingHashMessageNumber;
    uint256 l2MerkleTreesDepth;
    uint256 lastFinalizedForcedTransactionNumber;
    uint256 finalForcedTransactionNumber;
    bytes32 lastFinalizedForcedTransactionRollingHash;
    bytes32 finalBlockHash;
    bytes32 parentDataRollingHash;
    bytes32 endDataRollingHash;
    uint256 parentDataTailTakeBytes;
    uint256 finalDataTailDiscardBytes;
    bytes32[] l2MerkleRoots;
    address[] filteredAddresses;
    bytes32[] verifierKeys;
    bytes l2MessagingBlocksOffsets;
  }

  /**
   * @notice Emitted when the LinethRollup contract version has changed.
   * @dev All bytes8 values are string based SemVer in the format M.m - e.g. "6.0".
   * @param previousVersion The previous version.
   * @param newVersion The new version.
   */
  event LineaRollupVersionChanged(bytes8 indexed previousVersion, bytes8 indexed newVersion);

  /**
   * @notice Emitted when a verifier is set for a particular proof type.
   * @param verifierAddress The indexed new verifier address being set.
   * @param proofType The indexed proof type/index that the verifier is mapped to.
   * @param verifierSetBy The index address who set the verifier at the mapping.
   * @param oldVerifierAddress Indicates the previous address mapped to the proof type.
   * @dev The verifier will be set by an account with the VERIFIER_SETTER_ROLE. Typically the Safe.
   * @dev The oldVerifierAddress can be the zero address.
   */
  event VerifierAddressChanged(
    address indexed verifierAddress,
    uint256 indexed proofType,
    address indexed verifierSetBy,
    address oldVerifierAddress
  );

  /**
   * @notice Emitted when guest-program verifier keys are added to the allowed set.
   * @param verifierKeys The verifier keys being set.
   */
  event VerifierKeysSet(bytes32[] verifierKeys);

  /**
   * @notice Emitted when guest-program verifier keys are removed from the allowed set.
   * @param verifierKeys The verifier keys being unset.
   */
  event VerifierKeysUnset(bytes32[] verifierKeys);

  /**
   * @notice Emitted when L2 blocks have been finalized on L1.
   * @param startBlockNumber The indexed L2 block number indicating which block the finalization the data starts from.
   * @param endBlockNumber The indexed L2 block number indicating which block the finalization the data ends on.
   * @param endDataRollingHash The indexed end dataRollingHash of the finalized DA stream position.
   * @param finalDataTailDiscardBytes The number of bytes left unconsumed at the tail of the last-folded
   *   chunk of the finalized DA stream position.
   * @param parentBlockHash The parent L2 block hash that the current finalization starts from.
   *   Will be EMPTY_HASH on the first post-upgrade finalization (migration marker).
   * @param finalBlockHash The L2 block hash that the current finalization ends on.
   */
  event DataFinalizedV4(
    uint256 indexed startBlockNumber,
    uint256 indexed endBlockNumber,
    bytes32 indexed endDataRollingHash,
    uint256 finalDataTailDiscardBytes,
    bytes32 parentBlockHash,
    bytes32 finalBlockHash
  );

  /**
   * @notice Emitted once, on `reinitializeLineaRollupV10` / `reinitializeValidiumV3`, indicating the legacy shnarf was set
   *   as the live currentDataRollingHash and anchored into the dataRollingHash membership set.
   * @param migratedDataRollingHash The legacy shnarf value that was migrated.
   */
  event LegacyShnarfMigrated(bytes32 indexed migratedDataRollingHash);

  /**
   * @notice Emitted when L2 blocks have been finalized and the state is updated.
   * @dev Message rolling hash, forced transaction rolling hash, can be retrieved by using their numbered values.
   * @dev These fields can be used to reconstruct the values for `lastFinalizedState`.
   * @dev The `lastFinalizedState` fields are needed for liveness recovery as well as forced transactions.
   * @param blockNumber The indexed L2 block number indicating which block the finalization the data ends on.
   * @param timestamp The timestamp of the last block being finalized.
   * @param messageNumber The finalized L1 rolling hash message number, as stored in `currentFinalizedState`. Equal to
   *   the last finalized message number when the finalization passed the default (no transition).
   * @param forcedTransactionNumber The final forced transaction finalized.
   */
  event FinalizedStateUpdated(
    uint256 indexed blockNumber,
    uint256 timestamp,
    uint256 messageNumber,
    uint256 forcedTransactionNumber
  );

  /**
   * @notice Emitted when the LinethRollupBase contract is initialized.
   * @param initialContractVersion The initial contract version.
   * @param initializationData The initialization data.
   */
  event LineaRollupBaseInitialized(bytes8 indexed initialContractVersion, BaseInitializationData initializationData);

  /**
   * @dev Thrown when finalizationData.l1RollingHash does not exist on L1 (Feedback loop).
   */
  error L1RollingHashDoesNotExistOnL1(uint256 messageNumber, bytes32 rollingHash);

  /**
   * @dev Thrown when finalization state does not match.
   */
  error FinalizationStateIncorrect(bytes32 expected, bytes32 value);

  /**
   * @dev Thrown when the final block hash equals the zero hash during finalization.
   */
  error FinalizationBlockHashIsZeroHash();

  /**
   * @dev Thrown when the starting block hash does not match the stored block hash on the new finalization path.
   */
  error StartingBlockHashDoesNotMatch();

  /**
   * @dev Thrown when final l2 block timestamp higher than current block.timestamp during finalization.
   */
  error FinalizationInTheFuture(uint256 l2BlockTimestamp, uint256 currentBlockTimestamp);

  /**
   * @dev Thrown when a rolling hash is provided without a corresponding message number.
   */
  error MissingMessageNumberForRollingHash(bytes32 rollingHash);

  /**
   * @dev Thrown when a message number is provided without a corresponding rolling hash.
   */
  error MissingRollingHashForMessageNumber(uint256 messageNumber);

  /**
   * @dev Thrown when a non-zero L1 rolling hash message number is lower than the last finalized one.
   *   Equal is allowed (the pair is carried forward when no new L1 message was anchored).
   * @param messageNumber The L1 rolling hash message number submitted for finalization.
   * @param lastFinalizedMessageNumber The L1 rolling hash message number at the last finalization.
   */
  error L1RollingHashMessageNumberDecreasing(uint256 messageNumber, uint256 lastFinalizedMessageNumber);

  /**
   * @dev Thrown when the final forced transaction number is lower than the last finalized one.
   *   Equal is allowed (no forced transaction was processed in the finalized range).
   * @param forcedTransactionNumber The final forced transaction number submitted for finalization.
   * @param lastFinalizedForcedTransactionNumber The forced transaction number at the last finalization.
   */
  error ForcedTransactionNumberDecreasing(
    uint256 forcedTransactionNumber,
    uint256 lastFinalizedForcedTransactionNumber
  );

  /**
   * @dev Thrown when a final dataRollingHash being finalized was not anchored by a prior submission.
   */
  error FinalDataRollingHashNotAnchored(bytes32 dataRollingHash);

  /**
   * @dev Thrown when the parent dataRollingHash does not continue the previously-finalized position.
   */
  error DataRollingHashNotContinuous(bytes32 expected, bytes32 value);

  /**
   * @dev Thrown when `parentDataTailTakeBytes` does not equal `currentDataTailBytes`.
   */
  error ParentDataTailTakeBytesNotContinuous(uint256 previousDataTailBytes, uint256 parentDataTailTakeBytes);

  /**
   * @dev Thrown when `parentDataTailTakeBytes` or `finalDataTailDiscardBytes` is outside the valid range
   *   `[0, MAX_DATA_TAIL_BYTES]`.
   */
  error DataTailBytesOutOfRange(uint256 dataTailBytes);

  /**
   * @dev Thrown when `parentDataRollingHash == endDataRollingHash` (this finalization does not anchor a new
   *   chunk — it only advances further into an already-anchored, still-shared chunk) but
   *   `parentDataTailTakeBytes` is not strictly greater than `finalDataTailDiscardBytes`, i.e. this
   *   finalization would make no forward progress within that chunk.
   */
  error InvalidDataTailProgression(uint256 parentDataTailTakeBytes, uint256 finalDataTailDiscardBytes);

  /**
   * @dev Thrown when the rollup is missing a forced transaction in the finalization block range.
   */
  error FinalizationDataMissingForcedTransaction(uint256 nextForcedTransactionNumber);

  /**
   * @dev Thrown when an address is not filtered and expected to be.
   */
  error AddressIsNotFiltered(address addressNotFiltered);

  /**
   * @dev Thrown when the verifier keys array provided is empty.
   */
  error VerifierKeysEmpty();

  /**
   * @dev Thrown when a verifier key is not found in the allowed set.
   */
  error VerifierKeyNotFound(bytes32 verifierKey);

  /**
   * @dev Thrown when a verifier key is already set in the allowed set.
   */
  error VerifierKeyAlreadySet(bytes32 verifierKey);

  /**
   * @notice Returns the ABI version and not the reinitialize version.
   * @return contractVersion The contract ABI version.
   */
  function CONTRACT_VERSION() external view returns (string memory contractVersion);

  /**
   * @notice Adds or updates the verifier contract address for a proof type.
   * @dev VERIFIER_SETTER_ROLE is required to execute.
   * @param _newVerifierAddress The address for the verifier contract.
   * @param _proofType The proof type being set/updated.
   */
  function setVerifierAddress(address _newVerifierAddress, uint256 _proofType) external;

  /**
   * @notice Unsets the verifier contract address for a proof type.
   * @dev VERIFIER_UNSETTER_ROLE is required to execute.
   * @param _proofType The proof type being set/updated.
   */
  function unsetVerifierAddress(uint256 _proofType) external;

  /**
   * @notice Adds verifier keys to the allowed set.
   * @dev SET_VERIFIER_KEY_ROLE is required to execute.
   * @param _verifierKeys The verifier keys to add.
   */
  function setVerifierKeys(bytes32[] calldata _verifierKeys) external;

  /**
   * @notice Removes verifier keys from the allowed set.
   * @dev UNSET_VERIFIER_KEY_ROLE is required to execute.
   * @param _verifierKeys The verifier keys to remove.
   */
  function unsetVerifierKeys(bytes32[] calldata _verifierKeys) external;

  /**
   * @notice Finalize compressed blocks with proof.
   * @dev OPERATOR_ROLE is required to execute.
   * @param _aggregatedProof The aggregated proof.
   * @param _proofType The proof type.
   * @param _finalizationData The full finalization data.
   */
  function finalizeBlocks(
    bytes calldata _aggregatedProof,
    uint256 _proofType,
    FinalizationDataV5 calldata _finalizationData
  ) external;
}
