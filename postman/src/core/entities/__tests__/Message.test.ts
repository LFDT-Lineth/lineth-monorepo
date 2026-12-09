import { describe, it, expect } from "@jest/globals";

import { testMessage } from "../../../utils/testing/constants";
import { MESSAGE_STATUS_TRANSITIONS, MessageStatus } from "../../enums";

const withStatus = (status: MessageStatus) => testMessage({ status });

describe("Message.edit status transitions", () => {
  const allowed = Object.entries(MESSAGE_STATUS_TRANSITIONS).flatMap(([from, tos]) =>
    tos.map((to) => [from as MessageStatus, to]),
  );

  it.each(allowed)("allows %s -> %s", (from, to) => {
    const message = withStatus(from);
    message.edit({ status: to });
    expect(message.status).toBe(to);
  });

  it("throws on a transition not in the table and keeps the status", () => {
    const message = withStatus(MessageStatus.CLAIMED_SUCCESS);
    expect(() => message.edit({ status: MessageStatus.SENT, claimTxNonce: 1 })).toThrow(
      "Invalid message status transition: CLAIMED_SUCCESS -> SENT",
    );
    expect(message.status).toBe(MessageStatus.CLAIMED_SUCCESS);
    expect(message.claimTxNonce).toBeUndefined();
  });

  it("does not check transitions when the status is not edited", () => {
    const message = withStatus(MessageStatus.CLAIMED_SUCCESS);
    message.edit({ claimTxNonce: 1 });
    expect(message.claimTxNonce).toBe(1);
  });
});
