import { describe, it, expect, afterEach } from "@jest/globals";

import { Direction } from "../../../../core/enums";
import { buildDirectionPipelineDeps } from "../../../../utils/testing/fixtures";
import { mockL2ClaimTransactionSizeCalculator, mockLinethRollupClient } from "../../../../utils/testing/mocks";
import { buildDirectionPipeline, DirectionPipelineDeps } from "../DirectionPipeline";

jest.mock("@lfdt-lineth/shared-utils", () => {
  const buildLoggerMock = () => {
    const mock: Record<string, unknown> = {
      info: jest.fn(),
      warn: jest.fn(),
      error: jest.fn(),
      debug: jest.fn(),
      name: "test",
      child: jest.fn(),
    };
    (mock.child as jest.Mock).mockImplementation(() => buildLoggerMock());
    return mock;
  };
  return { WinstonLogger: jest.fn().mockImplementation(() => buildLoggerMock()) };
});

const cases: {
  name: string;
  pollerCount: number;
  claimableBlockLimit: "undefined" | "function";
  deps: () => DirectionPipelineDeps;
}[] = [
  {
    name: "L1 → L2 (with size step)",
    pollerCount: 5,
    claimableBlockLimit: "undefined",
    deps: () => buildDirectionPipelineDeps({ transactionSizeCalculator: mockL2ClaimTransactionSizeCalculator() }),
  },
  {
    name: "L2 → L1 (with claimable block limit)",
    pollerCount: 4,
    claimableBlockLimit: "function",
    deps: () => {
      const base = buildDirectionPipelineDeps();
      return {
        ...base,
        direction: Direction.L2_TO_L1,
        source: { ...base.source, layer: "L2" },
        target: { ...base.target, layer: "L1", messageServiceClient: mockLinethRollupClient() },
        transactionSizeCalculator: undefined,
        getLastClaimableBlockNumber: async () => 100n,
      };
    },
  },
];

describe.each(cases)("buildDirectionPipeline: $name", ({ pollerCount, claimableBlockLimit, deps }) => {
  afterEach(() => {
    jest.restoreAllMocks();
  });

  it(`creates ${pollerCount} pollers`, () => {
    expect(buildDirectionPipeline(deps()).pollers).toHaveLength(pollerCount);
  });

  it("starts and stops every poller", async () => {
    const pipeline = buildDirectionPipeline(deps());
    const startSpies = pipeline.pollers.map((p) => jest.spyOn(p, "start"));
    const stopSpies = pipeline.pollers.map((p) => jest.spyOn(p, "stop"));

    pipeline.start();
    await pipeline.stop();

    startSpies.forEach((spy) => expect(spy).toHaveBeenCalledTimes(1));
    stopSpies.forEach((spy) => expect(spy).toHaveBeenCalledTimes(1));
  });

  it("wires the direction-specific functions into the processors", () => {
    const d = deps();
    const pollers = buildDirectionPipeline(d).pollers as unknown as { processor: Record<string, unknown> }[];

    // Poller order: sent events, anchoring, claiming, persisting[, size].
    expect(typeof pollers[1].processor.getLastClaimableBlockNumber).toBe(claimableBlockLimit);
    expect(pollers[1].processor.getLastClaimableBlockNumber).toBe(d.getLastClaimableBlockNumber);
    expect(pollers[2].processor.getNextMessageToClaim).toBe(d.getNextMessageToClaim);
  });
});
