## [unreleased]

### ⚙️ Miscellaneous Tasks

- *(docker,misc)* Rename linea to lineth in local stack config names (#4784)
## [2.0.0] - 2026-11-30

### 🚀 Features

- *(docker,misc)* [**breaking**] Harden Dockerfiles — non-root users, digest pinning, re-enable KICS (#4471)

### ⚡ Performance

- *(prover)* Remove heap allocations from native Poseidon2 MDHasher (#4574)

### ⚙️ Miscellaneous Tasks

- *(deps)* Bump the go_modules group across 1 directory with 2 updates (#4258)
- *(misc)* Ship license files and metadata in all published artifacts (#4336)
## [1.0.8] - 2026-10-26

### 🐛 Bug Fixes

- *(prover)* Handle zero modulus in MODEXP (#4307)

### ⚙️ Miscellaneous Tasks

- *(misc)* Update copyright holder to Consensys Incorporated (#4244)
## [1.0.7] - 2026-10-05

### 🐛 Bug Fixes

- *(prover)* Segment MODEXP_LARGE by whole instances in limitless (#4127)
## [1.0.6] - 2026-09-02

### 🐛 Bug Fixes

- *(prover)* Fix the bitdecompose.go by removing IsPackedLimbNotZero (#3475)
- *(prover)* Bind aggregation's initial state root to the parent shnarf via in-circuit opening (#3542)
- *(prover)* Fix broken loop boundary in csDecomposedLimbs (#3474)
- *(prover)* Restore EIP-155 chain ID when decoding legacy transactions (#3782)
- *(prover)* Empty-codehash check (#3913)

### 🚜 Refactor

- *(prover)* Remove redundant and unsafe utility functions (#3273)

### ⚙️ Miscellaneous Tasks

- *(deps)* Bump golang.org/x/net (#3500)
- *(prover)* Rename Linea to Lineth in prover (#3709)
- *(misc)* Docker image build streamlining (#3790)
## [1.0.5] - 2026-06-30

### 🐛 Bug Fixes

- *(prover)* Reserve a padding row in the state-manager modules (#3470)
## [1.0.4] - 2026-06-29

### 🐛 Bug Fixes

- *(prover)* Bit-decompose limbs by absolute row, not compact position (#3464)
- *(prover)* Filter accumulator-summary state-summary inclusions (#3465)
## [1.0.3] - 2026-06-29

### 🐛 Bug Fixes

- *(prover)* Bump BLOCKHASH module limit from 2048 to 4096 (#3426)
- *(prover)* Resolve data race in limitless prover (#3442)
- *(prover)* Index-out-of-range panic in merkle proof verification (#3453)
## [1.0.2] - 2026-06-18

### ⚙️ Miscellaneous Tasks

- Update gnark to a3ad59ad083caac7691cba84a497d4d7c1759d2a (#3402)
## [1.0.1] - 2026-06-18

### 🐛 Bug Fixes

- *(coordinator, jvm-libs, e2e, state-recovery, prover, docker, misc)* Remove state manager request version (#3099)
- *(ci)* Provide correct path to rlp_blocks.bin (#3125)
- *(prover)* Update rlp_blocks.bin path in shnarf_calculator tests (#3129)
- *(prover)* Stronger soundness binding for euclidean division and crumb decomposition (#2910)
- *(prover)* Valid-nonce-ftx (#3179)
- *(prover)* L2 Messages (#3195)
- *(prover)* Incorporate `isAllowedCircuitID` into aggregation FPI (#3194)
- *(prover)* Invalidity prover bug fixes (#3138)
- *(prover)* Post small-fields constraints (#2845)
- *(prover)* Populate isAllowedCircuitID in aggregation response (#3381)

### 🚜 Refactor

- *(misc)* Rename Linea to Lineth across documentation and codebase (#3316)
- *(prover-ray)* Export logderivativesum internals for verifier-ray codegen (#3354)

### ⚡ Performance

- *(prover)* Limitless prover performance optimization (#3362)

### ⚙️ Miscellaneous Tasks

- Update gnark (#3089)
- Update to latest gnark and gnark-crypto (#3142)
- Update gnark dependency (#3215)
- *(ci)* Migrate amd64 runners to gha-lfdt-lineth-ss scale sets (#3280)
## [1.1.0-devnet] - 2026-06-08

### 🚀 Features

- *(prover)* Add chain config sanity check for invalidity proofs (#3174)

### 🐛 Bug Fixes

- *(coordinator, jvm-libs, e2e, state-recovery, prover, docker, misc)* Remove state manager request version (#3099)
- *(ci)* Provide correct path to rlp_blocks.bin (#3125)
- *(prover)* Update rlp_blocks.bin path in shnarf_calculator tests (#3129)
- *(prover)* Remove global overwrite in FullZKEVMWithSuite  (#3114)
- *(prover)* Populate CongloVK and VKMerkleRoot in invalidity limitless circuit (#3150)
- *(prover)* Valid-nonce-ftx (#3182)
- *(prover)* Make MAX_L2_LOGS configurable via traces_limits BLOCK_L2_L1_LOGS (#3285)
- *(prover)* Stronger soundness binding for euclidean division and crumb decomposition (#2910)
- *(prover)* Valid-nonce-ftx (#3179)
- *(prover)* L2 Messages (#3195)
- *(prover)* Incorporate `isAllowedCircuitID` into aggregation FPI (#3194)
- Failing invalidity tests

### ⚙️ Miscellaneous Tasks

- Update gnark (#3089)
- Update to latest gnark and gnark-crypto (#3142)
- Update gnark dependency (#3215)
- *(ci)* Migrate amd64 runners to gha-lfdt-lineth-ss scale sets (#3280)
