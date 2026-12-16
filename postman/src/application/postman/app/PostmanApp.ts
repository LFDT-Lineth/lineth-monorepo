import { IApplication, ILogger, IMetricsService, WinstonLogger } from "@lfdt-lineth/shared-utils";
import { DataSource } from "typeorm";

import { PostmanConfig, PostmanOptions } from "./config/config";
import { getConfig } from "./config/utils";
import { buildPostmanServices, PostmanServices } from "./PostmanContainer";
import {
  IMessageMetricsUpdater,
  ISponsorshipMetricsUpdater,
  ITransactionMetricsUpdater,
  LineaPostmanMetrics,
} from "../../../core/metrics";
import { createPostmanApi } from "../../../infrastructure/api/PostmanApi";
import { MessageMetricsUpdater } from "../../../infrastructure/metrics/MessageMetricsUpdater";
import { PostmanMetricsService } from "../../../infrastructure/metrics/PostmanMetricsService";
import { SponsorshipMetricsUpdater } from "../../../infrastructure/metrics/SponsorshipMetricsUpdater";
import { TransactionMetricsUpdater } from "../../../infrastructure/metrics/TransactionMetricsUpdater";
import { DB } from "../../../infrastructure/persistence/dataSource";
import { IntervalPoller } from "../../../services/pollers";

// The message gauges are derived from the table, so they lag the database by up to this interval.
const MESSAGE_METRICS_REFRESH_INTERVAL_MS = 15_000;

export class PostmanApp {
  private readonly config: PostmanConfig;
  private readonly db: DataSource;
  private readonly logger: ILogger;
  private readonly postmanMetricsService: IMetricsService<LineaPostmanMetrics>;
  private readonly messageMetricsUpdater: IMessageMetricsUpdater;
  private readonly sponsorshipMetricsUpdater: ISponsorshipMetricsUpdater;
  private readonly transactionMetricsUpdater: ITransactionMetricsUpdater;
  private readonly messageMetricsPoller: IntervalPoller;
  private api?: IApplication;
  private services?: PostmanServices;

  constructor(options: PostmanOptions) {
    this.config = getConfig(options);
    this.logger = new WinstonLogger(PostmanApp.name, this.config.loggerOptions);

    this.db = DB.create(this.config.databaseOptions);
    this.postmanMetricsService = new PostmanMetricsService();
    this.messageMetricsUpdater = new MessageMetricsUpdater(this.db.manager, this.postmanMetricsService);
    this.sponsorshipMetricsUpdater = new SponsorshipMetricsUpdater(this.postmanMetricsService);
    this.transactionMetricsUpdater = new TransactionMetricsUpdater(this.postmanMetricsService);
    this.messageMetricsPoller = new IntervalPoller(
      { process: () => this.messageMetricsUpdater.refresh() },
      { pollingInterval: MESSAGE_METRICS_REFRESH_INTERVAL_MS },
      new WinstonLogger("MessageMetricsPoller", this.config.loggerOptions),
    );
  }

  public async start(): Promise<void> {
    await this.db.initialize();
    this.logger.info("Database initialized.");

    this.services = await buildPostmanServices(
      this.config,
      this.db,
      this.sponsorshipMetricsUpdater,
      this.transactionMetricsUpdater,
      this.logger,
    );

    this.api = createPostmanApi(
      this.config.apiConfig.port,
      this.postmanMetricsService,
      new WinstonLogger("ExpressApiApplication", this.config.loggerOptions),
    );

    this.services.l1ToL2App?.start();
    this.services.l2ToL1App?.start();
    this.services.databaseCleaningPoller?.start();
    this.messageMetricsPoller.start();
    this.api.start();
    this.logger.info("All services started.");
  }

  public async stop(): Promise<void> {
    // Wait for in-flight work (e.g. a claim being persisted) before closing the database under it.
    await Promise.all([
      this.services?.l1ToL2App?.stop(),
      this.services?.l2ToL1App?.stop(),
      this.services?.databaseCleaningPoller?.stop(),
      this.messageMetricsPoller.stop(),
    ]);
    this.api?.stop();
    await this.db.destroy();
    this.logger.info("All services stopped.");
  }
}
