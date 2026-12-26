// Two kinds of browser tests. "flows" drives a real server with the pretend
// payment and sign-in providers. "pages" answers for the server, so that every
// state can be shown, checked and photographed.

import { randomBytes } from "node:crypto";
import { defineConfig, devices } from "@playwright/test";
import { RECORDING } from "./tests/fake.ts";
import { DATABASE_URL, SITE } from "./tests/setup.ts";

const secret = () => randomBytes(32).toString("hex");
const PAGES = "http://127.0.0.1:4173";
const PAY = "http://127.0.0.1:18091";
const ID = "http://127.0.0.1:8092";
const ci = Boolean(process.env.CI);

const providers = {
  FAKEPAY_KEY_SECRET: secret(), FAKEPAY_WEBHOOK_SECRET: secret(),
  GOOGLE_CLIENT_ID: "browser-tests", GOOGLE_CLIENT_SECRET: secret(),
};
const flows = [
  { command: "go run ./cmd/fakepay", cwd: "..", port: 18091, timeout: 180_000, env: { ...providers, FAKEPAY_ADDR: "127.0.0.1:18091", FAKEPAY_WEBHOOK_URL: `${SITE}/webhooks/fakepay` } },
  { command: "go run ./cmd/fakeid", cwd: "..", port: 8092, timeout: 180_000, env: providers },
  {
    command: "go run ./cmd/api", cwd: "..", url: `${SITE}/readyz`, timeout: 180_000,
    env: {
      ...providers, DATABASE_URL, API_ADDR: "127.0.0.1:18080", METRICS_ADDR: "127.0.0.1:19090", PUBLIC_URL: SITE, SESSION_SECRET: secret(),
      REDIS_URL: process.env.TEST_REDIS_URL ?? "redis://127.0.0.1:6379", DEMO_PROVIDER: "fakepay", FAKEPAY_URL: PAY, GOOGLE_ISSUER: ID,
      SMTP_HOST: "", OPERATOR_PASSWORD: "", RAZORPAY_KEY_ID: "", RUSH_BOTS: "60",
      // Every test comes from an address of its own, and nobody waits long.
      TRUSTED_PROXIES: "127.0.0.0/8", PROOF_BITS: "4", ADMISSION_RATE: "4", TURN_PAUSE_SECONDS: "1",
    },
  },
];
const pages = [{ command: "node tests/serve.ts", url: RECORDING, timeout: 60_000 }];
const only = process.argv.find((a) => a.startsWith("--project="))?.split("=")[1];

export default defineConfig({
  testDir: "tests",
  fullyParallel: true,
  forbidOnly: ci,
  workers: 4,
  timeout: 60_000,
  expect: { timeout: 15_000, toHaveScreenshot: { maxDiffPixelRatio: 0.02, animations: "disabled" } },
  snapshotPathTemplate: "tests/pictures/{arg}{ext}",
  reporter: ci ? [["list"], ["html", { open: "never" }]] : "line",
  use: { ...devices["Desktop Chrome"], locale: "en-IN", timezoneId: "Asia/Kolkata", trace: "retain-on-failure" },
  projects: [
    { name: "flows", testMatch: ["flows.spec.ts", "speed.spec.ts"], use: { baseURL: SITE } },
    { name: "pages", testMatch: "pages.spec.ts", use: { baseURL: PAGES } },
  ],
  webServer: [...(only === "pages" ? [] : flows), ...(only === "flows" ? [] : pages)],
});
