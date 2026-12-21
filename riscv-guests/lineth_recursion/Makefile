# lineth_recursion package — self-contained lifecycle.
#
# This folder is its own Zig package (build.zig + build.zig.zon). The riscv-guests/ top-level
# Makefile fans `compile`/`test`/`fetch`/`clean` out to this file. The package is a library that
# the guests build for their target; `test` runs its native tests, which build and run
# verifier-ray's devmode prover with `go`.

.PHONY: fetch test clean compile devmode-system

MAKEFILE_DIR := $(dir $(abspath $(lastword $(MAKEFILE_LIST))))

ZIG ?= zig

BUILD_CACHE_DIR ?= $(MAKEFILE_DIR).zig-cache
ZIG_BUILD_FLAGS ?= --cache-dir $(BUILD_CACHE_DIR) --summary all
# The native tests: they build the devmode prover.
ZIG_HOST_FLAGS ?= -Dhost-tools=true
ZIG_FETCH_FLAGS ?=
VERIFIER_SYSTEM ?=
VERIFIER_SYSTEM_FLAGS := $(if $(VERIFIER_SYSTEM),-Dverifier-system="$(abspath $(VERIFIER_SYSTEM))")
DEVMODE_SYSTEM_DEP := $(if $(VERIFIER_SYSTEM),,devmode-system)

# The system of the recursive verifier: verifier-ray's devmode system when VERIFIER_SYSTEM is
# unset, or the caller-supplied generated Zig verifier system file.
VERIFIER_RAY_DIR := $(MAKEFILE_DIR)../../verifier-ray
# Always refresh via verifier-ray; the generator skips rewriting unchanged files
# so Zig builds stay cached, while Go's build cache tracks all transitive inputs.
devmode-system:
	$(MAKE) -C $(VERIFIER_RAY_DIR) devmode-system ZIG="$(ZIG)"

fetch: $(DEVMODE_SYSTEM_DEP)
	$(ZIG) build $(ZIG_BUILD_FLAGS) $(ZIG_HOST_FLAGS) $(VERIFIER_SYSTEM_FLAGS) --fetch=all

test: $(DEVMODE_SYSTEM_DEP)
	$(ZIG) build test $(ZIG_BUILD_FLAGS) $(ZIG_HOST_FLAGS) $(VERIFIER_SYSTEM_FLAGS) $(ZIG_FETCH_FLAGS)

clean:
	rm -rf $(MAKEFILE_DIR)zig-out/
	rm -rf $(BUILD_CACHE_DIR)

# Dependency check of the package build; the fan-out calls this uniformly on every GUESTS entry.
compile: $(DEVMODE_SYSTEM_DEP)
	$(ZIG) build $(ZIG_BUILD_FLAGS) $(VERIFIER_SYSTEM_FLAGS) $(ZIG_FETCH_FLAGS)
