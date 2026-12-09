export interface IPoller {
  start(): Promise<void>;
  stop(): Promise<void>;
}
