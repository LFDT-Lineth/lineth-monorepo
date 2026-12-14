# l2-execution guest — self-contained lifecycle.
#
# This folder is its own Zig package (build.zig + build.zig.zon). The riscv-guests/ top-level
# Makefile fans `compile`/`test`/`fetch`/`clean` out to this file for every guest; guest-specific
# targets (reference-test, the ZKC fixture-exec/fixture-debug below) live here, not in the
# orchestrator.
#
# Scope split: building + host-testing is proving-system-AGNOSTIC and lives here (`compile` links the
# statically-linked rv64im ELF — the zkvm-standards artifact — via build_common). Only the ZKC run
# itself (ELF->JSON via elf_to_json, then zkc) is owned by
# arithmetization/src/test/Makefile; fixture-exec/fixture-debug build that ELF and hand it over.

.PHONY: fetch fetch-host fetch-mainnet-window test reference-test reference-test-zkc zkc-smoke-exec zkc-smoke-external zkc-smoke-trace zkc-smoke-trace-external link-zkevm-fixtures clean compile exec debug require-input require-elf

MAKEFILE_DIR := $(dir $(abspath $(lastword $(MAKEFILE_LIST))))

# The arithmetization test Makefile defines ZKC run (elf-to-json and zkc exec)
ARITHMETIZATION_TESTING_MAKEFILE ?= $(MAKEFILE_DIR)../../arithmetization/src/test/Makefile

ZIG ?= zig

BUILD_CACHE_DIR ?= $(MAKEFILE_DIR).zig-cache
ZIG_BUILD_FLAGS ?= --cache-dir $(BUILD_CACHE_DIR) --summary all
ZIG_HOST_FLAGS ?= -Dhost-tools=true
# NOTE: `zig build --fetch` fetches the dependency tree and EXITS without building or running, so it
# must NOT be passed to build/test targets. Pre-fetching is the dedicated `fetch` target.
ZIG_FETCH_FLAGS ?=

# EVM fork the guest executes: osaka (the build default) or amsterdam. The default fork installs
# into zig-out/, another one into zig-out/<fork>/.
FORK ?= osaka
ZIG_OUT := $(MAKEFILE_DIR)zig-out$(if $(filter-out osaka,$(FORK)),/$(FORK))
ZIG_FORK_FLAGS ?= -Dfork=$(FORK) --prefix $(ZIG_OUT)
# The Amsterdam guest, which the EF zkevm corpus is filled for.
ZIG_AMSTERDAM_FLAGS ?= -Dfork=amsterdam --prefix $(MAKEFILE_DIR)zig-out/amsterdam


# Name and ELF generated of the guest program (@TODO: check if we need that)
NAME     := evm_execution_guest
BIN      := $(ZIG_OUT)/bin/$(NAME)

# The release ELF executes FORK.
RELEASE_ZIG_FLAGS := -Dfork=$(FORK)
RELEASE_FORK := $(FORK)

include $(MAKEFILE_DIR)../build_common/release.mk
include $(MAKEFILE_DIR)../build_common/zkevm_fixtures.mk

ZIG_FIXTURES_FLAGS ?= -Dzkevm-fixtures="$(ZKEVM_FIXTURES_DIR)"

# Linea mainnet Osaka blocks 27434569-27434718 as one guest input, the asset of this repo's
# testdata/linea-mainnet-osaka-27434569-27434718 release: fetched once per machine into MAINNET_WINDOW,
# checked against its sha256, and run by the test/mainnet suites.
MAINNET_WINDOW_URL    := https://github.com/LFDT-Lineth/lineth-monorepo/releases/download/testdata/linea-mainnet-osaka-27434569-27434718/linea_mainnet_osaka_27434569_27434718.ssz
MAINNET_WINDOW_SHA256 := 0b6752299d15776fd19d4fc8d2533b5ac1173ac6fb1994d52f6c5266da543e52
MAINNET_WINDOW        ?= $(or $(XDG_CACHE_HOME),$(HOME)/.cache)/lineth/linea_mainnet_osaka_27434569_27434718.ssz
ZIG_MAINNET_FLAGS     ?= -Dmainnet-window="$(MAINNET_WINDOW)"

# Sample fixture input used by exec/debug / zkc-smoke-*: one empty block of FORK.
INPUT    ?= $(MAKEFILE_DIR)test/testdata/stateless_input$(if $(filter-out osaka,$(FORK)),_$(FORK)).ssz

# Flags forwarded to `zkc exec` by exec / zkc-smoke-exec. Quiet (no per-instruction printf) is zkc's
# default unless -v/-vv/-vvv raise verbosity.
ZKC_EXEC_FLAGS ?=

# Flags forwarded to `zkc trace` by trace / zkc-smoke-trace.
ZKC_TRACE_FLAGS ?= --stats

# Symlink to ZKEVM_FIXTURES_DIR at a fixed path, for external runners.
ZKEVM_FIXTURES_LINK ?= /tmp/execution-specs-json-fixtures/fixtures

# If true, generates an objdump of the generated ELF for debugging purposes
OBJDUMP     ?= false

# The output the native runner computes for INPUT, which the guest has to print under zkc.
EXPECTED_OUTPUT ?= $(ZIG_OUT)/zkc-smoke.expected.ssz
NATIVE_RUNNER   := $(ZIG_OUT)/bin/l2_execution_runner

# Runs ELF under zkc on INPUT and compares its output with EXPECTED_OUTPUT byte for byte.
# $(1) = zkc makefile target (elf-exec or elf-trace)
# $(2) = flags for that zkc run
define zkc-smoke-run
	$(ZIG) build install-runner $(ZIG_BUILD_FLAGS) $(ZIG_HOST_FLAGS) $(ZIG_FORK_FLAGS) $(ZIG_FETCH_FLAGS)
	$(NATIVE_RUNNER) "$(abspath $(INPUT))" --ssz > "$(EXPECTED_OUTPUT)"
	$(ZIG) build zkc-smoke $(ZIG_BUILD_FLAGS) $(ZIG_HOST_FLAGS) $(ZIG_FORK_FLAGS) $(ZIG_FETCH_FLAGS) -- \
		--elf "$(abspath $(ELF))" \
		--input "$(abspath $(INPUT))" \
		--expected "$(abspath $(EXPECTED_OUTPUT))" \
		--makefile "$(abspath $(ARITHMETIZATION_TESTING_MAKEFILE))" \
		--zkc-target "$(1)" \
		$(if $(2),--zkc-flags "$(2)")
endef

# ── Proving-system-agnostic guest lifecycle ─────────────────────────────────
fetch:
	$(ZIG) build $(ZIG_BUILD_FLAGS) --fetch

fetch-host:
	$(ZIG) build $(ZIG_BUILD_FLAGS) $(ZIG_HOST_FLAGS) --fetch=all

# Every suite on the default guest with the mainnet window, then every suite on the Amsterdam guest
# with the EF corpus suites.
test: fetch-host fetch-zkevm-fixtures fetch-mainnet-window
	$(ZIG) build test $(ZIG_BUILD_FLAGS) $(ZIG_HOST_FLAGS) $(ZIG_MAINNET_FLAGS) $(ZIG_FETCH_FLAGS)
	$(ZIG) build test $(ZIG_BUILD_FLAGS) $(ZIG_HOST_FLAGS) $(ZIG_AMSTERDAM_FLAGS) $(ZIG_FIXTURES_FLAGS) $(ZIG_FETCH_FLAGS)

fetch-mainnet-window:
	@set -eu; \
	file="$(MAINNET_WINDOW)"; sha="$(MAINNET_WINDOW_SHA256)"; \
	sha256() { if command -v sha256sum >/dev/null 2>&1; then s=$$(sha256sum "$$1"); else s=$$(shasum -a 256 "$$1"); fi; echo "$${s%% *}"; }; \
	if [ -f "$$file" ] && [ "$$(sha256 "$$file")" = "$$sha" ]; then exit 0; fi; \
	mkdir -p "$$(dirname "$$file")"; \
	tmp=$$(mktemp "$$file.XXXXXX"); trap 'rm -f "$$tmp"' EXIT; \
	echo "Fetching the Linea mainnet window into $$file"; \
	curl --fail --location --silent --show-error --connect-timeout 30 --retry 3 --output "$$tmp" "$(MAINNET_WINDOW_URL)"; \
	got=$$(sha256 "$$tmp"); \
	if [ "$$got" != "$$sha" ]; then \
		echo "sha256 mismatch for $(MAINNET_WINDOW_URL): expected $$sha, got $$got" >&2; exit 1; \
	fi; \
	chmod 644 "$$tmp"; \
	mv "$$tmp" "$$file"

# Permanent reference-test guard for the Amsterdam guest, run against the EF zkevm corpus on the
# host (see extended_vanilla_runner.zig): asserts the dummy-wrapped extended guest (runL2Execution,
# delegating per-block execution to execution.executeStatelessInputWithLogs) agrees with the EF
# fixture's own expected validity verdict, cheaply on the host instead of compiling to riscv64 and
# executing the real guest ELF via ZkC. Scoped to --fork Amsterdam to keep runtime bounded; narrow
# further with REFERENCE_ARGS.
REFERENCE_ARGS ?= --fork Amsterdam
reference-test: fetch-host fetch-zkevm-fixtures
	$(ZIG) build extended-vanilla $(ZIG_BUILD_FLAGS) $(ZIG_HOST_FLAGS) $(ZIG_AMSTERDAM_FLAGS) $(ZIG_FIXTURES_FLAGS) $(ZIG_FETCH_FLAGS) -- $(REFERENCE_ARGS)

# ZkC twin of reference-test: the corpus logic lives in tools/zkc_reference_runner.zig, which runs
# each block through the guest ELF under zkc (ELF->JSON->zkc exec) instead of in-process. Needs zkc
# and go on PATH (like exec/debug). ZKC_EXEC_FLAGS picks the `zkc exec` backend. Minutes per heavy
# block; use it to prove the real ELF agrees with the corpus.
reference-test-zkc: fetch-host fetch-zkevm-fixtures
	$(ZIG) build reference-test-zkc $(ZIG_BUILD_FLAGS) $(ZIG_HOST_FLAGS) $(ZIG_AMSTERDAM_FLAGS) $(ZIG_FIXTURES_FLAGS) $(ZIG_FETCH_FLAGS) -- $(REFERENCE_ARGS) $(if $(ZKC_EXEC_FLAGS),--zkc-flags "$(ZKC_EXEC_FLAGS)")

# Build the local guest ELF, then compare it through the prebuilt-ELF smoke target.
zkc-smoke-exec: require-input compile
	$(MAKE) zkc-smoke-external ELF="$(BIN)" INPUT="$(INPUT)" ZKC_EXEC_FLAGS="$(ZKC_EXEC_FLAGS)"

# Smoke a prebuilt production ELF under ZkC and compare its output with the native runner's.
ELF ?=
zkc-smoke-external: require-input require-elf fetch-host
	$(call zkc-smoke-run,elf-exec,$(ZKC_EXEC_FLAGS))

# The same comparison over a traced run of the local guest ELF.
zkc-smoke-trace: require-input compile fetch-host
	$(MAKE) zkc-smoke-trace-external ELF="$(BIN)" INPUT="$(INPUT)" ZKC_TRACE_FLAGS="$(ZKC_TRACE_FLAGS)"

zkc-smoke-trace-external: require-input require-elf
	$(call zkc-smoke-run,elf-trace,$(ZKC_TRACE_FLAGS))

link-zkevm-fixtures: fetch-zkevm-fixtures
	mkdir -p "$(dir $(ZKEVM_FIXTURES_LINK))"
	rm -rf "$(ZKEVM_FIXTURES_LINK)"
	ln -s "$(abspath $(ZKEVM_FIXTURES_DIR))" "$(ZKEVM_FIXTURES_LINK)"

clean:
	rm -rf $(MAKEFILE_DIR)zig-out/
	rm -rf $(BUILD_CACHE_DIR)

compile:
	$(ZIG) build $(ZIG_BUILD_FLAGS) $(ZIG_FORK_FLAGS) $(ZIG_FETCH_FLAGS) $(if $(KECCAK_ACCEL),-Dkeccak-accel=$(KECCAK_ACCEL)) $(if $(SECP256K1_BACKEND),-Dsecp256k1-backend=$(SECP256K1_BACKEND))
	@if command -v riscv64-unknown-elf-objdump >/dev/null 2>&1; then \
		if [ "$(OBJDUMP)" = "true" ]; then \
			echo "\nDisassembling $(BIN)"; \
			LANG=C riscv64-unknown-elf-objdump -D -s --line-numbers $(BIN) > $(BIN).objdump; \
		fi \
	else \
		echo "\nSkipping objdump: riscv64-unknown-elf-objdump is not on PATH"; \
	fi

# Fail early on a missing/empty INPUT instead of building then erroring in the converter.
require-input:
	@[ -n "$(INPUT)" ] && [ -f "$(INPUT)" ] || { echo "INPUT not found: '$(INPUT)' (set INPUT=path/to/input.ssz)"; exit 1; }

require-elf:
	@[ -n "$(ELF)" ] && [ -f "$(ELF)" ] || { echo "ELF not found: '$(ELF)' (set ELF=path/to/evm_execution_guest)"; exit 1; }

exec: require-input compile
	$(MAKE) -f $(ARITHMETIZATION_TESTING_MAKEFILE) elf-exec BIN_EXT="$(BIN)" IN_BYTES="@$(INPUT)" ZKC_EXEC_FLAGS="$(ZKC_EXEC_FLAGS)"

trace: require-input compile
	$(MAKE) -f $(ARITHMETIZATION_TESTING_MAKEFILE) elf-trace BIN_EXT="$(BIN)" IN_BYTES="@$(INPUT)" ZKC_TRACE_FLAGS="$(ZKC_TRACE_FLAGS)"

debug: require-input compile
	$(MAKE) -f $(ARITHMETIZATION_TESTING_MAKEFILE) elf-debug BIN_EXT="$(BIN)" IN_BYTES="@$(INPUT)" ZKC_EXEC_FLAGS="$(ZKC_EXEC_FLAGS)"
