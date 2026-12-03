# RISC-V guest programs — top-level orchestrator.
#
# Each guest under riscv-guests/ is a self-contained Zig package with its own build.zig,
# build.zig.zon (its dependencies) and Makefile (its compile/test/lint lifecycle). Shared build
# helpers live in build_common/. This Makefile is deliberately guest-agnostic: it just fans the
# common lifecycle out to every guest listed in GUESTS.
#
# Add a guest: create riscv-guests/<name>/ (build.zig + build.zig.zon + Makefile + src) and append
# <name> to GUESTS. Only targets that every guest implements are fanned out here; guest-specific
# targets (e.g. l2-execution's EF spec-test, ZKC exec/debug) live in that guest's own Makefile and
# run directly: `make -C <name> spec-test`.
#
# guest_common, lineth_da and lineth_recursion aren't guest programs themselves (no release ELF to
# link, just shared Zig packages other guests consume as path dependencies — the same role
# lineth_accelerators plays) but are listed here anyway so their own unit tests run as part of
# `make test`.

GUESTS ?= guest_common lineth_da lineth_recursion l2_execution rollup rollup_aggregation
ZIG    ?= zig

# Every directory holding a build.zig is a Zig package, so a new package is formatted without
# touching this file.
PACKAGES := $(patsubst %/build.zig,%,$(wildcard */build.zig))
FMT_EXCLUDES := $(foreach p,$(PACKAGES),--exclude $(p)/zig-pkg --exclude $(p)/zig-out --exclude $(p)/.zig-cache)

.PHONY: compile test fetch clean fmt fmt-check help install-constantine-deps install-zig install-deps release-check release-asset docker-artifacts

# Each common target fans out to every guest's own Makefile.
compile test fetch clean:
	@for g in $(GUESTS); do \
		echo "==> make $@ ($$g)"; \
		$(MAKE) -C $$g $@ ZIG="$(ZIG)" || exit $$?; \
	done

# Each guest stages its own ELF using the shared Zig build step. GUEST is the release name
# (e.g. l2-execution); the guest's directory spells the same name in snake_case.
RELEASE_DIR ?= $(CURDIR)/release-assets
GUEST_DIR = $(subst -,_,$(GUEST))
release-check:
	$(MAKE) -C $(GUEST_DIR) test ZIG="$(ZIG)"
	$(MAKE) -C $(GUEST_DIR) compile ZIG="$(ZIG)"

release-asset:
	$(MAKE) -C $(GUEST_DIR) release-asset RELEASE_DIR="$(abspath $(RELEASE_DIR))" ZIG="$(ZIG)" RELEASE_VERSION="$(RELEASE_VERSION)"

# sha256 of zig-<arch>-<os>-<.zigversion>.tar.xz (minisign-verified); update with .zigversion.
ZIG_LINUX_X64_SHA256 := 3581863e3cbcfd0fce0efc682ce7e9e93da96668a977791d356a26d2a7e9b17a
ZIG_LINUX_ARM64_SHA256 := a1546d5646eb184437918d6635ca6b762a0e889eac09cef720ee7a1ed3fe7795
ZIG_MACOS_ARM64_SHA256 := 75f1bc7a1e9852f17ec9a0c1895f767c4ec56d46bc8a834920eece1d0359dd8d
ZIG_MACOS_X64_SHA256 := 9af07b20319fbd0c92ee46ad23e81d6a782b1aaea2cfb8dcbff35f1d2c7ddbb7

# Installs the pinned Zig into ~/.local and links ~/.local/bin/zig to it.
install-zig:
	@set -eu; \
	version=$$(cat "$(CURDIR)/.zigversion"); \
	case "$$(uname -s)-$$(uname -m)" in \
		Linux-x86_64) host=x86_64-linux; sha=$(ZIG_LINUX_X64_SHA256) ;; \
		Linux-aarch64) host=aarch64-linux; sha=$(ZIG_LINUX_ARM64_SHA256) ;; \
		Darwin-arm64) host=aarch64-macos; sha=$(ZIG_MACOS_ARM64_SHA256) ;; \
		Darwin-x86_64) host=x86_64-macos; sha=$(ZIG_MACOS_X64_SHA256) ;; \
		*) echo "unsupported host for Zig: $$(uname -sm)" >&2; exit 1 ;; \
	esac; \
	name="zig-$$host-$$version"; \
	tmp=$$(mktemp -d); trap 'rm -rf "$$tmp"' EXIT; \
	curl --fail --location --silent --show-error "https://ziglang.org/download/$$version/$$name.tar.xz" -o "$$tmp/zig.tar.xz"; \
	if command -v sha256sum >/dev/null 2>&1; then got=$$(sha256sum "$$tmp/zig.tar.xz"); \
	else got=$$(shasum -a 256 "$$tmp/zig.tar.xz"); fi; \
	[ "$${got%% *}" = "$$sha" ] || { echo "sha256 mismatch for $$name.tar.xz" >&2; exit 1; }; \
	mkdir -p "$$HOME/.local/share" "$$HOME/.local/bin"; \
	rm -rf "$$HOME/.local/share/$$name"; \
	tar -xJf "$$tmp/zig.tar.xz" -C "$$HOME/.local/share"; \
	ln -sfn "$$HOME/.local/share/$$name/zig" "$$HOME/.local/bin/zig"; \
	echo "Installed Zig $$version: $$HOME/.local/bin/zig"

# Installs what the native guest build is missing: the pinned Zig, Nim and LLVM, and Go.
install-deps:
	@set -eu; \
	export PATH="$$HOME/.local/bin:$$PATH"; \
	if [ "$$(zig version 2>/dev/null || true)" != "$$(cat "$(CURDIR)/.zigversion")" ]; then \
		$(MAKE) --no-print-directory install-zig; \
	fi; \
	if ! command -v nim >/dev/null || ! command -v nimble >/dev/null || \
		! { command -v llvm-ar >/dev/null || [ -x /opt/homebrew/opt/llvm/bin/llvm-ar ]; }; then \
		$(MAKE) --no-print-directory install-constantine-deps; \
	fi; \
	if ! command -v go >/dev/null; then \
		if [ "$$(uname -s)" = Darwin ]; then brew install go; \
		else echo "Go not found: install it from https://go.dev/dl" >&2; exit 1; fi; \
	fi

# release-asset in Docker (see Dockerfile), used by prover-ray CI and e2e.
DOCKER ?= docker
OUT ?= $(RELEASE_DIR)
docker-artifacts:
	@test -n "$(GUEST)" || { echo "GUEST is required (e.g. GUEST=l2-execution)" >&2; exit 1; }
	$(DOCKER) buildx build --platform linux/amd64 --target artifacts \
		--build-arg ZIG_VERSION="$$(cat $(CURDIR)/.zigversion)" \
		--build-arg ZIG_SHA256="$(ZIG_LINUX_X64_SHA256)" \
		--build-arg GUEST="$(GUEST)" \
		--build-arg RELEASE_VERSION="$(or $(RELEASE_VERSION),0.0.0-dev)" \
		--output type=local,dest="$(abspath $(OUT))" \
		$(CURDIR)

NIM_VERSION := 2.2.10
CHOOSENIM_VERSION := 0.8.16
CHOOSENIM_LINUX_X64_SHA256 := 1034e03564b3e5b5321646f9ce290cc4d3cdff0cf0e9b523d43f0db8b9a45c74
# The sha256 values of the Nim tarballs are the contents of the published nim-lang.org .sha256 files.
NIM_LINUX_ARM64_SHA256 := cd86a6e2bcbf029c4870aa51df5c0169345dbf9959889112fd15d403c13ae33a
NIM_MACOSX_ARM64_SHA256 := 9a3b012d0680d11d6163dd2f145470b090c1045f5e634f42daf119bea1cb2b5e
NIM_MACOSX_X64_SHA256 := 35df59b9bbe9f5dfcdf40a82b41037e6ac499e2ec0be6688cd3dd0e55c8bc851

# Toolchain for the freestanding Constantine build: Nim, nimble, and LLVM clang.
install-constantine-deps:
	@set -eu; \
	mkdir -p "$$HOME/.local/bin"; \
	tmp=$$(mktemp -d); trap 'rm -rf "$$tmp"' EXIT; \
	install_nim_tarball() { \
		tarball="nim-$(NIM_VERSION)-$$1.tar.xz"; \
		nim_home="$$HOME/.local/nim-$(NIM_VERSION)"; \
		curl --fail --location --silent --show-error \
			"https://nim-lang.org/download/$$tarball" -o "$$tmp/$$tarball"; \
		if command -v sha256sum >/dev/null 2>&1; then got=$$(sha256sum "$$tmp/$$tarball"); \
		else got=$$(shasum -a 256 "$$tmp/$$tarball"); fi; \
		got=$${got%% *}; \
		[ "$$got" = "$$2" ] || { echo "sha256 mismatch for $$tarball: expected $$2, got $$got" >&2; exit 1; }; \
		rm -rf "$$nim_home"; mkdir -p "$$nim_home"; \
		tar -xJf "$$tmp/$$tarball" --strip-components=1 -C "$$nim_home"; \
		ln -sf "$$nim_home/bin/nim" "$$HOME/.local/bin/nim"; \
		ln -sf "$$nim_home/bin/nimble" "$$HOME/.local/bin/nimble"; \
	}; \
	if [ "$$(uname -s)" = "Darwin" ]; then \
		command -v brew >/dev/null 2>&1 || { echo "Homebrew not found: https://brew.sh"; exit 1; }; \
		brew list llvm >/dev/null 2>&1 || brew install llvm; \
		export PATH="$$(brew --prefix llvm)/bin:$$PATH"; \
		case "$$(uname -m)" in \
			arm64) install_nim_tarball macosx_arm64 "$(NIM_MACOSX_ARM64_SHA256)" ;; \
			x86_64) install_nim_tarball macosx_x64 "$(NIM_MACOSX_X64_SHA256)" ;; \
			*) echo "unsupported architecture for nim: $$(uname -m)" >&2; exit 1 ;; \
		esac; \
	else \
		sudo=$$(command -v sudo >/dev/null 2>&1 && echo sudo || echo ""); \
		$$sudo apt-get update -qq; \
		$$sudo apt-get install -y --no-install-recommends build-essential ca-certificates clang curl git llvm xz-utils; \
		case "$$(uname -m)" in \
			x86_64|amd64) \
				choosenim="choosenim-$(CHOOSENIM_VERSION)_linux_amd64"; \
				curl --fail --location --silent --show-error \
					"https://github.com/nim-lang/choosenim/releases/download/v$(CHOOSENIM_VERSION)/$$choosenim" \
					-o "$$tmp/$$choosenim"; \
				printf '%s  %s\n' "$(CHOOSENIM_LINUX_X64_SHA256)" "$$tmp/$$choosenim" | sha256sum --check --status; \
				install -m 0755 "$$tmp/$$choosenim" "$$HOME/.local/bin/choosenim"; \
				"$$HOME/.local/bin/choosenim" $(NIM_VERSION) -y \
					--choosenimDir:"$$HOME/.choosenim" --nimbleDir:"$$HOME/.local"; \
				;; \
			aarch64|arm64) install_nim_tarball linux_arm64 "$(NIM_LINUX_ARM64_SHA256)" ;; \
			*) echo "unsupported architecture for nim: $$(uname -m)" >&2; exit 1 ;; \
		esac; \
	fi; \
	export PATH="$$HOME/.local/bin:$$PATH"; \
	command -v nim >/dev/null; command -v nimble >/dev/null; command -v llvm-ar >/dev/null; \
	nim_version=$$(nim --version | sed -n '1s/.*Version \([0-9][0-9.]*\).*/\1/p'); \
	if [ "$$nim_version" != "$(NIM_VERSION)" ]; then \
		echo "Nim $(NIM_VERSION) required, found $$nim_version" >&2; exit 1; \
	fi

# Formatting reads sources only: `zig fmt` covers every package (guests and the non-guest
# build_common, lineth_zkvm_abi, lineth_accelerators, guest_crypto_ctt) without configuring any build. `fmt` rewrites
# in place; `fmt-check` only verifies — the same gate CI runs.
fmt:
	$(ZIG) fmt $(FMT_EXCLUDES) $(PACKAGES)

fmt-check:
	$(ZIG) fmt --check $(FMT_EXCLUDES) $(PACKAGES)

help:
	@echo "riscv-guests — builds every guest in GUESTS=\"$(GUESTS)\""
	@echo ""
	@echo "  make compile     # build each guest's statically-linked rv64im ELF"
	@echo "  make test        # run each guest's native host tests"
	@echo "  make fetch       # pre-fetch each guest's Zig dependencies"
	@echo "  make clean       # remove each guest's zig-out/ and .zig-cache/"
	@echo "  make fmt         # format every package's Zig sources in place (zig fmt)"
	@echo "  make fmt-check   # verify formatting without writing (the CI gate)"
	@echo "  make install-constantine-deps    # install nim/nimble/clang for the guest_crypto_ctt build"
	@echo "  make install-zig # install the pinned Zig into ~/.local"
	@echo "  make install-deps                # install whatever the native guest build is missing"
	@echo "  make docker-artifacts GUEST=l2-execution [RELEASE_VERSION=x] [OUT=dir]"
	@echo "                   # build the guest ELF in Docker, named for prover-ray's guests folder"
	@echo ""
