## [unreleased]

### 🚀 Features

- *(riscv-guest)* L2 execution guest rollup (#3783)
- *(riscv-guest)* Rollup guest program stub with shared SSZ package (#3894)
- *(riscv-guest)* Adding fallback precompile implementations (#3931)
- *(riscv-guest)* RiscV guests release workflow (#4102)
- *(riscv-guest)* Setting up the release workflow (#4119)
- *(riscv-guest)* Changing the output of the guest program to include the plain PI + its hash (#4092)
- *(riscv-guest)* Refactoring to enable further Rollup GP development (#4342)
- *(riscv-guest)* Refactoring for the Aggregation guest program (#4630)
- *(riscv-guest)* Zkvm accel refactoring (#4670)
- *(riscv-guest)* Upgrade Zig to 0.17.1 (#4675)
- *(riscv-guest, e2e)* Make Osaka the default fork of the RISC-V stack (#4715)
- *(riscv-guest, blob-libs)* Adjusted compressor settings. Single fr… (#4833)
- *(riscv-guest)* Increasing the heap size in the linker script (#4883)

### 🐛 Bug Fixes

- *(misc, riscv-guest, prover, coordinator)* Changing the spec to allow zero rolling hash and message number for the L2 Message Service (#4314)
- *(riscv-guest)* Renaming the kebab-case dirs to sneak case, which is more conventional in Zig world (#4320)
- *(riscv-guest)* Build script refactoring. Introducing a convention … (#4347)
- *(riscv-guest, misc, prover-ray)* Riscv guest/shared zkevm fixtures (#4368)
- *(riscv-guest)* Zesu update with some small breaking change (#4586)
- *(riscv-guest)* Hash address lists as abi.encodePacked(address[]) (#4615)
- *(riscv-guest)* Generate the devmode system before staging the release ELF (#4669)

### 🚜 Refactor

- *(coordinator, prover-ray, riscv-guest)* Rename the DA carry-over fields to match DaStreamPosition (#4556)
- *(jvm-libs, coordinator, riscv-guest)* Share the FFM plumbing of the lineth_da binding, share the DA segment, chunk layout and C ABI conventions (#4793)

### ⚙️ Miscellaneous Tasks

- *(misc)* Rollup zstd kzg clarifications (#3854)
## [0.1.0-rc1] - 2026-12-01

### 🚀 Features

- *(riscv-guest)* L2 execution guest rollup (#3783)
- *(riscv-guest)* Rollup guest program stub with shared SSZ package (#3894)
- *(riscv-guest)* Adding fallback precompile implementations (#3931)
- *(riscv-guest)* RiscV guests release workflow (#4102)
- *(riscv-guest)* Setting up the release workflow (#4119)
- *(riscv-guest)* Changing the output of the guest program to include the plain PI + its hash (#4092)
- *(riscv-guest)* Refactoring to enable further Rollup GP development (#4342)
- *(docker,misc)* [**breaking**] Harden Dockerfiles — non-root users, digest pinning, re-enable KICS (#4471)
- *(riscv-guest)* Refactoring for the Aggregation guest program (#4630)
- *(riscv-guest)* Zkvm accel refactoring (#4670)

### 🐛 Bug Fixes

- *(misc, riscv-guest, prover, coordinator)* Changing the spec to allow zero rolling hash and message number for the L2 Message Service (#4314)
- *(riscv-guest)* Renaming the kebab-case dirs to sneak case, which is more conventional in Zig world (#4320)
- *(riscv-guest)* Build script refactoring. Introducing a convention … (#4347)
- *(riscv-guest, misc, prover-ray)* Riscv guest/shared zkevm fixtures (#4368)
- *(riscv-guest)* Zesu update with some small breaking change (#4586)
- *(riscv-guest)* Hash address lists as abi.encodePacked(address[]) (#4615)
- *(riscv-guest)* Generate the devmode system before staging the release ELF (#4669)

### 🚜 Refactor

- *(coordinator, prover-ray, riscv-guest)* Rename the DA carry-over fields to match DaStreamPosition (#4556)

### ⚙️ Miscellaneous Tasks

- *(misc)* Rollup zstd kzg clarifications (#3854)
## [0.1.0-rc1] - 2026-11-30

### 🚀 Features

- *(riscv-guest)* L2 execution guest rollup (#3783)
- *(riscv-guest)* Rollup guest program stub with shared SSZ package (#3894)
- *(riscv-guest)* Adding fallback precompile implementations (#3931)
- *(riscv-guest)* RiscV guests release workflow (#4102)
- *(riscv-guest)* Setting up the release workflow (#4119)
- *(riscv-guest)* Changing the output of the guest program to include the plain PI + its hash (#4092)
- *(riscv-guest)* Refactoring to enable further Rollup GP development (#4342)
- *(docker,misc)* [**breaking**] Harden Dockerfiles — non-root users, digest pinning, re-enable KICS (#4471)
- *(riscv-guest)* Refactoring for the Aggregation guest program (#4630)

### 🐛 Bug Fixes

- *(misc, riscv-guest, prover, coordinator)* Changing the spec to allow zero rolling hash and message number for the L2 Message Service (#4314)
- *(riscv-guest)* Renaming the kebab-case dirs to sneak case, which is more conventional in Zig world (#4320)
- *(riscv-guest)* Build script refactoring. Introducing a convention … (#4347)
- *(riscv-guest, misc, prover-ray)* Riscv guest/shared zkevm fixtures (#4368)
- *(riscv-guest)* Zesu update with some small breaking change (#4586)
- *(riscv-guest)* Hash address lists as abi.encodePacked(address[]) (#4615)

### 🚜 Refactor

- *(coordinator, prover-ray, riscv-guest)* Rename the DA carry-over fields to match DaStreamPosition (#4556)

### ⚙️ Miscellaneous Tasks

- *(misc)* Rollup zstd kzg clarifications (#3854)
## [0.1.0--rc1] - 2026-11-30

### 🚀 Features

- *(riscv-guest)* L2 execution guest rollup (#3783)
- *(riscv-guest)* Rollup guest program stub with shared SSZ package (#3894)
- *(riscv-guest)* Adding fallback precompile implementations (#3931)
- *(riscv-guest)* RiscV guests release workflow (#4102)
- *(riscv-guest)* Setting up the release workflow (#4119)
- *(riscv-guest)* Changing the output of the guest program to include the plain PI + its hash (#4092)
- *(riscv-guest)* Refactoring to enable further Rollup GP development (#4342)
- *(docker,misc)* [**breaking**] Harden Dockerfiles — non-root users, digest pinning, re-enable KICS (#4471)
- *(riscv-guest)* Refactoring for the Aggregation guest program (#4630)

### 🐛 Bug Fixes

- *(misc, riscv-guest, prover, coordinator)* Changing the spec to allow zero rolling hash and message number for the L2 Message Service (#4314)
- *(riscv-guest)* Renaming the kebab-case dirs to sneak case, which is more conventional in Zig world (#4320)
- *(riscv-guest)* Build script refactoring. Introducing a convention … (#4347)
- *(riscv-guest, misc, prover-ray)* Riscv guest/shared zkevm fixtures (#4368)
- *(riscv-guest)* Zesu update with some small breaking change (#4586)
- *(riscv-guest)* Hash address lists as abi.encodePacked(address[]) (#4615)

### 🚜 Refactor

- *(coordinator, prover-ray, riscv-guest)* Rename the DA carry-over fields to match DaStreamPosition (#4556)

### ⚙️ Miscellaneous Tasks

- *(misc)* Rollup zstd kzg clarifications (#3854)
