// SPDX-License-Identifier: AGPL-3.0
pragma solidity ^0.8.33;

/**
 * @title Executes the Osaka opcode and precompile cases that OpcodeTester does not cover.
 * @author Consensys Incorporated
 * @custom:security-contact security-report@linea.build
 * @notice Test-only contract for the E2E suite. Together with OpcodeTester it executes every Osaka opcode and every
 * precompile (0x01 - 0x11 and 0x100): INVALID and the nine legacy precompiles 0x01 - 0x09 are covered here.
 * @dev Every function asserts the expected result of each call and reverts with `UnexpectedResult(testCase)` otherwise.
 * Failing precompile calls and INVALID burn all the gas they are given, so every call gets an explicit gas cap that is
 * well above the real cost of the precompile: a failure then comes from the input and not from running out of gas.
 *
 * The functions are split by what the zkEVM tracer can prove (see docker/config/common/traces-limits-v5.toml):
 * - RIPEMD-160 and BLAKE2f have a limit of 0 there, so a transaction calling them cannot be included on the zkEVM
 *   stack. They each have their own function, to be sent on the RISC-V stack only.
 * - A MODEXP whose base, exponent or modulus is longer than 32 bytes counts as a "large" call even when it fails, and
 *   only one is allowed per transaction. executeModexpPrecompile therefore has exactly one such call.
 */
contract OpcodeOsakaTester {
  /**
   * @notice Emitted when a function ran to completion with every assertion satisfied.
   * @param functionSelector The selector of the function that ran.
   */
  event Executed(bytes4 indexed functionSelector);

  /**
   * @dev Thrown when a call does not behave as the test expects.
   * @param testCase The label of the failing case.
   */
  error UnexpectedResult(string testCase);

  address private constant ECRECOVER_PRECOMPILE = address(0x01);
  address private constant SHA256_PRECOMPILE = address(0x02);
  address private constant RIPEMD160_PRECOMPILE = address(0x03);
  address private constant IDENTITY_PRECOMPILE = address(0x04);
  address private constant MODEXP_PRECOMPILE = address(0x05);
  address private constant BN254_ADD_PRECOMPILE = address(0x06);
  address private constant BN254_MUL_PRECOMPILE = address(0x07);
  address private constant BN254_PAIRING_PRECOMPILE = address(0x08);
  address private constant BLAKE2F_PRECOMPILE = address(0x09);

  /// @dev Gas given to every call that is not listed below. The costliest of them is ECMUL at 6_000.
  uint256 private constant DEFAULT_GAS_CAP = 20_000;
  /// @dev A pairing costs 45_000 + 34_000 per pair: 113_000 for the two pairs of the valid case.
  uint256 private constant PAIRING_GAS_CAP = 150_000;
  /// @dev EIP-7883 (Osaka) raised the minimum MODEXP cost from 200 to 500.
  uint256 private constant MODEXP_MIN_GAS = 500;
  /// @dev Without the EIP-7823 limit, the over-limit MODEXP call would cost 2 * ceil(1025 / 8)^2 = 33_282 gas. The cap
  /// must stay above that, or the call would fail from running out of gas and not from the limit.
  uint256 private constant MODEXP_OVER_LIMIT_GAS_CAP = 50_000;

  /// @dev EIP-7823 (Osaka): a MODEXP base, exponent or modulus longer than this many bytes makes the call fail.
  uint256 private constant MODEXP_MAX_OPERAND_LENGTH = 1024;

  /// @dev ECRECOVER vector: a signature of ECRECOVER_HASH by the key whose address is ECRECOVER_SIGNER.
  bytes32 private constant ECRECOVER_HASH = 0x2dcbedf357353a23451a08168c6657c2a572f76f8ef649817895d790857bc42c;
  uint256 private constant ECRECOVER_V = 28;
  bytes32 private constant ECRECOVER_R = 0xe51164a90733b4707cef53f8759e4c31968b69b584e90bb3787e29d3f3eb02b2;
  bytes32 private constant ECRECOVER_S = 0x62b2facc0d080a7c58035b08c05e80bfc113a9b6f3b1bd36591e0336b835b8de;
  address private constant ECRECOVER_SIGNER = 0x2c7536E3605D9C16a7a3D7b1898e529396a65c23;

  /// @dev SHA-256 digests of "", "abc" and the 56 bytes of SHA256_TWO_BLOCK_INPUT (FIPS 180-2 examples).
  bytes32 private constant SHA256_EMPTY = 0xe3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855;
  bytes32 private constant SHA256_ABC = 0xba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad;
  bytes32 private constant SHA256_TWO_BLOCK = 0x248d6a61d20638b8e5c026930c3e6039a33ce45964ff2167f6ecedd419db06c1;
  bytes private constant SHA256_TWO_BLOCK_INPUT = "abcdbcdecdefdefgefghfghighijhijkijkljklmklmnlmnomnopnopq";

  /// @dev RIPEMD-160 digests, left-padded with 12 zero bytes to a 32 byte word as the precompile returns them.
  bytes32 private constant RIPEMD160_EMPTY = 0x0000000000000000000000009c1185a5c5e9fc54612808977ee8f548b2258d31;
  bytes32 private constant RIPEMD160_ABC = 0x0000000000000000000000008eb208f7e05d987a9b044a8e98c6b087f15a0bfc;
  bytes32 private constant RIPEMD160_MESSAGE_DIGEST =
    0x0000000000000000000000005d0689ef49d2fae572b881b123a85ffa21595f36;

  /// @dev BN254 base field modulus, the generator G1 = (1, 2) and 2 * G1.
  uint256 private constant BN254_FIELD_MODULUS =
    21888242871839275222246405745257275088696311157297823662689037894645226208583;
  uint256 private constant BN254_G1_X = 1;
  uint256 private constant BN254_G1_Y = 2;
  uint256 private constant BN254_2G1_X = 0x030644e72e131a029b85045b68181585d97816a916871ca8d3c208c16d87cfd3;
  uint256 private constant BN254_2G1_Y = 0x15ed738c0e0a7c92e7845f96b2ae9c0a68a6a449e3538fc7ff3ebf7a5a18a2c4;
  /// @dev The G2 generator. The precompile expects an Fp2 coordinate as (imaginary part, real part).
  uint256 private constant BN254_G2_X_IM =
    11559732032986387107991004021392285783925812861821192530917403151452391805634;
  uint256 private constant BN254_G2_X_RE =
    10857046999023057135944570762232829481370756359578518086990519993285655852781;
  uint256 private constant BN254_G2_Y_IM = 4082367875863433681332203403145435568316851327593401208105741076214120093531;
  uint256 private constant BN254_G2_Y_RE = 8495653923123431417604973247489272438418190587263600148770280649306958101930;
  /// @dev A point that is not on the curve: y^2 = x^3 + 3 has no solution for (1, 3).
  uint256 private constant BN254_INVALID_Y = 3;

  /// @dev The EIP-152 vectors hash "abc": h is the BLAKE2b-512 initial state, t the 3 byte message counter.
  bytes private constant BLAKE2F_H =
    hex"48c9bdf267e6096a3ba7ca8485ae67bb2bf894fe72f36e3cf1361d5f3af54fa5d182e6ad7f520e511f6c3e2b8c68059b6bbd41fbabd9831f79217e1319cde05b";
  bytes private constant BLAKE2F_T = hex"03000000000000000000000000000000";
  uint256 private constant BLAKE2F_MESSAGE_LENGTH = 128;
  uint256 private constant BLAKE2F_INPUT_LENGTH = 213;

  /**
   * @notice Executes the INVALID opcode (0xFE) in a sub-call and checks that the caller survives it.
   * @dev INVALID aborts the frame and consumes all the gas it was given, hence the explicit cap.
   */
  function executeInvalidOpcode() external {
    (bool success, bytes memory output) = address(this).staticcall{ gas: DEFAULT_GAS_CAP }(
      abi.encodeCall(this.invalidOpcode, ())
    );
    if (success || output.length != 0) revert UnexpectedResult("INVALID");

    emit Executed(msg.sig);
  }

  /**
   * @notice Executes ECRECOVER (0x01), SHA-256 (0x02) and IDENTITY (0x04) with valid and invalid inputs.
   */
  function executeBasicPrecompiles() external {
    // ECRECOVER: a valid signature gives its signer, an invalid v or a zero r gives an empty output.
    _expectOutput(
      "ECRECOVER valid",
      ECRECOVER_PRECOMPILE,
      DEFAULT_GAS_CAP,
      abi.encode(ECRECOVER_HASH, ECRECOVER_V, ECRECOVER_R, ECRECOVER_S),
      abi.encode(ECRECOVER_SIGNER)
    );
    _expectOutput(
      "ECRECOVER invalid v",
      ECRECOVER_PRECOMPILE,
      DEFAULT_GAS_CAP,
      abi.encode(ECRECOVER_HASH, uint256(29), ECRECOVER_R, ECRECOVER_S),
      ""
    );
    _expectOutput(
      "ECRECOVER zero r",
      ECRECOVER_PRECOMPILE,
      DEFAULT_GAS_CAP,
      abi.encode(ECRECOVER_HASH, ECRECOVER_V, bytes32(0), ECRECOVER_S),
      ""
    );

    // SHA-256: empty, short and multi-block (56 bytes pad to two 64 byte blocks) inputs.
    _expectOutput("SHA256 empty", SHA256_PRECOMPILE, DEFAULT_GAS_CAP, "", abi.encode(SHA256_EMPTY));
    _expectOutput("SHA256 short", SHA256_PRECOMPILE, DEFAULT_GAS_CAP, "abc", abi.encode(SHA256_ABC));
    _expectOutput(
      "SHA256 multi-block",
      SHA256_PRECOMPILE,
      DEFAULT_GAS_CAP,
      SHA256_TWO_BLOCK_INPUT,
      abi.encode(SHA256_TWO_BLOCK)
    );

    // IDENTITY: returns its input, whatever its length.
    _expectOutput("IDENTITY empty", IDENTITY_PRECOMPILE, DEFAULT_GAS_CAP, "", "");
    _expectOutput(
      "IDENTITY non-empty",
      IDENTITY_PRECOMPILE,
      DEFAULT_GAS_CAP,
      hex"0102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f202122",
      hex"0102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f202122"
    );

    emit Executed(msg.sig);
  }

  /**
   * @notice Executes MODEXP (0x05): small valid cases, a zero modulus, a zero exponent, the Osaka minimum gas (EIP-7883)
   * and the Osaka operand length limit (EIP-7823).
   * @dev Every valid case has operands of at most 32 bytes. The only operand longer than that is the over-limit one:
   * the zkEVM tracer allows one such call per transaction.
   */
  function executeModexpPrecompile() external {
    bytes memory smallInput = _modexpInput(hex"03", hex"05", hex"07");

    // 3^5 mod 7 = 5
    _expectOutput("MODEXP small", MODEXP_PRECOMPILE, DEFAULT_GAS_CAP, smallInput, hex"05");
    // 5^0 mod 7 = 1
    _expectOutput(
      "MODEXP zero exponent",
      MODEXP_PRECOMPILE,
      DEFAULT_GAS_CAP,
      _modexpInput(hex"05", hex"00", hex"07"),
      hex"01"
    );
    // x^y mod 0 = 0, returned on as many bytes as the modulus has.
    _expectOutput(
      "MODEXP zero modulus",
      MODEXP_PRECOMPILE,
      DEFAULT_GAS_CAP,
      _modexpInput(hex"03", hex"05", hex"00"),
      hex"00"
    );

    // Fermat's little theorem with 32 byte operands: 3^(p - 1) mod p = 1, for p the secp256k1 field prime.
    uint256 prime = type(uint256).max - (1 << 32) - 976;
    _expectOutput(
      "MODEXP Fermat",
      MODEXP_PRECOMPILE,
      DEFAULT_GAS_CAP,
      _modexpInput(hex"03", abi.encodePacked(prime - 1), abi.encodePacked(prime)),
      abi.encodePacked(uint256(1))
    );

    // EIP-7883: the minimum cost is 500 (it was 200), so the same call succeeds with 500 gas and fails with 499.
    _expectFailure("MODEXP below the minimum gas", MODEXP_PRECOMPILE, MODEXP_MIN_GAS - 1, smallInput);
    _expectOutput("MODEXP at the minimum gas", MODEXP_PRECOMPILE, MODEXP_MIN_GAS, smallInput, hex"05");

    // EIP-7823: an operand longer than 1024 bytes fails the call. Only the lengths are read, so no data is needed.
    _expectFailure(
      "MODEXP base over the limit",
      MODEXP_PRECOMPILE,
      MODEXP_OVER_LIMIT_GAS_CAP,
      abi.encodePacked(MODEXP_MAX_OPERAND_LENGTH + 1, uint256(1), uint256(1), hex"030507")
    );

    emit Executed(msg.sig);
  }

  /**
   * @notice Executes the BN254 precompiles ECADD (0x06), ECMUL (0x07) and ECPAIRING (0x08) with valid and invalid inputs.
   */
  function executeBn254Precompiles() external {
    // ECADD: G + G = 2G, G + infinity = G, a point off the curve fails.
    _expectOutput(
      "ECADD double",
      BN254_ADD_PRECOMPILE,
      DEFAULT_GAS_CAP,
      abi.encode(BN254_G1_X, BN254_G1_Y, BN254_G1_X, BN254_G1_Y),
      abi.encode(BN254_2G1_X, BN254_2G1_Y)
    );
    _expectOutput(
      "ECADD point at infinity",
      BN254_ADD_PRECOMPILE,
      DEFAULT_GAS_CAP,
      abi.encode(uint256(0), uint256(0), BN254_G1_X, BN254_G1_Y),
      abi.encode(BN254_G1_X, BN254_G1_Y)
    );
    _expectFailure(
      "ECADD invalid point",
      BN254_ADD_PRECOMPILE,
      DEFAULT_GAS_CAP,
      abi.encode(BN254_G1_X, BN254_INVALID_Y, BN254_G1_X, BN254_G1_Y)
    );

    // ECMUL: G * 2 = 2G, G * 0 = infinity, a point off the curve fails.
    _expectOutput(
      "ECMUL valid",
      BN254_MUL_PRECOMPILE,
      DEFAULT_GAS_CAP,
      abi.encode(BN254_G1_X, BN254_G1_Y, uint256(2)),
      abi.encode(BN254_2G1_X, BN254_2G1_Y)
    );
    _expectOutput(
      "ECMUL zero scalar",
      BN254_MUL_PRECOMPILE,
      DEFAULT_GAS_CAP,
      abi.encode(BN254_G1_X, BN254_G1_Y, uint256(0)),
      abi.encode(uint256(0), uint256(0))
    );
    _expectFailure(
      "ECMUL invalid point",
      BN254_MUL_PRECOMPILE,
      DEFAULT_GAS_CAP,
      abi.encode(BN254_G1_X, BN254_INVALID_Y, uint256(1))
    );

    // ECPAIRING: no pair gives 1, e(G1, G2) * e(-G1, G2) = 1, e(G1, G2) alone is not 1, a length that is not
    // a multiple of 192 bytes fails.
    bytes memory pair = abi.encode(BN254_G1_X, BN254_G1_Y, BN254_G2_X_IM, BN254_G2_X_RE, BN254_G2_Y_IM, BN254_G2_Y_RE);
    _expectOutput("ECPAIRING empty", BN254_PAIRING_PRECOMPILE, PAIRING_GAS_CAP, "", abi.encode(uint256(1)));
    _expectOutput(
      "ECPAIRING valid",
      BN254_PAIRING_PRECOMPILE,
      PAIRING_GAS_CAP,
      bytes.concat(
        pair,
        abi.encode(
          BN254_G1_X,
          BN254_FIELD_MODULUS - BN254_G1_Y,
          BN254_G2_X_IM,
          BN254_G2_X_RE,
          BN254_G2_Y_IM,
          BN254_G2_Y_RE
        )
      ),
      abi.encode(uint256(1))
    );
    _expectOutput("ECPAIRING invalid", BN254_PAIRING_PRECOMPILE, PAIRING_GAS_CAP, pair, abi.encode(uint256(0)));
    _expectFailure(
      "ECPAIRING malformed length",
      BN254_PAIRING_PRECOMPILE,
      PAIRING_GAS_CAP,
      abi.encodePacked(pair, hex"00")
    );

    emit Executed(msg.sig);
  }

  /**
   * @notice Executes RIPEMD-160 (0x03) with an empty, a short and a non-word-aligned input.
   * @dev Cannot be included on the zkEVM stack, where the RIPEMD limit is 0: send it on the RISC-V stack only.
   */
  function executeRipemd160Precompile() external {
    _expectOutput("RIPEMD160 empty", RIPEMD160_PRECOMPILE, DEFAULT_GAS_CAP, "", abi.encode(RIPEMD160_EMPTY));
    _expectOutput("RIPEMD160 short", RIPEMD160_PRECOMPILE, DEFAULT_GAS_CAP, "abc", abi.encode(RIPEMD160_ABC));
    // 14 bytes: not a multiple of the 32 byte word.
    _expectOutput(
      "RIPEMD160 non-word-aligned",
      RIPEMD160_PRECOMPILE,
      DEFAULT_GAS_CAP,
      "message digest",
      abi.encode(RIPEMD160_MESSAGE_DIGEST)
    );

    emit Executed(msg.sig);
  }

  /**
   * @notice Executes BLAKE2f (0x09) with the EIP-152 vectors, an invalid length and an invalid final flag.
   * @dev Cannot be included on the zkEVM stack, where the BLAKE2f limit is 0: send it on the RISC-V stack only.
   */
  function executeBlake2fPrecompile() external {
    // 0 rounds, final block: the state is only xored with the work variables.
    _expectOutput(
      "BLAKE2F 0 rounds",
      BLAKE2F_PRECOMPILE,
      DEFAULT_GAS_CAP,
      _blake2fInput(0, 1),
      hex"08c9bcf367e6096a3ba7ca8485ae67bb2bf894fe72f36e3cf1361d5f3af54fa5d282e6ad7f520e511f6c3e2b8c68059b9442be0454267ce079217e1319cde05b"
    );
    // 1 round, final block.
    _expectOutput(
      "BLAKE2F 1 round",
      BLAKE2F_PRECOMPILE,
      DEFAULT_GAS_CAP,
      _blake2fInput(1, 1),
      hex"b63a380cb2897d521994a85234ee2c181b5f844d2c624c002677e9703449d2fba551b3a8333bcdf5f2f7e08993d53923de3d64fcc68c034e717b9293fed7a421"
    );
    // 12 rounds, final block: this is BLAKE2b-512("abc").
    _expectOutput(
      "BLAKE2F 12 rounds final",
      BLAKE2F_PRECOMPILE,
      DEFAULT_GAS_CAP,
      _blake2fInput(12, 1),
      hex"ba80a53f981c4d0d6a2797b69f12f6e94c212f14685ac4b74b12bb6fdbffa2d17d87c5392aab792dc252d5de4533cc9518d38aa8dbf1925ab92386edd4009923"
    );
    // 12 rounds, not the final block.
    _expectOutput(
      "BLAKE2F 12 rounds not final",
      BLAKE2F_PRECOMPILE,
      DEFAULT_GAS_CAP,
      _blake2fInput(12, 0),
      hex"75ab69d3190a562c51aef8d88f1c2775876944407270c42c9844252c26d2875298743e7f6d5ea2f2d3e8d226039cd31b4e426ac4f2d3d666a610c2116fde4735"
    );

    // A length other than 213 bytes and a final flag other than 0 or 1 fail the call.
    bytes memory validInput = _blake2fInput(12, 1);
    _expectFailure(
      "BLAKE2F input too short",
      BLAKE2F_PRECOMPILE,
      DEFAULT_GAS_CAP,
      _truncate(validInput, BLAKE2F_INPUT_LENGTH - 1)
    );
    _expectFailure("BLAKE2F input too long", BLAKE2F_PRECOMPILE, DEFAULT_GAS_CAP, bytes.concat(validInput, hex"00"));
    _expectFailure("BLAKE2F invalid final flag", BLAKE2F_PRECOMPILE, DEFAULT_GAS_CAP, _blake2fInput(12, 2));

    emit Executed(msg.sig);
  }

  /**
   * @notice Executes INVALID (0xFE). It always fails: it is only meant to be called through executeInvalidOpcode.
   */
  function invalidOpcode() external pure {
    assembly {
      invalid()
    }
  }

  /**
   * @dev Calls a precompile with at most `_gasCap` gas and reverts unless it succeeds with exactly `_expected`.
   */
  function _expectOutput(
    string memory _testCase,
    address _precompile,
    uint256 _gasCap,
    bytes memory _input,
    bytes memory _expected
  ) private view {
    (bool success, bytes memory output) = _precompile.staticcall{ gas: _gasCap }(_input);
    if (!success || keccak256(output) != keccak256(_expected)) revert UnexpectedResult(_testCase);
  }

  /**
   * @dev Calls a precompile with at most `_gasCap` gas and reverts unless the call fails.
   */
  function _expectFailure(
    string memory _testCase,
    address _precompile,
    uint256 _gasCap,
    bytes memory _input
  ) private view {
    (bool success, ) = _precompile.staticcall{ gas: _gasCap }(_input);
    if (success) revert UnexpectedResult(_testCase);
  }

  /**
   * @dev Encodes a MODEXP input: the three operand lengths, then the operands.
   */
  function _modexpInput(
    bytes memory _base,
    bytes memory _exponent,
    bytes memory _modulus
  ) private pure returns (bytes memory) {
    return abi.encodePacked(_base.length, _exponent.length, _modulus.length, _base, _exponent, _modulus);
  }

  /**
   * @dev Encodes a BLAKE2f input (EIP-152): rounds (4 bytes, big endian), h (64), m (128), t (16), final flag (1).
   * The message is "abc" padded with zeros.
   */
  function _blake2fInput(uint32 _rounds, uint8 _finalFlag) private pure returns (bytes memory) {
    return
      abi.encodePacked(
        _rounds,
        BLAKE2F_H,
        bytes.concat("abc", new bytes(BLAKE2F_MESSAGE_LENGTH - 3)),
        BLAKE2F_T,
        _finalFlag
      );
  }

  /**
   * @dev Returns the first `_length` bytes of `_data`.
   */
  function _truncate(bytes memory _data, uint256 _length) private pure returns (bytes memory result) {
    result = new bytes(_length);
    for (uint256 i; i < _length; i++) {
      result[i] = _data[i];
    }
  }
}
