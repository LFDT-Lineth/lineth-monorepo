export enum MessageStatus {
  SENT = "SENT",
  TRANSACTION_SIZE_COMPUTED = "TRANSACTION_SIZE_COMPUTED",
  ANCHORED = "ANCHORED",
  PENDING = "PENDING",
  CLAIMED_SUCCESS = "CLAIMED_SUCCESS",
  CLAIMED_REVERTED = "CLAIMED_REVERTED",
  NON_EXECUTABLE = "NON_EXECUTABLE",
  ZERO_FEE = "ZERO_FEE",
  FEE_UNDERPRICED = "FEE_UNDERPRICED",
  EXCLUDED = "EXCLUDED",
  NEEDS_MANUAL_INTERVENTION = "NEEDS_MANUAL_INTERVENTION",
}

const CLAIM_OUTCOMES = [
  MessageStatus.PENDING,
  MessageStatus.CLAIMED_SUCCESS,
  MessageStatus.ZERO_FEE,
  MessageStatus.NON_EXECUTABLE,
  MessageStatus.FEE_UNDERPRICED,
];

// Statuses each status may move to through `Message.edit`. An empty list is a final status.
export const MESSAGE_STATUS_TRANSITIONS: Record<MessageStatus, readonly MessageStatus[]> = {
  [MessageStatus.SENT]: [MessageStatus.ANCHORED, MessageStatus.CLAIMED_SUCCESS],
  // L1 → L2 computes the tx size first; L2 → L1 claims anchored messages directly.
  [MessageStatus.ANCHORED]: [MessageStatus.TRANSACTION_SIZE_COMPUTED, ...CLAIM_OUTCOMES],
  [MessageStatus.TRANSACTION_SIZE_COMPUTED]: CLAIM_OUTCOMES,
  [MessageStatus.FEE_UNDERPRICED]: CLAIM_OUTCOMES,
  [MessageStatus.PENDING]: [
    MessageStatus.SENT,
    MessageStatus.CLAIMED_SUCCESS,
    MessageStatus.CLAIMED_REVERTED,
    MessageStatus.NEEDS_MANUAL_INTERVENTION,
  ],
  [MessageStatus.CLAIMED_SUCCESS]: [],
  [MessageStatus.CLAIMED_REVERTED]: [],
  [MessageStatus.NON_EXECUTABLE]: [],
  [MessageStatus.ZERO_FEE]: [],
  [MessageStatus.EXCLUDED]: [],
  [MessageStatus.NEEDS_MANUAL_INTERVENTION]: [],
};
