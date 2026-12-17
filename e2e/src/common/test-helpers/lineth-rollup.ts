import { TestContext } from "../../config/setup";
import { LinethRollupV8Abi, LinethRollupV9Abi } from "../../generated";

// The zkEVM stack submits and finalizes on LinethRollup V8, which emits the V3 data events, and the RISC-V stack on V9,
// which emits the V4 ones.
export const LINETH_ROLLUP_DATA_EVENTS_ABI = [...LinethRollupV8Abi, ...LinethRollupV9Abi] as const;

export function getLinethRollupDataEventNames(context: TestContext) {
  return context.isRiscv()
    ? ({ dataSubmitted: "DataSubmittedV4", dataFinalized: "DataFinalizedV4" } as const)
    : ({ dataSubmitted: "DataSubmittedV3", dataFinalized: "DataFinalizedV3" } as const);
}
