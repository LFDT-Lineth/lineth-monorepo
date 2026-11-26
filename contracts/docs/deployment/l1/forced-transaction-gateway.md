# ForcedTransactionGateway

[← Back to index](../README.md)

<br />

Deploys the ForcedTransactionGateway contract on L1. This contract allows users to submit forced transactions that must be included by the sequencer. It requires a pre-deployed AddressFilter contract.

Parameters that should be filled either in .env or passed as CLI arguments:

| Parameter name        | Required | Input value | Description |
| --------------------- | -------- | -------------- | ----------- |
| VERIFY_CONTRACT    | false    | true\|false | Verifies the deployed contract |
| \**DEPLOYER_PRIVATE_KEY* | true     | key | Network-specific private key used when deploying the contract |
| \**BLOCK_EXPLORER_API_KEY*  | false     | key | Network-specific Block Explorer API Key used for verifying deployed contracts. |
| INFURA_API_KEY     | true     | key | Infura API Key. |
| LINETH_ROLLUP_ADDRESS | registry\|env | address | LinethRollup contract address. Read from registry on stable networks; env var used as fallback. |
| L1_SECURITY_COUNCIL | registry\|env | address | L1 Security Council address (default admin). Read from registry on stable networks; env var used as fallback. |
| FORCED_TRANSACTION_GATEWAY_L2_CHAIN_ID | true | uint256 | Destination L2 chain ID |
| FORCED_TRANSACTION_GATEWAY_L2_BLOCK_BUFFER | true | uint256 | L2 block buffer for forced transaction inclusion |
| FORCED_TRANSACTION_GATEWAY_MIN_GAS_LIMIT | true | uint256 | Flat minimum gas limit for forced transactions. Must cover the worst-case intrinsic gas of any accepted transaction; see [Sizing the minimum gas limit](#sizing-the-minimum-gas-limit) (the local stack uses 70000 for a 1000-byte maximum input length). Must not exceed the maximum, and should be raised ahead of L2 forks that increase intrinsic or account-creation gas |
| FORCED_TRANSACTION_GATEWAY_MAX_GAS_LIMIT | true | uint256 | Maximum gas limit for forced transactions |
| FORCED_TRANSACTION_GATEWAY_MAX_INPUT_LENGTH_BUFFER | true | uint256 | Maximum input length buffer |
| FORCED_TRANSACTION_ADDRESS_FILTER | registry\|env | address | AddressFilter contract address. Read from registry if present; env var used as fallback. |
| FORCED_TRANSACTION_L2_BLOCK_DURATION_SECONDS | true | uint256 | L2 block duration in seconds |
| FORCED_TRANSACTION_BLOCK_NUMBER_DEADLINE_BUFFER | true | uint256 | Block number deadline buffer |

<br />

**Prerequisites:**
- AddressFilter contract must be deployed (address provided via `FORCED_TRANSACTION_ADDRESS_FILTER`)

Base command:
```shell
npx hardhat deploy --network sepolia --tags ForcedTransactionGateway
```

Base command with cli arguments:
```shell
DEPLOYER_PRIVATE_KEY=<key> ETHERSCAN_API_KEY=<key> INFURA_API_KEY=<key> LINETH_ROLLUP_ADDRESS=<address> L1_SECURITY_COUNCIL=<address> FORCED_TRANSACTION_GATEWAY_L2_CHAIN_ID=<value> FORCED_TRANSACTION_GATEWAY_L2_BLOCK_BUFFER=<value> FORCED_TRANSACTION_GATEWAY_MIN_GAS_LIMIT=<value> FORCED_TRANSACTION_GATEWAY_MAX_GAS_LIMIT=<value> FORCED_TRANSACTION_GATEWAY_MAX_INPUT_LENGTH_BUFFER=<value> FORCED_TRANSACTION_ADDRESS_FILTER=<address> FORCED_TRANSACTION_L2_BLOCK_DURATION_SECONDS=<value> FORCED_TRANSACTION_BLOCK_NUMBER_DEADLINE_BUFFER=<value> npx hardhat deploy --network sepolia --tags ForcedTransactionGateway
```

(make sure to replace `<value>` `<key>` `<address>` with actual values)

<br />

## Sizing the minimum gas limit

`MIN_GAS_LIMIT` is a single flat floor. The gateway does not compute intrinsic gas per transaction, so the floor must be at least the intrinsic gas of the most expensive transaction the gateway will accept. A transaction accepted with a gas limit below its intrinsic gas can never be included on L2.

The worst case is a transaction whose input is `L = FORCED_TRANSACTION_GATEWAY_MAX_INPUT_LENGTH_BUFFER` bytes long with every byte non-zero. Two costs apply, and the floor must cover the larger:

| Case | Formula | Components |
|---|---|---|
| Contract creation (`to` is the zero address) | `21000 + 32000 + 16 * L + 2 * ceil(L / 32)` | Base transaction cost, contract creation cost, 16 gas per non-zero calldata byte, 2 gas per 32-byte initcode word (EIP-3860) |
| Calldata floor (EIP-7623) | `21000 + 40 * L` | Base transaction cost, 10 gas per calldata token, 4 tokens per non-zero byte |

`MIN_GAS_LIMIT >= max(contract creation, calldata floor)`

Contract creation is the larger of the two up to roughly 1,300 input bytes; above that the calldata floor is larger.

Worked example for the local stack (`L = 1000`):

| Case | Calculation | Gas |
|---|---|---|
| Contract creation | `21000 + 32000 + 16 * 1000 + 2 * 32` | 69064 |
| Calldata floor | `21000 + 40 * 1000` | 61000 |
| Required minimum | `max(69064, 61000)` | 69064 |
| Deployed value | rounded up | 70000 |

Notes:

- Access lists are not supported (the encoded access list is always empty), so they add nothing.
- The floor applies to every forced transaction, so a plain transfer must also be sent with at least `MIN_GAS_LIMIT`; it is only charged for the gas it uses.
- Recompute the value whenever the maximum input length changes, and ahead of any L2 fork that changes these gas costs.

<br />

## Gateway versions and the LinethRollup 8.0 -> 9.0 upgrade

The gateway is not upgradeable, and its `submitForcedTransaction` ABI differs between versions:

| | Legacy gateway (LinethRollup 8.0) | Current gateway (LinethRollup 9.0) |
|---|---|---|
| Transaction struct | 11 fields, including `accessList` | 10 fields, no `accessList` |
| Minimum gas limit | Fixed at 21000 in the bytecode | `MIN_GAS_LIMIT`, set at deployment |
| Local artifact | `static-artifacts/ForcedTransactionGatewayMimc.json` | `static-artifacts/ForcedTransactionGateway.json` |
| Local make target | `deploy-lineth-rollup-v8` | `deploy-lineth-rollup-v9` (`deploy-lineth-rollup-v9-stub`) |

The two structs encode to different function selectors, so a client must use the ABI matching the deployed gateway. `scripts/operational/forcedTransactions/sendForcedTransaction.ts` detects the version on-chain. In both versions the L2 transaction must be signed over an empty access list.

The rollup side (`storeForcedTransaction`, `getRequiredForcedTransactionFields`, the `ForcedTransactionAdded` event) is unchanged by the upgrade, and `reinitializeLineaRollupV10` does not touch roles or forced transaction state. To move an upgraded rollup to the current gateway:

1. Deploy the new gateway with this tag, pointing `LINETH_ROLLUP_ADDRESS` at the upgraded proxy.
2. Grant it `FORCED_TRANSACTION_SENDER_ROLE` on the rollup.
3. Revoke `FORCED_TRANSACTION_SENDER_ROLE` from the legacy gateway.

Forced transactions already stored through the legacy gateway keep their number, rolling hash and deadline, and the new gateway chains from the last stored rolling hash. This flow is covered by `test/hardhat/rollup/LegacyUpgrade.ts`; the per-version deployments are covered by `test/hardhat/rollup/ForcedTransactionGatewayVersions.ts`.
