import { LoggerOptions } from "winston";
import { z } from "zod";

import {
  claimingOptionsSchema,
  listenerOptionsSchema,
  networkOptionsSchema,
  l2NetworkOptionsSchema,
  dbCleanerOptionsSchema,
  apiOptionsSchema,
} from "./schema";
import { DBOptions, DBCleanerConfig } from "../../../../infrastructure/persistence/config/types";

import type {
  SignerConfig,
  Web3SignerTlsConfig,
} from "../../../../infrastructure/blockchain/viem/signers/SignerConfig";

export type { SignerConfig, Web3SignerTlsConfig };

// Options are what callers pass in; configs are the parsed result with schema defaults applied.
export type ClaimingOptions = z.input<typeof claimingOptionsSchema>;
export type ListenerOptions = z.input<typeof listenerOptionsSchema>;
export type L1NetworkOptions = z.input<typeof networkOptionsSchema>;
export type L2NetworkOptions = z.input<typeof l2NetworkOptionsSchema>;
export type DBCleanerOptions = z.input<typeof dbCleanerOptionsSchema>;
export type ApiOptions = z.input<typeof apiOptionsSchema>;

export type PostmanOptions = {
  l1Options: L1NetworkOptions;
  l2Options: L2NetworkOptions;
  l1L2AutoClaimEnabled: boolean;
  l2L1AutoClaimEnabled: boolean;
  databaseOptions: DBOptions;
  databaseCleanerOptions?: DBCleanerOptions;
  loggerOptions?: LoggerOptions;
  apiOptions?: ApiOptions;
};

export type ClaimingConfig = z.output<typeof claimingOptionsSchema>;
export type ListenerConfig = z.output<typeof listenerOptionsSchema>;
export type L1NetworkConfig = z.output<typeof networkOptionsSchema>;
export type L2NetworkConfig = z.output<typeof l2NetworkOptionsSchema>;

export type PostmanConfig = {
  l1Config: L1NetworkConfig;
  l2Config: L2NetworkConfig;
  l1L2AutoClaimEnabled: boolean;
  l2L1AutoClaimEnabled: boolean;
  databaseOptions: DBOptions;
  databaseCleanerConfig: DBCleanerConfig;
  loggerOptions?: LoggerOptions;
  apiConfig: z.output<typeof apiOptionsSchema>;
};
