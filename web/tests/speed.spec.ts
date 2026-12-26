// Budgets, measured on the real server because it compresses what it sends.

import { expect } from "@playwright/test";
import { aRun, test } from "./setup.ts";

const SCRIPT = 150 * 1024; // compressed, before someone books
const CONTENT = 2500; // milliseconds on a mid-range phone

test("script and main content stay within their budgets", async ({ page, db }) => {
  const run = await aRun(db);
  const phone = await page.context().newCDPSession(page);
  await phone.send("Emulation.setCPUThrottlingRate", { rate: 4 });
  await phone.send("Network.enable");
  await phone.send("Network.emulateNetworkConditions", { offline: false, latency: 150, downloadThroughput: (1.6 * 1024 * 1024) / 8, uploadThroughput: (750 * 1024) / 8 });
  await page.setViewportSize({ width: 360, height: 740 });
  for (const path of ["/search", "/trains?from=BCT&to=NDLS", `/trains/${run}`]) {
    await phone.send("Network.clearBrowserCache");
    await page.goto(path);
    await expect(page.locator("#page h1")).toBeVisible();
    await page.waitForTimeout(1500);
    const { script, content } = await page.evaluate(() => new Promise<{ script: number; content: number }>((done) => {
      const scripts = performance.getEntriesByType("resource").filter((r) => /\.js$/.test(r.name)) as PerformanceResourceTiming[];
      new PerformanceObserver((list) => done({ script: scripts.reduce((n, r) => n + r.encodedBodySize, 0), content: list.getEntries().at(-1)!.startTime }))
        .observe({ type: "largest-contentful-paint", buffered: true });
    }));
    console.log(`${path.slice(0, 12)}: ${(script / 1024).toFixed(1)} kB of script, main content after ${Math.round(content)} ms`);
    expect(script).toBeLessThan(SCRIPT);
    expect(content).toBeLessThan(CONTENT);
  }
});
