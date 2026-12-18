package main

import (
	"bytes"
	"fmt"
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

	// VERIFIER_HASH is the key L1 registers a verifier under, and every
	// party must say the same 32 bytes: the verifier, its registration
	// (setVerifierAddress checks VERIFIER_HASH()), and the prover's response,
	// whose verifierHash the Coordinator passes to finalizeBlocks. In its dev
	// modes prover-ray reports keccak256("IntegrationTestTrueVerifier") (PR
	// #4881), the hash e2e deploys IntegrationTestTrueVerifier with, so this
	// verifier declares the same: it can then replace that one in e2e, and
	// the fixtures' responses name it. It is a label, not a fingerprint of the
	// VK, unlike real verifiers' (PR #4859, spec 5.6).
	verifierConstants = `  bytes32 public constant VERIFIER_HASH = keccak256("IntegrationTestTrueVerifier");

  bytes32 private immutable CHAIN_CONFIGURATION;`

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
// It also declares VERIFIER_HASH, the key L1 registers a verifier under in
// issue #4830's verifier-input design (open PR #4859, which adds it to the
// interface as IPlonkVerifierRiscV).
func devVerifierSolidity(name string) ([]byte, error) {
	_, _, vk, err := devmode.GnarkSetup()
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	err = vk.ExportSolidity(&buf,
		solidity.WithPragmaVersion(solidityPragmaVersion),
		solidity.WithImport(strings.NewReader(verifierImport)),
		solidity.WithInterface(strings.NewReader("IPlonkVerifier")),
		solidity.WithConstants(strings.NewReader(verifierConstants)),
		solidity.WithConstructor(strings.NewReader(verifierConstructor)),
		solidity.WithFunctions(strings.NewReader(verifierFunctions)),
	)
	if err != nil {
		return nil, fmt.Errorf("exporting the devmode verifier: %w", err)
	}
	sol := buf.Bytes()
	const generated = "contract PlonkVerifier "
	if bytes.Count(sol, []byte(generated)) != 1 {
		return nil, fmt.Errorf("exported verifier does not declare %q exactly once", generated)
	}
	return bytes.Replace(sol, []byte(generated), []byte("contract "+name+" "), 1), nil
}
