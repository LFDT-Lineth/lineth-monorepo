package main

import (
	"bytes"
	"fmt"
	"math/big"
	"regexp"
	"strings"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/backend/devmode"
	"github.com/consensys/gnark/backend/solidity"
)

// The Solidity version follows the contracts. The import path is relative to
// contracts/src/_testing/unit/verifiers, where autoupdate.sh installs the
// verifier, beside the legacy TestPlonkVerifierForDataAggregation.sol.
const (
	solidityPragmaVersion = "0.8.39"

	verifierImport = `import { IPlonkVerifier } from "../../../verifiers/interfaces/IPlonkVerifier.sol";`

	verifierConstants = `  bytes32 private immutable CHAIN_CONFIGURATION;`

	// The doc comment is the contracts' own (PR #4859's verifiers).
	verifierHashConstant = "  /// @notice The verifier hash: keccak256 of the abi.encode-d `VK_*` constants above," +
		" in declaration order.\n  bytes32 public constant VERIFIER_HASH = %s;\n\n"

	verifierConstructor = `  /// @notice Constructor.
  /// @param _chainConfiguration The chain configuration parameters.
  constructor(ChainConfigurationParameter[] memory _chainConfiguration) {
    if (_chainConfiguration.length == 0) {
      revert ChainConfigurationNotProvided();
    }

    bytes32 chainConfigurationHash = _computeChainConfigurationHash(_chainConfiguration);

    CHAIN_CONFIGURATION = chainConfigurationHash;

    emit ChainConfigurationSet(chainConfigurationHash, _chainConfiguration);
  }`

	// The chain-configuration hash is rollup_spec block.ChainConfig.hash:
	// keccak256 over the 32-byte parameter values in the order supplied.
	verifierFunctions = `  /// @notice Compute the chain configuration hash.
  /// @dev keccak256 over the parameter values concatenated in the order supplied, each as a full 32-byte word.
  /// @param _chainConfiguration The chain configuration parameters.
  /// @return chainConfigurationHash The hash of the chain configuration.
  function _computeChainConfigurationHash(
    ChainConfigurationParameter[] memory _chainConfiguration
  ) internal pure returns (bytes32 chainConfigurationHash) {
    bytes memory hashPayload;
    for (uint256 i; i < _chainConfiguration.length; i++) {
      hashPayload = bytes.concat(hashPayload, _chainConfiguration[i].value);
    }

    chainConfigurationHash = keccak256(hashPayload);
  }

  /// @notice Get the chain configuration.
  /// @return chainConfigurationHash The hash of the chain configuration.
  function getChainConfiguration() external view returns (bytes32) {
    return CHAIN_CONFIGURATION;
  }`
)

// devVerifierSolidity exports the verifying key of the devmode gnark circuit
// as a Solidity contract named name, implementing IPlonkVerifier. It accepts
// the proofs of [devmode.GnarkProve], with two public inputs: the
// public-input hash and the aggregation program VK, each mod r. It must never
// be deployed outside tests: anyone can forge those proofs.
//
// It also declares VERIFIER_HASH ([verifierHash]), the key L1 registers a
// verifier under in issue #4830's verifier-input design (open PR #4859, which
// adds it to the interface as IPlonkVerifierRiscV).
func devVerifierSolidity(name string) ([]byte, error) {
	_, _, vk, err := devmode.GnarkSetup()
	if err != nil {
		return nil, err
	}
	// The hash covers the VK_* constants the export writes, so export once to
	// read them, then again with the hash declared after them.
	export := func(constants string) ([]byte, error) {
		var buf bytes.Buffer
		err := vk.ExportSolidity(&buf,
			solidity.WithPragmaVersion(solidityPragmaVersion),
			solidity.WithImport(strings.NewReader(verifierImport)),
			solidity.WithInterface(strings.NewReader("IPlonkVerifier")),
			solidity.WithConstants(strings.NewReader(constants)),
			solidity.WithConstructor(strings.NewReader(verifierConstructor)),
			solidity.WithFunctions(strings.NewReader(verifierFunctions)),
		)
		if err != nil {
			return nil, fmt.Errorf("exporting the devmode verifier: %w", err)
		}
		return buf.Bytes(), nil
	}
	first, err := export(verifierConstants)
	if err != nil {
		return nil, err
	}
	h, err := verifierHash(first)
	if err != nil {
		return nil, err
	}
	sol, err := export(fmt.Sprintf(verifierHashConstant, hexOf(h[:])) + verifierConstants)
	if err != nil {
		return nil, err
	}
	const generated = "contract PlonkVerifier "
	if bytes.Count(sol, []byte(generated)) != 1 {
		return nil, fmt.Errorf("exported verifier does not declare %q exactly once", generated)
	}
	return bytes.Replace(sol, []byte(generated), []byte("contract "+name+" "), 1), nil
}

// vkConstant matches a verifying-key constant of a gnark Solidity verifier,
// whose value may start on the next line.
var vkConstant = regexp.MustCompile(`uint256\s+private\s+constant\s+VK_\w+\s*=\s*(\d+)\s*;`)

// verifierHash is the contracts' VERIFIER_HASH of a gnark Solidity verifier:
// keccak256 of the abi.encode-d VK_* constants in declaration order, that is
// of their values as 32-byte big-endian words, one after the other.
func verifierHash(sol []byte) (hash32, error) {
	matches := vkConstant.FindAllSubmatch(sol, -1)
	if len(matches) == 0 {
		return hash32{}, fmt.Errorf("no VK_ constants in the verifier")
	}
	words := make([]byte, 0, 32*len(matches))
	for _, m := range matches {
		v, ok := new(big.Int).SetString(string(m[1]), 10)
		if !ok || v.BitLen() > 256 {
			return hash32{}, fmt.Errorf("VK_ constant %s is not a uint256", m[1])
		}
		words = append(words, v.FillBytes(make([]byte, 32))...)
	}
	return keccak256(words), nil
}
