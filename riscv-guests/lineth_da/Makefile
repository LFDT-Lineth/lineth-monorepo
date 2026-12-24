# lineth_da package — self-contained lifecycle.
#
# This folder is its own Zig package (build.zig + build.zig.zon). The riscv-guests/ top-level
# Makefile fans `compile`/`test`/`fetch`/`clean` out to this file. The package is a library that
# the guests build for their target; `test` runs its native unit and reference tests and builds and
# checks the shared libraries of its host layer.

.PHONY: fetch fetch-host test clean compile host-lib host-lib-check host-lib-asset host-lib-bundle

MAKEFILE_DIR := $(dir $(abspath $(lastword $(MAKEFILE_LIST))))

ZIG ?= zig

BUILD_CACHE_DIR ?= $(MAKEFILE_DIR).zig-cache
ZIG_BUILD_FLAGS ?= --cache-dir $(BUILD_CACHE_DIR) --summary all
# The native tests: they fetch the reference vectors and build the host crypto providers.
ZIG_HOST_FLAGS ?= -Dhost-tools=true
ZIG_FIXTURES_FLAGS ?= -Dzkevm-fixtures="$(ZKEVM_FIXTURES_DIR)"
# NOTE: `zig build --fetch` fetches the dependency tree and exits without building or running, so
# pre-fetching is the dedicated `fetch` and `fetch-host` targets alone; `fetch-host` adds the lazy
# dependencies of the native tests.
ZIG_FETCH_FLAGS ?=

fetch:
	$(ZIG) build $(ZIG_BUILD_FLAGS) --fetch

fetch-host:
	$(ZIG) build $(ZIG_BUILD_FLAGS) $(ZIG_HOST_FLAGS) --fetch=all

include $(MAKEFILE_DIR)../build_common/zkevm_fixtures.mk

test: fetch-host fetch-zkevm-fixtures host-lib host-lib-check
	$(ZIG) build test $(ZIG_BUILD_FLAGS) $(ZIG_HOST_FLAGS) $(ZIG_FIXTURES_FLAGS) $(ZIG_FETCH_FLAGS)

clean:
	rm -rf $(MAKEFILE_DIR)zig-out/
	rm -rf $(BUILD_CACHE_DIR)

# Dependency check of the package build; the fan-out calls this uniformly on every GUESTS entry.
compile:
	$(ZIG) build $(ZIG_BUILD_FLAGS) $(ZIG_FETCH_FLAGS)

# The shared libraries of the host layer, for the machine that builds them: zig-out/lib/liblineth_da.so
# and liblineth_da_decompressor.so (.dylib on macOS), and their headers in zig-out/include.
host-lib: fetch-host
	$(ZIG) build host-lib $(ZIG_BUILD_FLAGS) $(ZIG_HOST_FLAGS) $(ZIG_FETCH_FLAGS)

# The libraries of the host layer, each with the prefix of the functions it exports.
HOST_LIBS := lineth_da lineth_da_decompressor
HOST_LIB_PREFIX_lineth_da := lineth_da_
HOST_LIB_PREFIX_lineth_da_decompressor := lineth_da_decompress
# Zig links a Mach-O library without an export list. The macOS `lineth_da` also exports the `zkvm_*`
# providers and the Nim runtime symbols of the Constantine archive; `lineth_da_decompressor` exports
# its functions and the two symbols of the linker.
HOST_LIB_MACOS_EXPORTS_lineth_da_decompressor := ^(_lineth_da_decompress.*|___dso_handle|__mh_dylib_header)$$

# The newest glibc the Linux libraries may require.
HOST_LIB_GLIBC_MAX := 2.39
HOST_LIB_CHECK_DEPS := $(if $(filter Linux Darwin,$(shell uname -s)),host-lib)

# A Linux library exports the functions of its prefix alone and runs on the glibc of the oldest
# system that loads it. A macOS library holds libzstd, whose visibility the build sets, out of its
# exports, and exports what its macOS pattern matches. Other systems have nothing to check.
host-lib-check: $(HOST_LIB_CHECK_DEPS)
	@set -eu; \
	system=$$(uname -s); \
	case "$$system" in Linux|Darwin) ;; *) echo "host-lib-check: skipped on $$system"; exit 0 ;; esac; \
	check() { \
		name="$$1"; prefix="$$2"; macos_exports="$$3"; \
		if [ "$$system" = Linux ]; then \
			lib="$(MAKEFILE_DIR)zig-out/lib/lib$$name.so"; \
			foreign=$$(nm -D --defined-only "$$lib" | awk '{ print $$3 }' | grep -v "^$$prefix" || true); \
		else \
			lib="$(MAKEFILE_DIR)zig-out/lib/lib$$name.dylib"; \
			symbols=$$(nm -gU "$$lib" | awk '{ print $$3 }'); \
			foreign=$$(printf '%s\n' "$$symbols" | grep -E '^_(ZSTD|FSE|HUF|XXH|HIST|ERR)_' || true); \
			if [ -n "$$macos_exports" ]; then foreign="$$foreign$$(printf '%s\n' "$$symbols" | grep -Ev "$$macos_exports" || true)"; fi; \
		fi; \
		if [ -n "$$foreign" ]; then echo "host-lib-check: unexpected exported symbols of $$name:" >&2; echo "$$foreign" >&2; exit 1; fi; \
		if [ "$$system" != Linux ]; then echo "host-lib-check: $$name exports no libzstd symbols"; return; fi; \
		newest=$$(objdump -T "$$lib" | grep -o 'GLIBC_[0-9][0-9.]*' | sed 's/^GLIBC_//' | sort -V | tail -n 1); \
		if [ -n "$$newest" ] && [ "$$(printf '%s\n%s\n' "$$newest" "$(HOST_LIB_GLIBC_MAX)" | sort -V | tail -n 1)" != "$(HOST_LIB_GLIBC_MAX)" ]; then \
			echo "host-lib-check: $$name needs GLIBC_$$newest, newer than GLIBC_$(HOST_LIB_GLIBC_MAX)" >&2; exit 1; \
		fi; \
		echo "host-lib-check: $$name exports $${prefix}* only, newest glibc symbol $${newest:-none}"; \
	}; \
	$(foreach lib,$(HOST_LIBS),check $(lib) '$(HOST_LIB_PREFIX_$(lib))' '$(HOST_LIB_MACOS_EXPORTS_$(lib))';)

# The libraries of this machine, named for the release in RELEASE_DIR:
# <library>_v<RELEASE_VERSION>_<os>_<arch>.<so|dylib>.
RELEASE_VERSION ?=
RELEASE_DIR ?=

ifneq ($(filter host-lib-asset host-lib-bundle,$(MAKECMDGOALS)),)
ifeq ($(RELEASE_VERSION),)
$(error RELEASE_VERSION is required)
endif
ifeq ($(RELEASE_DIR),)
$(error RELEASE_DIR is required)
endif
endif

host-lib-asset: host-lib
	@set -eu; \
	printf '%s\n' "$(RELEASE_VERSION)" | grep -Eq '^[0-9]+\.[0-9]+\.[0-9]+([-+][0-9A-Za-z.-]+)?$$' || \
		{ echo "host-lib-asset: RELEASE_VERSION must be a semver without a leading v, got $(RELEASE_VERSION)" >&2; exit 1; }; \
	case "$$(uname -s)-$$(uname -m)" in \
		Linux-x86_64) platform=linux_x86_64; extension=so ;; \
		Linux-aarch64|Linux-arm64) platform=linux_arm64; extension=so ;; \
		Darwin-arm64) platform=darwin_arm64; extension=dylib ;; \
		*) echo "host-lib-asset: unsupported platform $$(uname -s)-$$(uname -m)" >&2; exit 1 ;; \
	esac; \
	mkdir -p "$(RELEASE_DIR)"; \
	for name in $(HOST_LIBS); do \
		library="$${name}_v$(RELEASE_VERSION)_$$platform.$$extension"; \
		cp "$(MAKEFILE_DIR)zig-out/lib/lib$$name.$$extension" "$(RELEASE_DIR)/$$library"; \
		echo "host-lib-asset: $(RELEASE_DIR)/$$library"; \
	done

# One release archive per library in RELEASE_DIR, which holds the libraries of every platform: the
# library's name with dashes, then -libs-v<RELEASE_VERSION>.zip (lineth-da-libs-v<RELEASE_VERSION>.zip
# for lineth_da), with the library of the three platforms, the dictionaries and the licenses of
# LICENSE_DIR at its top level.
LICENSE_DIR ?= $(MAKEFILE_DIR)../..
HOST_LIB_PLATFORMS := linux_x86_64.so linux_arm64.so darwin_arm64.dylib

host-lib-bundle:
	@set -eu; \
	dir="$(abspath $(RELEASE_DIR))"; license_dir="$(abspath $(LICENSE_DIR))"; \
	dictionaries=$$(ls "$(MAKEFILE_DIR)dictionaries"/*.bin 2>/dev/null || true); \
	[ -n "$$dictionaries" ] || { echo "host-lib-bundle: no dictionary in $(MAKEFILE_DIR)dictionaries" >&2; exit 1; }; \
	for license in LICENSE-APACHE LICENSE-MIT; do \
		[ -f "$$license_dir/$$license" ] || { echo "host-lib-bundle: $$license_dir/$$license is missing" >&2; exit 1; }; \
	done; \
	sha256() { if command -v sha256sum >/dev/null 2>&1; then sha256sum "$$1"; else shasum -a 256 "$$1"; fi | cut -c1-64; }; \
	notes=""; \
	for d in $$dictionaries; do \
		sum=$$(sha256 "$$d"); \
		[ "$${#sum}" -eq 64 ] || { echo "host-lib-bundle: no sha256 of $$d" >&2; exit 1; }; \
		notes="$$notes$$(basename "$$d") $$sum; "; \
	done; \
	assets=""; bundles=""; \
	for name in $(HOST_LIBS); do \
		archive="$$(printf '%s' "$$name" | tr _ -)-libs"; \
		files=""; \
		for platform in $(HOST_LIB_PLATFORMS); do \
			library="$${name}_v$(RELEASE_VERSION)_$$platform"; \
			[ -f "$$dir/$$library" ] || { echo "host-lib-bundle: $$dir/$$library is missing" >&2; exit 1; }; \
			files="$$files $$dir/$$library"; \
		done; \
		filename="$$archive-v$(RELEASE_VERSION).zip"; \
		rm -f "$$dir/$$filename"; \
		zip -q -X -j "$$dir/$$filename" $$files $$dictionaries "$$license_dir/LICENSE-APACHE" "$$license_dir/LICENSE-MIT"; \
		echo "host-lib-bundle: $$dir/$$filename (dictionaries: $$notes)"; \
		assets="$$assets $$dir/$$filename"; \
		bundles="$$bundles$${bundles:+, }\`$$filename\`"; \
	done; \
	if [ -n "$${GITHUB_OUTPUT:-}" ]; then \
		{ \
			printf 'assets<<LINETH_DA_ASSETS_EOF\n'; \
			for asset in $$assets; do printf '%s\n' "$$asset"; done; \
			printf 'LINETH_DA_ASSETS_EOF\n'; \
			printf 'bundles=%s\ndictionaries=%s\n' "$$bundles" "$$notes"; \
		} >> "$$GITHUB_OUTPUT"; \
	fi
