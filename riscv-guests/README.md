# RISC-V Guest Programs

This directory holds the RISC-V guest programs that target the Lineth ZKC interpreter. Each guest is a **self-contained Zig package** — its own `build.zig`, `build.zig.zon` (its dependencies), `Makefile` (its compile/test lifecycle) and `src/`. A thin top-level `Makefile` orchestrates them all, and shared build logic lives in `build_common/`. They share one Zig toolchain (`.zigversion`).

## Layout

```text
riscv-guests/
  .zigversion          Required Zig development version (shared by all guests)
  Makefile             Top-level orchestrator — fans compile/test/… out to every guest in GUESTS
  build_common/        Shared build helpers (+ the shared standalone-ELF link: start.s, linker_script.ld)
  lineth_zkvm_abi/     Shared library package: the zkVM C interface — the C headers (`include/`), their translation for the target (`zkvm_abi` module) and slice-based calls over them (`zkvm_calls` module)
  lineth_accelerators/ Shared library package: Lineth accelerator wrappers and the opt-in zkvm_* crypto providers, which define the symbols the headers declare
  guest_common/        Shared library package: generic SSZ primitives (`guest_common` module) and the cross-guest wire contracts with their SSZ codecs (`core_serde` module), with its own unit tests
  lineth_da/           Shared library package: data-availability building blocks (`lineth_da` module) — zstd dictionary decompression over upstream libzstd, the truncation of blocks, the 254-bit blob packing, the dataRollingHash, EIP-4844 blob verification and the verification of a DA stream against its chunks — with its own unit and reference tests
  lineth_recursion/    Shared library package: the recursive verification of a proof (`lineth_recursion` module) by the devmode system of verifier-ray, and the devmode prover (`devmode_prover` module) that builds proofs for tests
  l2_execution/        Vanilla EVM execution guest: build.zig + build.zig.zon + Makefile + src/ + test/ + tools/
  rollup/              Rollup guest: the rollup statement over conflations, DA chunks and l2-execution proofs: build.zig + build.zig.zon + Makefile + src/ + test/ + tools/
  rollup_aggregation/  Rollup-aggregation guest: the finalization statement over rollup proofs: build.zig + build.zig.zon + Makefile + src/ + test/ + tools/
```

Within a guest, `src/` holds **only the production code that ships in the rv64im object/ELF**. `src/root.zig` is the package module — one namespace per source file, which the files inside `src/` reach through relative imports — and `src/main.zig` is the guest entry point that exports `main`; the installed binary keeps the guest's own name (`evm_execution_guest`, `rollup_guest`). Host-only code lives beside it: unit tests and their helpers in `test/` (committed sample/test data in `test/testdata/`) and native programs in `tools/`. The split mirrors what `build.zig` builds: `build_common`'s `createPackageModule` and `addGuest` turn `src/` into the package module and the ELF; `zig build test` / `extended-vanilla` compile `test/` and `tools/` against the package module. (Automated tests read their EF fixtures from the shared copy described under Dependencies, not from committed data — `test/testdata/` is the manual ZkC-run samples, and for `rollup` its Linea mainnet block window.)

**Add a guest:** create `riscv-guests/<name>/` (its own `build.zig`, `build.zig.zon`, `Makefile`, `src/root.zig` + `src/main.zig` for production code, `test/` for host tests and `tools/` for host programs, depending on `../build_common`) (every directory with a `build.zig` is picked up by `make fmt` / `make fmt-check`), and append `<name>` to `GUESTS` in the top-level `Makefile`. `rollup` slots in this way — with its own dependencies and compile/lint sequence.

## Required Toolchain

- Zig `0.17.1`. Recorded in `.zigversion` and enforced by `build_common` (`requireZigVersion`).
- Go, for converting compiled ELFs into the JSON input consumed by the ZKC interpreter.
- `zkc` on `PATH`, for a guest's `exec` / `debug` / fixture targets.
- `curl`, `tar`, `mktemp` and `sha256sum` (or `shasum`), for fetching the EF zkevm fixtures.
- Optional: `riscv64-unknown-elf-objdump` for compile-time disassembly output.

Set `ZIG=/path/to/zig` when the required Zig binary is not first on `PATH`.

## Dependencies

Each guest pins its **own** external dependencies in its `build.zig.zon`. For `l2-execution`: **Zesu** (EVM/stateless execution). `lineth_accelerators` lists Zesu and the **`guest_crypto_ctt`** package (the Constantine staticlib backing secp256k1, BLS12-381, BN254, and KZG point evaluation; Constantine itself is a `lazy` dependency fetched by builds that use an archive) as `lazy` dependencies behind its `-Dzkvm-provide` option, so consumers that do not opt in never fetch or build them; it publishes the archive of its target as the named lazy path `zkvm_provide_archive`, which `build_common.HostCrypto` links into native tests and tools. `l2_execution`, `lineth_da` and `lineth_accelerators` pin the same Zesu commit, so the pin moves in all three at once. `rollup` takes the data-availability library (`lineth_da`) as a path dependency and builds its test-side modules with `-Dhost-tools`. Every guest also takes `../build_common` as a path dependency for the shared build helpers. `make fetch` pre-fetches a guest's Zig dependency tree; the EF zkevm fixtures below are fetched by `make fetch-zkevm-fixtures`.

The **execution-spec-tests `tests-zkevm` fixtures** live in one directory per machine that every checkout of any guest that includes [`build_common/zkevm_fixtures.mk`](build_common/zkevm_fixtures.mk) reads. [`build_common/zkevm_fixtures_pin.mk`](build_common/zkevm_fixtures_pin.mk) pins the release (URL and sha256), and the `fetch-zkevm-fixtures` target unpacks the release's `blockchain_tests/` into `ZKEVM_FIXTURES_DIR` (`$XDG_CACHE_HOME/lineth/zkevm-fixtures`, else `~/.cache/lineth/zkevm-fixtures`) once; while the directory's stamp matches the pinned sha256 the target is a no-op. A Zig dependency would be unpacked into the `zig-pkg/` of every package that declares it, repeating the whole release per package and per checkout. A guest's fixture-reading make targets depend on `fetch-zkevm-fixtures` and pass the directory as `-Dzkevm-fixtures=<dir>`; the corpus suites and reference steps exist only with that option, and `zig build test -Dhost-tools=true` alone runs every other suite.

## Crypto Backends

The host test and freestanding guest both use Zesu's `extern` crypto backend. Every required `zkvm_*` symbol is provided in-process: Zig `std.crypto` implements SHA-256 and P-256, the `guest_crypto_ctt` Constantine static library implements BLS12-381, BN254, and KZG point evaluation, secp256k1 ecrecover/verify come from a switchable backend (Constantine by default, or Zig `std.crypto`), Zesu supplies modexp/RIPEMD-160/BLAKE2f, and keccak uses either Zig `std.crypto` or the custom RISC-V opcode that the prover arithmetizes. The interface they implement is the C headers of `lineth_zkvm_abi`, whose `zkvm_abi` module is those headers translated for the target: every package takes `zkvm_abi` and `zkvm_calls` from `build_common.zkvmAbi(b, target)`, which takes the target alone, so one program holds one instance of each. The providers live in `lineth_accelerators` as the `zkvm_provide` module, and each provider is compiled against the translated declaration of its symbol (opt-in through `b.dependency("lineth_accelerators", .{ .@"zkvm-provide" = true })`, with `-Dkeccak-accel` and `-Dsecp256k1-backend` selecting the keccak and secp256k1 providers); its `guest_crypto` module holds the Zig bindings. `zkvm_provide` also owns the guest allocator behind the Constantine archive's C `malloc`/`free`: the guest installs its heap with `setAllocator`, and every allocation fails until it does; `initKzg` builds the KZG trusted-setup context from that heap on request, which a guest calls before its first input-dependent allocation.

## Development

From `riscv-guests/`, the top-level Makefile builds/tests **every** guest in `GUESTS`:

```bash
make compile ZIG=/path/to/zig   # build each guest's statically-linked rv64im ELF
make test    ZIG=/path/to/zig   # run each guest's native host tests
make clean   ZIG=/path/to/zig
make help
```

Work on a single guest by invoking its own Makefile directly:

```bash
make -C l2_execution compile ZIG=/path/to/zig
make -C l2_execution compile ZIG=/path/to/zig IN_ORIGIN=0x08800000   # override the input offset
```

`make -C l2_execution compile` builds the guest as a **statically-linked rv64im ELF** under `<guest>/zig-out/bin/` — the [zkvm-standards](https://github.com/eth-act/zkvm-standards/blob/main/standards/riscv-target/target.md) artifact ("Object Format: ELF, statically linked"). `make test` runs the native Zig unit tests through the same crypto providers.

### EVM fork of l2-execution

An l2-execution ELF executes one EVM fork, chosen at build time: Osaka by default, Amsterdam with `FORK=amsterdam` (`-Dfork=amsterdam` for `zig build`). Each fork is its own binary with its own Program ID, and a guest rejects a block of another fork.

```bash
make -C l2_execution compile ZIG=/path/to/zig                  # Osaka, under zig-out/
make -C l2_execution compile ZIG=/path/to/zig FORK=amsterdam   # Amsterdam, under zig-out/amsterdam/
```

The EF zkevm fixtures are Amsterdam blocks, so the suites that execute them (`test/corpus/`, `reference-test`, `reference-test-zkc`) build the Amsterdam guest. `make test` runs the other suites on the Osaka guest, then the `test/corpus/` suites on the Amsterdam one (`zig build test-corpus -Dfork=amsterdam`). `test/testdata/stateless_input.ssz` is an Osaka block, `stateless_input_amsterdam.ssz` and the `block_amsterdam_*.ssz` files are Amsterdam blocks. `block_osaka_mainnet_27434570_27434572.ssz` is three Linea mainnet Osaka blocks (180 transactions) with the `debug_executionWitness` of a Besu node, encoded by prover-ray's request encoder; the test executes them on the Osaka guest and checks the end block hash against mainnet's. `make test` also fetches all 150 blocks of that window (27434569–27434718, the rollup guest's Linea window) as one guest input, the asset of this repo's `testdata/linea-mainnet-osaka-27434569-27434718` release, checked against its sha256; the `test/mainnet/` suite executes it on the Osaka guest (`-Dmainnet-window=<file>`). The release also holds the witnesses the input was built from. `zig build refork-input -Dhost-tools=true -- <input.ssz> <output.ssz>` rewrites an input into one of the build's fork by executing its blocks again: that is how the Osaka sample was made from the Amsterdam one.

### Reference tests (full EF zkevm fixture suite)

l2-execution is the Rollup's extended guest, not a vanilla EVM-execution guest — the EF stateless-fixture suite is used as a reference test: it asserts the dummy-wrapped extended Amsterdam guest (`runL2Execution`) agrees with the fixture's own expected validity verdict on block validity (the reference-test corpus is the source of truth — no second, independently re-run implementation needed), so `reference-test` is a **per-guest target**, not an orchestrated one. The rollup guest's `make -C rollup test` also runs its `test/reference` suites over 12 curated blocks of the same corpus and a window of 150 Linea mainnet blocks (`rollup/test/testdata/`): they build valid rollup requests from them and assert acceptance and the rejection of tampered copies. The rollup-aggregation guest's `make -C rollup_aggregation test` aggregates three adjacent rollup requests built from the same Linea window, without the EF corpus. For l2-execution, `make test` is the fast single-fixture smoke test; the full suite:

```bash
make -C l2_execution reference-test ZIG=/path/to/zig
make -C l2_execution reference-test ZIG=/path/to/zig REFERENCE_ARGS="--fork Amsterdam"
make -C l2_execution reference-test ZIG=/path/to/zig REFERENCE_ARGS="--match bal_self_transfer"
make -C l2_execution reference-test ZIG=/path/to/zig REFERENCE_ARGS="--report-only"
```

The runner walks the `blockchain_tests/` tree of the shared fixtures directory (`-Dzkevm-fixtures`) and, for every block, wraps it into a dummy-filled extended input and checks the extended guest's validity verdict against the fixture's own expected `successful_validation` result — see [`extended_vanilla_runner.zig`](l2_execution/tools/extended_vanilla_runner.zig). The corpus walking/reporting is reusable ([`spec_runner.zig`](l2_execution/test/support/spec_runner.zig)); `extended_vanilla_runner.zig` supplies the only adapter that plugs into it today.

## Guest releases

Use the **RISC-V L2 Execution Guest Release**, **RISC-V Rollup Guest Release** or **RISC-V Rollup
Aggregation Guest Release** workflow in the GitHub Actions UI. Releases are independent, using
`releases/riscv-l2-execution/v<semver>`, `releases/riscv-rollup/v<semver>` and
`releases/riscv-rollup-aggregation/v<semver>` tags. On non-main branches, supply a release tag suffix. The
component changelogs track changes to the guest and its shared build inputs. The release manager
reviews the resulting draft by default; the pre-release option follows the normal component release
convention.

The workflow runs that guest's `make test` and `make compile` before creating the changelog commit
and tag. It checks out the tag to build and stage the released ELF. Reference tests run separately
and do not gate guest releases. The GitHub Release attaches the complete ELF as
`<guest>-v<version>-<program-id>.elf` (for example, `l2-execution-v0.0.1-<program-id>.elf`).
The Program ID is 64 lowercase hexadecimal characters with no `0x` in the filename. Its
notes give the `0x`-prefixed Program ID: **Keccak-256 of the complete uploaded ELF bytes** (not
SHA3-256). Published release assets are immutable; use a new tag for a changed binary. Coordinator
deployment and Program ID selection are handled separately.

To stage a release ELF locally, run `make release-asset GUEST=l2-execution RELEASE_VERSION=0.0.1`
(or use `GUEST=rollup` or `GUEST=rollup-aggregation`) from this directory. From inside a guest directory, use
`make release-asset RELEASE_VERSION=0.0.1`; the guest name is that directory's name with hyphens
in place of underscores. A release
version is required, and staging fails if it is missing. Each guest exposes the shared
`zig build program-id` step;
`-Drelease-dir=<path>` selects the asset directory. The staged ELF is named
`l2-execution-v0.0.1-<program-id>.elf`. The step hashes
the ELF produced by the Zig build graph using the pinned toolchain's Keccak implementation. Zig's
guest build defaults to accelerated Keccak; ordinary builds can opt out with `KECCAK_ACCEL=false` or
`-Dkeccak-accel=false`. Release staging uses the Zig build default.

Guest ELFs are not bundled in the prover-ray image: put the released `.elf` in prover-ray's guests
folder. The folder can hold several guests, e.g. both sides of a fork. The e2e stack, locally and in
CI, and the prover-ray release gate build the ELFs from the same commit with `make release-asset`
(`make install-deps` installs the toolchain), at version `0.0.0-dev`.

## Continuous Integration

Two workflows guard the guests.

[`riscv-guests-host-tests.yml`](../.github/workflows/riscv-guests-host-tests.yml) is the manual entry point for two sequential host-machine jobs:

- **Guest unit tests** — `make fmt-check` (`zig fmt --check` over every package's sources) plus the orchestrated `make test` (every guest in `GUESTS`).
- **EF reference-test guards (l2-execution)** — the l2-execution full EF fixture suite via `make reference-test` (fail-hard; ~2,900 files / ~23k blocks, minutes on a warm cache).

The integrated guest pipeline reuses the same test actions automatically on relevant PRs and `main` pushes. Reference-output-only changes run just the unit tests; full guest or interpreter changes run the unit and reference suites in parallel after the guest build.

[`riscv-guests-zkc-interpreter-run.yml`](../.github/workflows/riscv-guests-zkc-interpreter-run.yml) runs the complementary guest **under zkc**: it builds the l2-execution guest with the prover-accelerated keccak op (`KECCAK_ACCEL=true`) and executes it on the committed sample input via `make -C l2_execution exec ZKC_EXEC_FLAGS="--fast"` (the ELF → JSON → `zkc` path described below). Fast mode (`--fast`) skips tracing, which is not implemented yet — a far lighter path (tens of MB, seconds). It triggers on `riscv-guests/**` **and** the interpreter program + tooling it depends on under `arithmetization/` (the `main.zkc` program, the zkc stdlib, the keccak wrapper, and `elf_to_json`), and tracks the `zkc` `main` branch by default (override with the `zkc-ref` workflow input). This is a *runnability* gate — output-correctness over the full corpus is the host reference-test suite's job above. The same job runs the rollup guest on a generated sample request of one conflation in one blob (`make -C rollup zkc-smoke-external`) and requires the output it prints under zkc to equal, byte for byte, the output the native statement computes for that request. It does the same for the rollup-aggregation guest on its committed sample request of two rollup proofs (`make -C rollup_aggregation zkc-smoke-external`), against the committed output.

The shared host-test steps live in [`.github/actions/run-riscv-guests-host-tests`](../.github/actions/run-riscv-guests-host-tests/action.yml) and [`.github/actions/run-riscv-guests-reference-tests`](../.github/actions/run-riscv-guests-reference-tests/action.yml). Both compose [`.github/actions/setup-riscv-guests`](../.github/actions/setup-riscv-guests/action.yml), which installs the Zig version pinned in `.zigversion`, Nim, and LLVM for the Constantine build, with Zig package fetches, build artifacts and EF zkevm fixtures cached. The interpreter-run workflow reuses that setup and adds Go plus a `zkc` install.

## ZKC Interpreter Integration

Running a guest in the ZKC interpreter goes ELF → JSON → `zkc`. `make -C l2_execution compile` produces the statically-linked ELF (entry stub + rv64im memory layout from `build_common`'s `installGuestElf`, shared by all guests); the ELF→JSON conversion + `zkc` invocation are owned by [`arithmetization/src/test/Makefile`](../arithmetization/src/test/Makefile) (single source of truth). A guest's `exec`/`debug` build the ELF and **delegate** the run there:

```bash
make -C l2_execution debug INPUT=path/to/input.ssz
make -C l2_execution exec INPUT=path/to/input.ssz
```

These need `zkc` and `go` on `PATH`. The interpreter loads a finished ELF — `elf_to_json` reads its `PT_LOAD` segments + entry point — so there is no relocatable-`.o` step (a `.o` is not statically linked, and the interpreter does not perform a final link). `exec` forwards `ZKC_EXEC_FLAGS` to `zkc exec`; pass `ZKC_EXEC_FLAGS="--fast"` to skip tracing — what CI uses while the interpreter's trace path is unimplemented.

## Guest Packages

Each guest folder is a complete package: its own dependencies (`build.zig.zon`), compile/test logic (`build.zig`), lifecycle (`Makefile`), production source (`src/`), host-only test code (`test/`) and host programs (`tools/`). Shared build helpers are factored into `build_common/`; the toolchain pin (`.zigversion`) is shared at this level.

- `lineth_da/`: the data-availability library package: zstd dictionary decompression, the truncation of blocks, the 254-bit blob packing, the dataRollingHash, EIP-4844 blob verification and the verification of a DA stream against its chunks. See `lineth_da/README.md`.
- `lineth_recursion/`: the recursive verification of a proof by the devmode system of `verifier-ray`, and the devmode prover the tests of its consumers build their proofs with.
- `l2_execution/`: the Rollup's extended l2-execution guest. See `l2_execution/README.md`.
- `rollup/`: the rollup guest: block truncation, DA stream verification, recursion and chain checks, and the rollup public inputs. See `rollup/README.md`.
- `rollup_aggregation/`: the rollup-aggregation guest: recursive verification of the rollup proofs of a finalization range, their tiling and continuity, and the finalization public inputs. See `rollup_aggregation/README.md`.
```
