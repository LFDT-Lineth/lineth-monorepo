.PHONY: release-asset

RELEASE_DIR ?= $(MAKEFILE_DIR)../release-assets
RELEASE_GUEST := $(subst _,-,$(notdir $(patsubst %/,%,$(MAKEFILE_DIR))))
# A guest may set RELEASE_ZIG_FLAGS, the build options of its release ELF, and RELEASE_FORK, the EVM
# fork that ELF executes, which the release notes name.
RELEASE_ZIG_FLAGS ?=
RELEASE_FORK ?=

release-asset:
	@set -eu; \
	: "$${RELEASE_VERSION:?RELEASE_VERSION is required for release-asset}"; \
	$(ZIG) build program-id $(ZIG_BUILD_FLAGS) $(RELEASE_ZIG_FLAGS) -Drelease-dir="$(abspath $(RELEASE_DIR))" -Dprogram-id-file="$(MAKEFILE_DIR)zig-out/program-id" -Drelease-guest="$(RELEASE_GUEST)" -Drelease-version="$(RELEASE_VERSION)" --summary none; \
	id=$$(cat "$(MAKEFILE_DIR)zig-out/program-id"); \
	filename=$$(cat "$(MAKEFILE_DIR)zig-out/program-id.asset"); \
	echo "Program ID: 0x$$id"; \
	if [ -n "$(RELEASE_FORK)" ]; then echo "EVM fork: $(RELEASE_FORK)"; fi; \
	if [ -n "$${GITHUB_OUTPUT:-}" ]; then \
		printf 'program_id=%s\nasset=%s/%s\nfilename=%s\nfork=%s\n' "$$id" "$(abspath $(RELEASE_DIR))" "$$filename" "$$filename" "$(RELEASE_FORK)" >> "$$GITHUB_OUTPUT"; \
	fi
