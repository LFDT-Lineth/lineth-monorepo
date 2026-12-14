import { WinstonLogger } from "@lfdt-lineth/shared-utils";
import * as dotenv from "dotenv";

import { loadPostmanOptionsFromEnv } from "./application/postman/app/config/envLoader";
import { PostmanApp } from "./application/postman/app/PostmanApp";
import { wait } from "./core/utils/shared";

dotenv.config();

const bootstrapLogger = new WinstonLogger("Bootstrap");
let app: PostmanApp | undefined;
// A claim cycle can wait up to the receipt timeout (minutes); do not hold SIGTERM that long.
// Below the default Kubernetes terminationGracePeriodSeconds (30s) so we exit before SIGKILL.
const SHUTDOWN_TIMEOUT_MS = 25_000;

async function main() {
  const options = loadPostmanOptionsFromEnv();
  app = new PostmanApp(options);
  await app.start();
}

async function shutdown() {
  bootstrapLogger.info("Shutdown signal received — draining services.");
  try {
    await Promise.race([
      app?.stop(),
      wait(SHUTDOWN_TIMEOUT_MS).then(() => {
        throw new Error("Shutdown timed out.");
      }),
    ]);
  } catch (error) {
    bootstrapLogger.warn("Shutdown did not complete — exiting with work in flight.", { error });
    process.exit(1);
  }
  process.exit(0);
}

main().catch((error: unknown) => {
  bootstrapLogger.error("Fatal startup error.", error);
  process.exit(1);
});

process.on("SIGINT", shutdown);
process.on("SIGTERM", shutdown);
