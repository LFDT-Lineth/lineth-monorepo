# Invoked from repo root via: include contracts/makefile-contracts.mk
# Directory containing this file (contracts package root); works with relative or absolute include paths.
contracts_package_dir := $(dir $(lastword $(MAKEFILE_LIST)))

pnpm-install:
		pnpm install

clean-smc-folders:
		rm -f $(contracts_package_dir).openzeppelin/unknown-31648428.json
		rm -f $(contracts_package_dir).openzeppelin/unknown-1337.json

compile-contracts:
		cd $(contracts_package_dir); \
		$(MAKE) compile

compile-contracts-no-cache:
		cd $(contracts_package_dir); \
		$(MAKE) force-compile

deploy-eip-system-contracts:
		# WARNING: FOR LOCAL DEV ONLY - DO NOT REUSE THESE KEYS ELSEWHERE
		cd $(contracts_package_dir); \
		DEPLOYER_PRIVATE_KEY=$${DEPLOYMENT_PRIVATE_KEY:-0x1dd171cec7e2995408b5513004e8207fe88d6820aeff0d82463b3e41df251aae} \
		RPC_URL=http:\\localhost:8545/ \
		pnpm exec ts-node local-deployments-artifacts/deployEIPSystemContracts.ts

deploy-upgradeable-predeploys:
		# WARNING: FOR LOCAL DEV ONLY - DO NOT REUSE THESE KEYS ELSEWHERE
		cd $(contracts_package_dir); \
		DEPLOYER_PRIVATE_KEY=$${DEPLOYMENT_PRIVATE_KEY:-0x1dd171cec7e2995408b5513004e8207fe88d6820aeff0d82463b3e41df251aae} \
		RPC_URL=http:\\localhost:8545/ \
		pnpm exec ts-node local-deployments-artifacts/deployPredeployContractsV1.ts

deploy-lineth-rollup: L1_CONTRACT_VERSION:=8
deploy-lineth-rollup:
		# WARNING: FOR LOCAL DEV ONLY - DO NOT REUSE THESE KEYS ELSEWHERE
		# V8 and earlier deploy the legacy (Mimc-linked) ForcedTransactionGateway: its transaction struct carries an
		# access list and its minimum gas limit is fixed in the bytecode, so no MIN_GAS_LIMIT is passed here.
		export FORK_TIMESTAMP=$$(cat docker/config/l2-genesis-initialization/fork-timestamp.txt 2>/dev/null || true) && \
		cd $(contracts_package_dir); \
		DEPLOYER_PRIVATE_KEY=$${DEPLOYMENT_PRIVATE_KEY:-0xac0974bec39a17e36ba4a6b4d238ff944bacb478cbed5efcae784d7bf4f2ff80} \
		RPC_URL=http:\\localhost:8445/ \
		VERIFIER_CONTRACT_NAME=IntegrationTestTrueVerifier \
		INITIAL_L2_STATE_ROOT_HASH=0x01d9afcd495c870f3ae9d8362cd0257a7de2057055058183596719285cae6101 \
		INITIAL_L2_BLOCK_NUMBER=0 \
		L2_GENESIS_TIMESTAMP=$${FORK_TIMESTAMP:-1683325137} \
		L1_SECURITY_COUNCIL=0x90F79bf6EB2c4f870365E785982E1f101E93b906 \
		LINETH_ROLLUP_OPERATORS=$${LINETH_ROLLUP_OPERATORS:-0x70997970C51812dc3A010C7d01b50e0d17dc79C8,0x3C44CdDdB6a900fa2b585dd299e03d12FA4293BC} \
		LINETH_ROLLUP_RATE_LIMIT_PERIOD=86400 \
		LINETH_ROLLUP_RATE_LIMIT_AMOUNT=1000000000000000000000 \
		FORCED_TRANSACTION_GATEWAY_L2_CHAIN_ID=1337 \
		FORCED_TRANSACTION_GATEWAY_L2_BLOCK_BUFFER=2000 \
		FORCED_TRANSACTION_GATEWAY_MAX_GAS_LIMIT=300000 \
		FORCED_TRANSACTION_GATEWAY_MAX_INPUT_LENGTH_BUFFER=1000 \
		FORCED_TRANSACTION_L2_BLOCK_DURATION_SECONDS=2 \
		FORCED_TRANSACTION_BLOCK_NUMBER_DEADLINE_BUFFER=10 \
		SECURITY_COUNCIL_PRIVATE_KEY=0x7c852118294e51e653712a81e05800f419141751be58f605c371e15141b007a6 \
		YIELD_MANAGER_ADDRESS=0x000000000000000000000000000000000000dEaD \
		pnpm exec ts-node local-deployments-artifacts/deployPlonkVerifierAndLinethRollupV$(L1_CONTRACT_VERSION).ts

deploy-lineth-rollup-v6:
		$(MAKE) deploy-lineth-rollup L1_CONTRACT_VERSION=6

deploy-lineth-rollup-v7_1:
		$(MAKE) deploy-lineth-rollup L1_CONTRACT_VERSION=7_1

deploy-lineth-rollup-v7: deploy-lineth-rollup-v7_1

deploy-lineth-rollup-v8:
		$(MAKE) deploy-lineth-rollup L1_CONTRACT_VERSION=8

deploy-lineth-rollup-v9:
		# WARNING: FOR LOCAL DEV ONLY - DO NOT REUSE THESE KEYS ELSEWHERE
		# Deploys the V9 ForcedTransactionGateway (10-field transaction struct, no access list).
		# FORCED_TRANSACTION_GATEWAY_MIN_GAS_LIMIT=70000 is the worst-case intrinsic gas of a transaction the gateway
		# accepts, rounded up. With L = FORCED_TRANSACTION_GATEWAY_MAX_INPUT_LENGTH_BUFFER = 1000 input bytes:
		#   contract creation (to == 0): 21000 base + 32000 create + 16 x L + 2 x ceil(L / 32) = 69064
		#   calldata floor (EIP-7623):   21000 base + 40 x L                                   = 61000
		#   MIN_GAS_LIMIT >= max(69064, 61000) = 69064, rounded up to 70000.
		# Recompute if the max input length changes. See docs/deployment/l1/forced-transaction-gateway.md.
		# Deploys LinethRollup V9 with IntegrationTestTrueVerifier, starting from the local L2 genesis block.
		export FORK_TIMESTAMP=$$(cat docker/config/l2-genesis-initialization/fork-timestamp.txt 2>/dev/null || true) && \
		L2_GENESIS_BLOCK_HASH=$$(curl -sf -H 'Content-Type: application/json' http://localhost:8545 \
			--data '{"jsonrpc":"2.0","id":1,"method":"eth_getBlockByNumber","params":["0x0",false]}' | jq -r '.result.hash // empty') && \
		[ -n "$$L2_GENESIS_BLOCK_HASH" ] || { echo "Could not read the L2 genesis block hash from http://localhost:8545"; exit 1; }; \
		cd $(contracts_package_dir); \
		DEPLOYER_PRIVATE_KEY=$${DEPLOYMENT_PRIVATE_KEY:-0xac0974bec39a17e36ba4a6b4d238ff944bacb478cbed5efcae784d7bf4f2ff80} \
		RPC_URL=http:\\localhost:8445/ \
		VERIFIER_CONTRACT_NAME=IntegrationTestTrueVerifier \
		INITIAL_L2_BLOCK_HASH=$$L2_GENESIS_BLOCK_HASH \
		INITIAL_L2_BLOCK_NUMBER=0 \
		L2_GENESIS_TIMESTAMP=$${FORK_TIMESTAMP:-1683325137} \
		L1_SECURITY_COUNCIL=0x90F79bf6EB2c4f870365E785982E1f101E93b906 \
		LINETH_ROLLUP_OPERATORS=$${LINETH_ROLLUP_OPERATORS:-0x70997970C51812dc3A010C7d01b50e0d17dc79C8,0x3C44CdDdB6a900fa2b585dd299e03d12FA4293BC} \
		LINETH_ROLLUP_RATE_LIMIT_PERIOD=86400 \
		LINETH_ROLLUP_RATE_LIMIT_AMOUNT=1000000000000000000000 \
		FORCED_TRANSACTION_GATEWAY_L2_CHAIN_ID=1337 \
		FORCED_TRANSACTION_GATEWAY_L2_BLOCK_BUFFER=2000 \
		FORCED_TRANSACTION_GATEWAY_MIN_GAS_LIMIT=70000 \
		FORCED_TRANSACTION_GATEWAY_MAX_GAS_LIMIT=300000 \
		FORCED_TRANSACTION_GATEWAY_MAX_INPUT_LENGTH_BUFFER=1000 \
		FORCED_TRANSACTION_L2_BLOCK_DURATION_SECONDS=2 \
		FORCED_TRANSACTION_BLOCK_NUMBER_DEADLINE_BUFFER=10 \
		SECURITY_COUNCIL_PRIVATE_KEY=0x7c852118294e51e653712a81e05800f419141751be58f605c371e15141b007a6 \
		pnpm exec ts-node local-deployments-artifacts/deployLinethRollupV9.ts

upgrade-lineth-rollup-v8-to-v10:
		# WARNING: FOR LOCAL DEV ONLY - DO NOT REUSE THESE KEYS ELSEWHERE
		# Upgrades the local LinethRollup V8 proxy to the blob-spanning implementation and allows the program keys of the
		# guests in GUEST_PROGRAM_IDS.
		# With CUTOVER_TIMESTAMP set, waits first until L1 finalizes the last L2 block before the RISC-V cutover.
		cd $(contracts_package_dir); \
		DEPLOYER_PRIVATE_KEY=$${DEPLOYMENT_PRIVATE_KEY:-0xac0974bec39a17e36ba4a6b4d238ff944bacb478cbed5efcae784d7bf4f2ff80} \
		SECURITY_COUNCIL_PRIVATE_KEY=0x7c852118294e51e653712a81e05800f419141751be58f605c371e15141b007a6 \
		RPC_URL=http:\\localhost:8445/ \
		L2_RPC_URL=http:\\localhost:8545/ \
		LINETH_ROLLUP_ADDRESS=0xDc64a140Aa3E981100a9becA4E685f962f0cF6C9 \
		GUEST_PROGRAM_IDS=$(GUEST_PROGRAM_IDS) \
		CUTOVER_TIMESTAMP=$(CUTOVER_TIMESTAMP) \
		pnpm exec ts-node local-deployments-artifacts/upgradeLinethRollupV8ToV10.ts

deploy-validium: L1_CONTRACT_VERSION:=2
deploy-validium:
		# WARNING: FOR LOCAL DEV ONLY - DO NOT REUSE THESE KEYS ELSEWHERE
		export FORK_TIMESTAMP=$$(cat docker/config/l2-genesis-initialization/fork-timestamp.txt 2>/dev/null || true) && \
		cd $(contracts_package_dir); \
		DEPLOYER_PRIVATE_KEY=$${DEPLOYMENT_PRIVATE_KEY:-0xac0974bec39a17e36ba4a6b4d238ff944bacb478cbed5efcae784d7bf4f2ff80} \
		RPC_URL=http:\\localhost:8445/ \
		VERIFIER_CONTRACT_NAME=IntegrationTestTrueVerifier \
		INITIAL_L2_STATE_ROOT_HASH=0x01d9afcd495c870f3ae9d8362cd0257a7de2057055058183596719285cae6101 \
		INITIAL_L2_BLOCK_NUMBER=0 \
		L2_GENESIS_TIMESTAMP=$$FORK_TIMESTAMP \
		L1_SECURITY_COUNCIL=0x90F79bf6EB2c4f870365E785982E1f101E93b906 \
		VALIDIUM_OPERATORS=$${VALIDIUM_OPERATORS:-0x70997970C51812dc3A010C7d01b50e0d17dc79C8,0x3C44CdDdB6a900fa2b585dd299e03d12FA4293BC} \
		VALIDIUM_RATE_LIMIT_PERIOD=86400 \
		VALIDIUM_RATE_LIMIT_AMOUNT=1000000000000000000000 \
		pnpm exec ts-node local-deployments-artifacts/deployPlonkVerifierAndValidiumV$(L1_CONTRACT_VERSION).ts

deploy-validium-v1:
		$(MAKE) deploy-validium L1_CONTRACT_VERSION=1

deploy-validium-v2:
		$(MAKE) deploy-validium L1_CONTRACT_VERSION=2

deploy-validium-v3:
		# WARNING: FOR LOCAL DEV ONLY - DO NOT REUSE THESE KEYS ELSEWHERE
		# FORCED_TRANSACTION_GATEWAY_MIN_GAS_LIMIT=70000 is derived as in deploy-lineth-rollup-v9 above
		# (worst-case intrinsic gas for 1000 input bytes, rounded up).
		# Deploys Validium V3 with IntegrationTestTrueVerifier. Guest-program program keys are randomly generated,
		# since no local stack finalizes against this deployment yet.
		export FORK_TIMESTAMP=$$(cat docker/config/l2-genesis-initialization/fork-timestamp.txt 2>/dev/null || true) && \
		cd $(contracts_package_dir); \
		DEPLOYER_PRIVATE_KEY=$${DEPLOYMENT_PRIVATE_KEY:-0xac0974bec39a17e36ba4a6b4d238ff944bacb478cbed5efcae784d7bf4f2ff80} \
		RPC_URL=http:\\localhost:8445/ \
		VERIFIER_CONTRACT_NAME=IntegrationTestTrueVerifier \
		INITIAL_L2_BLOCK_HASH=0x01d9afcd495c870f3ae9d8362cd0257a7de2057055058183596719285cae6101 \
		INITIAL_L2_BLOCK_NUMBER=0 \
		L2_GENESIS_TIMESTAMP=$${FORK_TIMESTAMP:-1683325137} \
		L1_SECURITY_COUNCIL=0x90F79bf6EB2c4f870365E785982E1f101E93b906 \
		VALIDIUM_OPERATORS=$${VALIDIUM_OPERATORS:-0x70997970C51812dc3A010C7d01b50e0d17dc79C8,0x3C44CdDdB6a900fa2b585dd299e03d12FA4293BC} \
		VALIDIUM_RATE_LIMIT_PERIOD=86400 \
		VALIDIUM_RATE_LIMIT_AMOUNT=1000000000000000000000 \
		FORCED_TRANSACTION_GATEWAY_L2_CHAIN_ID=1337 \
		FORCED_TRANSACTION_GATEWAY_L2_BLOCK_BUFFER=2000 \
		FORCED_TRANSACTION_GATEWAY_MIN_GAS_LIMIT=70000 \
		FORCED_TRANSACTION_GATEWAY_MAX_GAS_LIMIT=300000 \
		FORCED_TRANSACTION_GATEWAY_MAX_INPUT_LENGTH_BUFFER=1000 \
		FORCED_TRANSACTION_L2_BLOCK_DURATION_SECONDS=2 \
		FORCED_TRANSACTION_BLOCK_NUMBER_DEADLINE_BUFFER=10 \
		SECURITY_COUNCIL_PRIVATE_KEY=0x7c852118294e51e653712a81e05800f419141751be58f605c371e15141b007a6 \
		pnpm exec ts-node local-deployments-artifacts/deployValidiumV3.ts

deploy-l2messageservice:
		# WARNING: FOR LOCAL DEV ONLY - DO NOT REUSE THESE KEYS ELSEWHERE
		cd $(contracts_package_dir); \
		L2_MESSAGE_SERVICE_CONTRACT_NAME=L2MessageService \
		DEPLOYER_PRIVATE_KEY=$${DEPLOYMENT_PRIVATE_KEY:-0x1dd171cec7e2995408b5513004e8207fe88d6820aeff0d82463b3e41df251aae} \
		RPC_URL=http:\\localhost:8545/ \
		L2_SECURITY_COUNCIL=0xf39fd6e51aad88f6f4ce6ab8827279cfffb92266 \
		L2_MESSAGE_SERVICE_L1L2_MESSAGE_SETTER=$${L2_MESSAGE_SERVICE_L1L2_MESSAGE_SETTER:-0xd42e308fc964b71e18126df469c21b0d7bcb86cc} \
		L2_MESSAGE_SERVICE_RATE_LIMIT_PERIOD=86400 \
		L2_MESSAGE_SERVICE_RATE_LIMIT_AMOUNT=1000000000000000000000 \
		pnpm exec ts-node local-deployments-artifacts/deployL2MessageServiceV1.ts

deploy-token-bridge-l1:
		# WARNING: FOR LOCAL DEV ONLY - DO NOT REUSE THESE KEYS ELSEWHERE
		cd $(contracts_package_dir); \
		DEPLOYER_PRIVATE_KEY=0xac0974bec39a17e36ba4a6b4d238ff944bacb478cbed5efcae784d7bf4f2ff80 \
		REMOTE_DEPLOYER_ADDRESS=0x1B9AbEeC3215D8AdE8a33607f2cF0f4F60e5F0D0 \
		RPC_URL=http:\\localhost:8445/ \
		REMOTE_CHAIN_ID=1337 \
		DEPLOY_TOKEN_BRIDGE_ON_L1=true \
		L1_SECURITY_COUNCIL=0x90F79bf6EB2c4f870365E785982E1f101E93b906 \
		L2_MESSAGE_SERVICE_ADDRESS=0xe537D669CA013d86EBeF1D64e40fC74CADC91987 \
		LINETH_ROLLUP_ADDRESS=0xDc64a140Aa3E981100a9becA4E685f962f0cF6C9 \
		pnpm exec ts-node local-deployments-artifacts/deployBridgedTokenAndTokenBridgeV1_1.ts

deploy-token-bridge-l2:
		# WARNING: FOR LOCAL DEV ONLY - DO NOT REUSE THESE KEYS ELSEWHERE
		cd $(contracts_package_dir); \
		DEPLOYER_PRIVATE_KEY=0x1dd171cec7e2995408b5513004e8207fe88d6820aeff0d82463b3e41df251aae \
		REMOTE_DEPLOYER_ADDRESS=0xf39Fd6e51aad88F6F4ce6aB8827279cffFb92266 \
		RPC_URL=http:\\localhost:8545/ \
		REMOTE_CHAIN_ID=31648428 \
		DEPLOY_TOKEN_BRIDGE_ON_L1=false \
		L2_SECURITY_COUNCIL=0xf17f52151EbEF6C7334FAD080c5704D77216b732 \
		L2_MESSAGE_SERVICE_ADDRESS=0xe537D669CA013d86EBeF1D64e40fC74CADC91987 \
		LINETH_ROLLUP_ADDRESS=0xDc64a140Aa3E981100a9becA4E685f962f0cF6C9 \
		pnpm exec ts-node local-deployments-artifacts/deployBridgedTokenAndTokenBridgeV1_1.ts

deploy-l1-test-erc20:
		# WARNING: FOR LOCAL DEV ONLY - DO NOT REUSE THESE KEYS ELSEWHERE
		cd $(contracts_package_dir); \
		DEPLOYER_PRIVATE_KEY=0xac0974bec39a17e36ba4a6b4d238ff944bacb478cbed5efcae784d7bf4f2ff80 \
		RPC_URL=http:\\localhost:8445/ \
		TEST_ERC20_L1=true \
		TEST_ERC20_NAME=TestERC20 \
		TEST_ERC20_SYMBOL=TERC20 \
		TEST_ERC20_INITIAL_SUPPLY=100000 \
		pnpm exec ts-node local-deployments-artifacts/deployTestERC20.ts

deploy-l2-test-erc20:
		# WARNING: FOR LOCAL DEV ONLY - DO NOT REUSE THESE KEYS ELSEWHERE
		cd $(contracts_package_dir); \
		DEPLOYER_PRIVATE_KEY=0x1dd171cec7e2995408b5513004e8207fe88d6820aeff0d82463b3e41df251aae \
		RPC_URL=http:\\localhost:8545/ \
		TEST_ERC20_L1=false \
		TEST_ERC20_NAME=TestERC20 \
		TEST_ERC20_SYMBOL=TERC20 \
		TEST_ERC20_INITIAL_SUPPLY=100000 \
		pnpm exec ts-node local-deployments-artifacts/deployTestERC20.ts

deploy-contracts: L1_CONTRACT_VERSION:=8
deploy-contracts: LINETH_PROTOCOL_CONTRACTS_ONLY:=false
deploy-contracts: LINETH_L1_CONTRACT_DEPLOYMENT_TARGET:=deploy-lineth-rollup-v$(L1_CONTRACT_VERSION)
deploy-contracts:
	cd $(contracts_package_dir); \
	export L1_NONCE=$$(pnpm exec ts-node local-deployments-artifacts/get-wallet-nonce.ts --wallet-priv-key 0xac0974bec39a17e36ba4a6b4d238ff944bacb478cbed5efcae784d7bf4f2ff80 --rpc-url http://localhost:8445 | tail -n 1) && \
	export L2_NONCE=$$(pnpm exec ts-node local-deployments-artifacts/get-wallet-nonce.ts --wallet-priv-key 0x1dd171cec7e2995408b5513004e8207fe88d6820aeff0d82463b3e41df251aae --rpc-url http://localhost:8545 | tail -n 1) && \
	cd .. && \
	if [ "$(LINETH_PROTOCOL_CONTRACTS_ONLY)" = "false" ]; then \
		$(MAKE) -j7 $(LINETH_L1_CONTRACT_DEPLOYMENT_TARGET) deploy-token-bridge-l1 deploy-l1-test-erc20 deploy-l2messageservice deploy-token-bridge-l2 deploy-l2-test-erc20 deploy-l2-evm-opcode-tester; \
	else \
		$(MAKE) -j6 $(LINETH_L1_CONTRACT_DEPLOYMENT_TARGET) deploy-l2messageservice; \
	fi


deploy-l2-evm-opcode-tester:
		# WARNING: FOR LOCAL DEV ONLY - DO NOT REUSE THESE KEYS ELSEWHERE
		cd $(contracts_package_dir); \
		DEPLOYER_PRIVATE_KEY=0x8f2a55949038a9610f50fb23b5883af3b4ecb3c3bb792cbcefbd1542c692be63 \
		RPC_URL=http:\\localhost:8545/ \
		pnpm exec ts-node local-deployments-artifacts/deployOpcodeTestingFramework.ts

evm-opcode-tester-execute-all-opcodes: OPCODE_TEST_CONTRACT_ADDRESS:=0xa50a51c09a5c451C52BB714527E1974b686D8e77
evm-opcode-tester-execute-all-opcodes: NUMBER_OF_RUNS:=3
evm-opcode-tester-execute-all-opcodes:
		# WARNING: FOR LOCAL DEV ONLY - DO NOT REUSE THESE KEYS ELSEWHERE
		cd $(contracts_package_dir); \
		OPCODE_TEST_CONTRACT_ADDRESS=$(OPCODE_TEST_CONTRACT_ADDRESS) \
		NUMBER_OF_RUNS=$(NUMBER_OF_RUNS) \
		DEPLOYER_PRIVATE_KEY=0x8f2a55949038a9610f50fb23b5883af3b4ecb3c3bb792cbcefbd1542c692be63 \
		RPC_URL=http:\\localhost:8545/ \
		pnpm exec ts-node local-deployments-artifacts/executeAllOpcodes.ts

deploy-l2-scenario-testing-proxy:
		# WARNING: FOR LOCAL DEV ONLY - DO NOT REUSE THESE KEYS ELSEWHERE
		cd $(contracts_package_dir); \
		DEPLOYER_PRIVATE_KEY=0x1dd171cec7e2995408b5513004e8207fe88d6820aeff0d82463b3e41df251aae \
		RPC_URL=http:\\localhost:8545/ \
		pnpm exec ts-node local-deployments-artifacts/deployLineaScenarioDelegatingProxy.ts

execute-scenario-testing-proxy-scenario: LINETH_SCENARIO_DELEGATING_PROXY_ADDRESS:=0x2f6dAaF8A81AB675fbD37Ca6Ed5b72cf86237453
execute-scenario-testing-proxy-scenario:
		# WARNING: FOR LOCAL DEV ONLY - DO NOT REUSE THESE KEYS ELSEWHERE
		# GAS_LIMIT=452500 will cause it to fail
		cd $(contracts_package_dir); \
		LINETH_SCENARIO_DELEGATING_PROXY_ADDRESS=$(LINETH_SCENARIO_DELEGATING_PROXY_ADDRESS) \
		NUMBER_OF_LOOPS=10000000 \
		LINETH_SCENARIO=1 \
		GAS_LIMIT=452500 \
		DEPLOYER_PRIVATE_KEY=0x1dd171cec7e2995408b5513004e8207fe88d6820aeff0d82463b3e41df251aae \
		RPC_URL=http:\\localhost:8545/ \
		pnpm exec ts-node local-deployments-artifacts/executeLineaScenarioDelegatingProxyScenario.ts

