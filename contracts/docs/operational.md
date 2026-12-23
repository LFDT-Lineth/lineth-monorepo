# Lineth Operational Scripts
<br />

This document aims to explain how to run the Lineth operational scripts. There are several ways the scripts can be executed depending on whether you have an environment file (.env) or not. 

Running the script with an .env file set, you will need to make sure that the correct variables are set in the .env file, considering the network that you're deploying on. In this way, when the script is being run, it will take the variables it needs to execute the script from that .env file. 

Running the script without an .env file will require you to place the variables as command-line arguments.
The command-line arguments will create or replace existing .env (only in memory) environment variables. If the variables are provided in the terminal as command-line arguments, they will have priority over the same variables if they are defined in the .env file. These need not exist in the .env file.

Selected operational Hardhat tasks also support browser-wallet signing with `HARDHAT_SIGNER_UI=true`. `HARDHAT_SIGNER_UI=true` and `DEPLOYER_PRIVATE_KEY` are mutually exclusive; Hardhat errors immediately if both are set.

<br />

## Network specific variables

dependent on which network you are using, the corresponding API Key or RPC URL must be set. The following table highlights which deployer key and API config is used per network. For all networks, use `DEPLOYER_PRIVATE_KEY` (e.g. `DEPLOYER_PRIVATE_KEY=<key> INFURA_API_KEY=<key>`).

| Network       | Private key parameter name   | API Key / RPC URL |
| ------------- | ----------------- | ---- | 
| sepolia    | DEPLOYER_PRIVATE_KEY    | INFURA_API_KEY  |
| linea_sepolia | DEPLOYER_PRIVATE_KEY   | INFURA_API_KEY  |
| mainnet   | DEPLOYER_PRIVATE_KEY | INFURA_API_KEY | 
| linea_mainnet | DEPLOYER_PRIVATE_KEY |  INFURA_API_KEY  | 
| custom    | DEPLOYER_PRIVATE_KEY | CUSTOM_RPC_URL | 
| zkevm_dev | DEPLOYER_PRIVATE_KEY | L1_RPC_URL or L2_RPC_URL | 


<br />
<br />

### getCurrentFinalizedBlockNumber
<br />
Parameters that should be filled either in .env or passed as CLI arguments:

| Parameter name        | Required | Input Value | Description |
| ------------------ | -------- | ---------- | ----------- |
| \**DEPLOYER_PRIVATE_KEY* | true     | key | Network-specific private key used when deploying the contract |
| INFURA_API_KEY     | true     | key | Infura API Key |
| CONTRACT_TYPE   | true    | Contract name | Contract name parameter. If ommited in the .env, it must be provided as CLI argument using the `--contract-type` flag |
| PROXY_ADDRESS | true | address | Proxy contract address. If ommited in the .env, it must be provided as CLI argument using the `--proxy-address` flag| 


<br />

Base command:

```shell
pnpm exec hardhat getCurrentFinalizedBlockNumber --network sepolia
```

Base command with cli arguments:

```shell
DEPLOYER_PRIVATE_KEY=<key> \
INFURA_API_KEY=<key> \
pnpm exec hardhat getCurrentFinalizedBlockNumber \
--contract-type <string> \
--proxy-address <address> \
--network sepolia
```

(make sure to replace `<key>` with actual values)

<br />
<br />

### grantContractRoles

<br />
Parameters that should be filled either in .env or passed as CLI arguments:

| Parameter name        | Required | Input Value | Description |
| ------------------ | -------- | ---------- | ----------- |
| \**DEPLOYER_PRIVATE_KEY* | true     | key | Network-specific private key used when deploying the contract |
| INFURA_API_KEY     | true     | key | Infura API Key |
| CONTRACT_TYPE   | true    | Contract name | Contract name parameter. If ommited in the .env, it must be provided as CLI argument using the `--contract-type` flag |
| PROXY_ADDRESS | true | address | Proxy contract address. If ommited in the .env, it must be provided as CLI argument using the `--proxy-address` flag| 
| ADMIN_ADDRESS | true | address | Admin address to which role will be granted. If ommited in the .env, it must be provided as CLI argument using the `--admin-address` flag| 
| CONTRACT_ROLES | true | bytes | Comma-separated list of bytes32-formatted roles that will be granted to the Admin address. If ommited in the .env, it must be provided as CLI argument using the `--contract-roles` flag| 

<br />

Base command:
```shell
pnpm exec hardhat grantContractRoles --network sepolia
```

Base command with cli arguments:

```shell
DEPLOYER_PRIVATE_KEY=<key> \
INFURA_API_KEY=<key> \
pnpm exec hardhat grantContractRoles \
--admin-address <address>  \
--proxy-address <address>  \
--contract-type <string> \
--contract-roles <bytes> \
--network sepolia
```


(make sure to replace `<key>` with actual values)

<br />
<br />

### renounceContractRoles

<br />
Parameters that should be filled either in .env or passed as CLI arguments:

| Parameter name        | Required | Input Value | Description |
| ------------------ | -------- | ---------- | ----------- |
| \**DEPLOYER_PRIVATE_KEY* | true     | key | Network-specific private key used when deploying the contract |
| INFURA_API_KEY     | true     | key | Infura API Key |
| OLD_ADMIN_ADDRESS | true | address | Old admin address. If ommited in the .env, it must be provided as CLI argument using the `--old-admin-address` flag |
| NEW_ADMIN_ADDRESS | true | address | New admin address. If ommited in the .env, it must be provided as CLI argument using the `--new-admin-address` flag |
| PROXY_ADDRESS | true | address | Proxy contract address. If ommited in the .env, it must be provided as CLI argument using the `--proxy-address` flag|
| CONTRACT_TYPE   | true    | Contract name | Contract name parameter. If ommited in the .env, it must be provided as CLI argument using the `--contract-type` flag |
| CONTRACT_ROLES | true | bytes | Comma-separated bytes32-formatted roles that will be renounced from the Old Admin address. New admin will be checked for roles before revoking from Old admin. If ommited in the .env, it must be provided as CLI argument using the `--contract-roles` flag| 
<br />

Base command:
```shell
pnpm exec hardhat renounceContractRoles --network sepolia
```

Base command with cli arguments:

```shell
DEPLOYER_PRIVATE_KEY=<key> \
INFURA_API_KEY=<key> \
pnpm exec hardhat renounceContractRoles \
--old-admin-address <address>  \
--new-admin-address <address>  \
--proxy-address <address> \
--contract-type <string> \
--contract-roles <bytes> \
--network sepolia
```


(make sure to replace `<key>` with actual values)

<br />
<br />

### setRateLimit


This task can be executed on the LinethRollup or L2MessageService contracts.
<br /> 
<br /> 
Parameters that should be filled either in .env or passed as CLI arguments:

<br /> 

| Parameter name        | Required | Input Value | Description |
| ------------------ | -------- | ---------- | ----------- |
| \**DEPLOYER_PRIVATE_KEY* | true     | key | Network-specific private key used when deploying the contract |
| INFURA_API_KEY     | true     | key | Infura API Key |
| MESSAGE_SERVICE_TYPE | true | contract name | Contract name parameter. If ommited in the .env, it must be provided as CLI argument using the `--message-service-type` flag |
| MESSAGE_SERVICE_ADDRESS | true | address | Proxy contract address. If ommited in the .env, it must be provided as CLI argument using the `--message-service-address` flag|
| WITHDRAW_LIMIT_IN_WEI | true | uint256 | Withdraw limit denominated in wei. If ommited in the .env, it must be provided as CLI argument using the `--withdraw-limit` flag|
<br />

Base command:
```shell
pnpm exec hardhat setRateLimit --network linea_sepolia
```

Base command with cli arguments:

```shell
DEPLOYER_PRIVATE_KEY=<key> \
INFURA_API_KEY=<key> \
pnpm exec hardhat setRateLimit \
--message-service-address <address> \
--message-service-type <string> \
--withdraw-limit <uint256> \
--network linea_sepolia
```


(make sure to replace `<key>` with actual values)

<br />
<br />

### setVerifierAddress

<br />
Parameters that should be filled either in .env or passed as CLI arguments:

| Parameter name        | Required | Input Value | Description |
| ------------------ | -------- | ---------- | ----------- |
| \**DEPLOYER_PRIVATE_KEY* | true     | key | Network-specific private key used when deploying the contract |
| INFURA_API_KEY     | true     | key | Infura API Key |
| VERIFIER_HASH | true | bytes32 | Verifier hash. The task fails before sending the transaction if it differs from the verifier's `VERIFIER_HASH()`. If omitted in the .env, it must be provided as CLI argument using the `--verifier-hash` flag|
| LINETH_ROLLUP_ADDRESS | true | address | Proxy contract address. If omitted in the .env, it must be provided as CLI argument using the `--proxy-address` flag|
| VERIFIER_ADDRESS | true | address | Verifier Address. If omitted in the .env, it must be provided as CLI argument using the `--verifier-address` flag|
| VERIFIER_CONTRACT_NAME | true | string | Verifier Name. If omitted in the .env, it must be provided as CLI argument using the `--verifier-contract-name` flag|

<br />

Base command:

```shell
pnpm exec hardhat setVerifierAddress --network sepolia
```

Base command with cli arguments:

```shell
DEPLOYER_PRIVATE_KEY=<key> \
INFURA_API_KEY=<key> \
pnpm exec hardhat setVerifierAddress \
--verifier-hash <bytes32> \
--proxy-address <address> \
--verifier-address <address> \
--verifier-contract-name <string> \
--network sepolia
```

(make sure to replace `<key>` with actual values)

<br />
<br />

### setMessageServiceOnTokenBridge

<br />
Sets the message service address on a TokenBridge contract.
<br />
<br />
Parameters that should be filled either in .env or passed as CLI arguments:

| Parameter name        | Required | Input Value | Description |
| ------------------ | -------- | ---------- | ----------- |
| \**DEPLOYER_PRIVATE_KEY* | true     | key | Network-specific private key used when deploying the contract |
| INFURA_API_KEY     | true     | key | Infura API Key |
| MESSAGE_SERVICE_ADDRESS | true | address | Message Service contract address. If omitted in the .env, it must be provided as CLI argument using the `--message-service-address` flag|
| TOKEN_BRIDGE_ADDRESS | true | address | TokenBridge contract address. If omitted in the .env, it must be provided as CLI argument using the `--token-bridge-address` flag|

<br />

Base command:

```shell
pnpm exec hardhat setMessageServiceOnTokenBridge --network sepolia
```

Base command with cli arguments:

```shell
DEPLOYER_PRIVATE_KEY=<key> \
INFURA_API_KEY=<key> \
pnpm exec hardhat setMessageServiceOnTokenBridge \
--message-service-address <address> \
--token-bridge-address <address> \
--network sepolia
```

(make sure to replace `<key>` `<address>` with actual values)

<br />
<br />

### transferProxyAdminOwnership

<br />
Transfers ownership of a proxy's ProxyAdmin to a new address.
<br />
<br />
Parameters that should be filled either in .env or passed as CLI arguments:

| Parameter name        | Required | Input Value | Description |
| ------------------ | -------- | ---------- | ----------- |
| \**DEPLOYER_PRIVATE_KEY* | true     | key | Network-specific private key used when deploying the contract |
| INFURA_API_KEY     | true     | key | Infura API Key |
| PROXY_ADMIN_OWNER_ADDRESS | true | address | New owner address for the ProxyAdmin. If omitted in the .env, it must be provided as CLI argument using the `--proxy-admin-owner-address` flag|
| PROXY_ADDRESS | true | address | Proxy contract address. If omitted in the .env, it must be provided as CLI argument using the `--proxy-address` flag|
| CONTRACT_TYPE | true | Contract name | Contract name parameter. If omitted in the .env, it must be provided as CLI argument using the `--contract-type` flag|

<br />

Base command:

```shell
pnpm exec hardhat transferProxyAdminOwnership --network sepolia
```

Base command with cli arguments:

```shell
DEPLOYER_PRIVATE_KEY=<key> \
INFURA_API_KEY=<key> \
pnpm exec hardhat transferProxyAdminOwnership \
--proxy-admin-owner-address <address> \
--proxy-address <address> \
--contract-type <string> \
--network sepolia
```

(make sure to replace `<key>` `<address>` with actual values)

<br />
<br />

### changeProxyAdmin

<br />
Changes the ProxyAdmin contract for a given proxy.
<br />
<br />
Parameters that should be filled either in .env or passed as CLI arguments:

| Parameter name        | Required | Input Value | Description |
| ------------------ | -------- | ---------- | ----------- |
| \**DEPLOYER_PRIVATE_KEY* | true     | key | Network-specific private key used when deploying the contract |
| INFURA_API_KEY     | true     | key | Infura API Key |
| NEW_PROXY_ADMIN_ADDRESS | true | address | New ProxyAdmin contract address. If omitted in the .env, it must be provided as CLI argument using the `--new-proxy-admin-address` flag|
| PROXY_ADDRESS | true | address | Proxy contract address. If omitted in the .env, it must be provided as CLI argument using the `--proxy-address` flag|
| CONTRACT_TYPE | true | Contract name | Contract name parameter. If omitted in the .env, it must be provided as CLI argument using the `--contract-type` flag|

<br />

Base command:

```shell
pnpm exec hardhat changeProxyAdmin --network sepolia
```

Base command with cli arguments:

```shell
DEPLOYER_PRIVATE_KEY=<key> \
INFURA_API_KEY=<key> \
pnpm exec hardhat changeProxyAdmin \
--new-proxy-admin-address <address> \
--proxy-address <address> \
--contract-type <string> \
--network sepolia
```

(make sure to replace `<key>` `<address>` with actual values)

<br />
<br />
