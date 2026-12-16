include contracts/makefile-contracts.mk
include scripts/docker/images.mk

docker-pull-images-external-to-monorepo:
		docker compose -f docker/compose-tracing-v2-ci-extension.yml --profile external-to-monorepo pull

CLEANUP_IMAGE ?= busybox:1.37.0@sha256:bdf57e528e45e4433820e045b29b4597825a1c9e38353532d90a01445013f82e

clean-local-folders:
		$(MAKE) clean-smc-folders
		# Containers may create root-owned data; fall back to deleting it through Docker.
		@if [ -d tmp/local ]; then \
			rm -rf tmp/local/* 2>/dev/null || \
			docker run --rm --network none --user 0:0 \
				--mount "type=bind,source=$(CURDIR)/tmp/local,target=/data" \
				$(CLEANUP_IMAGE) find /data -mindepth 1 -delete; \
		fi

clean-testnet-folders:
		$(MAKE) clean-smc-folders
		rm -rf tmp/testnet/* || true # ignore failure if folders do not exist already

clean-environment:
		docker compose -f docker/compose-tracing-v2-staterecovery-extension.yml --profile l1 --profile l2 --profile debug --profile staterecovery kill -s 9 || true;
		docker compose -f docker/compose-tracing-v2-staterecovery-extension.yml --profile l1 --profile l2 --profile debug --profile staterecovery down || true;
		docker compose -p lineth down --remove-orphans --timeout 0 || true; # start-env stacks run as project "lineth"
		$(MAKE) clean-local-folders;
		$(MAKE) seed-deny-list; # truncate runtime deny-list and drop any stale lockfile from a crashed run
		docker volume rm lineth-local-dev lineth-logs || true; # ignore failure if volumes do not exist already
		docker image prune -f || true;

.PHONY: start-env-with-riscv

LINETH_RISCV_PROVER_MODE ?= dev-zkvm
export LINETH_RISCV_PROVER_MODE
# dev-zkvm l2-execution guest ELF source dir (e.g. release assets); empty builds it natively from
# riscv-guests (needs Zig, Nim, clang and Go).
LINETH_RISCV_L2_EXECUTION_GUEST_ARTIFACTS ?=
# The same for the rollup guest.
LINETH_RISCV_ROLLUP_GUEST_ARTIFACTS ?=
# The same for the rollup-aggregation (finalization) guest.
LINETH_RISCV_ROLLUP_AGGREGATION_GUEST_ARTIFACTS ?=
LINETH_RISCV_COMPOSE_FILE = docker/compose-tracing-v2.yml -f docker/compose-riscv.yml$(if $(OVERRIDE_COMPOSE_FILE), -f $(abspath $(OVERRIDE_COMPOSE_FILE)))

start-env-with-riscv:
	@test -f docker/config/prover/riscv/prover-ray-config.$(LINETH_RISCV_PROVER_MODE).toml || \
		{ echo "Unsupported LINETH_RISCV_PROVER_MODE=$(LINETH_RISCV_PROVER_MODE) (expected dev-mock or dev-zkvm)"; exit 1; }
	@if [ "$(LINETH_RISCV_PROVER_MODE)" = dev-zkvm ] && \
		{ [ -z "$(LINETH_RISCV_L2_EXECUTION_GUEST_ARTIFACTS)" ] || [ -z "$(LINETH_RISCV_ROLLUP_GUEST_ARTIFACTS)" ] || \
			[ -z "$(LINETH_RISCV_ROLLUP_AGGREGATION_GUEST_ARTIFACTS)" ]; }; then \
		$(MAKE) -C riscv-guests install-deps; \
	fi
	$(MAKE) start-env COMPOSE_FILE="$(LINETH_RISCV_COMPOSE_FILE)" \
		L1_CONTRACT_VERSION=9 LINETH_PROTOCOL_CONTRACTS_ONLY=true \
		LINETH_L1_CONTRACT_DEPLOYMENT_TARGET=deploy-lineth-rollup-v9 \
		DEPLOY_FORCED_TRANSACTION_GATEWAY=false
	# The coordinator needs the deployed L1 contract, so it starts last. dev-zkvm
	# stages the guests and gives the coordinator their Program IDs.
	if [ "$(LINETH_RISCV_PROVER_MODE)" = dev-zkvm ]; then \
		R5_L2_EXECUTION_PROGRAM_ID=$$(prover-ray/scripts/stage-guest.sh tmp/local/prover-ray/guests $(if $(LINETH_RISCV_L2_EXECUTION_GUEST_ARTIFACTS),"$(LINETH_RISCV_L2_EXECUTION_GUEST_ARTIFACTS)")) || exit 1; \
		R5_ROLLUP_PROGRAM_ID=$$(GUEST=rollup prover-ray/scripts/stage-guest.sh tmp/local/prover-ray/guests $(if $(LINETH_RISCV_ROLLUP_GUEST_ARTIFACTS),"$(LINETH_RISCV_ROLLUP_GUEST_ARTIFACTS)")) || exit 1; \
		R5_ROLLUP_AGGREGATION_PROGRAM_ID=$$(GUEST=rollup-aggregation prover-ray/scripts/stage-guest.sh tmp/local/prover-ray/guests $(if $(LINETH_RISCV_ROLLUP_AGGREGATION_GUEST_ARTIFACTS),"$(LINETH_RISCV_ROLLUP_AGGREGATION_GUEST_ARTIFACTS)")) || exit 1; \
		export R5_L2_EXECUTION_PROGRAM_ID R5_ROLLUP_PROGRAM_ID R5_ROLLUP_AGGREGATION_PROGRAM_ID; \
	fi; \
	COMPOSE_PROFILES=l1,l2,riscv docker compose -f $(LINETH_RISCV_COMPOSE_FILE) up -d --no-deps --wait --wait-timeout 600 prover-ray coordinator
	$(MAKE) deploy-l2-evm-opcode-tester

.PHONY: start-env-with-riscv-switch switch-env-to-riscv

# Seconds from the start of start-env-with-riscv-switch to the RISC-V cutover: time to start the stack, then for the
# zkEVM path to prove some blocks.
LINETH_RISCV_SWITCH_DELAY_SECONDS ?= 600
LINETH_RISCV_SWITCH_COMPOSE_FILE = docker/compose-tracing-v2.yml -f docker/compose-riscv-switch.yml
# The cutover and the guests' Program IDs, written by start-env-with-riscv-switch for switch-env-to-riscv.
LINETH_RISCV_SWITCH_ENV_FILE = tmp/local/riscv-switch.env

# Starts the zkEVM stack like start-env, already set to switch to RISC-V at a cutover LINETH_RISCV_SWITCH_DELAY_SECONDS
# from now, as production will: the sequencer stops tracing at the cutover and the coordinator moves to the RISC-V
# provers on its own, so neither restarts. switch-env-to-riscv then completes the switch. Takes the same LINETH_RISCV_*
# guest options as start-env-with-riscv.
start-env-with-riscv-switch:
	@test -f docker/config/prover/riscv/prover-ray-config.$(LINETH_RISCV_PROVER_MODE).toml || \
		{ echo "Unsupported LINETH_RISCV_PROVER_MODE=$(LINETH_RISCV_PROVER_MODE) (expected dev-mock or dev-zkvm)"; exit 1; }
	@if [ "$(LINETH_RISCV_PROVER_MODE)" = dev-zkvm ] && \
		{ [ -z "$(LINETH_RISCV_L2_EXECUTION_GUEST_ARTIFACTS)" ] || [ -z "$(LINETH_RISCV_ROLLUP_GUEST_ARTIFACTS)" ] || \
			[ -z "$(LINETH_RISCV_ROLLUP_AGGREGATION_GUEST_ARTIFACTS)" ]; }; then \
		$(MAKE) -C riscv-guests install-deps; \
	fi
	R5_CUTOVER_TIMESTAMP=$$(( $$(date +%s) + $(LINETH_RISCV_SWITCH_DELAY_SECONDS) )); \
	R5_CUTOVER_INSTANT=$$(date -u -d "@$$R5_CUTOVER_TIMESTAMP" +%Y-%m-%dT%H:%M:%SZ 2>/dev/null || date -u -r "$$R5_CUTOVER_TIMESTAMP" +%Y-%m-%dT%H:%M:%SZ); \
	export R5_CUTOVER_TIMESTAMP R5_CUTOVER_INSTANT; \
	echo "RISC-V cutover timestamp: $$R5_CUTOVER_TIMESTAMP"; \
	$(MAKE) start-env COMPOSE_FILE="$(LINETH_RISCV_SWITCH_COMPOSE_FILE)" || exit 1; \
	if [ "$(LINETH_RISCV_PROVER_MODE)" = dev-zkvm ]; then \
		R5_L2_EXECUTION_PROGRAM_ID=$$(prover-ray/scripts/stage-guest.sh tmp/local/prover-ray/guests $(if $(LINETH_RISCV_L2_EXECUTION_GUEST_ARTIFACTS),"$(LINETH_RISCV_L2_EXECUTION_GUEST_ARTIFACTS)")) || exit 1; \
		R5_ROLLUP_PROGRAM_ID=$$(GUEST=rollup prover-ray/scripts/stage-guest.sh tmp/local/prover-ray/guests $(if $(LINETH_RISCV_ROLLUP_GUEST_ARTIFACTS),"$(LINETH_RISCV_ROLLUP_GUEST_ARTIFACTS)")) || exit 1; \
		R5_ROLLUP_AGGREGATION_PROGRAM_ID=$$(GUEST=rollup-aggregation prover-ray/scripts/stage-guest.sh tmp/local/prover-ray/guests $(if $(LINETH_RISCV_ROLLUP_AGGREGATION_GUEST_ARTIFACTS),"$(LINETH_RISCV_ROLLUP_AGGREGATION_GUEST_ARTIFACTS)")) || exit 1; \
		export R5_L2_EXECUTION_PROGRAM_ID R5_ROLLUP_PROGRAM_ID R5_ROLLUP_AGGREGATION_PROGRAM_ID; \
	fi; \
	[ "$$(date +%s)" -lt "$$R5_CUTOVER_TIMESTAMP" ] || \
		{ echo "The cutover passed before the coordinator started: raise LINETH_RISCV_SWITCH_DELAY_SECONDS"; exit 1; }; \
	COMPOSE_PROFILES=l1,l2,riscv docker compose -f $(LINETH_RISCV_SWITCH_COMPOSE_FILE) up -d --no-deps --wait --wait-timeout 600 prover-ray coordinator || exit 1; \
	printf 'R5_CUTOVER_TIMESTAMP=%s\nR5_CUTOVER_INSTANT=%s\nR5_L2_EXECUTION_PROGRAM_ID=%s\nR5_ROLLUP_PROGRAM_ID=%s\nR5_ROLLUP_AGGREGATION_PROGRAM_ID=%s\n' \
		"$$R5_CUTOVER_TIMESTAMP" "$$R5_CUTOVER_INSTANT" "$$R5_L2_EXECUTION_PROGRAM_ID" "$$R5_ROLLUP_PROGRAM_ID" \
		"$$R5_ROLLUP_AGGREGATION_PROGRAM_ID" > $(LINETH_RISCV_SWITCH_ENV_FILE)

# Completes the switch of a stack started with start-env-with-riscv-switch, as production will. It sends L2
# transactions so blocks keep coming, as the zkEVM stack's Maru produces no empty blocks. Once L1 finalizes the last
# block before the cutover, it upgrades LinethRollup V8 in place and allows the guests' program keys. Once L1 finalizes
# the first RISC-V block, it turns off what only the zkEVM flow uses: the tracer and Shomei features of l2-node-besu,
# which restarts as in the RISC-V stack, shomei and prover-v3. The transactions come from "account 17" of the local L2
# genesis (WARNING: FOR LOCAL DEV ONLY).
switch-env-to-riscv:
	@test -f $(LINETH_RISCV_SWITCH_ENV_FILE) || \
		{ echo "$(LINETH_RISCV_SWITCH_ENV_FILE) not found: start the stack with start-env-with-riscv-switch"; exit 1; }
	set -a; . ./$(LINETH_RISCV_SWITCH_ENV_FILE); set +a; \
	echo "Sending L2 transactions until the switch completes, logged to tmp/riscv-switch-traffic.log"; \
	(cd contracts && L2_RPC_URL=http://localhost:8545 \
		L2_TRAFFIC_PRIVATE_KEY=0xb35972d9380d1be620a2c61da77f68f127ef248ec55e1bc6033d20a7e13ef3fa \
		exec node_modules/.bin/ts-node local-deployments-artifacts/sendL2Traffic.ts) > tmp/riscv-switch-traffic.log 2>&1 & \
	TRAFFIC_PID=$$!; \
	trap 'kill $$TRAFFIC_PID 2>/dev/null' EXIT; \
	$(MAKE) upgrade-lineth-rollup-v8-to-v10 CUTOVER_TIMESTAMP=$$R5_CUTOVER_TIMESTAMP \
		GUEST_PROGRAM_IDS="$$R5_L2_EXECUTION_PROGRAM_ID,$$R5_ROLLUP_PROGRAM_ID" || exit 1; \
	echo "Turning off the zkEVM-only services: the tracer and Shomei features of l2-node-besu, shomei and prover-v3"; \
	COMPOSE_PROFILES=l1,l2,riscv docker compose -f $(LINETH_RISCV_COMPOSE_FILE) up -d --no-deps --wait --wait-timeout 600 l2-node-besu || exit 1; \
	COMPOSE_PROFILES=l1,l2 docker compose -f $(LINETH_RISCV_SWITCH_COMPOSE_FILE) stop shomei prover-v3 || exit 1; \
	l2_block() { hex=$$(curl -s -X POST -H 'Content-Type: application/json' \
		--data '{"jsonrpc":"2.0","method":"eth_blockNumber","params":[],"id":1}' "$$1" | \
		sed -n 's/.*"result":"\(0x[0-9a-fA-F]*\)".*/\1/p'); echo $$(( $${hex:-0} )); }; \
	echo "Waiting for l2-node-besu to sync the chain again"; \
	until [ "$$(l2_block http://localhost:9045)" -gt 0 ] && \
		[ "$$(l2_block http://localhost:9045)" -ge "$$(l2_block http://localhost:8545)" ]; do sleep 2; done; \
	echo "The switch to RISC-V is complete"

##
## CI e2e entry points, used by .github/actions/run-e2e-tests.
## E2E_STACK selects the stack and suite: zkevm (default) or riscv.
##
.PHONY: e2e-ci-detect-changes e2e-ci-load-images e2e-ci-pull-external-images e2e-ci-build-images \
	e2e-ci-build-l2-execution-guest e2e-ci-build-rollup-guest e2e-ci-build-rollup-aggregation-guest \
	e2e-ci-start-env e2e-ci-start-env-with-retry e2e-ci-test

E2E_STACK ?= zkevm
E2E_IMAGE_TAG ?=
E2E_ARTIFACT_DIR ?= tmp/artifacts
E2E_BESU_PACKAGE_PROVIDED ?= false
OVERRIDE_COMPOSE_FILE ?=

ifeq ($(E2E_STACK),riscv)
E2E_START_TARGET := start-env-with-riscv
E2E_TEST_SCRIPT := test:riscv:local
E2E_TEST_TIMEOUT := 40m
# Empty: keep the image tags pinned in docker/compose-riscv.yml.
E2E_FALLBACK_IMAGE_TAG :=
# CI always runs dev-zkvm with prover-ray and the guests built from this commit (see e2e-ci-build-images
# and e2e-ci-build-%-guest), so the suite never runs against a stale prover-ray.
# The coordinator is main.yml's docker-build image when the plan says it changed, otherwise the one pinned in
# docker/compose-riscv.yml.
export LINETH_RISCV_PROVER_MODE := dev-zkvm
export LINETH_PROVER_RAY_TAG := $(E2E_IMAGE_TAG)
e2e_guest_artifacts = tmp/e2e-$(1)-guest-artifacts
export LINETH_RISCV_L2_EXECUTION_GUEST_ARTIFACTS := $(CURDIR)/$(call e2e_guest_artifacts,l2-execution)
export LINETH_RISCV_ROLLUP_GUEST_ARTIFACTS := $(CURDIR)/$(call e2e_guest_artifacts,rollup)
export LINETH_RISCV_ROLLUP_AGGREGATION_GUEST_ARTIFACTS := $(CURDIR)/$(call e2e_guest_artifacts,rollup-aggregation)
else ifeq ($(E2E_STACK),zkevm)
E2E_START_TARGET := $(if $(OVERRIDE_COMPOSE_FILE),start-env-with-tracing-v2-ci-override OVERRIDE_COMPOSE_FILE=$(abspath $(OVERRIDE_COMPOSE_FILE)),start-env-with-tracing-v2-ci)
E2E_TEST_SCRIPT := test:local
E2E_TEST_TIMEOUT := 6m
E2E_FALLBACK_IMAGE_TAG := develop
else
$(error Unsupported E2E_STACK=$(E2E_STACK) (expected zkevm or riscv))
endif

e2e-ci-detect-changes:
	@.github/actions/run-e2e-tests/scripts/detect-changes.sh "$${E2E_ZKEVM_FILES:-[]}" "$${E2E_RISCV_FILES:-[]}"

e2e-ci-load-images:
	@E2E_FALLBACK_IMAGE_TAG="$(E2E_FALLBACK_IMAGE_TAG)" .github/actions/run-e2e-tests/scripts/load-image-artifacts.sh "$(E2E_ARTIFACT_DIR)"

# Skipped when besu-package is provided: its services carry the external-to-monorepo profile,
# so the pull would fetch an unpublished CI tag or overwrite the loaded artifact.
e2e-ci-pull-external-images:
ifeq ($(E2E_STACK)-$(E2E_BESU_PACKAGE_PROVIDED),zkevm-false)
	$(MAKE) retry TARGET=docker-pull-images-external-to-monorepo \
		RETRY_LIMIT=10 RETRY_TIMEOUT=10m RETRY_BACKOFF=30s
else
	@echo "Skipping external image pull for E2E_STACK=$(E2E_STACK) E2E_BESU_PACKAGE_PROVIDED=$(E2E_BESU_PACKAGE_PROVIDED)"
endif

e2e-ci-build-images:
ifeq ($(E2E_STACK),riscv)
	$(MAKE) -C prover-ray docker-build IMAGE_TAG="$(E2E_IMAGE_TAG)"
else
	@echo "No local images to build for E2E_STACK=$(E2E_STACK)"
endif

# Built natively, like start-env-with-riscv does, once here and outside tmp/local, which env
# retries wipe. Cleared first: a stale Program-ID-named ELF would make staging ambiguous.
e2e-ci-build-l2-execution-guest e2e-ci-build-rollup-guest e2e-ci-build-rollup-aggregation-guest: e2e-ci-build-%-guest:
ifeq ($(E2E_STACK),riscv)
	rm -rf "$(CURDIR)/$(call e2e_guest_artifacts,$*)"
	$(MAKE) -C riscv-guests release-asset GUEST=$* RELEASE_VERSION=0.0.0-dev \
		RELEASE_DIR="$(CURDIR)/$(call e2e_guest_artifacts,$*)"
else
	@echo "No guest to build for E2E_STACK=$(E2E_STACK)"
endif

e2e-ci-start-env:
	$(MAKE) $(E2E_START_TARGET) CLEAN_PREVIOUS_ENV=false

e2e-ci-start-env-with-retry:
	@if [ -n "$(OVERRIDE_COMPOSE_FILE)" ] && [ ! -f "$(OVERRIDE_COMPOSE_FILE)" ]; then \
		echo "Override compose file not found: $(OVERRIDE_COMPOSE_FILE)" >&2; exit 1; \
	fi
	$(MAKE) retry \
		TARGET="e2e-ci-start-env E2E_STACK=$(E2E_STACK) OVERRIDE_COMPOSE_FILE=$(if $(OVERRIDE_COMPOSE_FILE),$(abspath $(OVERRIDE_COMPOSE_FILE)))" \
		RETRY_LIMIT=3 RETRY_TIMEOUT=10m RETRY_BACKOFF=30s \
		RETRY_CLEANUP_TARGET=clean-environment RETRY_DIAG_TARGET=diagnose-unhealthy-containers

e2e-ci-test:
	timeout $(E2E_TEST_TIMEOUT) pnpm run -F e2e $(E2E_TEST_SCRIPT)

# Ensure the runtime sequencer deny-list exists (empty) before docker compose
# bind-mounts it. Gitignored; may be mutated at test time by withDenyListAddresses.
# Also drop any stale lockfile from a crashed previous run, otherwise every
# mutation in the next run would spin for 30s before timing out.
seed-deny-list:
		: > docker/config/lineth-besu-sequencer/deny-list.txt
		rm -f docker/config/lineth-besu-sequencer/deny-list.txt.lock || true

start-env: COMPOSE_PROFILES:=l1,l2
start-env: CLEAN_PREVIOUS_ENV:=true
start-env: COMPOSE_FILE:=docker/compose-tracing-v2.yml
start-env: L1_CONTRACT_VERSION:=8
start-env: SKIP_CONTRACTS_DEPLOYMENT:=false
start-env: SKIP_L1_L2_NODE_HEALTH_CHECK:=false
start-env: LINETH_PROTOCOL_CONTRACTS_ONLY:=false
start-env: LINETH_L1_CONTRACT_DEPLOYMENT_TARGET:=deploy-lineth-rollup-v$(L1_CONTRACT_VERSION)
# Repair permissions on any reused tree before creating directories, then make
# every bind-mounted host dir world-writable. Docker creates missing mount
# sources as root:root, and the root prover image can win the startup race with
# the uid-1000 coordinator; either leaves 0755 root-owned request directories
# that the coordinator cannot write to. If the host chmod fails on existing
# root-owned data, retry through the pinned cleanup container.
start-env:
	@if [ "$(CLEAN_PREVIOUS_ENV)" = "true" ]; then \
		$(MAKE) clean-environment; \
	else \
		echo "Starting stack reusing previous state"; \
	fi; \
	mkdir -p tmp/local; \
	chmod -R a+rwX tmp/local 2>/dev/null || \
		docker run --rm --network none --user 0:0 \
			--mount "type=bind,source=$(CURDIR)/tmp/local,target=/data" \
			$(CLEANUP_IMAGE) chmod -R a+rwX /data; \
	for pipeline in v3/execution v3/compression v3/aggregation v3/invalidity riscv/execution riscv/rollup riscv/aggregation; do \
		mkdir -p "tmp/local/prover/$$pipeline/requests" "tmp/local/prover/$$pipeline/responses" "tmp/local/prover/$$pipeline/requests-done"; \
	done; \
	mkdir -p tmp/local/prover-ray/guests tmp/local/traces/v2/conflated tmp/local/conflation-backtesting; \
	chmod -R a+rwX tmp/local 2>/dev/null || \
		docker run --rm --network none --user 0:0 \
			--mount "type=bind,source=$(CURDIR)/tmp/local,target=/data" \
			$(CLEANUP_IMAGE) chmod -R a+rwX /data; \

	$(MAKE) seed-deny-list; \
	COMPOSE_PROFILES=$(COMPOSE_PROFILES) docker compose -f $(COMPOSE_FILE) up -d; \
	poll=0; \
	while [ "$(SKIP_L1_L2_NODE_HEALTH_CHECK)" = "false" ] && \
			{ [ "$$(docker compose -f $(COMPOSE_FILE) ps -q l1-el-node | xargs -r docker inspect -f '{{.State.Health.Status}}')" != "healthy" ] || \
				[ "$$(docker compose -f $(COMPOSE_FILE) ps -q l1-cl-node | xargs -r docker inspect -f '{{.State.Health.Status}}')" != "healthy" ] || \
  			[ "$$(docker compose -f $(COMPOSE_FILE) ps -q sequencer | xargs -r docker inspect -f '{{.State.Health.Status}}')" != "healthy" ]; }; do \
  			poll=$$((poll + 1)); \
  			if [ $$poll -gt 150 ]; then \
  				echo "Timed out: l1-el-node, l1-cl-node and/or sequencer not healthy after 300s"; \
  				exit 1; \
  			fi; \
  			sleep 2; \
  			echo "Checking health status of: l1-el-node, l1-cl-node and l2 sequencer..."; \
  	done
	if [ "$(SKIP_CONTRACTS_DEPLOYMENT)" = "true" ]; then \
		echo "Skipping contracts deployment"; \
	else \
		echo "Deploying contracts (300s cap via perl alarm — GNU timeout is absent on macOS; same idiom as the retry target)"; \
		perl -e 'alarm shift; exec @ARGV' 300 $(MAKE) deploy-contracts L1_CONTRACT_VERSION=$(L1_CONTRACT_VERSION) LINETH_PROTOCOL_CONTRACTS_ONLY=$(LINETH_PROTOCOL_CONTRACTS_ONLY) LINETH_L1_CONTRACT_DEPLOYMENT_TARGET=$(LINETH_L1_CONTRACT_DEPLOYMENT_TARGET) || { echo "deploy-contracts timed out after 300s or failed"; exit 1; }; \
	fi

start-env-with-validium:
	$(MAKE) start-env L1_CONTRACT_VERSION=2 LINETH_COORDINATOR_DATA_AVAILABILITY=VALIDIUM LINETH_L1_CONTRACT_DEPLOYMENT_TARGET=deploy-validium

start-l1:
	$(MAKE) start-env COMPOSE_PROFILES:=l1 COMPOSE_FILE:=docker/compose-tracing-v2.yml SKIP_CONTRACTS_DEPLOYMENT:=true SKIP_L1_L2_NODE_HEALTH_CHECK:=true

start-l1-l2:
	$(MAKE) start-env COMPOSE_PROFILES:=l1,l2 COMPOSE_FILE:=docker/compose-tracing-v2.yml SKIP_CONTRACTS_DEPLOYMENT:=true SKIP_L1_L2_NODE_HEALTH_CHECK:=true

start-l2-blockchain-only:
	$(MAKE) start-env COMPOSE_PROFILES:=l2-bc COMPOSE_FILE:=docker/compose-tracing-v2.yml SKIP_CONTRACTS_DEPLOYMENT:=true SKIP_L1_L2_NODE_HEALTH_CHECK:=true

fresh-start-l2-blockchain-only:
	$(MAKE) clean-environment
	$(MAKE) start-l2-blockchain-only

##
## Creating new targets to avoid conflicts with existing targets
## Redundant targets above will cleanup once this gets merged
##
start-env-with-tracing-v2:
	$(MAKE) start-env COMPOSE_FILE=docker/compose-tracing-v2.yml LINETH_PROTOCOL_CONTRACTS_ONLY=true

## Run with tracing-v2 with partial prover
start-env-with-tracing-v2-partialprover:
	$(MAKE) start-env COMPOSE_FILE="docker/compose-tracing-v2.yml -f docker/compose-tracing-v2-partialprover-override.yml"

## Enable L2 geth node
start-env-with-tracing-v2-extra:
	$(MAKE) start-env COMPOSE_PROFILES:=l1,l2 COMPOSE_FILE:=docker/compose-tracing-v2-extra-extension.yml LINETH_PROTOCOL_CONTRACTS_ONLY=true LINETH_COORDINATOR_DISABLE_TYPE2_STATE_PROOF_PROVIDER=false LINETH_COORDINATOR_SIGNER_TYPE=web3signer

start-env-with-tracing-v2-ci:
	$(MAKE) start-env COMPOSE_FILE=docker/compose-tracing-v2-ci-extension.yml LINETH_COORDINATOR_DISABLE_TYPE2_STATE_PROOF_PROVIDER=false LINETH_COORDINATOR_SIGNER_TYPE=web3signer

## Start the tracing-v2 CI stack with a custom override compose file layered on top of the CI extension.
## Pass the override via OVERRIDE_COMPOSE_FILE (absolute, or relative to this directory)
start-env-with-tracing-v2-ci-override:
ifndef OVERRIDE_COMPOSE_FILE
	$(error OVERRIDE_COMPOSE_FILE is required. run: OVERRIDE_COMPOSE_FILE=<path-to-override.yml> make start-env-with-tracing-v2-ci-override)
endif
	$(MAKE) start-env COMPOSE_FILE="docker/compose-tracing-v2-ci-extension.yml -f $(OVERRIDE_COMPOSE_FILE)" LINETH_COORDINATOR_DISABLE_TYPE2_STATE_PROOF_PROVIDER=false LINETH_COORDINATOR_SIGNER_TYPE=web3signer

start-env-with-validium-and-tracing-v2-ci:
	$(MAKE) start-env-with-validium COMPOSE_FILE=docker/compose-tracing-v2-ci-extension.yml LINETH_COORDINATOR_DISABLE_TYPE2_STATE_PROOF_PROVIDER=false LINETH_COORDINATOR_SIGNER_TYPE=web3signer

start-env-with-staterecovery: COMPOSE_PROFILES:=l1,l2,staterecovery
start-env-with-staterecovery: L1_CONTRACT_VERSION:=6
start-env-with-staterecovery:
	$(MAKE) start-env COMPOSE_FILE=docker/compose-tracing-v2-staterecovery-extension.yml LINETH_PROTOCOL_CONTRACTS_ONLY=true L1_CONTRACT_VERSION=$(L1_CONTRACT_VERSION) COMPOSE_PROFILES=$(COMPOSE_PROFILES)

staterecovery-replay-from-block: L1_ROLLUP_CONTRACT_ADDRESS:=0xDc64a140Aa3E981100a9becA4E685f962f0cF6C9
staterecovery-replay-from-block: STATERECOVERY_OVERRIDE_START_BLOCK_NUMBER:=1
staterecovery-replay-from-block:
	docker compose -f docker/compose-tracing-v2-staterecovery-extension.yml down zkbesu-shomei-sr shomei-sr
	L1_ROLLUP_CONTRACT_ADDRESS=$(L1_ROLLUP_CONTRACT_ADDRESS) STATERECOVERY_OVERRIDE_START_BLOCK_NUMBER=$(STATERECOVERY_OVERRIDE_START_BLOCK_NUMBER) docker compose -f docker/compose-tracing-v2-staterecovery-extension.yml up zkbesu-shomei-sr shomei-sr -d

# Retries TARGET up to RETRY_LIMIT times, aborting each attempt after
# RETRY_TIMEOUT. Uses perl's alarm+exec instead of GNU coreutils `timeout`,
# which isn't installed by default on macOS. Optionally runs
# RETRY_CLEANUP_TARGET between failed attempts (e.g. to reset docker state).
retry: RETRY_LIMIT:=5
retry: RETRY_TIMEOUT:=10m
retry: RETRY_BACKOFF:=10s
retry:
	@if [ -z "$(TARGET)" ]; then \
		echo "Usage: make retry TARGET=<target> [RETRY_LIMIT=n] [RETRY_TIMEOUT=Xm] [RETRY_BACKOFF=Xs] [RETRY_CLEANUP_TARGET=<target>] [RETRY_DIAG_TARGET=<target>]"; \
		exit 1; \
	fi; \
	to_seconds() { \
		case "$$1" in \
			*h) echo $$(( $${1%h} * 3600 )) ;; \
			*m) echo $$(( $${1%m} * 60 )) ;; \
			*s) echo $${1%s} ;; \
			*) echo "$$1" ;; \
		esac; \
	}; \
	timeout_secs=$$(to_seconds $(RETRY_TIMEOUT)); \
	backoff_secs=$$(to_seconds $(RETRY_BACKOFF)); \
	attempt=1; \
	until perl -e 'alarm shift; exec @ARGV' $$timeout_secs $(MAKE) $(TARGET); do \
		if [ -n "$(RETRY_DIAG_TARGET)" ]; then \
			$(MAKE) $(RETRY_DIAG_TARGET) || true; \
		fi; \
		if [ $$attempt -ge $(RETRY_LIMIT) ]; then \
			echo "Retry limit ($(RETRY_LIMIT)) reached for target: $(TARGET)"; \
			exit 1; \
		fi; \
		echo "Attempt $$attempt of '$(TARGET)' failed. Retrying in $(RETRY_BACKOFF)..."; \
		if [ -n "$(RETRY_CLEANUP_TARGET)" ]; then \
			$(MAKE) $(RETRY_CLEANUP_TARGET) || true; \
		fi; \
		attempt=$$((attempt + 1)); \
		sleep $$backoff_secs; \
	done

## Prints container status and the logs of exited/unhealthy containers.
## Wire into `make retry` with RETRY_DIAG_TARGET so evidence is captured
## before RETRY_CLEANUP_TARGET tears the environment down.
diagnose-unhealthy-containers:
	@docker ps -a --format 'table {{.Names}}\t{{.Image}}\t{{.Status}}' || true
	@for id in $$(docker ps -aq); do \
		name=$$(docker inspect -f '{{.Name}}' $$id); \
		image=$$(docker inspect -f '{{.Config.Image}}' $$id); \
		status=$$(docker inspect -f '{{.State.Status}}{{if .State.Health}}/{{.State.Health.Status}}{{end}}' $$id); \
		case "$$status" in \
			exited*|*unhealthy*) \
				echo "===== $$name ($$image) $$status ====="; \
				docker logs --tail 80 $$id 2>&1 || true ;; \
		esac; \
	done

stop_pid:
		if [ -f $(PID_FILE) ]; then \
			kill `cat $(PID_FILE)`; \
			echo "Stopped process with PID `cat $(PID_FILE)`"; \
			rm $(PID_FILE); \
		else \
			echo "$(PID_FILE) does not exist. No process to stop."; \
		fi
