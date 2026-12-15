package lineth.coordinator.config.v2.toml

import linea.config.docs.ConfigDoc
import linea.config.docs.ConfigSection
import lineth.coordinator.config.v2.CoordinatorConfig
import net.consensys.linea.traces.TracesCountersV5
import net.consensys.linea.traces.TracingModuleV5

data class CoordinatorConfigFilesToml(
  @param:ConfigSection("Shared defaults (L1/L2 endpoints and retry policies) reused by coordinator services.")
  val defaults: DefaultsToml = DefaultsToml(),
  @param:ConfigSection("Lineth protocol contract addresses and genesis settings.")
  val protocol: ProtocolToml,
  @param:ConfigSection("Block conflation, blob compression, and proof aggregation settings.")
  val conflation: ConflationToml = ConflationToml(),
  @param:ConfigSection("File-based prover request/response directories and switch-over settings.")
  val prover: ProverToml,
  @param:ConfigSection("Trace generation (traces API / conflation counters) client settings.")
  val traces: TracesToml,
  @param:ConfigSection("Shomei state manager client settings.")
  val stateManager: StateManagerToml,
  @param:ConfigSection("Type-2 state proof provider (shnarf/state proof) settings.")
  val type2StateProofProvider: Type2StateProofManagerToml,
  @param:ConfigSection("L1 finalization monitor polling settings.")
  val l1FinalizationMonitor: L1FinalizationMonitorConfigToml,
  @param:ConfigSection("L1 blob/aggregation submission (data availability and finalization) settings.")
  val l1Submission: L1SubmissionConfigToml,
  @param:ConfigSection(
    "Forced transactions handling settings; omit the section to disable the feature. Ignored on " +
      "validium deployments: the coordinator does not support forced transactions there yet and " +
      "disables them with a warning.",
  )
  val forcedTransactions: ForcedTransactionsConfigToml? = null,
  @param:ConfigSection("L1 to L2 message anchoring settings.")
  val messageAnchoring: MessageAnchoringConfigToml,
  @param:ConfigSection("L2 network gas pricing (dynamic gas price publishing) settings.")
  val l2NetworkGasPricing: L2NetworkGasPricingConfigToml,
  @param:ConfigSection("Coordinator PostgreSQL persistence settings.")
  val database: DatabaseToml,
  @param:ConfigSection("Coordinator JSON-RPC and observability API settings.")
  val api: ApiConfigToml = ApiConfigToml(),
) {
  init {
    if (prover.type == ProverToml.ProverType.PRE_RISCV &&
      prover.new?.type == ProverToml.ProverType.RISCV
    ) {
      require(
        conflation.riscvStartingBlockTimestampInclusive != null &&
          conflation.riscvStartingBlockTimestampInclusive ==
          (prover.switchBlockTimestamp ?: prover.new.switchBlockTimestamp),
      ) {
        "conflation.riscvStartingBlockTimestampInclusive must be equal to prover.switchBlockTimestamp for" +
          " switching from pre RISC-V to RISC-V provers"
      }
    }
    val hardForks = conflation.proofAggregation.timestampBasedHardForks.toSet()
    require(prover.riscvProverSwitchTimestamp?.let(hardForks::contains) != false) {
      "conflation.proofAggregation.timestampBasedHardForks must contain prover.switchBlockTimestamp " +
        "${prover.riscvProverSwitchTimestamp} of a switch between RISC-V provers, so no proof spans it"
    }
    val upgradesNotCut = prover.guestUpgradeActivationTimestamps.filterNot(hardForks::contains)
    require(upgradesNotCut.isEmpty()) {
      "conflation.proofAggregation.timestampBasedHardForks must contain the activation timestamp of every " +
        "prover.guestUpgrades entry, so no conflation, rollup or aggregation spans a guest change: " +
        "missing $upgradesNotCut"
    }
  }
}

data class TracesLimitsConfigFileV5Toml(
  @param:ConfigDoc(
    description = "Per-module trace counter limits (v5 tracing modules). Each entry maps a " +
      "tracing module name to its maximum trace count.",
  )
  val tracesLimits: Map<TracingModuleV5, UInt>,
)

data class GasPriceCapTimeOfDayMultipliersConfigFileToml(
  @param:ConfigDoc(
    description = "L1 dynamic gas price cap multipliers keyed by time-of-day/day-of-week slot; " +
      "each entry scales the base gas price cap for that slot.",
  )
  val gasPriceCapTimeOfDayMultipliers: Map<String, Double>,
)

data class SmartContractErrorCodesConfigFileToml(
  @param:ConfigDoc(
    description = "Optional (override file only): mapping of Lineth smart-contract revert error codes to " +
      "human-readable messages, merged over the mapping bundled in the coordinator jar " +
      "(entries in this file win). Used to decode on-chain rejection reasons.",
  )
  val smartContractErrors: Map<String, String> = emptyMap(),
)

data class CoordinatorConfigToml(
  val configs: CoordinatorConfigFilesToml,
  val tracesLimitsV5: TracesLimitsConfigFileV5Toml,
  val l1DynamicGasPriceCapTimeOfDayMultipliers: GasPriceCapTimeOfDayMultipliersConfigFileToml? = null,
  val smartContractErrors: SmartContractErrorCodesConfigFileToml? = null,
) {
  fun reified(): CoordinatorConfig {
    return CoordinatorConfig(
      protocol = configs.protocol.reified(),
      conflation =
      configs.conflation.reified(
        defaults = configs.defaults,
        tracesCountersLimitsV5 = TracesCountersV5(tracesLimitsV5.tracesLimits),
      ),
      proversConfig = this.configs.prover.reified(),
      traces = this.configs.traces.reified(),
      stateManager = this.configs.stateManager.reified(),
      type2StateProofProvider = this.configs.type2StateProofProvider.reified(),
      l1FinalizationMonitor =
      this.configs.l1FinalizationMonitor.reified(
        defaults = this.configs.defaults,
      ),
      l1Submission =
      this.configs.l1Submission.reified(
        l1DefaultEndpoint = this.configs.defaults.l1Endpoint,
        l1DefaultRequestRetries = this.configs.defaults.l1RequestRetries,
        timeOfDayMultipliers =
        l1DynamicGasPriceCapTimeOfDayMultipliers
          ?.gasPriceCapTimeOfDayMultipliers
          ?: emptyMap(),
      ),
      forcedTransactions =
      this.configs.forcedTransactions?.reified(defaults = this.configs.defaults),
      messageAnchoring =
      this.configs.messageAnchoring.reified(
        l1DefaultEndpoint = this.configs.defaults.l1Endpoint,
        l2DefaultEndpoint = this.configs.defaults.l2Endpoint,
      ),
      l2NetworkGasPricing =
      this.configs.l2NetworkGasPricing.reified(defaults = this.configs.defaults),
      database = this.configs.database.reified(),
      api = this.configs.api.reified(),
      smartContractErrors = smartContractErrors?.smartContractErrors ?: emptyMap(),
    )
  }
}
