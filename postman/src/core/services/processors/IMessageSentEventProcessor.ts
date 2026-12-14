import { Direction } from "../../enums";

export interface IMessageSentEventProcessor {
  process(): Promise<void>;
}
import type { Address } from "../../types/primitives";

export type MessageSentEventProcessorConfig = {
  direction: Direction;
  initialFromBlock: number;
  originContractAddress: Address;
  maxBlocksToFetchLogs: number;
  blockConfirmation: number;
  isEOAEnabled: boolean;
  isCalldataEnabled: boolean;
  eventFilters?: {
    fromAddressFilter?: Address;
    toAddressFilter?: Address;
    calldataFilter?: {
      criteriaExpression: string;
      calldataFunctionInterface: string;
    };
  };
};
