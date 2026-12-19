# Besu Plugins

> Kotlin/Java plugins extending Besu for Linea sequencer and state recovery functionality.

> **Diagrams:** [Besu Plugins Architecture](../diagrams/besu-plugins-architecture.mmd) | [Plugin Lifecycle](../diagrams/plugin-lifecycle.mmd) | [Sequencer Architecture](../diagrams/sequencer-architecture.mmd)

## Overview

Two main plugin groups:
- **linea-sequencer**: Transaction selection, validation, and custom RPC endpoints
- **state-recovery**: Rebuild L2 state from L1 submission data

## Architecture

```
┌────────────────────────────────────────────────────────────────────────┐
│                           BESU PLUGINS                                 │
│                                                                        │
│  ┌──────────────────────────────────────────────────────────────────┐  │
│  │                    linea-sequencer                               │  │
│  │                                                                  │  │
│  │  ┌───────────────────┐ ┌───────────────────┐ ┌─────────────────┐ │  │
│  │  │ Transaction       │ │ Transaction Pool  │ │ Extra Data      │ │  │
│  │  │ Selector Plugin   │ │ Validator Plugin  │ │ Plugin          │ │  │
│  │  │                   │ │                   │ │                 │ │  │
│  │  │ - Trace limits    │ │ - Gas limits      │ │ - Block pricing │ │  │
│  │  │ - Block gas       │ │ - Call data size  │ │ - Extra data    │ │  │
│  │  │ - Profitability   │ │ - Profitability   │ │   management    │ │  │
│  │  │ - Bundle handling │ │ - Simulation      │ │                 │ │  │
│  │  └───────────────────┘ └───────────────────┘ └─────────────────┘ │  │
│  │                                                                  │  │
│  │  ┌───────────────────┐ ┌───────────────────┐ ┌─────────────────┐ │  │
│  │  │ Gas Estimation    │ │ Bundle Endpoints  │ │ Forced Tx       │ │  │
│  │  │ Endpoint Plugin   │ │ Plugin            │ │ Endpoints       │ │  │
│  │  │                   │ │                   │ │ Plugin          │ │  │
│  │  │ linea_estimateGas │ │ linea_sendBundle  │ │ linea_sendForced│ │  │
│  │  │                   │ │ linea_cancelBundle│ │ RawTransaction  │ │  │
│  │  └───────────────────┘ └───────────────────┘ └─────────────────┘ │  │
│  │                                                                  │  │
│  └──────────────────────────────────────────────────────────────────┘  │
│                                                                        │
│  ┌──────────────────────────────────────────────────────────────────┐  │
│  │                    state-recovery                                │  │
│  │                                                                  │  │
│  │  ┌────────────────────────────────────────────────────────────┐  │  │
│  │  │               LineaStateRecoveryPlugin                     │  │  │
│  │  │                                                            │  │  │
│  │  │ ┌─────────────┐  ┌─────────────┐  ┌─────────────────────┐  │  │  │
│  │  │ │ L1 Event    │  │ BlobScan    │  │ Block Importer      │  │  │  │
│  │  │ │ Monitor     │  │ Client      │  │                     │  │  │  │
│  │  │ │             │  │             │  │ - Decompress blob   │  │  │  │
│  │  │ │ Watch       │  │ Fetch blob  │  │ - Import blocks     │  │  │  │
│  │  │ │ LinethRollup │  │ data        │  │ - Verify state      │  │  │  │
│  │  │ └─────────────┘  └─────────────┘  └─────────────────────┘  │  │  │
│  │  │                                                            │  │  │
│  │  └────────────────────────────────────────────────────────────┘  │  │
│  │                                                                  │  │
│  └──────────────────────────────────────────────────────────────────┘  │
│                                                                        │
└────────────────────────────────────────────────────────────────────────┘
```

## Directory Structure

```
linea-besu/plugins/
├── linea-sequencer/
│   ├── sequencer/
│   │   └── src/main/java/
│   │       └── net/consensys/linea/sequencer/
│   │           ├── txselection/
│   │           │   └── LineaTransactionSelectorPlugin.java
│   │           ├── txpoolvalidation/
│   │           │   └── LineaTransactionPoolValidatorPlugin.java
│   │           ├── txvalidation/
│   │           │   └── LineaTransactionValidatorPlugin.java
│   │           ├── extradata/
│   │           │   └── LineaExtraDataPlugin.java
│   │           ├── rpc/
│   │           │   ├── LineaEstimateGasEndpointPlugin.java
│   │           │   ├── LineaBundleEndpointsPlugin.java
│   │           │   ├── LineaForcedTransactionEndpointsPlugin.java
│   │           │   └── LineaSetExtraDataEndpointPlugin.java
│   │           └── ForwardBundlesPlugin.java
│   └── acceptance-tests/
│       └── src/test/kotlin/          # Integration tests
│
└── state-recovery/                   # Written in Kotlin
    ├── appcore/
    │   ├── domain-models/            # Domain entities
    │   ├── clients-interfaces/       # Client abstractions
    │   └── logic/                    # Core recovery logic
    ├── besu-plugin/                  # Besu plugin entry point
    ├── clients/
    │   ├── blobscan-client/          # BlobScan HTTP client
    │   └── eth-api/                  # Ethereum API client
    └── test-cases/                   # Integration/E2E tests
```

> **Note**: The linea-sequencer plugins are written in **Java**, while state-recovery is written in **Kotlin**.

## Linea Sequencer Plugins

### 1. LineaTransactionSelectorPlugin

Controls which transactions are included in blocks.

**Selectors:**
- `TraceLineLimitTransactionSelector` - Enforces trace line limits
- `MaxBlockGasTransactionSelector` - Block gas limit
- `MaxBlockCallDataTransactionSelector` - Call data size limit
- `ProfitableTransactionSelector` - Minimum profitability
- `BundleConstraintTransactionSelector` - Bundle ordering

```kotlin
class LineaTransactionSelectorPlugin : AbstractLineaSharedPrivateOptionsPlugin() {
    
    override fun createTransactionSelector(
        configuration: TransactionSelectorConfiguration
    ): PluginTransactionSelector {
        return CompositeTransactionSelector(
            listOf(
                TraceLineLimitTransactionSelector(traceLimitsConfig),
                MaxBlockGasTransactionSelector(maxBlockGas),
                MaxBlockCallDataTransactionSelector(maxCallDataSize),
                ProfitableTransactionSelector(profitabilityConfig),
                BundleConstraintTransactionSelector(bundleConfig)
            )
        )
    }
}
```

### 2. LineaTransactionPoolValidatorPlugin

Validates transactions before pool admission.

**Validators:**
- Gas limit validation
- Call data size check
- Profitability check
- Transaction simulation
- Denied address check (sender, recipient, and EIP-7702 authorization list entries)

```kotlin
class LineaTransactionPoolValidatorPlugin : AbstractLineaSharedPrivateOptionsPlugin() {
    
    override fun createTransactionPoolValidator(
        configuration: TransactionPoolValidatorConfiguration
    ): PluginTransactionPoolValidator {
        return CompositeValidator(
            listOf(
                GasLimitValidator(maxTxGas),
                CalldataValidator(maxCallDataSize),
                ProfitabilityValidator(minProfit),
                SimulationValidator(simulationService),
                DeniedAddressValidator(deniedAddresses)
            )
        )
    }
}
```

### 3. LineaEstimateGasEndpointPlugin

Custom gas estimation with Linea-specific checks.

```kotlin
@RpcMethod("linea_estimateGas")
fun estimateGas(
    callParams: CallParameter,
    blockParam: BlockParameter
): JsonRpcResponse {
    // Estimate gas
    val gasEstimate = estimateGasService.estimate(callParams)
    
    // Validate trace line count
    val lineCount = traceService.getLineCount(callParams)
    if (lineCount > maxLineCount) {
        return JsonRpcError.TRACE_LIMIT_EXCEEDED
    }
    
    return JsonRpcSuccess(gasEstimate)
}
```

### 4. LineaBundleEndpointsPlugin

Transaction bundle management.

```kotlin
@RpcMethod("linea_sendBundle")
fun sendBundle(
    bundleParams: BundleParams
): JsonRpcResponse {
    // Validate bundle
    validateBundle(bundleParams)
    
    // Add to bundle pool
    bundlePoolService.addBundle(bundle)
    
    return JsonRpcSuccess(bundleId)
}

@RpcMethod("linea_cancelBundle")
fun cancelBundle(bundleId: String): JsonRpcResponse {
    bundlePoolService.cancelBundle(bundleId)
    return JsonRpcSuccess(true)
}
```

### 5. LineaExtraDataPlugin

Manages block extra data for pricing.

```kotlin
class LineaExtraDataPlugin : AbstractLineaSharedPrivateOptionsPlugin() {
    
    override fun createExtraDataProvider(): ExtraDataProvider {
        return LineaExtraDataProvider(pricingConfig)
    }
}
```

## State Recovery Plugin

### Purpose

Rebuild L2 state by replaying L1 submission data.

### Recovery Flow

```
┌────────────────────────────────────────────────────────────────────────┐
│                      STATE RECOVERY FLOW                               │
│                                                                        │
│  1. Monitor L1              2. Fetch Blobs           3. Import         │
│  ┌─────────────────┐        ┌─────────────────┐      ┌──────────────┐  │
│  │ Watch           │        │ BlobScan        │      │ Decompress   │  │
│  │ LinethRollup     │───────▶│ Client          │─────▶│ & Deserialize│  │
│  │ DataSubmittedV3 │        │                 │      │              │  │
│  │ events          │        │ GET /blobs/{id} │      │ Import via   │  │
│  └─────────────────┘        └─────────────────┘      │ BlockImporter│  │
│                                                      └──────┬───────┘  │
│                                                             │          │
│  4. Verify State            5. Continue/Stop                │          │
│  ┌─────────────────┐        ┌─────────────────┐             │          │
│  │ State Manager   │◀───────│ Check target    │◀────────────┘          │
│  │ (Shomei)        │        │ block reached?  │                        │
│  │                 │        │                 │                        │
│  │ Verify state    │        │ Yes → Stop P2P  │                        │
│  │ root matches    │        │ No → Continue   │                        │
│  └─────────────────┘        └─────────────────┘                        │
│                                                                        │
└────────────────────────────────────────────────────────────────────────┘
```

### Plugin Implementation

```kotlin
class LineaStateRecoveryPlugin : BesuPlugin {

    override fun defineOptions(options: PicoCLIOptions) {
        // Declare CLI options; the command line is parsed after every plugin has returned
        options.addPicoCLIOptions("staterecovery", cliOptions)
    }

    override fun register(context: RegistrationContext) {
        // Option values are bound here. Only registration-tier services are offered,
        // and this is the only phase in which registrations are accepted.
    }

    override fun start(context: StartContext) {
        // Start-tier services: blockchain, node configuration, status persistence
        val blockchainService = context.getBesuService(BlockchainService::class.java)
        recoveryStatusPersistence = FileBasedRecoveryStatusPersistence(
            context.getBesuService(BesuConfiguration::class.java)
                .dataPath.resolve("plugin-staterecovery-status.json")
        )
    }

    override fun afterMainLoop(context: RunningContext) {
        // Running-tier services (sync, P2P, mining) answer only once the main loop is up
        recoveryModeManager = RecoveryModeManager(
            p2pService = context.getBesuService(P2PService::class.java),
            miningService = context.getBesuService(MiningService::class.java),
            synchronizationService = context.getBesuService(SynchronizationService::class.java),
            // ...
        )
        stateRecoveryApp = createAppAllInProcess(/* L1, blobscan and Shomei clients */)
        context.getBesuService(BesuEvents::class.java).addBlockAddedListener(recoveryModeManager)
        stateRecoveryApp.start().get()
    }
}
```

### Architecture

```
state-recovery/
├── appcore/
│   ├── domain-models/
│   │   ├── SubmissionEvent.kt      # L1 submission event
│   │   ├── BlobData.kt             # Blob content
│   │   └── RecoveryState.kt        # Recovery progress
│   │
│   ├── clients-interfaces/
│   │   ├── IL1Client.kt            # L1 RPC interface
│   │   ├── IBlobscanClient.kt      # BlobScan interface
│   │   └── IStateManager.kt        # Shomei interface
│   │
│   └── logic/
│       ├── StateRecoveryService.kt # Main coordinator
│       ├── SubmissionsFetcher.kt   # Fetch L1 submissions
│       ├── BlobDecompressor.kt     # Decompress blobs
│       └── BlockImporter.kt        # Import blocks
│
├── clients/
│   ├── blobscan-client/
│   │   └── BlobScanApiClient.kt
│   └── eth-api/
│       └── L1EthApiClient.kt
│
└── besu-plugin/
    └── LineaStateRecoveryPlugin.kt  # Plugin entry point
```

## Plugin Lifecycle

Each phase receives its own context, and every Besu-provided service declares the earliest
phase it works in. A lookup in the wrong phase does not compile.

```
┌──────────────────────────────────────────────────────────────────────────────────┐
│                               PLUGIN LIFECYCLE                                   │
│                                                                                  │
│  1. Discovery          2. Define options       3. Register                       │
│  ┌──────────────────┐  ┌──────────────────┐    ┌───────────────────────────────┐ │
│  │ @AutoService     │  │ defineOptions    │    │ register(RegistrationContext) │ │
│  │ (BesuPlugin)     │─▶│ (PicoCLIOptions) │───▶│                               │ │
│  │                  │  │                  │    │ - options are bound           │ │
│  │ META-INF/        │  │ - add CLI options│    │ - registration-tier services  │ │
│  │ services/        │  │ - no other work  │    │ - register RPC, factories,    │ │
│  │ (alphabetical)   │  │                  │    │   rules, metric categories    │ │
│  └──────────────────┘  └──────────────────┘    │ - publish plugin services     │ │
│                                                └───────────────────────────────┘ │
│                                                                                  │
│  4. Start                        5. After main loop                              │
│  ┌────────────────────────────┐  ┌──────────────────────────────┐                │
│  │ start(StartContext)        │  │ afterMainLoop(RunningContext)│                │
│  │                            │─▶│                              │                │
│  │ - start-tier services      │  │ - running-tier services:     │                │
│  │ - initialize, subscribe    │  │   sync, P2P, mining, tx pool │                │
│  │ - before any port opens    │  │ - ports are already open     │                │
│  └────────────────────────────┘  └──────────────────────────────┘                │
│                                                                                  │
│  6. Running                      7. Stop                                         │
│  ┌────────────────────────────┐  ┌──────────────────────────────┐                │
│  │ Process blocks             │  │ stop()                       │                │
│  │ Handle requests            │─▶│                              │                │
│  │ Validate and select txs    │  │ - reverse start order        │                │
│  │                            │  │ - 30 s limit per plugin      │                │
│  └────────────────────────────┘  └──────────────────────────────┘                │
│                                                                                  │
└──────────────────────────────────────────────────────────────────────────────────┘
```

Service tiers used by the Linea plugins:

| Tier | Available from | Services |
|------|----------------|----------|
| Registration | `register()` | `BesuConfiguration`, `MetricCategoryRegistry`, `RpcEndpointRegistry`, `TransactionSelectionService`, `TransactionPoolValidatorService`, `TransactionValidatorService` |
| Start | `start()` and later | `BesuConfiguration`, `BlockchainService`, `WorldStateService`, `MetricsSystem`, `BesuEvents`, `TransactionSimulationService`, `BlockSimulationService`, `TraceService`, `InProcessRpcService` |
| Running | `afterMainLoop()` | `TransactionPoolService`, `SynchronizationService`, `P2PService`, `MiningService` |

Registrations are accepted only during `register()`; a registration made later fails with
`RegistrationClosedException`. Objects that Besu takes at registration but that depend on
start-tier services (the transaction selector and pool validator factories, the RPC method
objects) are therefore created in `register()` and completed in `start()`. Besu does not invoke
them before every plugin's `start()` has returned.

## Shared Infrastructure

### AbstractLineaSharedPrivateOptionsPlugin

Base class providing common functionality:

```kotlin
abstract class AbstractLineaSharedPrivateOptionsPlugin : BesuPlugin {

    // Shared services, held in statics and filled once by the first plugin to reach each phase
    protected lateinit var besuConfiguration: BesuConfiguration      // registration tier
    protected lateinit var rpcEndpointRegistry: RpcEndpointRegistry  // registration tier
    protected lateinit var blockchainService: BlockchainService      // start tier
    protected lateinit var worldStateService: WorldStateService      // start tier
    protected lateinit var metricsSystem: MetricsSystem              // start tier
    protected lateinit var inProcessRpcService: InProcessRpcService  // start tier
    protected lateinit var bundlePoolService: BundlePoolService      // built in start

    override fun register(context: RegistrationContext) {
        // once, by the first plugin registered: registration-tier services and the
        // ChainSecurityPolicy published for other plugins
        besuConfiguration = context.getBesuService(BesuConfiguration::class.java)
        rpcEndpointRegistry = context.getBesuService(RpcEndpointRegistry::class.java)
        context.registerService(ChainSecurityPolicy::class.java, lineaChainSecurityPolicy)
    }

    override fun start(context: StartContext) {
        // once, by the first plugin started: start-tier services and the shared Linea objects
        blockchainService = context.getBesuService(BlockchainService::class.java)
        worldStateService = context.getBesuService(WorldStateService::class.java)
        metricsSystem = context.getBesuService(MetricsSystem::class.java)
        inProcessRpcService = context.getBesuService(InProcessRpcService::class.java)
        bundlePoolService = LineaLimitedBundlePool(/* ... */)
        // ...
    }
}
```

## Building

```bash
# Build all plugins
./gradlew :linea-besu:plugins:linea-sequencer:build
./gradlew :linea-besu:plugins:state-recovery:besu-plugin:build

# Run tests
./gradlew :linea-besu:plugins:linea-sequencer:test
./gradlew :linea-besu:plugins:state-recovery:test-cases:test

# Run acceptance tests
./gradlew :linea-besu:plugins:linea-sequencer:acceptance-tests:test
```

## Configuration

### Sequencer Plugin Options

```bash
--plugin-linea-max-tx-gas-limit=30000000
--plugin-linea-max-call-data-size=30720
--plugin-linea-denied-addresses=0x...
--plugin-linea-profitability-min-margin=0.01
--plugin-linea-trace-limits-file=/config/traces-limits-v2.toml
```

### State Recovery Plugin Options

```bash
--plugin-linea-state-recovery-l1-rpc-url=http://l1-node:8545
--plugin-linea-state-recovery-blobscan-url=http://blobscan:4001
--plugin-linea-state-recovery-start-block=0
--plugin-linea-state-recovery-target-block=latest
```

## Dependencies

**linea-sequencer:**
- `:tracer:arithmetization` - Trace processing
- `build.linea:blob-compressor` - Compression

**state-recovery:**
- `:jvm-libs:linea:clients:linea-contract-clients`
- `:jvm-libs:linea:web3j-extensions`
- `:jvm-libs:linea:blob-decompressor`
