import { Proof } from "./IMerkleTreeService";
import { MessageProps } from "../../../entities/Message";
import {
  IMessageStatusReader,
  IMessageClaimer,
  IRateLimitChecker,
  IContractTransactionErrorParser,
} from "../../../services/contracts/IMessageServiceContract";
import { Address, Hash, MessageSent, Overrides } from "../../../types";

export interface ILinethRollupClient
  extends IMessageStatusReader, IMessageClaimer, IRateLimitChecker, IContractTransactionErrorParser {
  getMessageProof(messageHash: Hash): Promise<Proof>;
  // Last L2 block finalized on L1: L2→L1 messages above it cannot be claimed yet.
  getCurrentL2BlockNumber(): Promise<bigint>;
  estimateClaimGas(
    message: (MessageSent | MessageProps) & { feeRecipient?: Address; messageBlockNumber?: number },
    opts?: {
      claimViaAddress?: Address;
      overrides?: Overrides;
    },
  ): Promise<bigint>;
}
