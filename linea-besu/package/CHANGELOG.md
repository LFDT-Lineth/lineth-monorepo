## [unreleased]

### 🚀 Features

- *(deps)* Upgrade teku lib version to 26.11.1 (#4649)

### ⚙️ Miscellaneous Tasks

- *(misc)* Ci jvm test config fix (#4638)
- *(misc)* Use the LINETH prefix for env vars (#4722)
- *(sequencer)* Ask eth_estimateGas for a strict estimate (#4470)
- *(docker,misc)* Rename linea to lineth in local stack config names (#4784)
## [3.0.0] - 2026-11-26

### 🚀 Features

- *(docker,misc)* [**breaking**] Harden Dockerfiles — non-root users, digest pinning, re-enable KICS (#4471)

### ⚙️ Miscellaneous Tasks

- *(misc)* Apply a shared Vert.x options file to all test JVMs (#4604)
- *(linea-besu)* Update docker base image version digest for cve fix (#4617)
## [2.4.0] - 2026-11-19

### 🚀 Features

- *(linea-besu)* Update to 26.11.1 (#4532)

### 🐛 Bug Fixes

- *(tracer)* Adapt reference tests to Besu block processor API (#4328)

### ⚙️ Miscellaneous Tasks

- *(misc)* Ship license files and metadata in all published artifacts (#4336)
## [2.3.2] - 2026-10-26

### ⚙️ Miscellaneous Tasks

- *(misc)* Update copyright holder to Consensys Incorporated (#4244)
## [2.3.2-rc1] - 2026-10-16

### ⚙️ Miscellaneous Tasks

- *(misc)* Update linea-besu AGENTS.md
## [2.3.1] - 2026-10-09

### 🐛 Bug Fixes

- *(linea-besu)* Limit large MODEXP calls to 1 per block (#4128)

### ⚙️ Miscellaneous Tasks

- *(misc)* Fix code licence header (#4009)
- *(coordinator, maru, linea-besu)* Update jvm dependencies: (#4029)
- *(misc)* Update gradle to v9.8 (#4032)
- *(misc)* Fix gradle build correctness bugs (#4044)
- *(misc)* Gradle improve tasks (#4046)
- *(misc)* CI Merge sequencer plugin unit and acceptance jobs (#4048)
- *(misc)* Update gradle besu plugin to v0.3.0 (#4072)
## [2.3.0] - 2026-09-23

### 🚀 Features

- *(sequencer)* Stop bespoke tracing at configured timestamp (#3908)

### 🐛 Bug Fixes

- *(sequencer)* Deduplicate forced transactions in pool (#3807)

### ⚙️ Miscellaneous Tasks

- *(linea-besu)* Upgrade besu to 26.8.1 for vertx 5 (#3904)
- *(misc)* Upgrade teku libs to 26.9.0 (#3990)
## [2.2.0] - 2026-08-21

### 🚀 Features

- *(linea-besu)* Support custom liveness signers (#3666)

### 🐛 Bug Fixes

- *(linea-besu)* Update Besu to 26.8.0 (#3830)

### ⚙️ Miscellaneous Tasks

- *(linea-besu)* Logging consistency and noise reduction (#3788)
- *(misc)* Docker image build streamlining (#3790)
## [2.1.1] - 2026-08-11

### ⚙️ Miscellaneous Tasks

- *(linea-besu)* Package renaming to lineth.* (#3750)
## [2.1.0] - 2026-08-07

### 🚀 Features

- *(linea-besu)* Update to v26.7.0 (#3623)
- *(linea-besu)* Update to 26.7.1 (#3699)

### 🐛 Bug Fixes

- *(linea-besu)* Align Besu Kotlin runtime (#3734)
- *(linea-besu)* Add the missing web3j crypto jar in dist and fix ci … (#3737)

### ⚙️ Miscellaneous Tasks

- *(linea-besu)* Tidy v2.0.0 changelog entries (#3574)
- *(misc)* Update jackson from 2.19.4 to 2.22.1 (#3595)
- *(misc)* Rename gradle plugins (#3729)
## [2.0.0] - 2026-07-14

### 🐛 Bug Fixes

- *(linea-besu)* Updating Besu version (#3535)

### ⚙️ Miscellaneous Tasks

- *(deps)* Align bouncycastle catalog pin to 1.84 (#3562)
## [1.1.1] - 2026-06-26

### 🐛 Bug Fixes

- *(e2e)* Trying to fix rare profitability issues, FTX fix (#3388)
- *(besu-plugins)* Removed mutual exclusiveness of the txpool and blo… (#3416)
- *(Maru)* Fixed a bug when simultaneous mutual connection attempts r… (#3439)
## [1.1.0] - 2026-06-11

### 🚀 Features

- *(linea-besu)* Add interfaces module: security and LineaTransactionSelectionResult (#3238)
- *(linea-besu)* Forced transactions integration with security policy transaction selector (#3295)

### 🐛 Bug Fixes

- *(sequencer)* Bypass background scheduler collision in buildNewBlockAndWait(Long) (#3072)
- *(tracer)* No parallelism (#2957)
- *(arithmetization)* Fix alert 514 (#3246)
- *(arithmetization)* Security alert 513 on loop condition in BlockDataInstruction (#3253)

### 🚜 Refactor

- *(misc)* Rename Linea to Lineth across documentation and codebase (#3316)

### ⚙️ Miscellaneous Tasks

- *(linea-besu)* Move besu project under nested directory (#3063)
- *(linea-besu)* Move linea-besu-package into linea-besu/package (#3069)
- *(linea-besu)* Move besu-plugins into linea-besu/plugins (#3075)
- *(misc)* Besu-plugin acceptance test cleanup of deadcode (#3152)
- *(maru)* Remove spring dependency management (#3205)
- *(misc)* Rename Consensys/linea-monorepo references to LFDT-Lineth/lineth-monorepo (#3297)
- *(misc)* Point references at in-tree paths for previously-external repos (#3309)
