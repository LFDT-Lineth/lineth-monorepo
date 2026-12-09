import { IMetricsService } from "@lfdt-lineth/shared-utils";
import { EntityManager } from "typeorm";

import { Direction, MessageStatus } from "../../core/enums";
import { IMessageMetricsUpdater, LineaPostmanMetrics, MessagesMetricsAttributes } from "../../core/metrics";
import { MessageEntity } from "../persistence/entities/Message.entity";

export class MessageMetricsUpdater implements IMessageMetricsUpdater {
  constructor(
    private readonly entityManager: EntityManager,
    private readonly metricsService: IMetricsService<LineaPostmanMetrics>,
  ) {
    this.metricsService.createGauge(
      LineaPostmanMetrics.Messages,
      "Current number of messages by status and direction",
      ["status", "direction"],
    );
  }

  public async refresh(): Promise<void> {
    const totalNumberOfMessagesByAttributeGroups = await this.entityManager
      .createQueryBuilder(MessageEntity, "message")
      .select("message.status", "status")
      .addSelect("message.direction", "direction")
      .addSelect("COUNT(message.id)", "count") // Actually a string type
      .groupBy("message.status")
      .addGroupBy("message.direction")
      .getRawMany();

    // JSON.stringify(MessagesMetricsAttributes) => Count
    const resultMap = new Map<string, number>();

    totalNumberOfMessagesByAttributeGroups.forEach((r) => {
      const messageMetricAttributes: MessagesMetricsAttributes = {
        status: r.status,
        direction: r.direction,
      };
      resultMap.set(JSON.stringify(messageMetricAttributes), parseInt(r.count));
    });

    // Set every combination so a status whose rows were all deleted or moved drops back to 0.
    for (const status of Object.values(MessageStatus)) {
      for (const direction of Object.values(Direction)) {
        const attributes: MessagesMetricsAttributes = { status, direction };
        this.metricsService.setGauge(
          LineaPostmanMetrics.Messages,
          { status, direction },
          resultMap.get(JSON.stringify(attributes)) ?? 0,
        );
      }
    }
  }
}
