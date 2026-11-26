# Lineth Deployment Scripts

## Address Registry

For stable, named networks (`mainnet`, `sepolia`, `hoodi`, `linea_mainnet`, `linea_sepolia`) the deploy scripts read contract addresses from a **PR-reviewed registry** committed to the repository:

```
contracts/deployments/addresses/
  mainnet.json
  sepolia.json
  hoodi.json
  linea_mainnet.json
  linea_sepolia.json
```

See [contracts/deployments/addresses/README.md](../../deployments/addresses/README.md) for the full guide — how addresses are resolved, how to update the registry, and the registry-key-to-env-var mapping.

### Resolution order

| Registry entry | Env var set | Outcome |
|---|---|---|
| Present (non-zero) | Not set | Registry address used — env var is **optional** |
| Present (non-zero) | **Matches** registry | Registry address used |
| Present (non-zero) | **Conflicts** with registry | **Hard fail before any transaction is sent** |
| Absent or zero | Set | Env var used (format-validated) |
| Absent or zero | Not set | Hard fail — no source available |

Networks without a registry (`custom`, `zkevm_dev`, `l2`) fall back to env var only — same behavior as before.

### Address validation

Registry-backed address env vars are validated with `ethers.isAddress` before use and normalized to EIP-55 checksum form. The registry validator is stricter: committed JSON addresses must already be EIP-55 checksummed. An invalid address (wrong length, bad checksum, etc.) throws immediately with a clear message before any RPC call is made.

<br />

## Environment Variables Naming Convention

Environment variables follow a consistent naming pattern:

| Prefix | Usage |
|--------|-------|
| `L1_` | Ethereum L1 (e.g. `L1_SECURITY_COUNCIL`, `L1_RPC_URL`) |
| `L2_` | Lineth L2 (e.g. `L2_SECURITY_COUNCIL`, `L2_RPC_URL`, `L2_MESSAGE_SERVICE_ADDRESS`) |
| `LINETH_ROLLUP_*` | LinethRollup contract (L1), using the Lineth env namespace |

**Shared per layer:**

- `L1_SECURITY_COUNCIL` — shared across all L1 contracts (Lineth Rollup, Validium, Token Bridge L1, RecoverFunds, Yield Manager)
- `L2_SECURITY_COUNCIL` — shared across all L2 contracts (L2 Message Service, Rollup Revenue Vault, Token Bridge L2)

**Shared L1 base (Lineth Rollup & Validium):** `INITIAL_L2_BLOCK_HASH`, `INITIAL_L2_BLOCK_NUMBER`, `L2_GENESIS_TIMESTAMP` — common to both products via shared contract base. `INITIAL_L2_BLOCK_HASH` is the initial L2 block hash, passed as `initialBlockHash` on-chain.

**Product-specific:** `LINETH_ROLLUP_OPERATORS`, `LINETH_ROLLUP_RATE_LIMIT_*`, `LINETH_ROLLUP_VERIFIER_KEYS` (optional on fresh deploy; seeds guest-program keys at `initialize`, with `SET_VERIFIER_KEY_ROLE` / `UNSET_VERIFIER_KEY_ROLE` defaulting to the security council via `LINETH_ROLLUP_V8_ROLES`), `VALIDIUM_OPERATORS`, `VALIDIUM_RATE_LIMIT_*`, `VALIDIUM_VERIFIER_KEYS` (optional on fresh deploy; same role defaults via `VALIDIUM_ROLES`)

**RPC endpoints:** `L1_RPC_URL`, `L2_RPC_URL`, `CUSTOM_RPC_URL` (replaces legacy `BLOCKCHAIN_NODE`, `L2_BLOCKCHAIN_NODE`, `CUSTOM_BLOCKCHAIN_URL`)

<br />

This document aims to explain how to get started with deploying the Lineth deployment scripts. There are several ways the scripts can be executed depending on:
- If you're storing deployment variables in an environment file (.env)
- If you plan to deploy an individual script which will deploy a single contract.
- If you plan to deploy a chained deployment script that will include multiple contracts.

<br />
Running the script with an .env file set, you will need to make sure that the correct variables are set in the .env file, considering the network that you're deploying on. In this way when the script is being run, it will take the variables it needs to execute the script from that .env file. <br />
<br />

Running the script without an .env file will require you to place the variables as command-line arguments.
The command-line arguments will create or replace existing .env (only in memory) environment variables. If the variables are provided in the terminal as command-line arguments, they will have priority over the same variables if they are defined in the .env file. These need not exist in the .env file.

Furthermore, you can also specify a general set of variables in the .env file (VERIFY_CONTRACT, DEPLOYER_PRIVATE_KEY, ETHERSCAN_API_KEY, INFURA_API_KEY) and provide only the script-specific variables as command-line arguments, when you run each script.

Setting `VERIFY_CONTRACT=true` will start the verifying stage after the contract is deployed, provided that there is a `ETHERSCAN_API_KEY` available in the .env or provided as CLI argument.

<br />

## Network Specific Variables

Dependent on which network you are using, the corresponding API Key or RPC URL must be set.  The block explorer parameter name may also differ. The following table highlights which deployer key and API config is used per network. For all networks, use `DEPLOYER_PRIVATE_KEY` (e.g. `DEPLOYER_PRIVATE_KEY=<key> INFURA_API_KEY=<key>`).

| Network       | Private key parameter name   | API Key / RPC URL | Block explorer parameter name |
| ------------- | ----------------- | ---- | ----------------- | 
| sepolia    | DEPLOYER_PRIVATE_KEY    | INFURA_API_KEY  | ETHERSCAN_API_KEY |
| linea_sepolia | DEPLOYER_PRIVATE_KEY   | INFURA_API_KEY  | ETHERSCAN_API_KEY |
| mainnet   | DEPLOYER_PRIVATE_KEY | INFURA_API_KEY | ETHERSCAN_API_KEY |
| linea_mainnet | DEPLOYER_PRIVATE_KEY |  INFURA_API_KEY  | ETHERSCAN_API_KEY |
| custom    | DEPLOYER_PRIVATE_KEY | CUSTOM_RPC_URL | ETHERSCAN_API_KEY |
| zkevm_dev | DEPLOYER_PRIVATE_KEY | L1_RPC_URL or L2_RPC_URL | n/a |

<br />

## Generalized Command Format

```shell
<possible CLI environment arguments> pnpm exec hardhat deploy --network sepolia --tags <contract tags, comma delimitted list>
```

<br />

## Browser wallet signing (`HARDHAT_SIGNER_UI`)

The default flow continues to use **`DEPLOYER_PRIVATE_KEY`** (or the configured named account). No UI is involved unless you opt in.

`HARDHAT_SIGNER_UI=true` and `DEPLOYER_PRIVATE_KEY` are **mutually exclusive**. If both are set, Hardhat errors immediately instead of guessing which signer to use.

The signer UI under `contracts/signer-ui/` is local operator tooling launched by Hardhat. It is not a published package or an importable library.

To sign and send transactions from a **browser wallet** (MetaMask, Rabby, etc.) instead of putting a private key in the environment:

```shell
HARDHAT_SIGNER_UI=true pnpm exec hardhat deploy --network sepolia --tags <contract tags, comma delimited list>
```

Selected **operational Hardhat tasks** (under `scripts/operational/`) also support the same flag via `runWithSignerUiSession` + `getUiSigner`.

### Behaviour summary

| Topic | Details |
|-------|---------|
| **Opt-in** | Only `HARDHAT_SIGNER_UI=true` enables the UI. Any other value or unset → normal private-key / named-account flow. |
| **Exclusive signer mode** | `HARDHAT_SIGNER_UI=true` and `DEPLOYER_PRIVATE_KEY` cannot be set together. Hardhat fails fast when both are present. |
| **Chained `--tags`** | One **Hardhat deploy run** uses **one** browser session for the whole tag list: local HTTP bridge + Next.js app, sequential deploy scripts, session ends when the run finishes (not per-file restarts). |
| **Accounts in config** | With UI mode, `hardhat.config.ts` passes an empty `accounts` array for the network so Hardhat does not load `DEPLOYER_PRIVATE_KEY`; the wallet you connect in the browser is the signer. |
| **Security** | The bridge requires a per-run session token (embedded in the UI URL). Transactions are checked against the pending request before Hardhat continues. |
| **After the run** | After **`hardhat deploy`**, Hardhat **stops Next.js by default** with the bridge; the tab remains open with history in session storage. Set `HARDHAT_SIGNER_UI_LEAVE_NEXT_DEV_AFTER_DEPLOY=true` to keep Next running. For **non-deploy** UI sessions, use `HARDHAT_SIGNER_UI_SHUTDOWN_NEXT_DEV=true` to stop Next when the bridge closes. Optional: `HARDHAT_SIGNER_UI_SHUTDOWN_DRAIN_MS`, `HARDHAT_SIGNER_UI_SHUTDOWN_GRACE_MS`. |
| **Verification** | Unchanged: `VERIFY_CONTRACT` and explorer keys behave as for private-key deploys. |
| **Limitations** | Scripts that broadcast **fixed pre-signed** transactions (e.g. some L2 predeploy / system-contract paths) do not use the browser signer. OpenZeppelin upgradeable deploys may reuse implementation/ProxyAdmin from `.openzeppelin/`, so you may see fewer wallet prompts than “implementation + admin + proxy”. |

### Environment variables (UI)

| Variable | Effect |
|----------|--------|
| `HARDHAT_SIGNER_UI=true` | Enable browser signing. Must not be combined with `DEPLOYER_PRIVATE_KEY`. |
| `HARDHAT_SIGNER_UI_OPEN_BROWSER=false` | Print the UI URL only; do not open a tab automatically. |
| `HARDHAT_SIGNER_UI_DEBUG=true` | Forward `next dev` logs to the terminal. |
| `HARDHAT_SIGNER_UI_LEAVE_NEXT_DEV_AFTER_DEPLOY=true` | After `hardhat deploy`, keep the Next.js dev server when the bridge closes (default is to stop it). |
| `HARDHAT_SIGNER_UI_SHUTDOWN_NEXT_DEV=true` | For non-deploy signer UI sessions, stop Next.js when the HTTP bridge closes. |
| `HARDHAT_SIGNER_UI_SHUTDOWN_DRAIN_MS` | Optional. Milliseconds for the UI to read terminal session state before the bridge closes after deploy (default `1500`). |
| `HARDHAT_SIGNER_UI_SHUTDOWN_GRACE_MS` | Optional. Milliseconds after the bridge closes before stopping Next (default `2000`). |
| `EXPECTED_SIGNER_ADDRESS=0x...` | Optional safety guard. If set, deploy/sign flows fail fast unless the resolved signer address exactly matches this address. |

### Further reading

- **Operator guide** (ports, `zkevm_dev`, `TestERC20` example): [signer-ui/README.md](../../signer-ui/README.md)
- **Chained tag runs**: [chained-deployments.md](chained-deployments.md)
- **Removing this feature** (repo maintainers): [signer-ui-removal.md](signer-ui-removal.md)

<br />

## Order of Precedence

When deploying, the address resolution priority for deploy scripts is:

1. **Address registry** (`contracts/deployments/addresses/<network>.json`) — for stable, named networks. If an entry is present and a conflicting env var is also set, the deploy **hard fails before sending any transaction**.
2. **CLI arguments / env vars** — used when no registry entry exists (e.g. ephemeral addresses, unregistered contracts, or local networks like `custom` / `zkevm_dev`).

The old fallback to `deployments/<network_name>/ContractName.json` (hardhat-deploy artefact format) is deprecated in favour of the address registry above.

<br />

## Deployments

### L1 Contracts (Ethereum)

Verifier deployments require chain-configuration inputs in addition to the contract name and proof type. See [verifier.md](l1/verifier.md) for the full list, including `VERIFIER_IS_ALLOWED_CIRCUIT_ID`.

| Contract | Doc | Tags |
|----------|-----|------|
| PlonkVerifier | [verifier.md](l1/verifier.md) | `PlonkVerifier` |
| PlonkVerifier (RISC-V) | [verifier.md](l1/verifier.md#risc-v-verifiers) | `PlonkVerifierRiscV` |
| LinethRollup | [lineth-rollup.md](l1/lineth-rollup.md) | `LinethRollup`, `LinethRollupWithReinitialization`, `LinethRollupV10WithReinitialization` |
| Validium | [validium.md](l1/validium.md) | `Validium`, `ValidiumV3WithReinitialization` |
| Timelock | [timelock.md](l1/timelock.md) | `Timelock` |
| YieldManager | [yield-manager.md](l1/yield-manager.md) | `YieldManager`, `YieldManagerArtifacts`, `YieldManagerImplementation` |
| RecoverFunds | [recover-funds.md](l1/recover-funds.md) | `RecoverFunds` |
| CallForwardingProxy | [call-forwarding-proxy.md](l1/call-forwarding-proxy.md) | `CallForwardingProxy` |
| L1LineaTokenBurner | [l1-linea-token-burner.md](l1/l1-linea-token-burner.md) | `L1LineaTokenBurner` |
| AddressFilter | [address-filter.md](l1/address-filter.md) | `AddressFilter` |
| ForcedTransactionGateway | [forced-transaction-gateway.md](l1/forced-transaction-gateway.md) | `ForcedTransactionGateway` |

### L2 Contracts (Lineth)

| Contract | Doc | Tags |
|----------|-----|------|
| L2MessageService | [l2-message-service.md](l2/l2-message-service.md) | `L2MessageService`, `L2MessageServiceLineaMainnet`, `L2MessageServiceWithReinitialization` |
| L2 Predeploys | [predeploys.md](l2/predeploys.md) | `EIP2935SystemContract`, `EIP4788SystemContract`, `UpgradeableWithdrawalQueuePredeploy`, `UpgradeableConsolidationQueuePredeploy`, `UpgradeableBeaconChainDepositPredeploy` |
| RollupRevenueVault | [rollup-revenue-vault.md](l2/rollup-revenue-vault.md) | `RollupRevenueVault`, `RollupRevenueVaultWithReinitialization` |
| V3DexSwapAdapter | [v3-dex-swap-adapter.md](l2/v3-dex-swap-adapter.md) | `V3DexSwapAdapter` |
| LineaSequencerUptimeFeed | [sequencer-uptime-feed.md](l2/sequencer-uptime-feed.md) | `LineaSequencerUptimeFeed` |

### Dual-Chain Contracts (L1 or L2)

| Contract | Doc | Tags |
|----------|-----|------|
| TokenBridge | [token-bridge.md](dual-chain/token-bridge.md) | `BridgedToken`, `CustomBridgedToken`, `TokenBridge`, `TokenBridgeWithReinitialization` |

### Generic / Testing

| Contract | Doc | Tags |
|----------|-----|------|
| ImplementationForProxy | [implementation-for-proxy.md](generic/implementation-for-proxy.md) | `ImplementationForProxy` |
| PaymentSplitterWrapper | [payment-splitter.md](generic/payment-splitter.md) | `PaymentSplitterWrapper` |
| TestERC20 | [test-erc20.md](generic/test-erc20.md) | `TestERC20` |

### Chained Deployments

Multi-contract deployment sequences: [chained-deployments.md](chained-deployments.md)

### Optional deploy UI maintenance

How to fully remove the browser-signing stack from the repo: [signer-ui-removal.md](signer-ui-removal.md)
