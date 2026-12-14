## [unreleased]

### ⚙️ Miscellaneous Tasks

- *(docker,misc)* Rename linea to lineth in local stack config names (#4784)
## [2.1.0] - 2026-12-02

### 🚀 Features

- *(deps)* Upgrade teku lib version to 26.11.1 (#4649)
## [2.0.0] - 2026-11-26

### 🚀 Features

- *(coordinator, maru, docker)* Keep nested libs layout in images (#4543)
- *(maru)* Add and use native Engine API JSON-RPC client (#4397)
- *(docker,misc)* [**breaking**] Harden Dockerfiles — non-root users, digest pinning, re-enable KICS (#4471)

### ⚙️ Miscellaneous Tasks

- *(maru, coordinator, tx-exclusion-api)* Pin 25-noble image digest for the cve fix and remove the temp workaround (#4593)
- *(maru)* Remove noisy p2p connection stack trace (#4542)
## [1.6.0] - 2026-11-19

### 🚀 Features

- *(coordinator, maru, docker)* Let downstream images override the image labels and maru jar (#4393)

### ⚙️ Miscellaneous Tasks

- *(maru, coordinator, tx-exclusion-api)* JAVA_TOOL_OPTIONS="-XX:-UseBASE64Intrinsics"  (#4540)
## [1.5.0] - 2026-11-03

### 🚀 Features

- *(maru)* Add support of self-calculating terminal total difficulty (#4295)

### ⚙️ Miscellaneous Tasks

- *(misc)* Maru use root gradle configs (#4031)
- *(misc)* Use junit over kotlin test (#4045)
- *(misc)* Fix gradle build correctness bugs (#4044)
- *(misc)* Decrease vertx threadpool sizes for testing (#4047)
- *(misc)* Maru break down integration tests into smaller chunks (#4049)
- *(maru)* Refactor MaruClForkUpgradeTest to use new MaruCluster test (#4214)
- *(misc)* Update copyright holder to Consensys Incorporated (#4244)
- *(misc)* Ship license files and metadata in all published artifacts (#4336)
## [1.4.0] - 2026-09-23

### 🚀 Features

- *(maru)* Support Noise / Yamux (#3751)
- *(maru)* Support custom validator signers (#3700)
- *(maru)* Add Amsterdam support (#3939)

### 🐛 Bug Fixes

- *(maru)* Declare jar task dependency on runtimeClasspath to fix manifest race (#3694)

### ⚙️ Miscellaneous Tasks

- *(misc)* Update jackson from 2.19.4 to 2.22.1 (#3595)
- *(misc)* Cleanup redundant deps (#3596)
- *(misc)* Rename gradle plugins (#3729)
- *(maru)* Package renaming to lineth.* from (net.consensys.zkevm.*, net.consensys.linea.*, net.consensys.*, build.linea.*, linea.*) (#3755)
- *(misc)* Docker image build streamlining (#3790)
- *(misc)* Upgrade teku libs to 26.9.0 (#3990)
## [1.3.0] - 2026-07-14

### 🚀 Features

- *(maru)* Added a new CL phase in which Beacon block's chain identi… (#3493)

### 🐛 Bug Fixes

- *(maru)* Address PR 3126 workflow follow-ups (#3164)
- *(arithmetization)* Fix alert 514 (#3246)
- *(maru)* Making discovery retry configurable to increase the convergence speed (#3387)
- *(Maru)* Fixed a bug when simultaneous mutual connection attempts r… (#3439)
- *(coordinator)* Bound eth_getLogs in finalized-state lookup (#3519)
- *(linea-besu)* Updating Besu version (#3535)

### 🚜 Refactor

- *(maru)* Fix maru build circular dependencies (#3204)
- *(maru)* Relocate Maru JVM libs (#3236)

### ⚙️ Miscellaneous Tasks

- *(maru)* Follow up for pr 3236 (#3237)
- *(maru)* Split testing workflow (#3234)
- *(maru)* Remove unused test (#3279)
- *(maru)* Per-test log isolation + bounded integration-test concurrency (#3343)
- *(coordinator)* Update kotlin to v2.4 (#3454)
- *(coordinator)* LSP violation fix (#3386)
- *(misc)* Trying to speed up Maru integration tests and optimize resource consumption (#3462)
- *(maru)* Reuse hoplite decoders (#3559)
