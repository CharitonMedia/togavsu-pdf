// Togavsu: new file. Browser smoke test for the Togavsu module build (PRD
// section 12 "Browser smoke", MOD-PDF-15): the built UI runs inside a frame
// sandboxed exactly like Togavsu's module frame. Modeled on playwright.config.ts.
// Run `pnpm build:togavsu` first (or `pnpm test:togavsu-smoke`). No time limits
// are set: the PRD states none.
import { defineConfig, devices } from "@playwright/test";

export default defineConfig({
  testDir: "./smoke-togavsu",
  testMatch: "**/*.smoke.ts",
  // Togavsu: steps print as they finish, so a CI log shows how far a test got.
  reporter: [["list", { printSteps: true }]],
  timeout: 0,
  expect: {
    timeout: 0,
  },
  use: {
    ...devices["Desktop Chrome"],
    acceptDownloads: true,
    // Same override as playwright.config.ts: a system or separately installed
    // Chromium when Playwright's managed download isn't available.
    launchOptions: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE
      ? { executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE }
      : {},
  },
});
