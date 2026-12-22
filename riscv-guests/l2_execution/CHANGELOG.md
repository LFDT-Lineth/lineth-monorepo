## [unreleased]

### 🚀 Features

- *(riscv-guest)* Zkvm accel refactoring (#4670)
- *(riscv-guest)* Upgrade Zig to 0.17.1 (#4675)
- *(riscv-guest, e2e)* Make Osaka the default fork of the RISC-V stack (#4715)
- *(riscv-guest)* Increasing the heap size in the linker script (#4883)

### 🐛 Bug Fixes

- *(riscv-guest)* Hash address lists as abi.encodePacked(address[]) (#4615)
## [0.1.0] - 2026-11-27

### 🚀 Features

- *(riscv-guest)* L2 execution guest rollup (#3783)
- *(riscv-guest)* Rollup guest program stub with shared SSZ package (#3894)
- *(riscv-guest)* Adding fallback precompile implementations (#3931)
- *(riscv-guest)* RiscV guests release workflow (#4102)
- *(riscv-guest)* Setting up the release workflow (#4119)
- *(riscv-guest)* Refactoring to enable further Rollup GP development (#4342)
- *(docker,misc)* [**breaking**] Harden Dockerfiles — non-root users, digest pinning, re-enable KICS (#4471)
- *(riscv-guest)* Refactoring for the Aggregation guest program (#4630)

### 🐛 Bug Fixes

- *(riscv-guest)* Renaming the kebab-case dirs to sneak case, which is more conventional in Zig world (#4320)
- *(riscv-guest)* Added a build option to choose between crypto backe… (#4293)
- *(riscv-guest)* Build script refactoring. Introducing a convention … (#4347)
- *(riscv-guest, misc, prover-ray)* Riscv guest/shared zkevm fixtures (#4368)
- *(riscv-guest)* Zesu update with some small breaking change (#4586)

### 🚜 Refactor

- *(coordinator, prover-ray, riscv-guest)* Rename the DA carry-over fields to match DaStreamPosition (#4556)
## [0.1.0-debug] - 2026-10-05

### 🚀 Features

- *(riscv-guest)* L2 execution guest rollup (#3783)
- *(riscv-guest)* L2 exec guest coverage test harness (#3784)
- *(riscv-guest)* Rollup guest program stub with shared SSZ package (#3894)
- *(riscv-guest)* Added a makefile target to run reference tests wit… (#3906)
- *(riscv-guest)* Adding fallback precompile implementations (#3931)
- *(riscv-guest)* RiscV guests release workflow
- *(riscv-guest)* RiscV guests release workflow (#4102)

### 🐛 Bug Fixes

- *(riscv-guest)* Fixing the write_output usage (#3909)
- *(riscv-guest)* Rename parentProcessedFtxNumber to parentFtxNumber (#4011)
- *(riscv-guest)* Changed the default for the keccak accelerator
- *(riscv-guest)* Creating the release output dir before outputting the release artifact
- *(riscv-guest)* Flushing the changelog
- *(riscv-guest)* Added version and guest program to the name
- *(riscv-guest)* Rolling back the changelog

### ⚙️ Miscellaneous Tasks

- *(riscv-guest)* More tests (#3785)
- *(riscv-guest)* Error codes and their coverage (#3786)
- *(riscv-guest)* More coverage for the multi block case. Added an … (#3795)
