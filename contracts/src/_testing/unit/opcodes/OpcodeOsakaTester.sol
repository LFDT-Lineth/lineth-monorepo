// SPDX-License-Identifier: AGPL-3.0
pragma solidity ^0.8.33;

/**
 * @title OpcodeOsakaTester
 * @notice Covers the Osaka opcode and precompile gaps that OpcodeTester leaves: the INVALID (0xFE) opcode and the
 * precompiles 0x01-0x09. With OpcodeTester, it executes every Osaka opcode and calls every precompile.
 * @dev Not intended for mainnet or testnet deployment, only for local and e2e testing.
 * Each precompile check asserts the exact output, or that the call fails, and reverts with PrecompileCheckFailed
 * otherwise. RIPEMD-160 (0x03) and BLAKE2f (0x09) are in their own functions: the zkEVM stack rejects any
 * transaction that calls them, so only the RISC-V stack can run those two.
 * @author Consensys Incorporated
 * @custom:security-contact security-report@linea.build
 */
contract OpcodeOsakaTester {
  address internal constant ECRECOVER = address(0x01);
  address internal constant SHA256 = address(0x02);
  address internal constant RIPEMD160 = address(0x03);
  address internal constant IDENTITY = address(0x04);
  address internal constant MODEXP = address(0x05);
  address internal constant ECADD = address(0x06);
  address internal constant ECMUL = address(0x07);
  address internal constant ECPAIRING = address(0x08);
  address internal constant BLAKE2F = address(0x09);

  /// @dev Gas forwarded to calls that must fail. A failing precompile or INVALID consumes all of it.
  uint256 internal constant FAILING_CALL_GAS = 100_000;

  /// @dev EIP-7883: the MODEXP minimum cost is 500 gas (200 before Osaka).
  uint256 internal constant MODEXP_OSAKA_MIN_GAS = 500;

  /// @dev EIP-7823: MODEXP fails when the base, exponent or modulus is longer than 1024 bytes.
  uint256 internal constant MODEXP_OSAKA_MAX_INPUT_LENGTH = 1024;

  /// @dev BN254 base field modulus.
  uint256 internal constant BN254_P = 0x30644e72e131a029b85045b68181585d97816a916871ca8d3c208c16d87cfd47;

  /// @dev BN254 G2 generator, in the EIP-197 encoding (x_imaginary, x_real, y_imaginary, y_real).
  uint256 internal constant BN254_G2_X_IM = 0x198e9393920d483a7260bfb731fb5d25f1aa493335a9e71297e485b7aef312c2;
  uint256 internal constant BN254_G2_X_RE = 0x1800deef121f1e76426a00665e5c4479674322d4f75edadd46debd5cd992f6ed;
  uint256 internal constant BN254_G2_Y_IM = 0x090689d0585ff075ec9e99ad690c3395bc4b313370b38ef355acdadcd122975b;
  uint256 internal constant BN254_G2_Y_RE = 0x12c85ea5db8c6deb4aab71808dcb408fe3d1e7690c43d37b4ce6cc0166fa7daa;

  /// @dev 2 * G1, where G1 = (1, 2) is the BN254 G1 generator.
  uint256 internal constant BN254_2G1_X = 0x030644e72e131a029b85045b68181585d97816a916871ca8d3c208c16d87cfd3;
  uint256 internal constant BN254_2G1_Y = 0x15ed738c0e0a7c92e7845f96b2ae9c0a68a6a449e3538fc7ff3ebf7a5a18a2c4;

  /// @notice The number of successful calls to the execute* functions.
  uint256 public executionCount;

  /**
   * @notice Thrown when a precompile result differs from the expected one.
   * @param precompile The precompile address.
   * @param caseId The failing case, numbered within each precompile.
   */
  error PrecompileCheckFailed(address precompile, uint256 caseId);

  /**
   * @notice Thrown when the INVALID sub-call succeeds or does not consume all its gas.
   */
  error InvalidOpcodeCheckFailed();

  /**
   * @notice Executes the INVALID (0xFE) opcode in a sub-call and checks that the sub-call failed and consumed all
   * the gas it was given.
   */
  function executeInvalidOpcode() external {
    uint256 gasBefore = gasleft();
    (bool success, ) = address(this).call{ gas: FAILING_CALL_GAS }(abi.encodeCall(this.triggerInvalidOpcode, ()));
    uint256 gasUsed = gasBefore - gasleft();

    if (success || gasUsed < FAILING_CALL_GAS) {
      revert InvalidOpcodeCheckFailed();
    }

    ++executionCount;
  }

  /**
   * @notice Executes the INVALID (0xFE) opcode. It always fails.
   * @dev External so that executeInvalidOpcode can run it in its own frame.
   */
  function triggerInvalidOpcode() external pure {
    assembly {
      invalid()
    }
  }

  /**
   * @notice Calls ECRECOVER (0x01), SHA-256 (0x02) and IDENTITY (0x04) with valid and invalid inputs.
   */
  function executeEcRecoverSha256IdentityPrecompiles() external {
    _checkEcRecover();
    _checkSha256();
    _checkIdentity();

    ++executionCount;
  }

  /**
   * @notice Calls MODEXP (0x05) with small inputs, a zero modulus and a zero exponent, and checks the Osaka rules:
   * the EIP-7883 minimum cost of 500 gas and the EIP-7823 limit of 1024 bytes per input.
   */
  function executeModexpPrecompile() external {
    // 3^5 mod 7 = 5
    _expectOutput(MODEXP, 1, _modexpInput(hex"03", hex"05", hex"07"), hex"05");
    // A zero modulus gives zero, as many bytes as the modulus length.
    _expectOutput(MODEXP, 2, _modexpInput(hex"03", hex"05", hex"0000"), hex"0000");
    // A zero exponent gives 1.
    _expectOutput(MODEXP, 3, _modexpInput(hex"03", hex"00", hex"07"), hex"01");
    // A zero modulus length gives an empty output.
    _expectOutput(MODEXP, 4, _modexpInput(hex"03", hex"05", ""), "");

    // EIP-7883: the minimum cost is 500 gas, so 499 gas runs out and 500 gas is enough.
    _expectFailureWithGas(MODEXP, 5, _modexpInput(hex"03", hex"05", hex"07"), MODEXP_OSAKA_MIN_GAS - 1);
    _expectOutputWithGas(MODEXP, 6, _modexpInput(hex"03", hex"05", hex"07"), hex"05", MODEXP_OSAKA_MIN_GAS);

    // EIP-7823: a base or a modulus longer than 1024 bytes fails, whatever the gas. Only the lengths are checked,
    // so the input carries no base, exponent or modulus bytes.
    _expectFailure(MODEXP, 7, abi.encodePacked(MODEXP_OSAKA_MAX_INPUT_LENGTH + 1, uint256(1), uint256(1)));
    _expectFailure(MODEXP, 8, abi.encodePacked(uint256(1), uint256(1), MODEXP_OSAKA_MAX_INPUT_LENGTH + 1));

    ++executionCount;
  }

  /**
   * @notice Calls the BN254 precompiles ECADD (0x06), ECMUL (0x07) and ECPAIRING (0x08) with valid and invalid
   * inputs.
   */
  function executeBn254Precompiles() external {
    bytes memory g1 = abi.encode(uint256(1), uint256(2));
    bytes memory twoG1 = abi.encode(BN254_2G1_X, BN254_2G1_Y);
    bytes memory infinity = abi.encode(uint256(0), uint256(0));
    // (1, 3) is not on the curve y^2 = x^3 + 3.
    bytes memory notOnCurve = abi.encode(uint256(1), uint256(3));

    // ECADD
    _expectOutput(ECADD, 1, bytes.concat(g1, g1), twoG1);
    _expectOutput(ECADD, 2, bytes.concat(infinity, g1), g1);
    _expectFailure(ECADD, 3, bytes.concat(notOnCurve, g1));

    // ECMUL
    _expectOutput(ECMUL, 1, bytes.concat(g1, abi.encode(uint256(2))), twoG1);
    _expectOutput(ECMUL, 2, bytes.concat(g1, abi.encode(uint256(0))), infinity);
    _expectFailure(ECMUL, 3, bytes.concat(notOnCurve, abi.encode(uint256(2))));

    // ECPAIRING
    bytes memory g2 = abi.encode(BN254_G2_X_IM, BN254_G2_X_RE, BN254_G2_Y_IM, BN254_G2_Y_RE);
    bytes memory minusG1 = abi.encode(uint256(1), BN254_P - 2);
    // An empty input is an empty product of pairings, which is 1.
    _expectOutput(ECPAIRING, 1, "", abi.encode(uint256(1)));
    // e(G1, G2) * e(-G1, G2) = 1
    _expectOutput(ECPAIRING, 2, bytes.concat(g1, g2, minusG1, g2), abi.encode(uint256(1)));
    // e(G1, G2) != 1
    _expectOutput(ECPAIRING, 3, bytes.concat(g1, g2), abi.encode(uint256(0)));
    // The input length must be a multiple of 192 bytes.
    bytes memory pair = bytes.concat(g1, g2);
    assembly {
      mstore(pair, sub(mload(pair), 1))
    }
    _expectFailure(ECPAIRING, 4, pair);

    ++executionCount;
  }

  /**
   * @notice Calls RIPEMD-160 (0x03) with an empty, a short and a non-word-aligned input.
   * @dev The zkEVM stack rejects transactions that call this precompile: run it on the RISC-V stack only.
   */
  function executeRipemd160Precompile() external {
    _expectOutput(
      RIPEMD160,
      1,
      "",
      abi.encode(uint256(uint160(bytes20(hex"9c1185a5c5e9fc54612808977ee8f548b2258d31"))))
    );
    _expectOutput(
      RIPEMD160,
      2,
      "abc",
      abi.encode(uint256(uint160(bytes20(hex"8eb208f7e05d987a9b044a8e98c6b087f15a0bfc"))))
    );
    _expectOutput(
      RIPEMD160,
      3,
      "message digest",
      abi.encode(uint256(uint160(bytes20(hex"5d0689ef49d2fae572b881b123a85ffa21595f36"))))
    );

    ++executionCount;
  }

  /**
   * @notice Calls BLAKE2f (0x09) with the EIP-152 vectors: 0, 1 and 12 rounds, the final flag set and unset, and the
   * invalid inputs (a wrong length and a final flag other than 0 or 1).
   * @dev The zkEVM stack rejects transactions that call this precompile: run it on the RISC-V stack only.
   */
  function executeBlake2fPrecompile() external {
    _expectOutput(
      BLAKE2F,
      1,
      _blake2fInput(0, hex"01"),
      hex"08c9bcf367e6096a3ba7ca8485ae67bb2bf894fe72f36e3cf1361d5f3af54fa5d282e6ad7f520e511f6c3e2b8c68059b9442be0454267ce079217e1319cde05b"
    );
    _expectOutput(
      BLAKE2F,
      2,
      _blake2fInput(1, hex"01"),
      hex"b63a380cb2897d521994a85234ee2c181b5f844d2c624c002677e9703449d2fba551b3a8333bcdf5f2f7e08993d53923de3d64fcc68c034e717b9293fed7a421"
    );
    _expectOutput(
      BLAKE2F,
      3,
      _blake2fInput(12, hex"01"),
      hex"ba80a53f981c4d0d6a2797b69f12f6e94c212f14685ac4b74b12bb6fdbffa2d17d87c5392aab792dc252d5de4533cc9518d38aa8dbf1925ab92386edd4009923"
    );
    _expectOutput(
      BLAKE2F,
      4,
      _blake2fInput(12, hex"00"),
      hex"75ab69d3190a562c51aef8d88f1c2775876944407270c42c9844252c26d2875298743e7f6d5ea2f2d3e8d226039cd31b4e426ac4f2d3d666a610c2116fde4735"
    );

    // The input must be exactly 213 bytes.
    bytes memory tooShort = _blake2fInput(12, hex"01");
    assembly {
      mstore(tooShort, sub(mload(tooShort), 1))
    }
    _expectFailure(BLAKE2F, 5, tooShort);
    // The final flag must be 0 or 1.
    _expectFailure(BLAKE2F, 6, _blake2fInput(12, hex"02"));

    ++executionCount;
  }

  /**
   * @notice Checks ECRECOVER with a valid signature and with invalid ones, which give an empty output.
   */
  function _checkEcRecover() private view {
    // keccak256("lineth opcode osaka tester"), signed by the well-known test key of address
    // 0xf39Fd6e51aad88F6F4ce6aB8827279cffFb92266.
    bytes32 hash = 0x08e14bc8668a5a5d077deed45889fbe1ffad7cb68e8ccae6a0a8f200a8368501;
    bytes32 r = 0x616019dd5bceb71daaeb1d57752aa0d834f93318ac39b77082d33eeefcbc21d0;
    bytes32 s = 0x2499c4cda4737886e5c5b8ba8de34ab2346465fc468e886ffcec93c1d106d6d3;

    _expectOutput(
      ECRECOVER,
      1,
      abi.encode(hash, uint256(27), r, s),
      abi.encode(address(0xf39Fd6e51aad88F6F4ce6aB8827279cffFb92266))
    );
    // v must be 27 or 28.
    _expectOutput(ECRECOVER, 2, abi.encode(hash, uint256(29), r, s), "");
    // r must not be zero.
    _expectOutput(ECRECOVER, 3, abi.encode(hash, uint256(27), bytes32(0), s), "");
  }

  /**
   * @notice Checks SHA-256 with an empty, a short and a two-block input.
   */
  function _checkSha256() private view {
    _expectOutput(SHA256, 1, "", hex"e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855");
    _expectOutput(SHA256, 2, "abc", hex"ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad");
    _expectOutput(
      SHA256,
      3,
      "abcdbcdecdefdefgefghfghighijhijkijkljklmklmnlmnomnopnopq",
      hex"248d6a61d20638b8e5c026930c3e6039a33ce45964ff2167f6ecedd419db06c1"
    );
  }

  /**
   * @notice Checks IDENTITY with an empty and a non-word-aligned input.
   */
  function _checkIdentity() private view {
    _expectOutput(IDENTITY, 1, "", "");
    bytes memory input = "an input of thirty-three bytes..!";
    _expectOutput(IDENTITY, 2, input, input);
  }

  /**
   * @notice Builds a MODEXP input.
   * @param _base The base.
   * @param _exponent The exponent.
   * @param _modulus The modulus.
   * @return input The lengths of the base, exponent and modulus, then the base, exponent and modulus.
   */
  function _modexpInput(
    bytes memory _base,
    bytes memory _exponent,
    bytes memory _modulus
  ) private pure returns (bytes memory input) {
    input = abi.encodePacked(_base.length, _exponent.length, _modulus.length, _base, _exponent, _modulus);
  }

  /**
   * @notice Builds the EIP-152 BLAKE2b test input, the compression of "abc", for the given rounds and final flag.
   * @param _rounds The number of rounds.
   * @param _finalFlag The final block flag, which must be 0 or 1 for the call to succeed.
   * @return input The 213-byte input: rounds, state h, message m, offset counters t and the final flag.
   */
  function _blake2fInput(uint32 _rounds, bytes1 _finalFlag) private pure returns (bytes memory input) {
    input = abi.encodePacked(
      _rounds,
      hex"48c9bdf267e6096a3ba7ca8485ae67bb2bf894fe72f36e3cf1361d5f3af54fa5d182e6ad7f520e511f6c3e2b8c68059b6bbd41fbabd9831f79217e1319cde05b",
      bytes32("abc"),
      bytes32(0),
      bytes32(0),
      bytes32(0),
      hex"03000000000000000000000000000000",
      _finalFlag
    );
  }

  /**
   * @notice Calls a precompile with all the available gas and reverts unless the call succeeds with the expected output.
   * @param _precompile The precompile address.
   * @param _caseId The case, for the revert reason.
   * @param _input The call data.
   * @param _expectedOutput The expected return data.
   */
  function _expectOutput(
    address _precompile,
    uint256 _caseId,
    bytes memory _input,
    bytes memory _expectedOutput
  ) private view {
    _expectOutputWithGas(_precompile, _caseId, _input, _expectedOutput, gasleft());
  }

  /**
   * @notice Calls a precompile with the given gas and reverts unless the call succeeds with the expected output.
   * @param _precompile The precompile address.
   * @param _caseId The case, for the revert reason.
   * @param _input The call data.
   * @param _expectedOutput The expected return data.
   * @param _gas The gas to forward.
   */
  function _expectOutputWithGas(
    address _precompile,
    uint256 _caseId,
    bytes memory _input,
    bytes memory _expectedOutput,
    uint256 _gas
  ) private view {
    (bool success, bytes memory output) = _precompile.staticcall{ gas: _gas }(_input);
    if (!success || keccak256(output) != keccak256(_expectedOutput)) {
      revert PrecompileCheckFailed(_precompile, _caseId);
    }
  }

  /**
   * @notice Calls a precompile with FAILING_CALL_GAS and reverts if the call succeeds.
   * @param _precompile The precompile address.
   * @param _caseId The case, for the revert reason.
   * @param _input The call data.
   */
  function _expectFailure(address _precompile, uint256 _caseId, bytes memory _input) private view {
    _expectFailureWithGas(_precompile, _caseId, _input, FAILING_CALL_GAS);
  }

  /**
   * @notice Calls a precompile with the given gas and reverts if the call succeeds.
   * @param _precompile The precompile address.
   * @param _caseId The case, for the revert reason.
   * @param _input The call data.
   * @param _gas The gas to forward.
   */
  function _expectFailureWithGas(address _precompile, uint256 _caseId, bytes memory _input, uint256 _gas) private view {
    (bool success, ) = _precompile.staticcall{ gas: _gas }(_input);
    if (success) {
      revert PrecompileCheckFailed(_precompile, _caseId);
    }
  }
}
