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
# install-deps puts Zig and Nim here; exported for the scripts and sub-makes that recipes run.
export PATH := $(HOME)/.local/bin:$(PATH)

# Every directory holding a build.zig is a Zig package, so a new package is formatted without
# touching this file.
PACKAGES := $(patsubst %/build.zig,%,$(wildcard */build.zig))
FMT_EXCLUDES := $(foreach p,$(PACKAGES),--exclude $(p)/zig-pkg --exclude $(p)/zig-out --exclude $(p)/.zig-cache)

.PHONY: compile test fetch clean fmt fmt-check help install-constantine-deps install-deps release-check release-asset docker-artifacts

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

# Installs what the native guest build is missing (see scripts/install-deps.sh); STEPS picks steps.
install-deps:
	@$(CURDIR)/scripts/install-deps.sh $(STEPS)

# release-asset in Docker (see Dockerfile), used by the prover-ray release gate.
DOCKER ?= docker
OUT ?= $(RELEASE_DIR)
docker-artifacts:
	@test -n "$(GUEST)" || { echo "GUEST is required (e.g. GUEST=l2-execution)" >&2; exit 1; }
	$(DOCKER) buildx build --platform linux/amd64 --target artifacts \
		--build-arg GUEST="$(GUEST)" \
		--build-arg RELEASE_VERSION="$(or $(RELEASE_VERSION),0.0.0-dev)" \
		--output type=local,dest="$(abspath $(OUT))" \
		$(CURDIR)

# Toolchain for the freestanding Constantine build: Nim, nimble, and LLVM clang. CI and the
# guest_crypto_ctt build name this target.
install-constantine-deps:
	@$(CURDIR)/scripts/install-deps.sh constantine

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
	@echo "  make install-deps                # install whatever the native guest build is missing"
	@echo "  make docker-artifacts GUEST=l2-execution [RELEASE_VERSION=x] [OUT=dir]"
	@echo "                   # build the guest ELF in Docker, named for prover-ray's guests folder"
	@echo ""
