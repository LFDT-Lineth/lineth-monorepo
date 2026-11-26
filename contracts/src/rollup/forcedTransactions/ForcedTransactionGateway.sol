// SPDX-License-Identifier: AGPL-3.0
pragma solidity 0.8.33;
import { IGenericErrors } from "../../interfaces/IGenericErrors.sol";
import { IAcceptForcedTransactions } from "./interfaces/IAcceptForcedTransactions.sol";
import { IForcedTransactionGateway } from "./interfaces/IForcedTransactionGateway.sol";
import { IAddressFilter } from "./interfaces/IAddressFilter.sol";
import { FinalizedStateHashing } from "../../libraries/FinalizedStateHashing.sol";
import { ErrorUtils } from "../../libraries/ErrorUtils.sol";
import { AccessControl } from "@openzeppelin/contracts/access/AccessControl.sol";

import { LibRLP } from "solady/src/utils/LibRLP.sol";

import { ECDSA } from "@openzeppelin/contracts/utils/cryptography/ECDSA.sol";
/**
 * @title Contract to manage forced transactions on L1.
 * @author Consensys Incorporated
 * @custom:security-contact security-report@linea.build
 */
contract ForcedTransactionGateway is AccessControl, IForcedTransactionGateway {
  using LibRLP for *;
  using FinalizedStateHashing for *;

  /// @notice Contains the minimum gas allowed for a forced transaction.
  /// @dev A flat floor set at deployment; execution gas is bounded separately by `MAX_GAS_LIMIT`. The contract does
  ///   not compute intrinsic gas per transaction, so the deployer must size the floor to the worst-case intrinsic gas
  ///   of any transaction the gateway accepts, because a transaction accepted with a gas limit below its intrinsic
  ///   gas cannot be included on L2.
  /// @dev With L = `MAX_INPUT_LENGTH_LIMIT` and every input byte non-zero, the worst case is the larger of:
  ///   - contract creation (`to == address(0)`): 21000 + 32000 + 16 * L + 2 * ceil(L / 32);
  ///   - the EIP-7623 calldata floor: 21000 + 40 * L.
  ///   Example for L = 1000: max(69064, 61000) = 69064, deployed as 70000.
  ///   Access lists are not supported (the encoded access list is always empty), so they add no intrinsic gas.
  /// @dev Configurable at deployment so it can be raised for future L2 gas cost increases.
  ///   TODO(Glamsterdam): raise by ~189k gas ahead of that fork.
  uint256 public immutable MIN_GAS_LIMIT;

  /// @notice Contains the destination address to store the forced transactions on.
  IAcceptForcedTransactions public immutable LINEA_ROLLUP;

  /// @notice Contains the destination chain ID used in the RLP encoding.
  uint256 public immutable DESTINATION_CHAIN_ID;

  /// @notice Contains the buffer for computing the L2 block the transaction will be processed by.
  uint256 public immutable L2_BLOCK_BUFFER;

  /// @notice Contains the l2 block time in seconds.
  uint256 public immutable L2_BLOCK_DURATION_SECONDS;

  /// @notice Contains the maximum gas allowed for a forced transaction.
  uint256 public immutable MAX_GAS_LIMIT;

  /// @notice Contains the maximum calldata length allowed for a forced transaction.
  uint256 public immutable MAX_INPUT_LENGTH_LIMIT;

  /// @notice Contains the buffer for the block number deadline if it is too low.
  /// @dev This is to accomodate the scenario where the next block deadline is lower than the previous one,
  ///      around the time of finalization.
  uint256 public immutable BLOCK_NUMBER_DEADLINE_BUFFER;

  /// @notice Contains the address for the transaction address filter.
  IAddressFilter public immutable ADDRESS_FILTER;

  /// @notice Toggles the feature switch for using the address filter.
  bool public useAddressFilter = true;

  /// @notice The L1 block number of the last submitted forced transaction.
  uint256 public lastSubmissionBlock;

  constructor(
    address _rollup,
    uint256 _destinationChainId,
    uint256 _l2BlockBuffer,
    uint256 _minGasLimit,
    uint256 _maxGasLimit,
    uint256 _maxInputLengthBuffer,
    address _defaultAdmin,
    address _addressFilter,
    uint256 _l2BlockDurationSeconds,
    uint256 _blockNumberDeadlineBuffer
  ) {
    ErrorUtils.revertIfZeroAddress(_rollup);
    require(_destinationChainId != 0, IGenericErrors.ZeroValueNotAllowed());
    require(_l2BlockBuffer != 0, IGenericErrors.ZeroValueNotAllowed());
    require(_minGasLimit != 0, IGenericErrors.ZeroValueNotAllowed());
    require(_maxGasLimit != 0, IGenericErrors.ZeroValueNotAllowed());
    require(_minGasLimit <= _maxGasLimit, MinGasLimitExceedsMaxGasLimit(_minGasLimit, _maxGasLimit));
    require(_maxInputLengthBuffer != 0, IGenericErrors.ZeroValueNotAllowed());
    ErrorUtils.revertIfZeroAddress(_defaultAdmin);
    ErrorUtils.revertIfZeroAddress(_addressFilter);
    require(_l2BlockDurationSeconds != 0, IGenericErrors.ZeroValueNotAllowed());
    require(_blockNumberDeadlineBuffer != 0, IGenericErrors.ZeroValueNotAllowed());

    LINEA_ROLLUP = IAcceptForcedTransactions(_rollup);
    DESTINATION_CHAIN_ID = _destinationChainId;
    L2_BLOCK_BUFFER = _l2BlockBuffer;
    MIN_GAS_LIMIT = _minGasLimit;
    MAX_GAS_LIMIT = _maxGasLimit;
    MAX_INPUT_LENGTH_LIMIT = _maxInputLengthBuffer;
    ADDRESS_FILTER = IAddressFilter(_addressFilter);
    L2_BLOCK_DURATION_SECONDS = _l2BlockDurationSeconds;
    BLOCK_NUMBER_DEADLINE_BUFFER = _blockNumberDeadlineBuffer;

    _grantRole(DEFAULT_ADMIN_ROLE, _defaultAdmin);
  }

  /**
   * @notice Function to submit forced transactions.
   * @dev Access lists are not supported: the transaction is always RLP encoded (and must be signed) with an
   *   empty access list.
   * @param _forcedTransaction The fields required for the transaction excluding chainId.
   * @param _lastFinalizedState The last finalized state validated to use the timestamp in block number calculation.
   */
  function submitForcedTransaction(
    Eip1559Transaction memory _forcedTransaction,
    LastFinalizedState memory _lastFinalizedState
  ) external payable {
    require(_forcedTransaction.gasLimit >= MIN_GAS_LIMIT, GasLimitTooLow());
    require(_forcedTransaction.gasLimit <= MAX_GAS_LIMIT, MaxGasLimitExceeded());
    require(_forcedTransaction.input.length <= MAX_INPUT_LENGTH_LIMIT, CalldataInputLengthLimitExceeded());
    require(
      _forcedTransaction.maxPriorityFeePerGas > 0 && _forcedTransaction.maxFeePerGas > 0,
      GasFeeParametersContainZero(_forcedTransaction.maxFeePerGas, _forcedTransaction.maxPriorityFeePerGas)
    );

    require(
      _forcedTransaction.maxPriorityFeePerGas <= _forcedTransaction.maxFeePerGas,
      MaxPriorityFeePerGasHigherThanMaxFee(_forcedTransaction.maxFeePerGas, _forcedTransaction.maxPriorityFeePerGas)
    );

    require(_forcedTransaction.yParity <= 1, YParityGreaterThanOne(_forcedTransaction.yParity));

    require(block.number > lastSubmissionBlock, ForcedTransactionAlreadySubmittedInBlock(block.number));

    (
      bytes32 currentFinalizedState,
      bytes32 previousForcedTransactionRollingHash,
      uint256 previousForcedTransactionBlockDeadline,
      uint256 currentFinalizedL2BlockNumber,
      uint256 forcedTransactionFeeAmount
    ) = LINEA_ROLLUP.getRequiredForcedTransactionFields();

    require(msg.value == forcedTransactionFeeAmount, ForcedTransactionFeeNotMet(forcedTransactionFeeAmount, msg.value));

    if (
      currentFinalizedState !=
      FinalizedStateHashing._computeLastFinalizedState(
        _lastFinalizedState.messageNumber,
        _lastFinalizedState.messageRollingHash,
        _lastFinalizedState.forcedTransactionNumber,
        _lastFinalizedState.forcedTransactionRollingHash,
        _lastFinalizedState.timestamp
      )
    ) {
      revert FinalizationStateIncorrect(
        currentFinalizedState,
        FinalizedStateHashing._computeLastFinalizedState(
          _lastFinalizedState.messageNumber,
          _lastFinalizedState.messageRollingHash,
          _lastFinalizedState.forcedTransactionNumber,
          _lastFinalizedState.forcedTransactionRollingHash,
          _lastFinalizedState.timestamp
        )
      );
    }

    LibRLP.List memory transactionFieldList = LibRLP.p(DESTINATION_CHAIN_ID);
    transactionFieldList = LibRLP.p(transactionFieldList, _forcedTransaction.nonce);
    transactionFieldList = LibRLP.p(transactionFieldList, _forcedTransaction.maxPriorityFeePerGas);
    transactionFieldList = LibRLP.p(transactionFieldList, _forcedTransaction.maxFeePerGas);
    transactionFieldList = LibRLP.p(transactionFieldList, _forcedTransaction.gasLimit);

    if (_forcedTransaction.to == address(0)) {
      transactionFieldList = LibRLP.p(transactionFieldList, bytes(""));
    } else {
      transactionFieldList = LibRLP.p(transactionFieldList, _forcedTransaction.to);
    }
    transactionFieldList = LibRLP.p(transactionFieldList, _forcedTransaction.value);
    transactionFieldList = LibRLP.p(transactionFieldList, _forcedTransaction.input);
    /// @dev Access lists are not supported; the access list field is always the empty list.
    LibRLP.List memory emptyAccessList;
    transactionFieldList = LibRLP.p(transactionFieldList, emptyAccessList);

    bytes32 hashedPayload = keccak256(abi.encodePacked(hex"02", LibRLP.encode(transactionFieldList)));

    address signer;
    unchecked {
      signer = ECDSA.recover(
        hashedPayload,
        _forcedTransaction.yParity + 27,
        bytes32(_forcedTransaction.r),
        bytes32(_forcedTransaction.s)
      );
    }

    if (useAddressFilter) {
      require(!ADDRESS_FILTER.addressIsFiltered(signer), AddressIsFiltered());
      if (signer != _forcedTransaction.to) {
        require(!ADDRESS_FILTER.addressIsFiltered(_forcedTransaction.to), AddressIsFiltered());
      }
    }

    uint256 blockNumberDeadline;
    unchecked {
      /// @dev Converts elapsed time since last finalization to L2 blocks using the configured block time.
      blockNumberDeadline =
        currentFinalizedL2BlockNumber +
        (block.timestamp - _lastFinalizedState.timestamp) / L2_BLOCK_DURATION_SECONDS +
        L2_BLOCK_BUFFER;
    }

    if (blockNumberDeadline <= previousForcedTransactionBlockDeadline) {
      blockNumberDeadline = previousForcedTransactionBlockDeadline + BLOCK_NUMBER_DEADLINE_BUFFER;
    }

    transactionFieldList = LibRLP.p(transactionFieldList, _forcedTransaction.yParity);
    transactionFieldList = LibRLP.p(transactionFieldList, _forcedTransaction.r);
    transactionFieldList = LibRLP.p(transactionFieldList, _forcedTransaction.s);

    bytes memory rlpEncodedSignedTransaction = abi.encodePacked(hex"02", LibRLP.encode(transactionFieldList));

    /// @dev Rolling hash formula per the rollup spec (§6.3): keccak256(prev ‖ txHash ‖ deadline ‖ from),
    /// where txHash is the standard EIP-2718 transaction hash keccak256(signedTxRlp).
    bytes32 forcedTransactionRollingHash = keccak256(
      abi.encodePacked(
        previousForcedTransactionRollingHash,
        keccak256(rlpEncodedSignedTransaction),
        blockNumberDeadline,
        signer
      )
    );

    LINEA_ROLLUP.storeForcedTransaction{ value: msg.value }(
      forcedTransactionRollingHash,
      signer,
      blockNumberDeadline,
      rlpEncodedSignedTransaction
    );

    lastSubmissionBlock = block.number;
  }

  /**
   * @notice Function to toggle the usage of the address filter.
   * @dev Only callable by an account with the DEFAULT_ADMIN_ROLE.
   * @param _useAddressFilter Bool indicating whether or not to use the address filter.
   */
  function toggleUseAddressFilter(bool _useAddressFilter) external onlyRole(DEFAULT_ADMIN_ROLE) {
    require(useAddressFilter != _useAddressFilter, AddressFilterAlreadySet(_useAddressFilter));
    useAddressFilter = _useAddressFilter;
    emit AddressFilterSet(_useAddressFilter);
  }
}
