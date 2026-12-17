import { ILogger } from "@lfdt-lineth/shared-utils";

import { IPoller } from "../../core/services/pollers/IPoller";

export interface IProcessable {
  process(): Promise<void>;
}

type IntervalPollerConfig = {
  pollingInterval: number;
};

export class IntervalPoller implements IPoller {
  private isPolling = false;
  private loop: Promise<void> = Promise.resolve();
  private wakeUp?: () => void;

  constructor(
    private readonly processor: IProcessable,
    private readonly config: IntervalPollerConfig,
    private readonly logger: ILogger,
  ) {}

  public start(): Promise<void> {
    if (this.isPolling) {
      this.logger.warn("Poller has already started.");
      return Promise.resolve();
    }
    this.logger.info("Starting poller.", { pollingInterval: this.config.pollingInterval });
    this.isPolling = true;
    this.loop = this.run();
    return this.loop;
  }

  /** Resolves once the in-flight `process()` has finished, so callers can release shared resources safely. */
  public async stop(): Promise<void> {
    this.logger.info("Stopping poller.");
    this.isPolling = false;
    this.wakeUp?.();
    await this.loop;
    this.logger.info("Poller stopped.");
  }

  private async run(): Promise<void> {
    while (this.isPolling) {
      try {
        await this.processor.process();
      } catch (error) {
        this.logger.error("Unhandled error in polling loop — continuing.", { error });
      }
      if (!this.isPolling) break;
      // stop() resolves this early so shutdown does not sit out a long interval (e.g. the DB cleaner's).
      await new Promise<void>((resolve) => {
        const timer = setTimeout(resolve, this.config.pollingInterval);
        this.wakeUp = () => {
          clearTimeout(timer);
          resolve();
        };
      });
    }
  }
}
