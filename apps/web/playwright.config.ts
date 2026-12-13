import { existsSync } from "node:fs";
import { defineConfig } from "@playwright/test";

const local = "http://127.0.0.1:5173";
const systemChrome = existsSync(
  "C:/Program Files/Google/Chrome/Application/chrome.exe",
);
export default defineConfig({
  testDir: "./e2e",
  timeout: 60000,
  expect: { timeout: 10000 },
  workers: 1,
  use: {
    baseURL: process.env.E2E_BASE_URL || local,
    channel: process.env.E2E_BROWSER || (systemChrome ? "chrome" : undefined),
    headless: true,
  },
  webServer: process.env.E2E_BASE_URL
    ? undefined
    : {
        command: "node node_modules/vite/bin/vite.js",
        url: local,
        reuseExistingServer: !process.env.CI,
        timeout: 60000,
      },
});
