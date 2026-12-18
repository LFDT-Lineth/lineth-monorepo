# Verifier (PlonkVerifier)

[← Back to index](../README.md)

<br />

Parameters that should be filled either in .env or passed as CLI arguments:

| Parameter name             | Required | Input Value | Description |
| -------------------------- | -------- | ---------- | ----------- |
| VERIFY_CONTRACT    | false    |true\|false| Verifies the deployed contract |
| \**DEPLOYER_PRIVATE_KEY* | true     | key | Network-specific private key used when deploying the contract |
| \**BLOCK_EXPLORER_API_KEY*  | false     | key | Network-specific Block Explorer API Key used for verifying deployed contracts. |
| INFURA_API_KEY     | true     | key | Infura API Key. This is required only when deploying contracts to a live network, not required when deploying on a local dev network. |
| VERIFIER_CONTRACT_NAME | true  | string | The name of the PlonkVerifier contract that should be deployed |
| VERIFIER_PROOF_TYPE | true  | string | The proof type that the verifier should be mapped to |
| VERIFIER_CHAIN_ID | true  | uint256 | Chain ID passed to the verifier constructor |
| VERIFIER_BASE_FEE | true  | uint256 | Base fee passed to the verifier constructor |
| VERIFIER_COINBASE | true  | address | Coinbase address passed to the verifier constructor |
| L2_MESSAGE_SERVICE_ADDRESS | registry\|env | address | L2 Message Service address passed to the verifier constructor. Read from registry on stable networks; env var used as fallback. |
| VERIFIER_IS_ALLOWED_CIRCUIT_ID | true | uint256 | Allowed-circuit bit mask passed to the verifier constructor and folded into the verifier chain configuration hash. This value must match the prover-side `isAllowedCircuitID` used to generate aggregation proofs. |

<br />

Base command:
```shell
pnpm exec hardhat deploy --network sepolia --tags PlonkVerifier
```

Base command with cli arguments:

```shell
VERIFY_CONTRACT=true DEPLOYER_PRIVATE_KEY=<key> ETHERSCAN_API_KEY=<key> INFURA_API_KEY=<key> VERIFIER_CONTRACT_NAME=PlonkVerifierDev VERIFIER_IS_ALLOWED_CIRCUIT_ID=<value> pnpm exec hardhat deploy --network sepolia --tags PlonkVerifier
```

(make sure to replace `<key>` and `<value>` with actual values)

<br />

## RISC-V verifiers

The RISC-V proving stack uses separate verifier contracts, deployed with the `PlonkVerifierRiscV` tag:

| Legacy contract | RISC-V contract |
|---|---|
| `PlonkVerifierDev` | `PlonkVerifierDevRiscV` |
| `PlonkVerifierForDataAggregation` | `PlonkVerifierForDataAggregationRiscV` |
| `PlonkVerifierFull` | `PlonkVerifierFullRiscV` |

They keep the legacy constructor, event and interface: the deployer supplies a list of `(bytes32 value, string name)` parameters, and the contract hashes the values in the order given. Nothing about which parameters are supplied, or how many, is fixed by the contract.

The only contract difference is the hash itself:

| | Legacy (`PlonkVerifier` tag) | RISC-V (`PlonkVerifierRiscV` tag) |
|---|---|---|
| Hash | `keccak256` of the concatenated values | `keccak256` of the concatenated values |
| Value with its top bit set | Split into two 32-byte words (high and low 128 bits), a leftover from MiMC | Hashed as one 32-byte word |
| Values the deploy script supplies | chainId, baseFee, coinbase, l2MessageService, isAllowedCircuitId | chainId, coinbase, l2MessageService, baseFee |
| `VERIFIER_IS_ALLOWED_CIRCUIT_ID` | Required | Not used |

`finalizeBlocks` reads `getChainConfiguration()` from the verifier and binds it into the proof's public input, so the value must equal the `dynamicChainConfigHash` computed by the RISC-V guest program. With the values this script supplies, the hash is:

```
keccak256(bytes32 chainId || bytes32 coinbase || bytes32 l2MessageService || bytes32 baseFee)
```

Every value is a full 32-byte word: integers are big-endian and addresses are left-padded with 12 zero bytes, so the payload is 4 x 32 = 128 bytes and equals `abi.encode(uint256 chainId, address coinbase, address l2MessageService, uint256 baseFee)`. The RISC-V guest program and the reference model (`ChainConfig.hash` in `rollup_spec/src/rollup_spec/block.py`) must pad addresses the same way; the reference model is being updated from 20-byte packing to this padded layout.

The proof verification code and verifying keys in the RISC-V contracts are currently copies of the legacy ones and must be regenerated for the RISC-V proving stack before production use.

Parameters:

| Parameter name             | Required | Input Value | Description |
| -------------------------- | -------- | ---------- | ----------- |
| VERIFIER_CONTRACT_NAME | true  | string | One of `PlonkVerifierDevRiscV`, `PlonkVerifierForDataAggregationRiscV`, `PlonkVerifierFullRiscV`. Any other name is rejected. |
| VERIFIER_HASH | true  | bytes32 | The verifier hash the verifier should be mapped to. The script fails after the deployment if it differs from the verifier's `VERIFIER_HASH()` |
| VERIFIER_CHAIN_ID | true  | uint256 | L2 chain ID |
| VERIFIER_COINBASE | true  | address | L2 coinbase address |
| L2_MESSAGE_SERVICE_ADDRESS | registry\|env | address | L2 Message Service address. Read from registry on stable networks; env var used as fallback. |
| VERIFIER_BASE_FEE | true  | uint256 | Fixed L2 base fee per gas |

The common parameters (`VERIFY_CONTRACT`, `DEPLOYER_PRIVATE_KEY`, `BLOCK_EXPLORER_API_KEY`, `INFURA_API_KEY`) are the same as above.

Base command:
```shell
pnpm exec hardhat deploy --network sepolia --tags PlonkVerifierRiscV
```

Base command with cli arguments:

```shell
VERIFY_CONTRACT=true DEPLOYER_PRIVATE_KEY=<key> ETHERSCAN_API_KEY=<key> INFURA_API_KEY=<key> VERIFIER_CONTRACT_NAME=PlonkVerifierDevRiscV VERIFIER_HASH=<value> VERIFIER_CHAIN_ID=<value> VERIFIER_COINBASE=<address> L2_MESSAGE_SERVICE_ADDRESS=<address> VERIFIER_BASE_FEE=<value> pnpm exec hardhat deploy --network sepolia --tags PlonkVerifierRiscV
```
