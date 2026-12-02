import { defineConfig } from "@playwright/test";

// Runs against a real `ael server` with the embedded dashboard.
// AEL_BIN points at a built binary (default ../ael-e2e, built by the setup).
export default defineConfig({
  testDir: "tests",
  globalSetup: "./tests/setup.ts",
  globalTeardown: "./tests/teardown.ts",
  workers: 1,
  fullyParallel: false,
  timeout: 30_000,
  use: { baseURL: "http://127.0.0.1:17350", locale: "zh-CN", trace: "retain-on-failure" },
  reporter: [["list"]],
});
