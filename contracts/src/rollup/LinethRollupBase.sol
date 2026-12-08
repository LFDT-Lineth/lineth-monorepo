// SPDX-License-Identifier: AGPL-3.0
pragma solidity ^0.8.33;

import { SafeCastUpgradeable } from "@openzeppelin/contracts-upgradeable/utils/math/SafeCastUpgradeable.sol";
import { AccessControlUpgradeable } from "@openzeppelin/contracts-upgradeable/access/AccessControlUpgradeable.sol";
import { L1MessageService } from "../messaging/l1/L1MessageService.sol";
import { ZkEvmV2 } from "./ZkEvmV2.sol";
import { ILinethRollupBase } from "./interfaces/ILinethRollupBase.sol";
import { IProvideDataRollingHash } from "./dataAvailability/interfaces/IProvideDataRollingHash.sol";
import { PermissionsManager } from "../security/access/PermissionsManager.sol";
import { IPlonkVerifier } from "../verifiers/interfaces/IPlonkVerifier.sol";
import { FinalizedStateHashing } from "../libraries/FinalizedStateHashing.sol";
import { EfficientLeftRightKeccak } from "../libraries/EfficientLeftRightKeccak.sol";
import { IAcceptForcedTransactions } from "./forcedTransactions/interfaces/IAcceptForcedTransactions.sol";
import { IGenericErrors } from "../interfaces/IGenericErrors.sol";
import { IAddressFilter } from "./forcedTransactions/interfaces/IAddressFilter.sol";
import { ErrorUtils } from "../libraries/ErrorUtils.sol";

/**
 * @title Contract to manage cross-chain messaging on L1, L2 data submission, and rollup proof verification.
 * @author Consensys Incorporated
 * @custom:security-contact security-report@linea.build
 */
abstract contract LinethRollupBase is
  AccessControlUpgradeable,
  ZkEvmV2,
  L1MessageService,
  PermissionsManager,
  IAcceptForcedTransactions,
  ILinethRollupBase,
  IProvideDataRollingHash
{
  /// @notice The role required to set/add proof verifiers by type.
  bytes32 public constant VERIFIER_SETTER_ROLE = keccak256("VERIFIER_SETTER_ROLE");

  /// @notice The role required to unset proof verifiers by type.
  bytes32 public constant VERIFIER_UNSETTER_ROLE = keccak256("VERIFIER_UNSETTER_ROLE");

  /// @notice The role required to set the address filter.
  bytes32 public constant SET_ADDRESS_FILTER_ROLE = keccak256("SET_ADDRESS_FILTER_ROLE");

  /// @notice The role required to send forced transactions.
  bytes32 public constant FORCED_TRANSACTION_SENDER_ROLE = keccak256("FORCED_TRANSACTION_SENDER_ROLE");

  /// @notice The role required to set the forced transaction fee.
  bytes32 public constant FORCED_TRANSACTION_FEE_SETTER_ROLE = keccak256("FORCED_TRANSACTION_FEE_SETTER_ROLE");

  /// @notice The role required to add guest-program keys.
  bytes32 public constant SET_PROGRAM_KEY_ROLE = keccak256("SET_PROGRAM_KEY_ROLE");

  /// @notice The role required to remove guest-program keys.
  bytes32 public constant UNSET_PROGRAM_KEY_ROLE = keccak256("UNSET_PROGRAM_KEY_ROLE");

  /// @notice The empty hash value.
  bytes32 internal constant EMPTY_HASH = 0x0;

  /// @notice Value indicating a dataRollingHash is anchored in `_dataRollingHashExists`.
  uint256 internal constant DATA_ROLLING_HASH_EXISTS_DEFAULT_VALUE = 1;

  /// @notice Maximum valid `parentDataTailTakeBytes`/`finalDataTailDiscardBytes` value: a blob's
  ///   254-bit-packed usable payload length, minus one. Calldata submissions always use 0.
  uint256 internal constant MAX_DATA_TAIL_BYTES = 130046;

  /// @notice Number of low-order bits of the finalized state slot used by the three packed uint64
  ///   `currentFinalized*` variables. Any bit set above this means the slot still holds the legacy hash.
  uint256 internal constant FINALIZED_STATE_USED_BITS = 192;

  /// @notice This is the ABI version and not the reinitialize version.
  string private constant _CONTRACT_VERSION = "9.0";

  /// @dev DEPRECATED in favor of the single _dataRollingHashExists mapping.
  mapping(bytes32 dataHash => bytes32 finalStateRootHash) private dataFinalStateRootHashes_DEPRECATED;
  /// @dev DEPRECATED in favor of the single _dataRollingHashExists mapping.
  mapping(bytes32 dataHash => bytes32 parentHash) private dataParents_DEPRECATED;
  /// @dev DEPRECATED in favor of the single _dataRollingHashExists mapping.
  mapping(bytes32 dataHash => bytes32 shnarfHash) private dataShnarfHashes_DEPRECATED;
  /// @dev DEPRECATED in favor of the single _dataRollingHashExists mapping.
  mapping(bytes32 dataHash => uint256 startingBlock) private dataStartingBlock_DEPRECATED;
  /// @dev DEPRECATED in favor of the single _dataRollingHashExists mapping.
  mapping(bytes32 dataHash => uint256 endingBlock) private dataEndingBlock_DEPRECATED;

  /// @dev DEPRECATED in favor of currentFinalizedL1RollingHashMessageNumber.
  uint256 private currentL2StoredL1MessageNumber_DEPRECATED;
  /// @dev DEPRECATED, the rolling hash is looked up from `rollingHashes` by message number.
  bytes32 private currentL2StoredL1RollingHash_DEPRECATED;

  /**
   * @notice DEPRECATED. Retained in its original storage slot to hold the last legacy shnarf for the
   *   one-time legacy-shnarf migration performed by the top-level reinitializers (`LinethRollup.reinitializeLineaRollupV10`,
   *   `Validium.reinitializeValidiumV3`). The base contract never reads or writes it.
   * @dev Wiped to EMPTY_HASH once migrated; never written again. Do not use for new logic.
   * @dev CONSUMER NOTICE: integrations reading the finalized shnarf must migrate to `currentDataRollingHash`
   *   (paired with `currentDataTailBytes`). The getter may be removed in a future version.
   */
  bytes32 public currentFinalizedShnarf_DEPRECATED;

  /**
   * @dev The only mapping used for data submission tracking. Keys are anchored dataRollingHash
   *   values (previously shnarfs); only the final dataRollingHash of each submission is anchored.
   *   Membership-only — execution continuity no longer travels with the DA accumulator.
   */
  mapping(bytes32 dataRollingHash => uint256 exists) internal _dataRollingHashExists;

  /**
   * @notice The L2 block timestamp of the last finalization.
   * @dev `currentFinalizedTimestamp`, `currentFinalizedL1RollingHashMessageNumber` and
   *   `currentFinalizedForcedTransactionNumber` are packed by the compiler into the single storage slot that
   *   formerly held the `currentFinalizedState` hash (the three uint64s occupy offsets 0, 8 and 16).
   * @dev Until the first finalization after an in-place upgrade, the slot still holds the legacy hash, so these
   *   three variables read as fragments of that hash and are meaningless (see `_validateLastFinalizedState`).
   */
  uint64 public currentFinalizedTimestamp;

  /**
   * @notice The L2 computed L1 rolling hash message number of the last finalization.
   * @dev Shares the slot formerly holding the `currentFinalizedState` hash, see `currentFinalizedTimestamp`.
   *   Meaningless until the first finalization after an in-place upgrade.
   */
  uint64 public currentFinalizedL1RollingHashMessageNumber;

  /**
   * @notice The forced transaction number of the last finalization.
   * @dev Shares the slot formerly holding the `currentFinalizedState` hash, see `currentFinalizedTimestamp`.
   *   Meaningless until the first finalization after an in-place upgrade.
   */
  uint64 public currentFinalizedForcedTransactionNumber;

  /**
   * @dev TEMPORARY MIGRATION CODE (throwaway): occupies the upper 64 bits of the slot shared with the three
   *   `currentFinalized*` variables. Before the first finalization after an in-place upgrade it holds the upper
   *   bits of the legacy finalized state hash; it is zeroed whenever the finalized state is stored, which is what
   *   `_validateLastFinalizedState` relies on to tell live values from the legacy hash. Never holds anything else.
   */
  uint64 private _legacyFinalizedStateHashUpperBits;

  /// @notice The address of the liveness recovery operator.
  /// @dev This address is granted the OPERATOR_ROLE after six months of finalization inactivity by the current operators.
  address public livenessRecoveryOperator;

  /// @notice The address of the dataRollingHash provider.
  /// @dev Default is address(this).
  IProvideDataRollingHash public dataRollingHashProvider;

  /// @dev The unique forced transaction number.
  uint256 public nextForcedTransactionNumber;

  /// @dev The expected L2 block numbers for forced transactions.
  mapping(uint256 forcedTransactionNumber => uint256 l2BlockNumber) public forcedTransactionL2BlockNumbers;

  /// @dev The rolling hash for a forced transaction.
  mapping(uint256 forcedTransactionNumber => bytes32 rollingHash) public forcedTransactionRollingHashes;

  /// @dev The forced transaction fee in wei.
  uint256 public forcedTransactionFeeInWei;

  /// @notice The address of the address filter.
  IAddressFilter public addressFilter;

  /// @notice Allowed guest-program keys, managed by SET_PROGRAM_KEY_ROLE / UNSET_PROGRAM_KEY_ROLE.
  mapping(bytes32 programKey => bool exists) public programKeys;

  /**
   * @notice The L2 block hash stored per block number. Populated on finalization and at initialization.
   * @dev Replaces the DEPRECATED `stateRootHashes` mapping, which is no longer written. Consumers tracking
   *   finalized L2 state must read from here. EMPTY_HASH for blocks finalized before the block-hash anchoring
   *   upgrade; those only have a legacy `stateRootHashes` entry.
   */
  mapping(uint256 blockNumber => bytes32 blockHash) public blockHashes;

  /**
   * @notice The current live end dataRollingHash of the finalized DA stream position.
   * @dev Directly readable on-chain so the coordinator can determine where to build the next
   *   submission/finalization from. EMPTY_HASH with `currentDataTailBytes == 0` marks a
   *   fresh network or one awaiting the one-time legacy-shnarf bridge (see `currentFinalizedShnarf_DEPRECATED`).
   * @dev Appended at the end of the layout (taken from `__gap_LinethRollup`) to avoid shifting existing slots.
   */
  bytes32 public currentDataRollingHash;

  /**
   * @notice The last finalization's `finalDataTailDiscardBytes`, paired with `currentDataRollingHash`.
   *   The next finalization's `parentDataTailTakeBytes` must equal this value.
   * @dev Always 0 for calldata-based submissions; only EIP-4844 blob submissions advance it.
   */
  uint256 public currentDataTailBytes;

  /// @dev Keep 46 free storage slots for inheriting contracts (reduced from 50 for the four new slots above:
  ///   `programKeys`, `blockHashes`, `currentDataRollingHash`, `currentDataTailBytes`).
  uint256[46] private __gap_LinethRollup;

  /// @custom:oz-upgrades-unsafe-allow constructor
  constructor() {
    _disableInitializers();
  }

  /**
   * @notice Initializes LinethRollup and underlying service dependencies - used for new networks only.
   * @dev `currentDataRollingHash` is deterministically seeded from `initialBlockHash` and anchored into
   *   `_dataRollingHashExists`. `currentDataTailBytes`/`currentFinalizedShnarf_DEPRECATED` are
   *   left at zero — fresh networks have no legacy shnarf to migrate from.
   * @param _initializationData The initial data used for contract initialization.
   */
  function __LinethRollup_init(BaseInitializationData calldata _initializationData) internal virtual onlyInitializing {
    ErrorUtils.revertIfZeroAddress(_initializationData.defaultVerifier);
    ErrorUtils.revertIfZeroAddress(_initializationData.addressFilter);

    __PauseManager_init(_initializationData.pauseTypeRoles, _initializationData.unpauseTypeRoles);

    __MessageService_init(_initializationData.rateLimitPeriodInSeconds, _initializationData.rateLimitAmountInWei);

    ErrorUtils.revertIfZeroAddress(_initializationData.defaultAdmin);

    /**
     * @dev DEFAULT_ADMIN_ROLE is set for the security council explicitly,
     * as the permissions init purposefully does not allow DEFAULT_ADMIN_ROLE to be set.
     */
    _grantRole(DEFAULT_ADMIN_ROLE, _initializationData.defaultAdmin);

    __Permissions_init(_initializationData.roleAddresses);

    verifiers[0] = _initializationData.defaultVerifier;

    ErrorUtils.revertIfZeroHash(_initializationData.initialBlockHash);
    currentL2BlockNumber = _initializationData.initialL2BlockNumber;
    blockHashes[_initializationData.initialL2BlockNumber] = _initializationData.initialBlockHash;

    bytes32 genesisDataRollingHash = EfficientLeftRightKeccak._efficientKeccak(
      EMPTY_HASH,
      _initializationData.initialBlockHash
    );
    currentDataRollingHash = genesisDataRollingHash;
    _dataRollingHashExists[genesisDataRollingHash] = DATA_ROLLING_HASH_EXISTS_DEFAULT_VALUE;

    currentFinalizedTimestamp = SafeCastUpgradeable.toUint64(_initializationData.genesisTimestamp);
    currentFinalizedL1RollingHashMessageNumber = 0;
    currentFinalizedForcedTransactionNumber = 0;

    nextForcedTransactionNumber = 1;

    address dataRollingHashProviderAddress = _initializationData.dataRollingHashProvider;

    if (dataRollingHashProviderAddress == address(0)) {
      dataRollingHashProviderAddress = address(this);
    }

    dataRollingHashProvider = IProvideDataRollingHash(dataRollingHashProviderAddress);

    addressFilter = IAddressFilter(_initializationData.addressFilter);

    // Seed the initial allowed program keys.
    for (uint256 i; i < _initializationData.programKeys.length; i++) {
      ErrorUtils.revertIfZeroHash(_initializationData.programKeys[i]);
      programKeys[_initializationData.programKeys[i]] = true;
    }
    if (_initializationData.programKeys.length > 0) {
      emit ProgramKeysSet(_initializationData.programKeys);
    }

    emit LineaRollupBaseInitialized(bytes8(bytes(CONTRACT_VERSION())), _initializationData);
  }

  /**
   * @notice Returns the ABI version and not the reinitialize version.
   * @return contractVersion The contract ABI version.
   */
  function CONTRACT_VERSION() public view virtual returns (string memory contractVersion) {
    contractVersion = _CONTRACT_VERSION;
  }

  /**
   * @notice Provides state fields for forced transactions.
   * @dev Reverts with `FinalizationStateIncorrect` if the supplied last finalized state is not the current one.
   * @param _lastFinalizedTimestamp The last finalized L2 block timestamp.
   * @param _lastFinalizedL1RollingHashMessageNumber The last finalized L1 rolling hash message number.
   * @param _lastFinalizedForcedTransactionNumber The last finalized forced transaction number.
   * @return previousForcedTransactionRollingHash The previous forced transaction rolling hash.
   * @return previousForcedTransactionBlockDeadline The previous forced transaction block deadline.
   * @return currentFinalizedL2BlockNumber The current finalized L2 block number.
   * @return forcedTransactionFeeAmount The forced transaction fee.
   */
  function getRequiredForcedTransactionFields(
    uint64 _lastFinalizedTimestamp,
    uint64 _lastFinalizedL1RollingHashMessageNumber,
    uint64 _lastFinalizedForcedTransactionNumber
  )
    external
    view
    returns (
      bytes32 previousForcedTransactionRollingHash,
      uint256 previousForcedTransactionBlockDeadline,
      uint256 currentFinalizedL2BlockNumber,
      uint256 forcedTransactionFeeAmount
    )
  {
    _validateLastFinalizedState(
      _lastFinalizedTimestamp,
      _lastFinalizedL1RollingHashMessageNumber,
      _lastFinalizedForcedTransactionNumber
    );

    uint256 previousForcedTransactionNumber = nextForcedTransactionNumber - 1;
    unchecked {
      previousForcedTransactionRollingHash = forcedTransactionRollingHashes[previousForcedTransactionNumber];
      previousForcedTransactionBlockDeadline = forcedTransactionL2BlockNumbers[previousForcedTransactionNumber];
      currentFinalizedL2BlockNumber = currentL2BlockNumber;
      forcedTransactionFeeAmount = forcedTransactionFeeInWei;
    }
  }

  /**
   * @notice Sets the forced transaction fee.
   * @dev FORCED_TRANSACTION_FEE_SETTER_ROLE is required to set the forced transaction fee.
   * @param _forcedTransactionFeeInWei The forced transaction fee in wei.
   */
  function setForcedTransactionFee(
    uint256 _forcedTransactionFeeInWei
  ) external onlyRole(FORCED_TRANSACTION_FEE_SETTER_ROLE) {
    require(_forcedTransactionFeeInWei > 0, IGenericErrors.ZeroValueNotAllowed());
    forcedTransactionFeeInWei = _forcedTransactionFeeInWei;
    emit ForcedTransactionFeeSet(_forcedTransactionFeeInWei);
  }

  /**
   * @notice Stores forced transaction details required for proving feedback loop.
   * @dev FORCED_TRANSACTION_SENDER_ROLE is required to store a forced transaction.
   * @dev The forced transaction number is incremented for the next transaction post storage.
   * @param _forcedTransactionRollingHash The rolling hash for all the forced transaction fields.
   * @param _from The recovered signer's from address.
   * @param _blockNumberDeadline The maximum expected L2 block number processing will occur by.
   * @param _rlpEncodedSignedTransaction The RLP encoded type 02 transaction payload including signature.
   */
  function storeForcedTransaction(
    bytes32 _forcedTransactionRollingHash,
    address _from,
    uint256 _blockNumberDeadline,
    bytes calldata _rlpEncodedSignedTransaction
  ) external payable virtual onlyRole(FORCED_TRANSACTION_SENDER_ROLE) {
    unchecked {
      require(_rlpEncodedSignedTransaction.length > 0, IGenericErrors.ZeroLengthNotAllowed());
      require(_blockNumberDeadline > 0, IGenericErrors.ZeroValueNotAllowed());
      ErrorUtils.revertIfZeroAddress(_from);
      ErrorUtils.revertIfZeroHash(_forcedTransactionRollingHash);

      uint256 forcedTransactionNumber = nextForcedTransactionNumber++;

      require(
        forcedTransactionL2BlockNumbers[forcedTransactionNumber - 1] < _blockNumberDeadline,
        ForcedTransactionExistsForBlockOrIsTooLow(_blockNumberDeadline)
      );

      forcedTransactionRollingHashes[forcedTransactionNumber] = _forcedTransactionRollingHash;
      forcedTransactionL2BlockNumbers[forcedTransactionNumber] = _blockNumberDeadline;

      emit ForcedTransactionAdded(
        forcedTransactionNumber,
        _from,
        _blockNumberDeadline,
        _forcedTransactionRollingHash,
        _rlpEncodedSignedTransaction
      );
    }
  }

  /**
   * @notice Adds or updates the verifier contract address for a proof type.
   * @dev VERIFIER_SETTER_ROLE is required to execute.
   * @param _newVerifierAddress The address for the verifier contract.
   * @param _proofType The proof type being set/updated.
   */
  function setVerifierAddress(address _newVerifierAddress, uint256 _proofType) external onlyRole(VERIFIER_SETTER_ROLE) {
    ErrorUtils.revertIfZeroAddress(_newVerifierAddress);

    emit VerifierAddressChanged(_newVerifierAddress, _proofType, msg.sender, verifiers[_proofType]);

    verifiers[_proofType] = _newVerifierAddress;
  }

  /**
   * @notice Unset the verifier contract address for a proof type.
   * @dev VERIFIER_UNSETTER_ROLE is required to execute.
   * @param _proofType The proof type being set/updated.
   */
  function unsetVerifierAddress(uint256 _proofType) external onlyRole(VERIFIER_UNSETTER_ROLE) {
    emit VerifierAddressChanged(address(0), _proofType, msg.sender, verifiers[_proofType]);

    delete verifiers[_proofType];
  }

  /**
   * @notice Adds guest-program keys to the allowed set.
   * @dev SET_PROGRAM_KEY_ROLE is required to execute.
   * @param _programKeys The program keys to add.
   */
  function setProgramKeys(bytes32[] calldata _programKeys) external onlyRole(SET_PROGRAM_KEY_ROLE) {
    require(_programKeys.length > 0, ProgramKeysEmpty());
    for (uint256 i; i < _programKeys.length; i++) {
      ErrorUtils.revertIfZeroHash(_programKeys[i]);
      require(!programKeys[_programKeys[i]], ProgramKeyAlreadySet(_programKeys[i]));
      programKeys[_programKeys[i]] = true;
    }
    emit ProgramKeysSet(_programKeys);
  }

  /**
   * @notice Removes guest-program keys from the allowed set.
   * @dev UNSET_PROGRAM_KEY_ROLE is required to execute.
   * @param _programKeys The program keys to remove.
   */
  function unsetProgramKeys(bytes32[] calldata _programKeys) external onlyRole(UNSET_PROGRAM_KEY_ROLE) {
    require(_programKeys.length > 0, ProgramKeysEmpty());
    for (uint256 i; i < _programKeys.length; i++) {
      require(programKeys[_programKeys[i]], ProgramKeyNotFound(_programKeys[i]));
      delete programKeys[_programKeys[i]];
    }
    emit ProgramKeysUnset(_programKeys);
  }

  /**
   * @notice Sets the address filter.
   * @dev SET_ADDRESS_FILTER_ROLE is required to execute.
   * @param _addressFilter The address filter value.
   */
  function setAddressFilter(address _addressFilter) external onlyRole(SET_ADDRESS_FILTER_ROLE) {
    ErrorUtils.revertIfZeroAddress(_addressFilter);
    address oldAddressFilter = address(addressFilter);

    if (_addressFilter != oldAddressFilter) {
      addressFilter = IAddressFilter(_addressFilter);
      emit AddressFilterChanged(oldAddressFilter, _addressFilter);
    }
  }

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
  ) external virtual whenTypeAndGeneralNotPaused(PauseType.FINALIZATION) onlyRole(OPERATOR_ROLE) {
    if (_aggregatedProof.length == 0) {
      revert ProofIsEmpty();
    }

    address verifier = verifiers[_proofType];

    if (verifier == address(0)) {
      revert InvalidProofType();
    }

    bytes32 l1RollingHash = _validateAndGetL1RollingHash(
      _finalizationData.l1RollingHashMessageNumber,
      _finalizationData.lastFinalizedL1RollingHashMessageNumber
    );

    /// @dev Unlike the L1 message number, zero is not a "no change" marker for forced transactions, so there is no
    ///   special case: number zero simply reads the never-written entry and yields EMPTY_HASH.
    bytes32 finalForcedTransactionRollingHash = forcedTransactionRollingHashes[
      _finalizationData.finalForcedTransactionNumber
    ];

    if (_finalizationData.finalForcedTransactionNumber > 0 && finalForcedTransactionRollingHash == EMPTY_HASH) {
      revert MissingRollingHashForForcedTransactionNumber(_finalizationData.finalForcedTransactionNumber);
    }

    _validateProgramKeys(_finalizationData.programKeys);

    _finalizeBlocks(_finalizationData, currentL2BlockNumber);

    /// @dev The last finalized forced transaction number was authenticated in `_finalizeBlocks`, so this lookup
    ///   only happens for an authenticated number.
    _verifyProof(
      _computePublicInput(
        _finalizationData,
        l1RollingHash,
        forcedTransactionRollingHashes[_finalizationData.lastFinalizedForcedTransactionNumber],
        finalForcedTransactionRollingHash,
        IPlonkVerifier(verifier).getChainConfiguration()
      ),
      verifier,
      _aggregatedProof
    );
  }

  /**
   * @notice Internal function to finalize compressed blocks.
   * @dev Block-hash anchoring replaced state-root anchoring. If blockHashes[_lastFinalizedBlock] is EMPTY_HASH
   *   the parent was finalized under the legacy state-root model, so this is the one-time migration round:
   *   `_finalizationData.parentBlockHash` must also be EMPTY_HASH and the guest program treats the round as a
   *   migration, binding the legacy parent state root in the proof rather than a parent block hash.
   * @dev Every round after the migration must supply the non-zero parent block hash anchored by the previous
   *   finalization, and every finalization (including the migration round) must anchor a non-zero final block hash.
   * @dev Validation order is deliberate: calldata-only checks (forced transaction number monotonicity, filtered
   *   addresses) run first, then the caller-supplied last finalized tuple is authenticated against
   *   stored finalized state, and only then are the remaining storage reads performed. The L1 rolling hash
   *   monotonicity check and `rollingHashes` lookup are performed earlier by `finalizeBlocks`
   *   (see `_validateAndGetL1RollingHash`), so a stale last finalized tuple may surface there first. Any mismatch
   *   reverts the whole finalization either way.
   * @param _finalizationData The full finalization data.
   * @param _lastFinalizedBlock The last finalized block number.
   */
  function _finalizeBlocks(FinalizationDataV5 calldata _finalizationData, uint256 _lastFinalizedBlock) internal {
    /// @dev The final forced transaction number may stay equal to the last finalized one (no forced transaction
    ///   processed in this range) or advance, but it may never go backwards. The guest program already enforces
    ///   this; the explicit on-chain check is an additional safeguard for finalization paths that do not rely on a
    ///   zk proof (e.g. signed attestations). `lastFinalizedForcedTransactionNumber` is authenticated against
    ///   stored finalized state below.
    require(
      _finalizationData.finalForcedTransactionNumber >= _finalizationData.lastFinalizedForcedTransactionNumber,
      ForcedTransactionNumberDecreasing(
        _finalizationData.finalForcedTransactionNumber,
        _finalizationData.lastFinalizedForcedTransactionNumber
      )
    );

    _validateFilteredAddresses(_finalizationData.filteredAddresses);

    _validateLastFinalizedState(
      _finalizationData.lastFinalizedTimestamp,
      _finalizationData.lastFinalizedL1RollingHashMessageNumber,
      _finalizationData.lastFinalizedForcedTransactionNumber
    );

    require(
      _finalizationData.finalTimestamp < block.timestamp,
      FinalizationInTheFuture(_finalizationData.finalTimestamp, block.timestamp)
    );

    /// @dev Check the next forced transaction is outside the scope of our finalization for censorship resistance checking.
    unchecked {
      /// @dev Widened to uint256 before adding, as `finalForcedTransactionNumber` is a uint64 that would wrap at max.
      uint256 nextForcedTransactionNumberToCheck = uint256(_finalizationData.finalForcedTransactionNumber) + 1;
      uint256 nextFinalizationStartingForcedTxNumber = forcedTransactionL2BlockNumbers[
        nextForcedTransactionNumberToCheck
      ];

      require(
        nextFinalizationStartingForcedTxNumber == 0 ||
          nextFinalizationStartingForcedTxNumber > _finalizationData.endBlockNumber,
        FinalizationDataMissingForcedTransaction(nextForcedTransactionNumberToCheck)
      );
    }

    // EMPTY_HASH signals the one-time migration path: parent was committed under the old state-root-hash
    // model, so there is no parent block hash to soft-check against. Every round after relies on the
    // block hash anchored below.
    bytes32 parentBlockHash = blockHashes[_lastFinalizedBlock];

    if (parentBlockHash == EMPTY_HASH) {
      require(_finalizationData.parentBlockHash == EMPTY_HASH, StartingBlockHashDoesNotMatch());
    } else {
      require(parentBlockHash == _finalizationData.parentBlockHash, StartingBlockHashDoesNotMatch());
    }

    require(_finalizationData.finalBlockHash != EMPTY_HASH, FinalizationBlockHashIsZeroHash());

    // Checked as a pair against currentDataRollingHash/currentDataTailBytes: the same
    // dataRollingHash can recur at different tail-byte counts, so both must match exactly.
    require(
      _finalizationData.parentDataRollingHash == currentDataRollingHash,
      DataRollingHashNotContinuous(currentDataRollingHash, _finalizationData.parentDataRollingHash)
    );

    require(
      _finalizationData.parentDataTailTakeBytes == currentDataTailBytes,
      ParentDataTailTakeBytesNotContinuous(currentDataTailBytes, _finalizationData.parentDataTailTakeBytes)
    );

    // Both tail-byte counts must lie within a single blob chunk's unpacked payload. Calldata-based
    // submissions are open-ended in length and always carry a tail-byte count of 0, so they satisfy
    // this trivially; blob submissions are bounded by the blob's 254-bit-packed usable byte length.
    require(
      _finalizationData.parentDataTailTakeBytes <= MAX_DATA_TAIL_BYTES,
      DataTailBytesOutOfRange(_finalizationData.parentDataTailTakeBytes)
    );
    require(
      _finalizationData.finalDataTailDiscardBytes <= MAX_DATA_TAIL_BYTES,
      DataTailBytesOutOfRange(_finalizationData.finalDataTailDiscardBytes)
    );

    // Same-dataRollingHash guard: no new chunk anchored, so this finalization only advances further
    // into an already-shared chunk. Forward progress requires parentDataTailTakeBytes >
    // finalDataTailDiscardBytes (both measure bytes from the same chunk's tail).
    if (_finalizationData.parentDataRollingHash == _finalizationData.endDataRollingHash) {
      require(
        _finalizationData.parentDataTailTakeBytes > _finalizationData.finalDataTailDiscardBytes,
        InvalidDataTailProgression(
          _finalizationData.parentDataTailTakeBytes,
          _finalizationData.finalDataTailDiscardBytes
        )
      );
    }

    // DA anchoring: the end dataRollingHash must have been anchored by a prior submission.
    require(
      dataRollingHashProvider.dataRollingHashExists(_finalizationData.endDataRollingHash) != 0,
      FinalDataRollingHashNotAnchored(_finalizationData.endDataRollingHash)
    );

    _addL2MerkleRoots(_finalizationData.l2MerkleRoots, _finalizationData.l2MerkleTreesDepth);
    _anchorL2MessagingBlocks(_finalizationData.l2MessagingBlocksOffsets, _lastFinalizedBlock);

    // Anchor the new block hash — moves the next finalization round onto the new path.
    blockHashes[_finalizationData.endBlockNumber] = _finalizationData.finalBlockHash;

    currentL2BlockNumber = _finalizationData.endBlockNumber;
    currentDataRollingHash = _finalizationData.endDataRollingHash;
    currentDataTailBytes = _finalizationData.finalDataTailDiscardBytes;
    _updateFinalizedState(_finalizationData);

    unchecked {
      emit DataFinalizedV4(
        ++_lastFinalizedBlock,
        _finalizationData.endBlockNumber,
        _finalizationData.endDataRollingHash,
        _finalizationData.finalDataTailDiscardBytes,
        parentBlockHash,
        _finalizationData.finalBlockHash
      );
    }
  }

  /**
   * @notice Stores the new finalized state and emits FinalizedStateUpdated, keeping the previous L1 rolling
   *   hash message number when it is passed as the default.
   * @dev A default `l1RollingHashMessageNumber == 0` signals "no transition" (the guest program(s) infer the same),
   *   so `lastFinalizedL1RollingHashMessageNumber` is kept in the stored state. Only the public input uses the
   *   values exactly as passed in.
   * @dev The forced transaction number is always stored as passed in.
   * @dev The emitted message number always matches the stored state, as off-chain consumers (e.g. forced
   *   transaction submitters) rebuild the last finalized state from the latest event.
   * @dev The `lastFinalized*` values were validated against the stored state earlier in `_finalizeBlocks`.
   * @param _finalizationData The full finalization data.
   */
  function _updateFinalizedState(FinalizationDataV5 calldata _finalizationData) internal {
    uint64 messageNumber = _finalizationData.l1RollingHashMessageNumber;
    if (messageNumber == 0) {
      messageNumber = _finalizationData.lastFinalizedL1RollingHashMessageNumber;
    }

    currentFinalizedTimestamp = _finalizationData.finalTimestamp;
    currentFinalizedL1RollingHashMessageNumber = messageNumber;
    currentFinalizedForcedTransactionNumber = _finalizationData.finalForcedTransactionNumber;
    /// @dev Clears the legacy hash remnant so later validations compare the three variables above.
    _legacyFinalizedStateHashUpperBits = 0;

    emit FinalizedStateUpdated(
      _finalizationData.endBlockNumber,
      _finalizationData.finalTimestamp,
      messageNumber,
      _finalizationData.finalForcedTransactionNumber
    );
  }

  /**
   * @notice Authenticates the caller-supplied last finalized state fields against the stored finalized state.
   * @dev Lives here (rather than in `LivenessRecovery`) so that `_finalizeBlocks`,
   *   `getRequiredForcedTransactionFields` and `LivenessRecovery.setLivenessRecoveryOperator` share it.
   * @dev TEMPORARY MIGRATION CODE (throwaway): before the first finalization after an in-place upgrade, the slot
   *   shared by the three `currentFinalized*` variables still holds the legacy hash of
   *   (messageNumber, messageRollingHash, forcedTransactionNumber, forcedTransactionRollingHash, timestamp). To avoid
   *   downtime, the rolling hashes are looked up by number and the legacy hash is compared with the raw slot word.
   * @dev The legacy hash is told apart from live values by the slot's upper 64 bits, which the three uint64
   *   variables never set. Without this, the fragments of a legacy hash read through the three variables could be
   *   supplied back and accepted as a finalized state (e.g. an arbitrary timestamp in the forced transaction gateway).
   *   DELETE the fallback (and `FinalizedStateHashing._computeLastFinalizedState`) once every network has
   *   finalized once on this version.
   * @param _timestamp The last finalized L2 block timestamp.
   * @param _messageNumber The last finalized L1 rolling hash message number.
   * @param _forcedTransactionNumber The last finalized forced transaction number.
   */
  function _validateLastFinalizedState(
    uint64 _timestamp,
    uint64 _messageNumber,
    uint64 _forcedTransactionNumber
  ) internal view {
    bytes32 rawFinalizedStateSlot;
    assembly {
      rawFinalizedStateSlot := sload(currentFinalizedTimestamp.slot)
    }

    // The three uint64 variables only ever occupy the low 192 bits. Any set upper bit means the slot still holds
    // the legacy hash, whose fragments must never be accepted as finalized state values.
    if (uint256(rawFinalizedStateSlot) >> FINALIZED_STATE_USED_BITS == 0) {
      if (
        _timestamp == currentFinalizedTimestamp &&
        _messageNumber == currentFinalizedL1RollingHashMessageNumber &&
        _forcedTransactionNumber == currentFinalizedForcedTransactionNumber
      ) {
        return;
      }
    } else if (
      // TODO(migration): delete this legacy branch once every network has finalized once on this version.
      FinalizedStateHashing._computeLastFinalizedState(
        _messageNumber,
        rollingHashes[_messageNumber],
        _forcedTransactionNumber,
        forcedTransactionRollingHashes[_forcedTransactionNumber],
        _timestamp
      ) == rawFinalizedStateSlot
    ) {
      return;
    }

    revert FinalizationStateIncorrect(_timestamp, _messageNumber, _forcedTransactionNumber);
  }

  /**
   * @notice Internal function to validate filtered addresses.
   * @param _filteredAddresses The filtered addresses.
   */
  function _validateFilteredAddresses(address[] calldata _filteredAddresses) internal view {
    if (_filteredAddresses.length > 0) {
      IAddressFilter addressFilterCached = addressFilter;

      for (uint256 i; i < _filteredAddresses.length; i++) {
        require(
          addressFilterCached.addressIsFiltered(_filteredAddresses[i]),
          AddressIsNotFiltered(_filteredAddresses[i])
        );
      }
    }
  }

  /**
   * @notice Validates the L2 computed L1 rolling hash message number and returns the matching L1 rolling hash.
   * @dev A zero message number means no transition in this range: no storage lookup is done and EMPTY_HASH is returned.
   * @dev A non-zero message number must have a non-empty rolling hash stored in `rollingHashes`.
   * @dev Like the forced transaction number, the message number may stay equal to the last finalized one
   *   (the prover carries the parent aggregation's value forward when no new L1 message was anchored) or
   *   advance, but it may never go backwards. The guest program already enforces this; the explicit on-chain
   *   check is an additional safeguard for finalization paths that do not rely on a zk proof (e.g. signed
   *   attestations).
   * @dev Ordering: the calldata-only monotonicity check runs before the `rollingHashes` state read.
   *   `_lastFinalizedRollingHashMessageNumber` is caller-supplied and only authenticated against
   *   the stored finalized state later in `_finalizeBlocks`, so a stale last-finalized tuple may surface here first.
   *   Any mismatch reverts the whole finalization either way.
   * @param _rollingHashMessageNumber Message number associated with the rolling hash as computed on L2.
   * @param _lastFinalizedRollingHashMessageNumber The last finalized L1 rolling hash message number.
   * @return l1RollingHash The L1 rolling hash for the message number, or EMPTY_HASH if the message number is zero.
   */
  function _validateAndGetL1RollingHash(
    uint64 _rollingHashMessageNumber,
    uint64 _lastFinalizedRollingHashMessageNumber
  ) internal view returns (bytes32 l1RollingHash) {
    if (_rollingHashMessageNumber == 0) {
      return EMPTY_HASH;
    }

    if (_rollingHashMessageNumber < _lastFinalizedRollingHashMessageNumber) {
      revert L1RollingHashMessageNumberDecreasing(_rollingHashMessageNumber, _lastFinalizedRollingHashMessageNumber);
    }

    l1RollingHash = rollingHashes[_rollingHashMessageNumber];

    if (l1RollingHash == EMPTY_HASH) {
      revert MissingRollingHashForMessageNumber(_rollingHashMessageNumber);
    }
  }

  /**
   * @notice Internal function to validate that all program keys used in a finalization are in the allowed set.
   * @dev Applies to execution and compression proofs. The aggregation verifier manages its own key constraints.
   * @param _programKeysUsed The program keys used in the finalization batch.
   */
  function _validateProgramKeys(bytes32[] calldata _programKeysUsed) internal view {
    for (uint256 i; i < _programKeysUsed.length; i++) {
      require(programKeys[_programKeysUsed[i]], ProgramKeyNotFound(_programKeysUsed[i]));
    }
  }

  /**
   * @notice Compute the public input.
   * @dev Assembly is cheaper gas wise; the dynamic-sized fields are placed last in `_finalizationData`
   *   to optimise hashing ranges.
   * @dev Binds the blob-spanning public-input surface (see
   *   `docs/workflows/operations/blobSubmissionAndFinalization.md`) directly from the plain
   *   `parentDataRollingHash`/`endDataRollingHash`/`parentDataTailTakeBytes`/`finalDataTailDiscardBytes`
   *   fields, rather than the opaque shnarf commitments used previously. Execution continuity is bound via
   *   `parentBlockHash`/`finalBlockHash`, occupying the position the shnarf pair previously held.
   * @dev IMPORTANT: this changes the public input byte layout vs. the prior version and MUST be
   *   mirrored bit-for-bit by the off-chain prover/circuit — a required, coordinated follow-up
   *   outside this repo.
   * @dev The previous L1 to L2 messaging values (rolling hash and message number) are not part of the public input;
   *   the previous forced transaction values are.
   * @dev The uint64 struct fields (`finalTimestamp`, `l1RollingHashMessageNumber`,
   *   `lastFinalizedForcedTransactionNumber`, `finalForcedTransactionNumber`) are read with `calldataload`, which
   *   does not range-validate them. Each of them is also read in Solidity (which does validate) on every path before
   *   this function is reached: `finalizeBlocks` reads `l1RollingHashMessageNumber` and
   *   `finalForcedTransactionNumber`, and `_finalizeBlocks` reads `lastFinalizedForcedTransactionNumber` and
   *   `finalTimestamp`.
   * @dev Computing the public input as the following:
   * keccak256(
   *  abi.encode(
   *     _finalizationData.parentBlockHash,
   *     _finalizationData.finalBlockHash,
   *     _finalizationData.finalTimestamp,
   *     _finalizationData.endBlockNumber,
   *     _l1RollingHash,
   *     _finalizationData.l1RollingHashMessageNumber,
   *     _lastFinalizedForcedTransactionRollingHash,
   *     _finalForcedTransactionRollingHash,
   *     _finalizationData.lastFinalizedForcedTransactionNumber,
   *     _finalizationData.finalForcedTransactionNumber,
   *     _finalizationData.l2MerkleTreesDepth,
   *     _finalizationData.parentDataRollingHash,
   *     _finalizationData.endDataRollingHash,
   *     _finalizationData.parentDataTailTakeBytes,
   *     _finalizationData.finalDataTailDiscardBytes,
   *     keccak256(abi.encodePacked(_finalizationData.l2MerkleRoots)),
   *     _verifierChainConfiguration,
   *     keccak256(abi.encodePacked(_finalizationData.filteredAddresses)),
   *     keccak256(abi.encodePacked(_finalizationData.programKeys)),
   *     keccak256(abi.encodePacked(_finalizationData.l2MessagingBlocksOffsets))
   *   )
   * ) mod MODULO_R
   * Data is found at the following calldata offsets (relative to the start of `_finalizationData`):
   * 0x00    parentBlockHash
   * 0x20    endBlockNumber
   * 0x40    lastFinalizedTimestamp
   * 0x60    finalTimestamp
   * 0x80    lastFinalizedL1RollingHashMessageNumber
   * 0xa0    l1RollingHashMessageNumber
   * 0xc0    l2MerkleTreesDepth
   * 0xe0    lastFinalizedForcedTransactionNumber
   * 0x100   finalForcedTransactionNumber
   * 0x120   finalBlockHash
   * 0x140   parentDataRollingHash
   * 0x160   endDataRollingHash
   * 0x180   parentDataTailTakeBytes
   * 0x1a0   finalDataTailDiscardBytes
   * 0x1c0   l2MerkleRootsLengthLocation
   * 0x1e0   filteredAddressesLengthLocation
   * 0x200   programKeysLengthLocation
   * 0x220   l2MessagingBlocksOffsetsLengthLocation
   * Dynamic l2MerkleRootsLength
   * Dynamic l2MerkleRoots
   * Dynamic filteredAddressesLength
   * Dynamic filteredAddresses
   * Dynamic programKeysLength
   * Dynamic programKeys
   * Dynamic l2MessagingBlocksOffsetsLength (location depends on where programKeys ends)
   * Dynamic l2MessagingBlocksOffsets (location depends on where programKeys ends)
   * @param _finalizationData The full finalization data.
   * @param _l1RollingHash The L1 rolling hash looked up for `l1RollingHashMessageNumber` (EMPTY_HASH if it is zero).
   * @param _lastFinalizedForcedTransactionRollingHash The last finalized forced transaction's rolling hash.
   * @param _finalForcedTransactionRollingHash The final processed forced transactions's rolling hash.
   * @param _verifierChainConfiguration The verifier chain configuration.
   * @return publicInput The computed public input.
   */
  function _computePublicInput(
    FinalizationDataV5 calldata _finalizationData,
    bytes32 _l1RollingHash,
    bytes32 _lastFinalizedForcedTransactionRollingHash,
    bytes32 _finalForcedTransactionRollingHash,
    bytes32 _verifierChainConfiguration
  ) private pure returns (uint256 publicInput) {
    bytes32 hashedL2MerkleRoots = keccak256(abi.encodePacked(_finalizationData.l2MerkleRoots));
    bytes32 hashedFilteredAddresses = keccak256(abi.encodePacked(_finalizationData.filteredAddresses));
    bytes32 hashedProgramKeys = keccak256(abi.encodePacked(_finalizationData.programKeys));
    bytes32 hashedL2MessagingBlocksOffsets = keccak256(abi.encodePacked(_finalizationData.l2MessagingBlocksOffsets));

    assembly {
      let mPtr := mload(0x40)

      /**
       * _finalizationData.parentBlockHash
       * _finalizationData.finalBlockHash
       */
      mstore(mPtr, calldataload(_finalizationData))
      mstore(add(mPtr, 0x20), calldataload(add(_finalizationData, 0x120)))

      /**
       * _finalizationData.finalTimestamp
       * _finalizationData.endBlockNumber
       */
      mstore(add(mPtr, 0x40), calldataload(add(_finalizationData, 0x60)))
      mstore(add(mPtr, 0x60), calldataload(add(_finalizationData, 0x20)))

      // _l1RollingHash
      mstore(add(mPtr, 0x80), _l1RollingHash)

      // _finalizationData.l1RollingHashMessageNumber
      mstore(add(mPtr, 0xa0), calldataload(add(_finalizationData, 0xa0)))

      // _lastFinalizedForcedTransactionRollingHash
      mstore(add(mPtr, 0xc0), _lastFinalizedForcedTransactionRollingHash)

      // _finalForcedTransactionRollingHash
      mstore(add(mPtr, 0xe0), _finalForcedTransactionRollingHash)

      /**
       * _finalizationData.lastFinalizedForcedTransactionNumber
       * _finalizationData.finalForcedTransactionNumber
       */
      calldatacopy(add(mPtr, 0x100), add(_finalizationData, 0xe0), 0x40)

      // _finalizationData.l2MerkleTreesDepth
      mstore(add(mPtr, 0x140), calldataload(add(_finalizationData, 0xc0)))

      /**
       * _finalizationData.parentDataRollingHash
       * _finalizationData.endDataRollingHash
       * _finalizationData.parentDataTailTakeBytes
       * _finalizationData.finalDataTailDiscardBytes
       */
      calldatacopy(add(mPtr, 0x160), add(_finalizationData, 0x140), 0x80)

      mstore(add(mPtr, 0x1e0), hashedL2MerkleRoots)
      mstore(add(mPtr, 0x200), _verifierChainConfiguration)
      mstore(add(mPtr, 0x220), hashedFilteredAddresses)
      mstore(add(mPtr, 0x240), hashedProgramKeys)
      mstore(add(mPtr, 0x260), hashedL2MessagingBlocksOffsets)

      publicInput := mod(keccak256(mPtr, 0x280), MODULO_R)
    }
  }

  /**
   * @notice Verifies the proof with locally computed public inputs.
   * @dev If the verifier based on proof type is not found, it reverts with InvalidProofType.
   * @param _publicInput The computed public input hash cast as uint256.
   * @param _verifierAddress The address of the proof type verifier contract.
   * @param _proof The proof to be verified with the proof type verifier contract.
   */
  function _verifyProof(uint256 _publicInput, address _verifierAddress, bytes calldata _proof) internal {
    uint256[] memory publicInput = new uint256[](1);
    publicInput[0] = _publicInput;

    (bool callSuccess, bytes memory result) = _verifierAddress.call(
      abi.encodeCall(IPlonkVerifier.Verify, (_proof, publicInput))
    );

    if (!callSuccess) {
      if (result.length > 0) {
        assembly {
          let dataOffset := add(result, 0x20)

          // Store the modified first 32 bytes back into memory overwriting the location after having swapped out the selector.
          mstore(
            dataOffset,
            or(
              // InvalidProofOrProofVerificationRanOutOfGas(string) = 0xca389c44bf373a5a506ab5a7d8a53cb0ea12ba7c5872fd2bc4a0e31614c00a85.
              shl(224, 0xca389c44),
              and(mload(dataOffset), 0x00000000ffffffffffffffffffffffffffffffffffffffffffffffffffffffff)
            )
          )

          revert(dataOffset, mload(result))
        }
      } else {
        revert InvalidProofOrProofVerificationRanOutOfGas("Unknown");
      }
    }

    bool proofSucceeded = abi.decode(result, (bool));
    if (!proofSucceeded) {
      revert InvalidProof();
    }
  }
}
