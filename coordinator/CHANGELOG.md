## [3.6.1] - 2026-12-29

### ⚙️ Miscellaneous Tasks

- *(coordinator)* Refactor smart contract client interfaces (#4893)
- *(coordinator)* Rename the module blob-submitter to l1-submitter (#4917)
## [3.6.0] - 2026-12-18

### 🚀 Features

- *(coordinator)* Add a rollup blocks limit and make the l2-executions section optional (#4862)
- *(coordinator)* Fixed validium finalized state provider and gas price caps metric transition (#4845)

### 🐛 Bug Fixes

- *(coordinator)* Log a stopped RISC-V stage once and check rollup proofs with isProofAlreadyDone (#4791)

### 🚜 Refactor

- *(jvm-libs, coordinator, riscv-guest)* Share the FFM plumbing of the lineth_da binding, share the DA segment, chunk layout and C ABI conventions (#4793)
## [3.5.0] - 2026-12-17

### 🚀 Features

- *(coordinator)* Count uncompressed block RLP bytes in the rollup data limit (#4795)
- *(coordinator)* Add the conflation.l2-executions section for RISC-V batches (#4809)
- *(coordinator)* Wire v2 submitters with L1RelayingAppOrchestrator (#4789)
- *(coordinator)* Add uncompressed data, gas and tx count limits for RISC-V batches (#4810)

### 🐛 Bug Fixes

- *(coordinator)* Seal the last pre-RISC-V batch at the RISC-V cutover without conflating the cutover block (#4770)
- *(coordinator)* Review fixes for the riscv finalization coordinator (follow-up to #4768) (#4798)
- *(coordinator)* End an aggregation before a hard fork when another trigger fires on the same unit (#4806)
- *(coordinator)* Risc5 contract client update (#4822)
## [3.4.0] - 2026-12-14

### 🚀 Features

- *(coordinator)* Generalize the aggregation calculator over its units (#4726)
- *(coordinator)* Add the RISC-V rollup aggregation proof stage (#4733)
- *(coordinator)* Wire the RISC-V rollup aggregation stage (#4764)
- *(coordinator)* Read the aggregation program VK and the program VKs (#4767)
- *(coordinator)* Add blob submission coordinator V2 and update risc… (#4759)
- *(coordinator)* Finalization submission coordinator riscv (#4768)

### 🐛 Bug Fixes

- *(coordinator)* Stop RISC-V stages uniformly and log their errors once (#4776)

### ⚙️ Miscellaneous Tasks

- *(docker,misc)* Rename linea to lineth in local stack config names (#4784)
## [3.3.0] - 2026-12-08

### 🚀 Features

- *(coordinator)* Add the RISC-V rollup aggregation config (#4727)

### 🐛 Bug Fixes

- *(coordinator)* Read the RISC-V start data rolling hash at the finalization tag, and switch test follow-ups (#4700)
- *(coordinator)* End RISC-V rollups at hard forks (#4724)
- *(coordinator)* Store the aggregation's first block timestamp (#4725)

### ⚙️ Miscellaneous Tasks

- *(misc)* Use the LINETH prefix for env vars (#4722)
## [3.2.0] - 2026-12-03

### 🚀 Features

- *(rollup-spec, coordinator, prover-ray)* Replace publicInputs with guestOutput in the l2-execution and rollup proof API (#4624)
## [3.1.0] - 2026-12-03

### 🚀 Features

- *(coordinator)* Add the RISC-V rollup resume point (#4379)
- *(coordinator)* Switch the RISC-V rollup coordinator to the DA stream (#4380)
- *(coordinator)* JVM side of the compression lib (#4585)
- *(coordinator)* Move startup DB cleanup to the conflation orchestrator, with a RISC-V path (#4449)
- *(coordinator)* Wire the RISC-V rollup stage into ConflationAppV2 (#4530)

### 🐛 Bug Fixes

- *(coordinator)* RISC-V switch test through the orchestrator, and read the V9 data rolling hash (#4693)
## [3.0.0] - 2026-11-26

### 🚀 Features

- *(coordinator, maru, docker)* Keep nested libs layout in images (#4543)
- *(coordinator)* Add RISC-V rollup calculator and DA witness assembler (#4378)
- *(coordinator)* Store RISC-V rollups and their blobs in separate tables (#4591)
- *(docker,misc)* [**breaking**] Harden Dockerfiles — non-root users, digest pinning, re-enable KICS (#4471)

### 🐛 Bug Fixes

- *(coordinator)* Submit each RISC-V blob once when adjacent rollups share a blob (#4605)

### 🚜 Refactor

- *(coordinator, prover-ray, riscv-guest)* Rename the DA carry-over fields to match DaStreamPosition (#4556)
- *(coordinator)* Rename the per-blob prevDataRollingHash to parentDataRollingHash (#4602)

### ⚙️ Miscellaneous Tasks

- *(maru, coordinator, tx-exclusion-api)* Pin 25-noble image digest for the cve fix and remove the temp workaround (#4593)
## [2.4.0] - 2026-11-19

### 🚀 Features

- *(misc)* Adding blob commitment and a proof to Rollup input (#4329)
- *(coordinator, maru, docker)* Let downstream images override the image labels and maru jar (#4393)
- *(coordinator)* Add RISC-V DaStream interface and FakeDaStream (#4339)
- *(coordinator)* Add RISC-V GlobalBlobCalculator (blob cut-offs) (#4377)

### 🐛 Bug Fixes

- *(coordinator)* Enforce end-block invariant in RollupAggregationProofResponseV1 (#4315)
- *(coordinator, docker)* Let downstream images opt out of the license files (#4382)
- *(coordinator)* Resolve L1 gas fees asynchronously to avoid blocking the event loop (#4423) (#4432)

### ⚙️ Miscellaneous Tasks

- *(misc)* Ship license files and metadata in all published artifacts (#4336)
- *(coordinator)* Review fixes — null safety, typos, concurrency and error handling (#2965) (#4421)
- *(maru, coordinator, tx-exclusion-api)* JAVA_TOOL_OPTIONS="-XX:-UseBASE64Intrinsics"  (#4540)
## [2.3.0] - 2026-10-28

### 🚀 Features

- *(coordinator)* RISC-V rollup proof coordinator — chunk assembly + proof submission (#3967)
- *(coordinator)* Added BlobSubmitterV2 interface and implementation (#3673)
- *(coordinator)* Generic AggregationsDaoG and AggregationV2 for RISC-V aggregation proofs (#4174)

### 🐛 Bug Fixes

- *(coordinator)* Align RISC-V l2-execution DTOs and request envelope with rollup_spec (#4260)
- *(coordinator)* Align RISC-V rollup DTOs with rollup_spec (#4262)
- *(misc)* Moved filtered addresses into the list of the PI (#4166)
- *(coordinator)* Align RISC-V rollup-aggregation DTOs with rollup_spec (#4263)
- *(misc, riscv-guest, prover, coordinator)* Changing the spec to allow zero rolling hash and message number for the L2 Message Service (#4314)
## [2.2.0] - 2026-10-12

### 🚀 Features

- *(coordinator)* Extension config sections and deprecated key aliases (#4162)
- *(coordinator)* Inline pluggable signer types and per-proof-type prover transport (#4164)

### 🚜 Refactor

- *(coordinator)* Move prover transport from per-proof-type to RiscvProverConfig (#4172)
- *(coordinator)* Remove TracingModuleV2 and TracingModuleV4 support (#4180)
## [2.1.0] - 2026-10-09

### 🚀 Features

- *(coordinator)* Bundle smart-contract errors in jar and make --smart-contract-errors optional (#4161)
## [2.0.2] - 2026-10-07

### 🚜 Refactor

- *(coordinator)* Select batches insert query by DB schema version (#4145)

### ⚙️ Miscellaneous Tasks

- *(coordinator)* Make RISC-V rollup prover clients transport-agnostic (#4140)
## [2.0.1] - 2026-10-06

### ⚙️ Miscellaneous Tasks

- *(coordinator)* Simplify Risc5 prover DTO mappers (#4121)
## [2.0.0] - 2026-10-02

### 🚀 Features

- *(coordinator)* Add new metadata fields in RISC-V request (#3998)
- *(coordinator)* [**breaking**] Add new fields on riscv proof requests and revise … (#3993)

### 🐛 Bug Fixes

- *(misc)* Make timer stop() await in-flight task execution (#4042)

### ⚙️ Miscellaneous Tasks

- *(misc)* Improv JVM flakiness test and gradle configs (#4021)
- *(coordinator, maru, linea-besu)* Update jvm dependencies: (#4029)
- *(misc)* Update gradle to v9.8 (#4032)
- *(misc)* Fix gradle build correctness bugs (#4044)
- *(misc)* Decrease vertx threadpool sizes for testing (#4047)
- *(coordinator)* Tidy up move DB sql files to db/coordinator (#4068)
- *(coordinator)* Make vertx instantiation responsibility of CoordinatorAppMain runner (#4090)
- *(coordinator)* Carve out config module (#4093)
- *(coordinator)* Arrange config module dependencies (#4100)
- *(coordinator)* Remove unsupported invalidity proof client (#4101)
## [1.2.0] - 2026-09-23

### 🚀 Features

- *(coordinator)* Support custom transaction signers (#3597)
- *(coordinator)* Implement ExecutionProofGeneratingCoordinator for RISC-V l2-execution proofs (#3684)
- *(coordinator)* Implement L2ExecutionRequestBuilderImpl for RISC-V execution proofs (#3745)
- *(coordinator)* Add StartingPoint sealed class to BlockCreationMonitor (#3769)
- *(coordinator)* Check proof response before submitting request in ExecutionProofGeneratingCoordinator (#3772)
- *(coordinator)* Add RISC-V prover and protocol config to coordinator config v2 (#3799)
- *(coordinator)* Add RiscvProverClientFactory with execution proof support (#3800)
- *(coordinator)* Update rollup proof domain types for flexible-blobs spec (#3801)
- *(misc)* Rename guestProgramId to programVk in coordinator Kotlin (#3816)
- *(coordinator)* Add programVk to L2 execution and rollup proof response chain (#3819)
- *(coordinator)* Support finalization on validium chains (#3910)
- *(coordinator)* Wire ConflationAppV2 RISC-V execution proof pipeline (#3811)
- *(coordinator)* Add startBlockTimestamp and totalGasUsed request m… (#3953)
- *(coordinator)* Store proof_index_hash in batches table for RISC-V rollup proof assembly (#3973)
- *(coordinator)* Improve ProverClientFactory (#4000)

### 🐛 Bug Fixes

- *(coordinator)* Correct ByteArray equality checks in domain classes (#3625)
- *(coordinator)* Address error handling issues from review (#3626)
- *(coordinator)* Supply parent shnarf preimage for aggregation requests (#3542)
- *(coordinator)* Apply message anchoring L1 retries (#3715)
- *(coordinator)* Make runtime invariants explicit (#3716)
- *(coordinator)* Preserve Amsterdam execution payload fields (#3949)

### 🚜 Refactor

- *(coordinator)* L1RelayingAppV1 to better allow RISC-V extension (#3640)
- *(coordinator)* Restructure chain params in L2 execution proof request (#3848)
- *(coordinator)* Extract ForcedTransactionsApp from ConflationAppV1, make invalidity proof service injectable (#3856)

### ⚙️ Miscellaneous Tasks

- *(coordinator)* Remove dead code and apply small cleanups from review (#3627)
- *(coordinator)* Riscv blob data skeleton (#3609)
- *(coordinator)* Rename LineaRollup to LinethRollup in JVM components (#3421)
- *(coordinator)* Rename Linea to Lineth in app and config (#3707)
- *(misc)* Rename gradle plugins (#3729)
- *(coordinator)* Apply review cleanups (#3717)
- *(coordinator)* Package renaming to lineth (#3746)
- *(coordinator)* Scaffold ConflationAppV2 for RISC-V cutover (#3771)
- *(misc)* Enrich R5 request/response samples (#3806)
- *(misc)* Increase timeout to avoid CI flakiness (#3926)
- *(coordinator)* Consolidate prover clients (#3944)
## [1.1.0] - 2026-07-28

### 🚀 Features

- *(coordinator)* Wire config-docs via a buildSrc plugin and declarative spec (#3607)
- *(coordinator)* Document all TOML config keys with @ConfigDoc/@ConfigSection (#3568)
- *(coordinator)* GasPriceCapProviderV2 and DRY (#3624)

### 🐛 Bug Fixes

- *(coordinator)* Small fix on start/stop handlers (#3621)
- *(coordinator)* Truncate coefficient-adjusted gas caps (#3644)

### 🚜 Refactor

- *(coordinator)* Decompose L1DependentApp into smaller scoped apps (#3615)

### ⚙️ Miscellaneous Tasks

- *(coordinator)* Add riscv enablement config (#3617)
- *(coordinator)* Adds initial scafold for contract v9 RISC-V (#3618)
- *(coordinator)* Cleanup replaced apps in PR #3615 (#3622)
## [1.0.0] - 2026-07-22

### 🚀 Features

- *(coordinator)* [**breaking**] Web3j upgrade to onboard 7594 support (#3514)
- *(coordinator)* Add inital block number config for finalized state search (#3534)
- *(coordinator)* Add extension seam (#3532)

### ⚙️ Miscellaneous Tasks

- *(misc)* Refactor hoplite decoders to it's own module (#3557)
- *(misc)* Update jackson from 2.19.4 to 2.22.1 (#3595)
- *(misc)* Cleanup redundant deps (#3596)
## [0.3.0] - 2026-07-07

### 🚀 Features

- *(coordinator)* Add config schema walker for docs generation (#3488)

### 🐛 Bug Fixes

- *(coordinator)* Pretty-print startup config logs (#3203)
- *(coordinator)* Bound eth_getLogs in finalized-state lookup (#3519)
- *(coordinator)* Bound eth_getLogs in deployment-block lookup (#3520)
- *(coordinator)* L1FinalizationPriorityFeeCalculator feeLowerBound config (#3517)
## [0.2.0] - 2026-07-03

### 🚀 Features

- *(coordinator)* Add config documentation annotations (#3463)
- *(coordinator)* First draft of risc-v prover client (#3269)

### 🐛 Bug Fixes

- *(coordinator, jvm-libs, e2e, state-recovery, prover, docker, misc)* Remove state manager request version (#3099)
- *(coordinator)* Remove traces version from requests (#3110)
- *(coordinator)* Export FTX number metrics (#3165)
- *(coordinator)* Drop insecure FileWriter temp-file fallback (CodeQL 21207) (#3413)
- *(coordinator)* Fixed a flacky test by closing the ftxInvalidityProofService in the ForcedTransactionsApp (#3438)
- *(coordinator)* Forced transactions concurrency update (#3444)
- *(coordinator)* Bound eth_getLogs queries to provider block-range limits (#3473)

### 🚜 Refactor

- *(misc)* Rename Linea to Lineth across documentation and codebase (#3316)

### ⚙️ Miscellaneous Tasks

- *(coordinator)* Make persistence module flat (#3066)
- *(coordinator)* Rename package net.consensys.zkevm.persistence to linea.persistence #3073
- *(2876)* Rename catch variable from it to e in GoBackedBlobShnarfCalculator (#2889)
- *(2876)* Coordinator review fixes — dead code, null safety, exception handling, dedup (#2882)
- *(coordinator)* Move Web3SignerTxSignService into web3j-extensions lib (#3091)
- *(coordinator)* Remove "build" prefix from package names
- *(coordinator)* Rename packages net.consensys.zkevm.* -> linea.* (#3105)
- *(coordinator)* Log and message error improvements (#3193)
- *(coordinator)* Favour generic name ChainSecurityRuleViolation over specific implementation Phylax (#3330)
- *(coordinator)* Update kotlin to v2.4 (#3454)
- *(coordinator)* LSP violation fix (#3386)
