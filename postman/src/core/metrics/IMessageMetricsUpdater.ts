export interface IMessageMetricsUpdater {
  // Sets the message gauges from the current row counts in the database.
  refresh(): Promise<void>;
}
