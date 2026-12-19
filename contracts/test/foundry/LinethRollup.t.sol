// SPDX-License-Identifier: AGPL-3.0
pragma solidity 0.8.39;

import "forge-std/Test.sol";

import { LinethRollup } from "src/rollup/LinethRollup.sol";
import { ILinethRollupBase } from "src/rollup/interfaces/ILinethRollupBase.sol";
import { CalldataBlobAcceptor } from "src/rollup/dataAvailability/CalldataBlobAcceptor.sol";
import { EfficientLeftRightKeccak } from "src/libraries/EfficientLeftRightKeccak.sol";
import { FinalizedStateHashing } from "src/libraries/FinalizedStateHashing.sol";
import { IPlonkVerifier } from "src/verifiers/interfaces/IPlonkVerifier.sol";
import { IGenericErrors } from "src/interfaces/IGenericErrors.sol";
import { IZkEvmV2 } from "src/rollup/interfaces/IZkEvmV2.sol";

import { IPauseManager } from "src/security/pausing/interfaces/IPauseManager.sol";
import { IPermissionsManager } from "src/security/access/interfaces/IPermissionsManager.sol";
import { ERC1967Proxy } from "@openzeppelin/contracts/proxy/ERC1967/ERC1967Proxy.sol";
import { IntegrationTestTrueVerifier } from "src/_testing/integration/IntegrationTestTrueVerifier.sol";
import { AccessControlUpgradeable } from "@openzeppelin/contracts-upgradeable/access/AccessControlUpgradeable.sol";

/// @dev Verifier that records the last public inputs it was asked to verify.
contract RecordingVerifier is IPlonkVerifier {
  bytes32 public constant VERIFIER_HASH = keccak256("RecordingVerifier");

  uint256 public lastPublicInput;
  uint256 public lastAggregationProgramKeyInput;
  uint256 public lastPublicInputsLength;

  function getChainConfiguration() external pure returns (bytes32) {
    return bytes32(0);
  }

  function Verify(bytes calldata, uint256[] calldata _publicInputs) external returns (bool) {
    lastPublicInputsLength = _publicInputs.length;
    lastPublicInput = _publicInputs[0];
    lastAggregationProgramKeyInput = _publicInputs[1];
    return true;
  }
}

/// @dev Mirrors TestLinethRollup: production LinethRollup plus calldata DA for unit tests.
contract LinethRollupTestHelper is LinethRollup, CalldataBlobAcceptor {
  function computeDataRollingHash(bytes32 _parentDataRollingHash, bytes32 _chunkHash) external pure returns (bytes32) {
    return EfficientLeftRightKeccak._efficientKeccak(_parentDataRollingHash, _chunkHash);
  }

  function setSlotValue(uint256 _slot, uint256 _value) external {
    assembly {
      sstore(_slot, _value)
    }
  }

  function setupParentDataRollingHash(bytes32 _dataRollingHash) external {
    _dataRollingHashExists[_dataRollingHash] = DATA_ROLLING_HASH_EXISTS_DEFAULT_VALUE;
  }

  function setLegacyFinalizedShnarf(bytes32 _legacyShnarf) external {
    currentFinalizedShnarf_DEPRECATED = _legacyShnarf;
  }

  function setRollingHash(uint256 _messageNumber, bytes32 _rollingHash) external {
    rollingHashes[_messageNumber] = _rollingHash;
  }

  function setForcedTransaction(
    uint256 _forcedTransactionNumber,
    bytes32 _rollingHash,
    uint256 _l2BlockNumber
  ) external {
    forcedTransactionRollingHashes[_forcedTransactionNumber] = _rollingHash;
    forcedTransactionL2BlockNumbers[_forcedTransactionNumber] = _l2BlockNumber;
  }

  function setLastFinalizedState(uint64 _timestamp, uint64 _messageNumber, uint64 _forcedTransactionNumber) external {
    currentFinalizedTimestamp = _timestamp;
    currentFinalizedL1RollingHashMessageNumber = _messageNumber;
    currentFinalizedForcedTransactionNumber = _forcedTransactionNumber;
  }

  /// @dev Writes an arbitrary word into the slot shared by the three `currentFinalized*` variables.
  function setRawFinalizedStateSlot(bytes32 _word) external {
    assembly {
      sstore(currentFinalizedTimestamp.slot, _word)
    }
  }

  function getRawFinalizedStateSlot() external view returns (bytes32 rawSlot) {
    assembly {
      rawSlot := sload(currentFinalizedTimestamp.slot)
    }
  }

  function finalizedStateSlotIndex() external pure returns (uint256 slotIndex) {
    assembly {
      slotIndex := currentFinalizedTimestamp.slot
    }
  }

  function validateLastFinalizedState(
    uint64 _timestamp,
    uint64 _messageNumber,
    uint64 _forcedTransactionNumber
  ) external view {
    _validateLastFinalizedState(_timestamp, _messageNumber, _forcedTransactionNumber);
  }

  function setCurrentDataPosition(bytes32 _dataRollingHash, uint256 _dataTailBytes) external {
    currentDataRollingHash = _dataRollingHash;
    currentDataTailBytes = _dataTailBytes;
  }

  function renounceRole(
    bytes32 _role,
    address _account
  ) public virtual override(LinethRollup, AccessControlUpgradeable) {
    super.renounceRole(_role, _account);
  }
}

contract LinethRollupTest is Test {
  using stdStorage for StdStorage;

  LinethRollupTestHelper linethRollup;
  LinethRollupTestHelper implementation;
  address operator;
  address defaultAdmin;
  address verifier;
  address nonAuthorizedAccount;
  address fallbackOperator;
  address yieldManager;

  bytes32 VERIFIER_SETTER_ROLE;
  bytes32 VERIFIER_UNSETTER_ROLE;
  bytes32 OPERATOR_ROLE;
  bytes32 DEFAULT_ADMIN_ROLE;

  bytes32 constant INITIAL_BLOCK_HASH = keccak256("initial-block-hash");
  bytes32 constant GENESIS_DATA_ROLLING_HASH = bytes32(0);
  bytes32 constant TRUE_VERIFIER_HASH = keccak256("IntegrationTestTrueVerifier");
  /// @dev Above MODULO_R so the reduction of the second public input is exercised.
  bytes32 constant AGGREGATION_PROGRAM_KEY = bytes32(type(uint256).max);

  function setUp() public {
    operator = address(0x1);
    defaultAdmin = address(0x2);
    securityCouncilSetup();
    fallbackOperator = address(0x4);
    nonAuthorizedAccount = address(0x5);
    yieldManager = address(0x6);

    IntegrationTestTrueVerifier trueVerifier = new IntegrationTestTrueVerifier();
    verifier = address(trueVerifier);

    implementation = new LinethRollupTestHelper();

    ILinethRollupBase.BaseInitializationData memory initData;
    initData.initialBlockHash = INITIAL_BLOCK_HASH;
    initData.initialL2BlockNumber = 0;
    initData.genesisTimestamp = 1;
    initData.defaultVerifier = verifier;
    initData.defaultVerifierHash = TRUE_VERIFIER_HASH;
    initData.rateLimitPeriodInSeconds = 86400;
    initData.rateLimitAmountInWei = 100 ether;

    initData.roleAddresses = new IPermissionsManager.RoleAddress[](1);
    initData.roleAddresses[0] = IPermissionsManager.RoleAddress({
      addressWithRole: operator,
      role: implementation.OPERATOR_ROLE()
    });

    initData.pauseTypeRoles = new IPauseManager.PauseTypeRole[](0);
    initData.unpauseTypeRoles = new IPauseManager.PauseTypeRole[](0);
    initData.programKeys = new bytes32[](1);
    initData.programKeys[0] = AGGREGATION_PROGRAM_KEY;
    initData.defaultAdmin = defaultAdmin;
    initData.dataRollingHashProvider = address(0);
    initData.addressFilter = defaultAdmin;

    bytes memory initializer = abi.encodeWithSelector(
      LinethRollup.initialize.selector,
      initData,
      fallbackOperator,
      yieldManager
    );

    ERC1967Proxy proxy = new ERC1967Proxy(address(implementation), initializer);

    linethRollup = LinethRollupTestHelper(address(proxy));

    VERIFIER_SETTER_ROLE = linethRollup.VERIFIER_SETTER_ROLE();
    VERIFIER_UNSETTER_ROLE = linethRollup.VERIFIER_UNSETTER_ROLE();
    OPERATOR_ROLE = linethRollup.OPERATOR_ROLE();
    DEFAULT_ADMIN_ROLE = linethRollup.DEFAULT_ADMIN_ROLE();

    assertEq(linethRollup.hasRole(DEFAULT_ADMIN_ROLE, defaultAdmin), true, "Default admin not set");
    assertEq(linethRollup.hasRole(OPERATOR_ROLE, operator), true, "Operator not set");
  }

  function securityCouncilSetup() internal view {
    // defaultAdmin doubles as security council in these unit tests.
    assertTrue(defaultAdmin != address(0));
  }

  function testSubmitDataAsCalldata() public {
    bytes memory compressedData = hex"00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff";

    // Genesis DA stream position: parent dataRollingHash is the genesis anchor.
    bytes32 parentDataRollingHash = GENESIS_DATA_ROLLING_HASH;
    bytes32 chunkHash = keccak256(compressedData);
    bytes32 storedDataRollingHash = linethRollup.computeDataRollingHash(parentDataRollingHash, chunkHash);

    vm.prank(operator);
    linethRollup.submitDataAsCalldata(compressedData, parentDataRollingHash, storedDataRollingHash);

    uint256 exists = linethRollup.dataRollingHashExists(storedDataRollingHash);
    assertEq(exists, 1, "Data rolling hash should be anchored after submission");
  }

  function testFinalizeBlocksHappyPath() public {
    bytes memory compressedData = hex"00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff";
    bytes32 finalBlockHash = keccak256("final-block-hash");

    // Genesis position: parent dataRollingHash = genesis anchor, offset = 0.
    bytes32 parentDataRollingHash = GENESIS_DATA_ROLLING_HASH;

    bytes32 chunkHash = keccak256(compressedData);
    bytes32 endDataRollingHash = linethRollup.computeDataRollingHash(parentDataRollingHash, chunkHash);

    vm.prank(operator);
    linethRollup.submitDataAsCalldata(compressedData, parentDataRollingHash, endDataRollingHash);

    ILinethRollupBase.FinalizationDataV5 memory finalizationData;
    finalizationData.parentBlockHash = INITIAL_BLOCK_HASH;
    finalizationData.endBlockNumber = 10;
    finalizationData.lastFinalizedTimestamp = 1;
    finalizationData.finalTimestamp = 2;
    finalizationData.finalBlockHash = finalBlockHash;
    finalizationData.parentDataRollingHash = parentDataRollingHash;
    finalizationData.endDataRollingHash = endDataRollingHash;
    finalizationData.parentDataTailTakeBytes = 0;
    finalizationData.finalDataTailDiscardBytes = 100;
    finalizationData.l2MerkleRoots = new bytes32[](0);
    finalizationData.filteredAddresses = new address[](0);
    finalizationData.programKeys = new bytes32[](0);
    finalizationData.aggregationProgramKey = AGGREGATION_PROGRAM_KEY;
    finalizationData.l2MessagingBlocksOffsets = hex"";

    vm.warp(10);
    vm.prank(operator);
    linethRollup.finalizeBlocks(hex"01", TRUE_VERIFIER_HASH, finalizationData);

    assertEq(linethRollup.blockHashes(10), finalBlockHash, "Final block hash not anchored");
    assertEq(linethRollup.currentL2BlockNumber(), 10, "Current L2 block not updated");
    assertEq(linethRollup.currentDataRollingHash(), endDataRollingHash, "currentDataRollingHash not updated");
    assertEq(linethRollup.currentDataTailBytes(), 100, "currentDataTailBytes not updated");
    assertEq(linethRollup.dataRollingHashExists(GENESIS_DATA_ROLLING_HASH), 1, "genesis dataRollingHash not anchored");
  }

  function testComputeDataRollingHash() public view {
    bytes32 parent = keccak256("parent");
    bytes32 chunk = keccak256("chunk");
    bytes32 expected = keccak256(abi.encodePacked(parent, chunk));
    assertEq(linethRollup.computeDataRollingHash(parent, chunk), expected, "2-input dataRollingHash mismatch");
  }

  function testSubmitDataAsCalldataRevertsOnUnanchoredParent() public {
    bytes memory compressedData = hex"00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff";
    bytes32 unanchoredParent = keccak256("not-anchored");
    bytes32 endDataRollingHash = linethRollup.computeDataRollingHash(unanchoredParent, keccak256(compressedData));

    vm.prank(operator);
    vm.expectRevert(
      abi.encodeWithSelector(bytes4(keccak256("ParentDataRollingHashNotAnchored(bytes32)")), unanchoredParent)
    );
    linethRollup.submitDataAsCalldata(compressedData, unanchoredParent, endDataRollingHash);
  }

  function testSubmitDataAsCalldataRevertsOnDataRollingHashMismatch() public {
    bytes memory compressedData = hex"00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff";
    bytes32 parentDataRollingHash = bytes32(0);
    bytes32 wrongStored = keccak256("wrong");
    // Precompute before the prank so the helper call is not intercepted by expectRevert.
    bytes32 computedDataRollingHash = linethRollup.computeDataRollingHash(
      parentDataRollingHash,
      keccak256(compressedData)
    );

    vm.expectRevert(
      abi.encodeWithSelector(
        bytes4(keccak256("DataRollingHashMismatch(bytes32,bytes32)")),
        wrongStored,
        computedDataRollingHash
      )
    );
    vm.prank(operator);
    linethRollup.submitDataAsCalldata(compressedData, parentDataRollingHash, wrongStored);
  }

  // ---------------------------------------------------------------------------------------------------------
  // Finalization defaults: a default final L1 rolling hash / message number signals "no transition": it is bound
  // as-is into the public input, while storage keeps the previous values. Forced transaction values are always the
  // actual values and are stored as passed in.
  // ---------------------------------------------------------------------------------------------------------

  bytes32 constant RECORDING_VERIFIER_HASH = keccak256("RecordingVerifier");
  uint256 constant MODULO_R = 21888242871839275222246405745257275088548364400416034343698204186575808495617;

  uint64 constant L1_MESSAGE_NUMBER = 5;
  bytes32 constant L1_ROLLING_HASH = keccak256("l1-rolling-hash");
  uint64 constant FTX_NUMBER = 2;
  bytes32 constant FTX_ROLLING_HASH = keccak256("ftx-rolling-hash");
  bytes32 constant ROUND_1_BLOCK_HASH = keccak256("round-1-block-hash");
  bytes32 constant ROUND_2_BLOCK_HASH = keccak256("round-2-block-hash");
  bytes constant CHUNK_1 = hex"00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff";
  bytes constant CHUNK_2 = hex"ffeeddccbbaa99887766554433221100ffeeddccbbaa99887766554433221100";

  function _setupRecordingVerifier() internal returns (RecordingVerifier recordingVerifier) {
    recordingVerifier = new RecordingVerifier();
    vm.startPrank(defaultAdmin);
    linethRollup.grantRole(VERIFIER_SETTER_ROLE, defaultAdmin);
    linethRollup.setVerifierAddress(address(recordingVerifier), RECORDING_VERIFIER_HASH);
    vm.stopPrank();
  }

  function _data(
    bytes32 _parentBlockHash,
    uint256 _endBlockNumber,
    uint64 _lastFinalizedTimestamp,
    uint64 _finalTimestamp,
    bytes32 _finalBlockHash,
    bytes32 _parentDataRollingHash,
    bytes32 _endDataRollingHash,
    uint256 _parentTailTake,
    uint256 _finalTailDiscard
  ) internal pure returns (ILinethRollupBase.FinalizationDataV5 memory finalizationData) {
    finalizationData.parentBlockHash = _parentBlockHash;
    finalizationData.endBlockNumber = _endBlockNumber;
    finalizationData.lastFinalizedTimestamp = _lastFinalizedTimestamp;
    finalizationData.finalTimestamp = _finalTimestamp;
    finalizationData.finalBlockHash = _finalBlockHash;
    finalizationData.parentDataRollingHash = _parentDataRollingHash;
    finalizationData.endDataRollingHash = _endDataRollingHash;
    finalizationData.parentDataTailTakeBytes = _parentTailTake;
    finalizationData.finalDataTailDiscardBytes = _finalTailDiscard;
    finalizationData.l2MerkleRoots = new bytes32[](0);
    finalizationData.filteredAddresses = new address[](0);
    finalizationData.programKeys = new bytes32[](0);
    finalizationData.aggregationProgramKey = AGGREGATION_PROGRAM_KEY;
    finalizationData.l2MessagingBlocksOffsets = hex"";
  }

  /// @dev Independent re-implementation of the public input layout (20 words). The previous L1 to L2 messaging values
  ///   are not part of it; the previous forced transaction number and rolling hash are.
  function _expectedPublicInput(
    ILinethRollupBase.FinalizationDataV5 memory _d,
    uint256 _finalL1Number,
    bytes32 _finalL1Hash,
    bytes32 _lastFtxHash,
    uint256 _finalFtxNumber,
    bytes32 _finalFtxHash
  ) internal pure returns (uint256) {
    return
      _expectedPublicInput(_d, _finalL1Number, _finalL1Hash, _lastFtxHash, _finalFtxNumber, _finalFtxHash, bytes32(0));
  }

  /// @dev As above, for a verifier whose chain configuration is `_chainConfiguration`.
  function _expectedPublicInput(
    ILinethRollupBase.FinalizationDataV5 memory _d,
    uint256 _finalL1Number,
    bytes32 _finalL1Hash,
    bytes32 _lastFtxHash,
    uint256 _finalFtxNumber,
    bytes32 _finalFtxHash,
    bytes32 _chainConfiguration
  ) internal pure returns (uint256) {
    bytes memory part1 = abi.encodePacked(
      _d.parentBlockHash,
      _d.finalBlockHash,
      uint256(_d.finalTimestamp),
      _d.endBlockNumber,
      _finalL1Hash,
      _finalL1Number
    );
    bytes memory part2 = abi.encodePacked(
      _lastFtxHash,
      _finalFtxHash,
      uint256(_d.lastFinalizedForcedTransactionNumber),
      _finalFtxNumber,
      _d.l2MerkleTreesDepth
    );
    bytes memory part3 = abi.encodePacked(
      _d.parentDataRollingHash,
      _d.endDataRollingHash,
      _d.parentDataTailTakeBytes,
      _d.finalDataTailDiscardBytes
    );
    // Each dynamic field is bound as the hash of its packed elements; an empty one hashes to keccak256("").
    bytes memory part4 = abi.encodePacked(
      keccak256(abi.encodePacked(_d.l2MerkleRoots)),
      _chainConfiguration,
      keccak256(abi.encodePacked(_d.filteredAddresses)),
      keccak256(abi.encodePacked(_d.programKeys)),
      keccak256(_d.l2MessagingBlocksOffsets)
    );
    return uint256(keccak256(abi.encodePacked(part1, part2, part3, part4))) % MODULO_R;
  }

  /// @dev Independent (shift based) expectation of the raw slot word holding the three auto-packed uint64 variables:
  ///   timestamp at bits 0-63, message number at bits 64-127, forced transaction number at bits 128-191.
  function _expectedRawSlot(
    uint64 _timestamp,
    uint64 _messageNumber,
    uint64 _ftxNumber
  ) internal pure returns (bytes32) {
    return bytes32(uint256(_timestamp) | (uint256(_messageNumber) << 64) | (uint256(_ftxNumber) << 128));
  }

  /// @dev Asserts the three getters AND the raw storage word (read with `vm.load`, independent of the harness).
  function _assertFinalizedState(
    uint64 _timestamp,
    uint64 _messageNumber,
    uint64 _ftxNumber,
    string memory _msg
  ) internal view {
    assertEq(linethRollup.currentFinalizedTimestamp(), _timestamp, string.concat(_msg, ": timestamp"));
    assertEq(
      linethRollup.currentFinalizedL1RollingHashMessageNumber(),
      _messageNumber,
      string.concat(_msg, ": message number")
    );
    assertEq(
      linethRollup.currentFinalizedForcedTransactionNumber(),
      _ftxNumber,
      string.concat(_msg, ": forced transaction number")
    );
    assertEq(
      vm.load(address(linethRollup), bytes32(linethRollup.finalizedStateSlotIndex())),
      _expectedRawSlot(_timestamp, _messageNumber, _ftxNumber),
      string.concat(_msg, ": raw slot")
    );
  }

  /// @dev Seeds the slot with a legacy 5-field hash for the given state, using the stored rolling hashes.
  function _legacyHash(
    uint64 _timestamp,
    uint64 _messageNumber,
    uint64 _ftxNumber,
    bytes32 _rollingHash,
    bytes32 _ftxRollingHash
  ) internal pure returns (bytes32) {
    return
      FinalizedStateHashing._computeLastFinalizedState(
        _messageNumber,
        _rollingHash,
        _ftxNumber,
        _ftxRollingHash,
        _timestamp
      );
  }

  function _incorrectStateError(uint64 _t, uint64 _m, uint64 _f) internal pure returns (bytes memory) {
    return abi.encodeWithSelector(bytes4(keccak256("FinalizationStateIncorrect(uint256,uint256,uint256)")), _t, _m, _f);
  }

  /// @dev Round 1 explicitly sets the final L1 rolling hash/message number and the final forced transaction number.
  function _finalizeRound1Explicit() internal returns (bytes32 endDataRollingHash1) {
    linethRollup.setRollingHash(L1_MESSAGE_NUMBER, L1_ROLLING_HASH);
    // Forced transaction 2 is processed (deadline block 5 <= end block 10); forced transaction 3 does not exist yet.
    linethRollup.setForcedTransaction(FTX_NUMBER, FTX_ROLLING_HASH, 5);

    endDataRollingHash1 = linethRollup.computeDataRollingHash(GENESIS_DATA_ROLLING_HASH, keccak256(CHUNK_1));
    vm.prank(operator);
    linethRollup.submitDataAsCalldata(CHUNK_1, GENESIS_DATA_ROLLING_HASH, endDataRollingHash1);

    ILinethRollupBase.FinalizationDataV5 memory d = _data(
      INITIAL_BLOCK_HASH,
      10,
      1,
      2,
      ROUND_1_BLOCK_HASH,
      GENESIS_DATA_ROLLING_HASH,
      endDataRollingHash1,
      0,
      100
    );
    d.l1RollingHashMessageNumber = L1_MESSAGE_NUMBER;
    d.finalForcedTransactionNumber = FTX_NUMBER;

    vm.warp(10);
    vm.prank(operator);
    linethRollup.finalizeBlocks(hex"01", RECORDING_VERIFIER_HASH, d);
  }

  /// @dev Round 2 data with the final L1 rolling hash fields left at their defaults and the actual (unchanged) final
  ///   forced transaction number.
  function _round2Data(bytes32 _endDataRollingHash1) internal returns (ILinethRollupBase.FinalizationDataV5 memory d) {
    bytes32 endDataRollingHash2 = linethRollup.computeDataRollingHash(_endDataRollingHash1, keccak256(CHUNK_2));
    vm.prank(operator);
    linethRollup.submitDataAsCalldata(CHUNK_2, _endDataRollingHash1, endDataRollingHash2);

    d = _data(ROUND_1_BLOCK_HASH, 20, 2, 3, ROUND_2_BLOCK_HASH, _endDataRollingHash1, endDataRollingHash2, 100, 0);
    d.lastFinalizedL1RollingHashMessageNumber = L1_MESSAGE_NUMBER;
    d.lastFinalizedForcedTransactionNumber = FTX_NUMBER;
    d.finalForcedTransactionNumber = FTX_NUMBER;
  }

  function testFinalizeBlocksWithExplicitFinalStateBindsPublicInput() public {
    RecordingVerifier recordingVerifier = _setupRecordingVerifier();
    _finalizeRound1Explicit();

    ILinethRollupBase.FinalizationDataV5 memory d = _data(
      INITIAL_BLOCK_HASH,
      10,
      1,
      2,
      ROUND_1_BLOCK_HASH,
      GENESIS_DATA_ROLLING_HASH,
      linethRollup.currentDataRollingHash(),
      0,
      100
    );

    _assertFinalizedState(2, uint64(L1_MESSAGE_NUMBER), uint64(FTX_NUMBER), "Explicit final state not stored");
    assertEq(
      recordingVerifier.lastPublicInput(),
      _expectedPublicInput(d, L1_MESSAGE_NUMBER, L1_ROLLING_HASH, bytes32(0), FTX_NUMBER, FTX_ROLLING_HASH),
      "Public input layout mismatch"
    );
    assertEq(recordingVerifier.lastPublicInputsLength(), 2, "Expected two public inputs");
    assertEq(
      recordingVerifier.lastAggregationProgramKeyInput(),
      uint256(AGGREGATION_PROGRAM_KEY) % MODULO_R,
      "Aggregation program key public input mismatch"
    );
  }

  /// @dev All 20 words of the first public input are non-zero and distinct, so a swapped, dropped or zeroed word
  ///   changes the expected hash. The other tests leave the dynamic fields empty and the chain configuration zero.
  function testFinalizeBlocksPublicInputBindsEveryWord() public {
    RecordingVerifier recordingVerifier = _setupRecordingVerifier();
    bytes32 chainConfiguration = keccak256("chain-configuration");
    vm.mockCall(
      address(recordingVerifier),
      abi.encodeWithSelector(IPlonkVerifier.getChainConfiguration.selector),
      abi.encode(chainConfiguration)
    );

    address addressFilter = makeAddr("address-filter");
    vm.etch(addressFilter, hex"00");
    vm.mockCall(addressFilter, abi.encodeWithSignature("addressIsFiltered(address)"), abi.encode(true));

    bytes32[] memory innerProgramKeys = new bytes32[](2);
    innerProgramKeys[0] = keccak256("l2-execution-program-key");
    innerProgramKeys[1] = keccak256("rollup-program-key");

    vm.startPrank(defaultAdmin);
    linethRollup.grantRole(linethRollup.SET_ADDRESS_FILTER_ROLE(), defaultAdmin);
    linethRollup.grantRole(linethRollup.SET_PROGRAM_KEY_ROLE(), defaultAdmin);
    linethRollup.setAddressFilter(addressFilter);
    linethRollup.setProgramKeys(innerProgramKeys);
    vm.stopPrank();

    // Round 1 leaves a non-zero last finalized L1 message number and forced transaction, for round 2 to start from.
    ILinethRollupBase.FinalizationDataV5 memory d = _round2Data(_finalizeRound1Explicit());

    bytes32 finalL1RollingHash = keccak256("l1-rolling-hash-2");
    bytes32 finalFtxRollingHash = keccak256("ftx-rolling-hash-2");
    linethRollup.setRollingHash(L1_MESSAGE_NUMBER + 1, finalL1RollingHash);
    linethRollup.setForcedTransaction(FTX_NUMBER + 1, finalFtxRollingHash, 15);

    d.finalTimestamp = 8;
    d.l1RollingHashMessageNumber = L1_MESSAGE_NUMBER + 1;
    d.finalForcedTransactionNumber = FTX_NUMBER + 1;
    d.finalDataTailDiscardBytes = 50;
    d.l2MerkleTreesDepth = 5;
    d.l2MerkleRoots = new bytes32[](2);
    d.l2MerkleRoots[0] = keccak256("l2-merkle-root-1");
    d.l2MerkleRoots[1] = keccak256("l2-merkle-root-2");
    d.filteredAddresses = new address[](2);
    d.filteredAddresses[0] = makeAddr("filtered-1");
    d.filteredAddresses[1] = makeAddr("filtered-2");
    d.programKeys = innerProgramKeys;
    d.l2MessagingBlocksOffsets = hex"00030007";

    vm.prank(operator);
    linethRollup.finalizeBlocks(hex"01", RECORDING_VERIFIER_HASH, d);

    assertEq(
      recordingVerifier.lastPublicInput(),
      _expectedPublicInput(
        d,
        L1_MESSAGE_NUMBER + 1,
        finalL1RollingHash,
        FTX_ROLLING_HASH,
        FTX_NUMBER + 1,
        finalFtxRollingHash,
        chainConfiguration
      ),
      "Public input layout mismatch"
    );
    assertEq(recordingVerifier.lastPublicInputsLength(), 2, "Expected two public inputs");
    assertEq(
      recordingVerifier.lastAggregationProgramKeyInput(),
      uint256(AGGREGATION_PROGRAM_KEY) % MODULO_R,
      "Aggregation program key public input mismatch"
    );
  }

  /// @dev The second public input is the aggregation program key reduced modulo `MODULO_R`: unchanged just below
  ///   the modulus, zero at it, one just above it.
  function testAggregationProgramKeyPublicInputIsReducedAtTheModulus() public {
    RecordingVerifier recordingVerifier = _setupRecordingVerifier();

    bytes32[] memory keys = new bytes32[](3);
    keys[0] = bytes32(MODULO_R - 1);
    keys[1] = bytes32(MODULO_R);
    keys[2] = bytes32(MODULO_R + 1);
    uint256[3] memory expectedPublicInputs = [MODULO_R - 1, 0, 1];

    vm.startPrank(defaultAdmin);
    linethRollup.grantRole(linethRollup.SET_PROGRAM_KEY_ROLE(), defaultAdmin);
    linethRollup.setProgramKeys(keys);
    vm.stopPrank();

    bytes32 endDataRollingHash = linethRollup.computeDataRollingHash(GENESIS_DATA_ROLLING_HASH, keccak256(CHUNK_1));
    vm.prank(operator);
    linethRollup.submitDataAsCalldata(CHUNK_1, GENESIS_DATA_ROLLING_HASH, endDataRollingHash);

    ILinethRollupBase.FinalizationDataV5 memory d = _data(
      INITIAL_BLOCK_HASH,
      10,
      1,
      2,
      ROUND_1_BLOCK_HASH,
      GENESIS_DATA_ROLLING_HASH,
      endDataRollingHash,
      0,
      100
    );
    vm.warp(10);

    // Each key finalizes the same range from the same state.
    uint256 snapshot = vm.snapshotState();
    for (uint256 i; i < keys.length; i++) {
      d.aggregationProgramKey = keys[i];
      vm.prank(operator);
      linethRollup.finalizeBlocks(hex"01", RECORDING_VERIFIER_HASH, d);

      assertEq(
        recordingVerifier.lastAggregationProgramKeyInput(),
        expectedPublicInputs[i],
        "Aggregation program key public input mismatch"
      );
      vm.revertToState(snapshot);
    }
  }

  function testFinalizeBlocksRevertsWhenAggregationProgramKeyNotAllowed() public {
    _setupRecordingVerifier();
    bytes32 endDataRollingHash = linethRollup.computeDataRollingHash(GENESIS_DATA_ROLLING_HASH, keccak256(CHUNK_1));
    vm.prank(operator);
    linethRollup.submitDataAsCalldata(CHUNK_1, GENESIS_DATA_ROLLING_HASH, endDataRollingHash);

    ILinethRollupBase.FinalizationDataV5 memory d = _data(
      INITIAL_BLOCK_HASH,
      10,
      1,
      2,
      ROUND_1_BLOCK_HASH,
      GENESIS_DATA_ROLLING_HASH,
      endDataRollingHash,
      0,
      100
    );
    bytes32 unknownKey = keccak256("unknown-aggregation-program-key");
    d.aggregationProgramKey = unknownKey;

    vm.warp(10);
    vm.prank(operator);
    vm.expectRevert(abi.encodeWithSelector(ILinethRollupBase.ProgramKeyNotFound.selector, unknownKey));
    linethRollup.finalizeBlocks(hex"01", RECORDING_VERIFIER_HASH, d);
  }

  function testFinalizeBlocksRevertsWhenVerifierHashNotSet() public {
    ILinethRollupBase.FinalizationDataV5 memory d;

    vm.prank(operator);
    vm.expectRevert(IZkEvmV2.InvalidVerifierHash.selector);
    linethRollup.finalizeBlocks(hex"01", keccak256("unset-verifier-hash"), d);
  }

  function testFinalizeBlocksDefaultsAtGenesisKeepGenesisState() public {
    _setupRecordingVerifier();
    bytes32 endDataRollingHash = linethRollup.computeDataRollingHash(GENESIS_DATA_ROLLING_HASH, keccak256(CHUNK_1));
    vm.prank(operator);
    linethRollup.submitDataAsCalldata(CHUNK_1, GENESIS_DATA_ROLLING_HASH, endDataRollingHash);

    ILinethRollupBase.FinalizationDataV5 memory d = _data(
      INITIAL_BLOCK_HASH,
      10,
      1,
      2,
      ROUND_1_BLOCK_HASH,
      GENESIS_DATA_ROLLING_HASH,
      endDataRollingHash,
      0,
      100
    );

    vm.warp(10);
    vm.prank(operator);
    linethRollup.finalizeBlocks(hex"01", RECORDING_VERIFIER_HASH, d);

    _assertFinalizedState(2, 0, 0, "Genesis defaults");
  }

  function testFinalizeBlocksL1DefaultsCarryForwardLastFinalizedState() public {
    RecordingVerifier recordingVerifier = _setupRecordingVerifier();
    bytes32 endDataRollingHash1 = _finalizeRound1Explicit();
    ILinethRollupBase.FinalizationDataV5 memory d = _round2Data(endDataRollingHash1);

    vm.expectEmit(true, false, false, true, address(linethRollup));
    emit ILinethRollupBase.FinalizedStateUpdated(20, 3, L1_MESSAGE_NUMBER, FTX_NUMBER);
    vm.prank(operator);
    linethRollup.finalizeBlocks(hex"01", RECORDING_VERIFIER_HASH, d);

    _assertFinalizedState(
      3,
      uint64(L1_MESSAGE_NUMBER),
      uint64(FTX_NUMBER),
      "Defaults did not carry the last finalized state forward"
    );
    assertEq(linethRollup.currentL2BlockNumber(), 20, "Block number not advanced");
    assertEq(linethRollup.blockHashes(20), ROUND_2_BLOCK_HASH, "Block hash not anchored");

    assertEq(
      recordingVerifier.lastPublicInput(),
      _expectedPublicInput(d, 0, bytes32(0), FTX_ROLLING_HASH, FTX_NUMBER, FTX_ROLLING_HASH),
      "Public input must bind the L1 defaults as passed in"
    );
  }

  function testFinalizeBlocksExplicitL1PairCarryForwardMatchesDefaults() public {
    RecordingVerifier recordingVerifier = _setupRecordingVerifier();
    bytes32 endDataRollingHash1 = _finalizeRound1Explicit();
    ILinethRollupBase.FinalizationDataV5 memory d = _round2Data(endDataRollingHash1);

    // Re-supplying the already finalized pair explicitly (the prover carries it forward when no new L1 message
    // was anchored) is accepted: equal is fine, only a lower message number reverts.
    d.l1RollingHashMessageNumber = L1_MESSAGE_NUMBER;

    vm.expectEmit(true, false, false, true, address(linethRollup));
    emit ILinethRollupBase.FinalizedStateUpdated(20, 3, L1_MESSAGE_NUMBER, FTX_NUMBER);
    vm.prank(operator);
    linethRollup.finalizeBlocks(hex"01", RECORDING_VERIFIER_HASH, d);

    _assertFinalizedState(
      3,
      uint64(L1_MESSAGE_NUMBER),
      uint64(FTX_NUMBER),
      "Explicit carry-forward must leave the same finalized state as the defaults"
    );
    assertEq(
      recordingVerifier.lastPublicInput(),
      _expectedPublicInput(d, L1_MESSAGE_NUMBER, L1_ROLLING_HASH, FTX_ROLLING_HASH, FTX_NUMBER, FTX_ROLLING_HASH),
      "Public input must bind the explicitly carried-forward L1 pair"
    );
  }

  function testFinalizeBlocksDefaultL1KeepsStateWithForcedTransactionTransition() public {
    RecordingVerifier recordingVerifier = _setupRecordingVerifier();
    bytes32 endDataRollingHash1 = _finalizeRound1Explicit();
    ILinethRollupBase.FinalizationDataV5 memory d = _round2Data(endDataRollingHash1);

    // No L1 rolling hash transition (defaults), but forced transaction 3 is processed in this range.
    bytes32 ftx3RollingHash = keccak256("ftx-3");
    linethRollup.setForcedTransaction(FTX_NUMBER + 1, ftx3RollingHash, 15);
    d.finalForcedTransactionNumber = FTX_NUMBER + 1;

    vm.expectEmit(true, false, false, true, address(linethRollup));
    emit ILinethRollupBase.FinalizedStateUpdated(20, 3, L1_MESSAGE_NUMBER, FTX_NUMBER + 1);
    vm.prank(operator);
    linethRollup.finalizeBlocks(hex"01", RECORDING_VERIFIER_HASH, d);

    _assertFinalizedState(
      3,
      uint64(L1_MESSAGE_NUMBER),
      uint64(FTX_NUMBER + 1),
      "L1 state not kept or forced transaction state not advanced"
    );
    assertEq(
      recordingVerifier.lastPublicInput(),
      _expectedPublicInput(d, 0, bytes32(0), FTX_ROLLING_HASH, FTX_NUMBER + 1, ftx3RollingHash),
      "Public input must bind the L1 defaults as passed in and the new forced transaction state"
    );
  }

  function testFinalizeBlocksL1DefaultsRevertOnIncorrectLastFinalizedState() public {
    _setupRecordingVerifier();
    bytes32 endDataRollingHash1 = _finalizeRound1Explicit();
    ILinethRollupBase.FinalizationDataV5 memory d = _round2Data(endDataRollingHash1);

    // A wrong carried-forward L1 rolling hash state must not be accepted via defaults.
    d.lastFinalizedL1RollingHashMessageNumber = 0;

    vm.prank(operator);
    vm.expectRevert(_incorrectStateError(2, 0, uint64(FTX_NUMBER)));
    linethRollup.finalizeBlocks(hex"01", RECORDING_VERIFIER_HASH, d);
  }

  function testFinalizeBlocksRevertsOnMessageNumberWithoutStoredRollingHash() public {
    _setupRecordingVerifier();
    bytes32 endDataRollingHash1 = _finalizeRound1Explicit();
    ILinethRollupBase.FinalizationDataV5 memory d = _round2Data(endDataRollingHash1);

    // A non-zero message number whose rolling hash was never stored on L1 (the hash is no longer supplied).
    d.l1RollingHashMessageNumber = L1_MESSAGE_NUMBER + 1;
    vm.prank(operator);
    vm.expectRevert(
      abi.encodeWithSelector(bytes4(keccak256("MissingRollingHashForMessageNumber(uint256)")), L1_MESSAGE_NUMBER + 1)
    );
    linethRollup.finalizeBlocks(hex"01", RECORDING_VERIFIER_HASH, d);
  }

  function testFinalizeBlocksRevertsOnDecreasingL1RollingHashMessageNumber() public {
    _setupRecordingVerifier();
    bytes32 endDataRollingHash1 = _finalizeRound1Explicit();
    ILinethRollupBase.FinalizationDataV5 memory d = _round2Data(endDataRollingHash1);

    // An older anchored pair (an authentic hash that exists on L1) must not be accepted.
    bytes32 olderRollingHash = keccak256("older-l1-rolling-hash");
    linethRollup.setRollingHash(L1_MESSAGE_NUMBER - 1, olderRollingHash);
    d.l1RollingHashMessageNumber = L1_MESSAGE_NUMBER - 1;
    vm.prank(operator);
    vm.expectRevert(
      abi.encodeWithSelector(
        bytes4(keccak256("L1RollingHashMessageNumberDecreasing(uint256,uint256)")),
        L1_MESSAGE_NUMBER - 1,
        L1_MESSAGE_NUMBER
      )
    );
    linethRollup.finalizeBlocks(hex"01", RECORDING_VERIFIER_HASH, d);
  }

  // ---------------------------------------------------------------------------------------------------------
  // Finalized state: three auto-packed uint64 variables sharing one slot
  // (timestamp: bits 0-63, message number: bits 64-127, forced transaction number: bits 128-191).
  // ---------------------------------------------------------------------------------------------------------

  function testInitializeStoresGenesisFinalizedState() public view {
    // genesisTimestamp = 1, message number 0, forced transaction number 0.
    _assertFinalizedState(1, 0, 0, "Genesis state mismatch");
    assertEq(linethRollup.getRawFinalizedStateSlot(), bytes32(uint256(1)), "Genesis raw slot mismatch");
  }

  function testFinalizedStateBitPositionsAfterFinalization() public {
    _setupRecordingVerifier();
    _finalizeRound1Explicit();

    // timestamp 2, message number 5, forced transaction number 2.
    uint256 raw = uint256(vm.load(address(linethRollup), bytes32(linethRollup.finalizedStateSlotIndex())));
    assertEq(raw, uint256(2) | (uint256(5) << 64) | (uint256(2) << 128), "Raw slot bit layout mismatch");
    assertEq(raw >> 192, 0, "Top 64 bits must be zero");
    assertEq(uint64(raw), 2, "timestamp bits");
    assertEq(uint64(raw >> 64), 5, "message number bits");
    assertEq(uint64(raw >> 128), 2, "forced transaction number bits");
  }

  function testFuzzFinalizedStateLayoutAndValidation(
    uint64 _timestamp,
    uint64 _messageNumber,
    uint64 _ftxNumber,
    uint8 _field,
    uint64 _delta
  ) public {
    linethRollup.setLastFinalizedState(_timestamp, _messageNumber, _ftxNumber);

    _assertFinalizedState(_timestamp, _messageNumber, _ftxNumber, "layout");
    assertEq(uint256(linethRollup.getRawFinalizedStateSlot()) >> 192, 0, "Top 64 bits must be zero");

    // Exactly the stored tuple is accepted (by the internal check and by the public forced transaction view).
    linethRollup.validateLastFinalizedState(_timestamp, _messageNumber, _ftxNumber);
    linethRollup.getRequiredForcedTransactionFields(_timestamp, _messageNumber, _ftxNumber);

    // Any single perturbed field is rejected, carrying the SUPPLIED values.
    _delta = _delta == 0 ? 1 : _delta;
    uint64 t = _timestamp;
    uint64 m = _messageNumber;
    uint64 f = _ftxNumber;
    unchecked {
      if (_field % 3 == 0) t += _delta;
      else if (_field % 3 == 1) m += _delta;
      else f += _delta;
    }

    vm.expectRevert(_incorrectStateError(t, m, f));
    linethRollup.validateLastFinalizedState(t, m, f);

    vm.expectRevert(_incorrectStateError(t, m, f));
    linethRollup.getRequiredForcedTransactionFields(t, m, f);
  }

  function testFinalizeBlocksRevertsOnIncorrectLastFinalizedTimestamp() public {
    _setupRecordingVerifier();
    bytes32 endDataRollingHash1 = _finalizeRound1Explicit();
    ILinethRollupBase.FinalizationDataV5 memory d = _round2Data(endDataRollingHash1);

    d.lastFinalizedTimestamp = 99;
    vm.prank(operator);
    vm.expectRevert(_incorrectStateError(99, uint64(L1_MESSAGE_NUMBER), uint64(FTX_NUMBER)));
    linethRollup.finalizeBlocks(hex"01", RECORDING_VERIFIER_HASH, d);
  }

  function testFinalizeBlocksRevertsOnIncorrectLastFinalizedForcedTransactionNumber() public {
    _setupRecordingVerifier();
    bytes32 endDataRollingHash1 = _finalizeRound1Explicit();
    ILinethRollupBase.FinalizationDataV5 memory d = _round2Data(endDataRollingHash1);

    d.lastFinalizedForcedTransactionNumber = 1;
    vm.prank(operator);
    vm.expectRevert(_incorrectStateError(2, uint64(L1_MESSAGE_NUMBER), 1));
    linethRollup.finalizeBlocks(hex"01", RECORDING_VERIFIER_HASH, d);
  }

  /// @dev TEMPORARY migration fallback: the slot still holds the legacy 5-field keccak (rolling hashes are rebuilt
  ///   from storage by number); the first finalization succeeds and overwrites the slot with the three packed
  ///   uint64 variables. Delete with the fallback.
  function testFinalizeBlocksLegacyHashFallbackSucceedsThenStoresPackedState() public {
    RecordingVerifier recordingVerifier = _setupRecordingVerifier();
    bytes32 endDataRollingHash1 = _finalizeRound1Explicit();
    ILinethRollupBase.FinalizationDataV5 memory d = _round2Data(endDataRollingHash1);

    bytes32 legacyState = FinalizedStateHashing._computeLastFinalizedState(
      L1_MESSAGE_NUMBER,
      L1_ROLLING_HASH,
      FTX_NUMBER,
      FTX_ROLLING_HASH,
      2
    );
    linethRollup.setRawFinalizedStateSlot(legacyState);
    assertEq(linethRollup.getRawFinalizedStateSlot(), legacyState, "Legacy state not set");
    assertTrue(uint256(legacyState) >> 192 != 0, "Legacy hash must be told apart by its upper bits");

    vm.prank(operator);
    linethRollup.finalizeBlocks(hex"01", RECORDING_VERIFIER_HASH, d);

    assertEq(linethRollup.currentFinalizedTimestamp(), 3, "timestamp");
    assertEq(linethRollup.currentFinalizedL1RollingHashMessageNumber(), L1_MESSAGE_NUMBER, "message number");
    assertEq(linethRollup.currentFinalizedForcedTransactionNumber(), FTX_NUMBER, "forced transaction number");
    assertEq(
      recordingVerifier.lastPublicInput(),
      _expectedPublicInput(d, 0, bytes32(0), FTX_ROLLING_HASH, FTX_NUMBER, FTX_ROLLING_HASH),
      "Public input mismatch on migration round"
    );

    // A following round authenticates against the packed slot.
    bytes32 endDataRollingHash3 = linethRollup.computeDataRollingHash(d.endDataRollingHash, keccak256(CHUNK_1));
    vm.prank(operator);
    linethRollup.submitDataAsCalldata(CHUNK_1, d.endDataRollingHash, endDataRollingHash3);
    ILinethRollupBase.FinalizationDataV5 memory d3 = _data(
      ROUND_2_BLOCK_HASH,
      30,
      3,
      4,
      keccak256("round-3-block-hash"),
      d.endDataRollingHash,
      endDataRollingHash3,
      0,
      0
    );
    d3.lastFinalizedL1RollingHashMessageNumber = L1_MESSAGE_NUMBER;
    d3.lastFinalizedForcedTransactionNumber = FTX_NUMBER;
    d3.finalForcedTransactionNumber = FTX_NUMBER;
    vm.warp(10);
    vm.prank(operator);
    linethRollup.finalizeBlocks(hex"01", RECORDING_VERIFIER_HASH, d3);
    _assertFinalizedState(4, uint64(L1_MESSAGE_NUMBER), uint64(FTX_NUMBER), "Packed path broken");
  }

  /// @dev The legacy hash occupies all 256 bits; the three uint64 variables only write the low 192. The migration
  ///   round must leave the upper 64 bits zero, otherwise the slot keeps being treated as a legacy hash.
  function testFinalizeBlocksLegacyMigrationClearsUpperSlotBits() public {
    _setupRecordingVerifier();
    bytes32 endDataRollingHash1 = _finalizeRound1Explicit();
    ILinethRollupBase.FinalizationDataV5 memory d = _round2Data(endDataRollingHash1);

    linethRollup.setRawFinalizedStateSlot(
      FinalizedStateHashing._computeLastFinalizedState(
        L1_MESSAGE_NUMBER,
        L1_ROLLING_HASH,
        FTX_NUMBER,
        FTX_ROLLING_HASH,
        2
      )
    );

    vm.prank(operator);
    linethRollup.finalizeBlocks(hex"01", RECORDING_VERIFIER_HASH, d);

    _assertFinalizedState(3, uint64(L1_MESSAGE_NUMBER), uint64(FTX_NUMBER), "Packed state after migration round");
  }

  function testFinalizeBlocksLegacyHashFallbackRevertsOnMismatch() public {
    _setupRecordingVerifier();
    bytes32 endDataRollingHash1 = _finalizeRound1Explicit();
    ILinethRollupBase.FinalizationDataV5 memory d = _round2Data(endDataRollingHash1);

    // Legacy hash built with a rolling hash that is not the one in storage for the message number.
    bytes32 wrongLegacyState = FinalizedStateHashing._computeLastFinalizedState(
      L1_MESSAGE_NUMBER,
      keccak256("not-the-stored-rolling-hash"),
      FTX_NUMBER,
      FTX_ROLLING_HASH,
      2
    );
    linethRollup.setRawFinalizedStateSlot(wrongLegacyState);

    vm.prank(operator);
    vm.expectRevert(_incorrectStateError(2, uint64(L1_MESSAGE_NUMBER), uint64(FTX_NUMBER)));
    linethRollup.finalizeBlocks(hex"01", RECORDING_VERIFIER_HASH, d);
  }

  function testSetLivenessRecoveryOperatorWithPackedState() public {
    vm.warp(1 + 183 days);
    // Recovery operator is configured at initialization to `fallbackOperator`.
    assertEq(linethRollup.hasRole(OPERATOR_ROLE, fallbackOperator), false);
    linethRollup.setLivenessRecoveryOperator(1, 0, 0);
    assertEq(linethRollup.hasRole(OPERATOR_ROLE, fallbackOperator), true, "Liveness operator not granted");
  }

  function testSetLivenessRecoveryOperatorWithLegacyHashFallback() public {
    linethRollup.setRawFinalizedStateSlot(
      FinalizedStateHashing._computeLastFinalizedState(0, bytes32(0), 0, bytes32(0), 1)
    );
    vm.warp(1 + 183 days);
    linethRollup.setLivenessRecoveryOperator(1, 0, 0);
    assertEq(linethRollup.hasRole(OPERATOR_ROLE, fallbackOperator), true, "Liveness operator not granted");
  }

  function testSetLivenessRecoveryOperatorRevertsOnIncorrectState() public {
    vm.warp(1 + 183 days);
    vm.expectRevert(_incorrectStateError(1, 1, 0));
    linethRollup.setLivenessRecoveryOperator(1, 1, 0);
  }

  function testSetLivenessRecoveryOperatorWithLegacyHashFallbackRevertsOnMismatch() public {
    // Legacy hash of a different timestamp than the one supplied.
    linethRollup.setRawFinalizedStateSlot(
      FinalizedStateHashing._computeLastFinalizedState(0, bytes32(0), 0, bytes32(0), 2)
    );
    vm.warp(1 + 183 days);
    vm.expectRevert(_incorrectStateError(1, 0, 0));
    linethRollup.setLivenessRecoveryOperator(1, 0, 0);
  }

  // ---------------------------------------------------------------------------------------------------------
  // Legacy hash fragments: before the first post-upgrade finalization the three getters expose slices of the
  // legacy hash. Those slices must never be accepted as a finalized state.
  // ---------------------------------------------------------------------------------------------------------

  function _readStateGetters() internal view returns (uint64 t, uint64 m, uint64 f) {
    t = linethRollup.currentFinalizedTimestamp();
    m = linethRollup.currentFinalizedL1RollingHashMessageNumber();
    f = linethRollup.currentFinalizedForcedTransactionNumber();
  }

  function _assertFragmentsRejected(bytes32 _legacyHash) internal {
    linethRollup.setRawFinalizedStateSlot(_legacyHash);
    (uint64 t, uint64 m, uint64 f) = _readStateGetters();

    // The getters expose exactly the three low 64-bit words of the hash.
    assertEq(t, uint64(uint256(_legacyHash)), "timestamp fragment");
    assertEq(m, uint64(uint256(_legacyHash) >> 64), "message number fragment");
    assertEq(f, uint64(uint256(_legacyHash) >> 128), "forced transaction number fragment");

    vm.expectRevert(_incorrectStateError(t, m, f));
    linethRollup.validateLastFinalizedState(t, m, f);

    vm.expectRevert(_incorrectStateError(t, m, f));
    linethRollup.getRequiredForcedTransactionFields(t, m, f);

    // The liveness recovery path (time lapse satisfied for any uint64 timestamp) must reject them too.
    vm.warp(uint256(type(uint64).max) + 183 days);
    vm.expectRevert(_incorrectStateError(t, m, f));
    linethRollup.setLivenessRecoveryOperator(t, m, f);
    assertEq(linethRollup.hasRole(OPERATOR_ROLE, fallbackOperator), false, "Liveness operator must not be granted");

    // The slot is untouched by the rejected calls.
    assertEq(linethRollup.getRawFinalizedStateSlot(), _legacyHash, "slot must be unchanged");
  }

  function testLegacyHashFragmentsReadFromGettersAreRejected() public {
    bytes32 legacyHash = FinalizedStateHashing._computeLastFinalizedState(
      L1_MESSAGE_NUMBER,
      L1_ROLLING_HASH,
      FTX_NUMBER,
      FTX_ROLLING_HASH,
      2
    );
    assertTrue(uint256(legacyHash) >> 192 != 0, "fixture hash must have non-zero upper bits");
    _assertFragmentsRejected(legacyHash);
  }

  function testLegacyHashFragmentsRejectedByFinalizeBlocks() public {
    _setupRecordingVerifier();
    bytes32 endDataRollingHash1 = _finalizeRound1Explicit();
    ILinethRollupBase.FinalizationDataV5 memory d = _round2Data(endDataRollingHash1);

    bytes32 legacyHash = FinalizedStateHashing._computeLastFinalizedState(
      L1_MESSAGE_NUMBER,
      L1_ROLLING_HASH,
      FTX_NUMBER,
      FTX_ROLLING_HASH,
      2
    );
    linethRollup.setRawFinalizedStateSlot(legacyHash);
    (uint64 t, uint64 m, uint64 f) = _readStateGetters();

    d.lastFinalizedTimestamp = t;
    d.lastFinalizedL1RollingHashMessageNumber = m;
    d.lastFinalizedForcedTransactionNumber = f;
    // Keep the (calldata-only) monotonicity check, which runs before the state check, satisfied.
    d.finalForcedTransactionNumber = f;
    // The final forced transaction number must have a stored rolling hash (looked up before the state check).
    linethRollup.setForcedTransaction(f, keccak256("fragment-ftx"), 5);

    vm.prank(operator);
    vm.expectRevert(_incorrectStateError(t, m, f));
    linethRollup.finalizeBlocks(hex"01", RECORDING_VERIFIER_HASH, d);

    assertEq(linethRollup.getRawFinalizedStateSlot(), legacyHash, "slot must be unchanged");
  }

  function testFuzzLegacyHashFragmentsAreRejected(bytes32 _legacyHash) public {
    vm.assume(uint256(_legacyHash) >> 192 != 0);
    _assertFragmentsRejected(_legacyHash);
  }

  function testFinalizeBlocksRevertsOnUnanchoredEndDataRollingHash() public {
    bytes32 parentDataRollingHash = GENESIS_DATA_ROLLING_HASH;

    ILinethRollupBase.FinalizationDataV5 memory finalizationData;
    finalizationData.parentBlockHash = INITIAL_BLOCK_HASH;
    finalizationData.endBlockNumber = 10;
    finalizationData.lastFinalizedTimestamp = 1;
    finalizationData.finalTimestamp = 2;
    finalizationData.finalBlockHash = keccak256("final-block-hash");
    finalizationData.parentDataRollingHash = parentDataRollingHash;
    finalizationData.endDataRollingHash = keccak256("never-anchored");
    finalizationData.parentDataTailTakeBytes = 0;
    finalizationData.finalDataTailDiscardBytes = 100;
    finalizationData.l2MerkleRoots = new bytes32[](0);
    finalizationData.filteredAddresses = new address[](0);
    finalizationData.programKeys = new bytes32[](0);
    finalizationData.aggregationProgramKey = AGGREGATION_PROGRAM_KEY;
    finalizationData.l2MessagingBlocksOffsets = hex"";

    vm.warp(10);
    vm.prank(operator);
    vm.expectRevert(
      abi.encodeWithSelector(bytes4(keccak256("FinalDataRollingHashNotAnchored(bytes32)")), keccak256("never-anchored"))
    );
    linethRollup.finalizeBlocks(hex"01", TRUE_VERIFIER_HASH, finalizationData);
  }

  function testFinalizeBlocksRevertsOnDataRollingHashNotContinuous() public {
    bytes memory compressedData = hex"00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff";
    bytes32 endDataRollingHash = linethRollup.computeDataRollingHash(
      GENESIS_DATA_ROLLING_HASH,
      keccak256(compressedData)
    );

    vm.prank(operator);
    linethRollup.submitDataAsCalldata(compressedData, GENESIS_DATA_ROLLING_HASH, endDataRollingHash);

    ILinethRollupBase.FinalizationDataV5 memory finalizationData;
    finalizationData.parentBlockHash = INITIAL_BLOCK_HASH;
    finalizationData.endBlockNumber = 10;
    finalizationData.lastFinalizedTimestamp = 1;
    finalizationData.finalTimestamp = 2;
    finalizationData.finalBlockHash = keccak256("final-block-hash");
    // Wrong parent: does not match the live currentDataRollingHash (deliberately wrong value).
    finalizationData.parentDataRollingHash = keccak256("wrong-prev");
    finalizationData.endDataRollingHash = endDataRollingHash;
    finalizationData.parentDataTailTakeBytes = 0;
    finalizationData.finalDataTailDiscardBytes = 100;
    finalizationData.l2MerkleRoots = new bytes32[](0);
    finalizationData.filteredAddresses = new address[](0);
    finalizationData.programKeys = new bytes32[](0);
    finalizationData.aggregationProgramKey = AGGREGATION_PROGRAM_KEY;
    finalizationData.l2MessagingBlocksOffsets = hex"";

    vm.warp(10);
    vm.prank(operator);
    vm.expectRevert(
      abi.encodeWithSelector(
        bytes4(keccak256("DataRollingHashNotContinuous(bytes32,bytes32)")),
        GENESIS_DATA_ROLLING_HASH,
        keccak256("wrong-prev")
      )
    );
    linethRollup.finalizeBlocks(hex"01", TRUE_VERIFIER_HASH, finalizationData);
  }

  function testReinitializeLineaRollupV10AlreadyInitializedReverts() public {
    // setUp() already ran `initialize`, which itself uses reinitializer(10); calling
    // reinitializeLineaRollupV10 again must revert since version 10 was already consumed on this proxy.
    vm.expectRevert(); // InvalidInitialization
    linethRollup.reinitializeLineaRollupV10();
  }

  function testReinitializeLineaRollupV10MigratesLegacyShnarf() public {
    // Simulate a pre-v10 upgrade: lower the initialized version so reinitializer(10) can run again.
    linethRollup.setSlotValue(0, 9);

    bytes32 legacyShnarf = keccak256("legacy-shnarf-to-migrate");
    linethRollup.setLegacyFinalizedShnarf(legacyShnarf);

    linethRollup.reinitializeLineaRollupV10();

    assertEq(
      linethRollup.currentFinalizedShnarf_DEPRECATED(),
      bytes32(0),
      "Legacy shnarf not wiped after reinitializer migration"
    );
    assertEq(linethRollup.currentDataRollingHash(), legacyShnarf, "currentDataRollingHash not migrated");
    assertEq(linethRollup.dataRollingHashExists(legacyShnarf), 1, "migrated legacy shnarf not anchored");
  }

  function testReinitializeLineaRollupV10EmitsLegacyShnarfMigrated() public {
    linethRollup.setSlotValue(0, 9);

    bytes32 legacyShnarf = keccak256("legacy-shnarf-for-event");
    linethRollup.setLegacyFinalizedShnarf(legacyShnarf);

    vm.expectEmit(true, false, false, false);
    emit ILinethRollupBase.LegacyShnarfMigrated(legacyShnarf);
    linethRollup.reinitializeLineaRollupV10();
  }

  function testInitializeMapsDefaultVerifierToDefaultVerifierHash() public view {
    assertEq(
      linethRollup.verifiers(uint256(TRUE_VERIFIER_HASH)),
      verifier,
      "Default verifier not mapped to defaultVerifierHash"
    );
    assertEq(linethRollup.verifiers(0), address(0), "Default verifier must not be mapped to proof type 0");
  }

  function testChangeVerifierNotAuthorized() public {
    address newVerifier = address(new RecordingVerifier());

    vm.prank(nonAuthorizedAccount);
    vm.expectRevert(
      abi.encodePacked(
        "AccessControl: account ",
        _toAsciiString(nonAuthorizedAccount),
        " is missing role ",
        _toHexString(VERIFIER_SETTER_ROLE)
      )
    );
    linethRollup.setVerifierAddress(newVerifier, RECORDING_VERIFIER_HASH);
  }

  function testSetVerifierAddressSuccess() public {
    vm.startPrank(defaultAdmin);
    linethRollup.grantRole(VERIFIER_SETTER_ROLE, defaultAdmin);
    vm.stopPrank();

    address newVerifier = address(new RecordingVerifier());

    // The verifier hash is read once when it matches.
    vm.expectCall(newVerifier, abi.encodeWithSignature("VERIFIER_HASH()"), 1);
    vm.expectEmit(true, true, true, true);
    emit ILinethRollupBase.VerifierAddressChangedV2(newVerifier, RECORDING_VERIFIER_HASH, defaultAdmin, address(0));
    vm.prank(defaultAdmin);
    linethRollup.setVerifierAddress(newVerifier, RECORDING_VERIFIER_HASH);

    assertEq(linethRollup.verifiers(uint256(RECORDING_VERIFIER_HASH)), newVerifier, "Verifier address not updated");
  }

  function testSetVerifierAddressRevertsOnHashMismatch() public {
    vm.prank(defaultAdmin);
    linethRollup.grantRole(VERIFIER_SETTER_ROLE, defaultAdmin);

    address newVerifier = address(new RecordingVerifier());
    bytes32 wrongHash = keccak256("wrong-verifier-hash");

    vm.prank(defaultAdmin);
    vm.expectRevert(
      abi.encodeWithSelector(ILinethRollupBase.VerifierHashMismatch.selector, wrongHash, RECORDING_VERIFIER_HASH)
    );
    linethRollup.setVerifierAddress(newVerifier, wrongHash);
  }

  function testSetVerifierAddressRevertsOnZeroAddress() public {
    vm.prank(defaultAdmin);
    linethRollup.grantRole(VERIFIER_SETTER_ROLE, defaultAdmin);

    vm.prank(defaultAdmin);
    vm.expectRevert(IGenericErrors.ZeroAddressNotAllowed.selector);
    linethRollup.setVerifierAddress(address(0), RECORDING_VERIFIER_HASH);
  }

  function testSetVerifierAddressRevertsOnZeroHash() public {
    vm.prank(defaultAdmin);
    linethRollup.grantRole(VERIFIER_SETTER_ROLE, defaultAdmin);

    // The verifier reports the zero hash itself, so only the zero hash check can reject it.
    address newVerifier = address(new RecordingVerifier());
    vm.mockCall(newVerifier, abi.encodeWithSignature("VERIFIER_HASH()"), abi.encode(bytes32(0)));

    vm.prank(defaultAdmin);
    vm.expectRevert(IGenericErrors.ZeroHashNotAllowed.selector);
    linethRollup.setVerifierAddress(newVerifier, bytes32(0));
  }

  function testUnsetVerifierAddress() public {
    vm.prank(defaultAdmin);
    linethRollup.grantRole(VERIFIER_UNSETTER_ROLE, defaultAdmin);

    vm.prank(defaultAdmin);
    linethRollup.unsetVerifierAddress(TRUE_VERIFIER_HASH);

    assertEq(linethRollup.verifiers(uint256(TRUE_VERIFIER_HASH)), address(0), "Verifier address not unset");
  }

  function testUnsetVerifierAddressRemovesLegacyProofTypeEntry() public {
    // Simulates a verifier stored under legacy proof type 0 before the upgrade.
    stdstore.target(address(linethRollup)).sig("verifiers(uint256)").with_key(uint256(0)).checked_write(
      address(0xbeef)
    );
    assertEq(linethRollup.verifiers(0), address(0xbeef), "Legacy entry not seeded");

    vm.prank(defaultAdmin);
    linethRollup.grantRole(VERIFIER_UNSETTER_ROLE, defaultAdmin);
    vm.prank(defaultAdmin);
    linethRollup.unsetVerifierAddress(bytes32(0));

    assertEq(linethRollup.verifiers(0), address(0), "Legacy entry not unset");
  }

  function testUnsetVerifierNotAuthorized() public {
    vm.prank(nonAuthorizedAccount);
    vm.expectRevert(
      abi.encodePacked(
        "AccessControl: account ",
        _toAsciiString(nonAuthorizedAccount),
        " is missing role ",
        _toHexString(VERIFIER_UNSETTER_ROLE)
      )
    );
    linethRollup.unsetVerifierAddress(TRUE_VERIFIER_HASH);
  }

  function _toAsciiString(address x) internal pure returns (string memory) {
    bytes memory s = new bytes(42);
    s[0] = "0";
    s[1] = "x";
    for (uint256 i = 0; i < 20; i++) {
      uint8 b = uint8(uint256(uint160(x)) / (2 ** (8 * (19 - i))));
      uint8 hi = b / 16;
      uint8 lo = b - 16 * hi;
      s[2 + 2 * i] = _char(hi);
      s[3 + 2 * i] = _char(lo);
    }
    return string(s);
  }

  function _char(uint8 b) internal pure returns (bytes1 c) {
    if (b < 10) {
      return bytes1(b + 0x30);
    } else {
      return bytes1(b + 0x57);
    }
  }

  function _toHexString(bytes32 data) internal pure returns (string memory) {
    return _toHexString(abi.encodePacked(data));
  }

  function _toHexString(bytes memory data) internal pure returns (string memory) {
    bytes memory hexString = new bytes(data.length * 2 + 2);
    hexString[0] = "0";
    hexString[1] = "x";
    bytes memory hexChars = "0123456789abcdef";
    for (uint256 i = 0; i < data.length; i++) {
      hexString[2 + i * 2] = hexChars[uint8(data[i] >> 4)];
      hexString[3 + i * 2] = hexChars[uint8(data[i] & 0x0f)];
    }
    return string(hexString);
  }
}
