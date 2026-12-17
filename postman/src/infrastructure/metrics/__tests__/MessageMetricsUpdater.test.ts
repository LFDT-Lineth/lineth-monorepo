import { mock, MockProxy } from "jest-mock-extended";
import { EntityManager, SelectQueryBuilder } from "typeorm";

import { Direction, MessageStatus } from "../../../core/enums";
import { LineaPostmanMetrics } from "../../../core/metrics";
import { MessageMetricsUpdater } from "../MessageMetricsUpdater";
import { PostmanMetricsService } from "../PostmanMetricsService";

describe("MessageMetricsUpdater", () => {
  let messageMetricsUpdater: MessageMetricsUpdater;
  let metricService: PostmanMetricsService;
  let mockEntityManager: MockProxy<EntityManager>;
  let getRawMany: jest.Mock;

  const gauge = (status: MessageStatus, direction: Direction) =>
    metricService.getGaugeValue(LineaPostmanMetrics.Messages, { status, direction });

  beforeEach(() => {
    mockEntityManager = mock<EntityManager>();
    metricService = new PostmanMetricsService();
    messageMetricsUpdater = new MessageMetricsUpdater(mockEntityManager, metricService);
    getRawMany = jest.fn();
    jest.spyOn(mockEntityManager, "createQueryBuilder").mockReturnValue({
      select: jest.fn().mockReturnThis(),
      addSelect: jest.fn().mockReturnThis(),
      groupBy: jest.fn().mockReturnThis(),
      addGroupBy: jest.fn().mockReturnThis(),
      getRawMany,
    } as unknown as SelectQueryBuilder<any>);
  });

  it("should set each gauge to the grouped row count and 0 for missing groups", async () => {
    getRawMany.mockResolvedValue([
      { status: MessageStatus.SENT, direction: Direction.L1_TO_L2, count: "5" },
      { status: MessageStatus.CLAIMED_SUCCESS, direction: Direction.L1_TO_L2, count: "10" },
    ]);

    await messageMetricsUpdater.refresh();

    expect(await gauge(MessageStatus.SENT, Direction.L1_TO_L2)).toBe(5);
    expect(await gauge(MessageStatus.CLAIMED_SUCCESS, Direction.L1_TO_L2)).toBe(10);
    expect(await gauge(MessageStatus.PENDING, Direction.L2_TO_L1)).toBe(0);
  });

  it("should not accumulate across refreshes", async () => {
    getRawMany.mockResolvedValue([{ status: MessageStatus.SENT, direction: Direction.L1_TO_L2, count: "5" }]);

    await messageMetricsUpdater.refresh();
    await messageMetricsUpdater.refresh();

    expect(await gauge(MessageStatus.SENT, Direction.L1_TO_L2)).toBe(5);
  });

  it("should drop a gauge to 0 once its rows are gone (e.g. deleted by the cleaner)", async () => {
    getRawMany.mockResolvedValueOnce([
      { status: MessageStatus.CLAIMED_SUCCESS, direction: Direction.L1_TO_L2, count: "10" },
    ]);
    await messageMetricsUpdater.refresh();

    getRawMany.mockResolvedValueOnce([]);
    await messageMetricsUpdater.refresh();

    expect(await gauge(MessageStatus.CLAIMED_SUCCESS, Direction.L1_TO_L2)).toBe(0);
  });
});
