import { describe, it, expect } from "@jest/globals";
import { ILogger } from "@lfdt-lineth/shared-utils";
import { mock } from "jest-mock-extended";
import { DataSource } from "typeorm";

import {
  TEST_CONTRACT_ADDRESS_1,
  TEST_CONTRACT_ADDRESS_2,
  TEST_L1_SIGNER_PRIVATE_KEY,
  TEST_L2_SIGNER_PRIVATE_KEY,
} from "../../../../utils/testing/constants";
import { getConfig } from "../config/utils";
import { buildPostmanServices } from "../PostmanContainer";

jest.mock("../../../../infrastructure/blockchain/viem", () => ({
  ...jest.requireActual("../../../../infrastructure/blockchain/viem"),
  createChainContext: jest.fn(async () => ({
    chainId: 59144,
    publicClient: {},
    walletClient: {},
    account: { address: "0x00000000000000000000000000000000000000aa" },
    signer: {},
  })),
}));

const SECRET_RPC_URL = "http://secret-rpc.example:8545/apikey123";
const DB_PASSWORD = "db-secret-password";

describe("buildPostmanServices", () => {
  it("logs one startup line without RPC URLs, private keys or the database password", async () => {
    const config = getConfig({
      l1Options: {
        rpcUrl: SECRET_RPC_URL,
        messageServiceContractAddress: TEST_CONTRACT_ADDRESS_1,
        listener: {},
        claiming: { signer: { type: "private-key", privateKey: TEST_L1_SIGNER_PRIVATE_KEY } },
      },
      l2Options: {
        rpcUrl: SECRET_RPC_URL,
        messageServiceContractAddress: TEST_CONTRACT_ADDRESS_2,
        listener: {},
        claiming: { signer: { type: "private-key", privateKey: TEST_L2_SIGNER_PRIVATE_KEY } },
      },
      l1L2AutoClaimEnabled: false,
      l2L1AutoClaimEnabled: false,
      databaseOptions: { type: "postgres", password: DB_PASSWORD },
    });
    const logger = mock<ILogger>();

    await buildPostmanServices(config, mock<DataSource>(), mock(), mock(), logger);

    const startup = logger.info.mock.calls.filter(([msg]) => msg === "Postman starting.");
    expect(startup).toHaveLength(1);
    const meta = startup[0][1] as Record<string, unknown>;
    expect(meta).toMatchObject({
      l1ChainId: 59144,
      l1MessageServiceAddress: TEST_CONTRACT_ADDRESS_1,
      l2MessageServiceAddress: TEST_CONTRACT_ADDRESS_2,
      l1L2AutoClaimEnabled: false,
    });
    const serialized = JSON.stringify(meta);
    for (const secret of [SECRET_RPC_URL, TEST_L1_SIGNER_PRIVATE_KEY, TEST_L2_SIGNER_PRIVATE_KEY, DB_PASSWORD]) {
      expect(serialized).not.toContain(secret);
    }
  });
});
