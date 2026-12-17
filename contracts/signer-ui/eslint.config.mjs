import { nextjs } from "@lfdt-lineth/eslint-config/nextjs";

/** @type {import("eslint").Linter.Config[]} */
export default [
  {
    ignores: ["next.config.mjs"],
  },
  ...nextjs,
  {
    languageOptions: {
      parserOptions: {
        project: "./tsconfig.json",
        tsconfigRootDir: import.meta.dirname,
      },
    },
  },
  {
    rules: {
      "@typescript-eslint/no-unused-vars": ["error", { argsIgnorePattern: "^_" }],
      // Enforced since eslint-plugin-react-hooks 7.1; existing effects sync from storage and the wallet provider.
      "react-hooks/set-state-in-effect": "warn",
    },
  },
];
