import { defineConfig } from "@playwright/test";
export default defineConfig({
  globalSetup: "./e2e/global-setup.ts",
  webServer:
    process.env.E2E_UI_CONTRACT === "1"
      ? {
          command: "npm run dev",
          url: "http://localhost:5173",
          reuseExistingServer: true,
        }
      : undefined,
  testDir: "e2e",
  timeout: 60000,
  fullyParallel: false,
  workers: 1,
  retries: 0,
  use: {
    baseURL: process.env.E2E_BASE_URL || "http://localhost:8080",
    trace: "retain-on-failure",
  },
  projects: [
    {
      name: "chromium",
      use: {
        browserName: "chromium",
        channel: process.env.E2E_CHANNEL || undefined,
      },
    },
  ],
});
