import { PostmanConfig, PostmanOptions } from "./config";
import { postmanOptionsSchema } from "./schema";

/**
 * @notice Generates the configuration for the Postman service based on provided options.
 * @dev Validation and defaults come from the zod schema.
 * @param postmanOptions The options provided to configure the Postman service.
 * @return postmanConfig The complete configuration for the Postman service.
 */
export function getConfig(postmanOptions: PostmanOptions): PostmanConfig {
  const result = postmanOptionsSchema.safeParse(postmanOptions);
  if (!result.success) {
    const issues = result.error.issues.map((issue) => `  - ${issue.path.join(".")}: ${issue.message}`).join("\n");
    throw new Error(`Invalid postman configuration:\n${issues}`);
  }

  const { l1Options, l2Options, l1L2AutoClaimEnabled, l2L1AutoClaimEnabled, databaseCleanerOptions, apiOptions } =
    result.data;

  return {
    l1Config: l1Options,
    l2Config: l2Options,
    l1L2AutoClaimEnabled,
    l2L1AutoClaimEnabled,
    // Kept as given so it keeps its TypeORM type; the schema only checks `type`.
    databaseOptions: postmanOptions.databaseOptions,
    databaseCleanerConfig: databaseCleanerOptions,
    loggerOptions: postmanOptions.loggerOptions,
    apiConfig: apiOptions,
  };
}
