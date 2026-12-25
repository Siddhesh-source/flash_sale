// Every state of every page: it says the right thing, says it again after a
// reload, fits a small screen, has no serious accessibility fault and looks as
// it did. New pictures: npx playwright test --project=pages --update-snapshots

import AxeBuilder from "@axe-core/playwright";
import { expect, test, type Page } from "@playwright/test";
import { answerWith, at, BOOKING, booking, NOW, PNR, RECORDING, RUN, ticketOf, world, type World } from "./fake.ts";

type Case = { name: string; path?: string; heading: string | RegExp; says?: string | RegExp; set?: (w: World) => void; act?: (page: Page, w: World) => Promise<void> };
const book = `/book/${RUN}`;
const admitted = { state: "admitted", ahead: 0, verified: true, books_from: at(-1), expires_at: at(4) } as const;
const full = (w: World) => { w.place = { ...admitted }; w.status!.free_berths = 0; w.saved[`full:${RUN}`] = "0-5"; };
const account = (w: World) => { w.user = { ...w.user!, display_name: "Asha Rao", account: true }; w.people = [{ name: "Asha Rao", age: 34, gender: "F" }, { name: "Meera Das", age: 71, gender: "F", needs_lower: true }]; };
const has = (...args: Parameters<typeof booking>) => (w: World) => {
  w.bookings = [booking(...args)];
  w.ticket = ticketOf(w, []);
};

const CASES: Case[] = [
  // The booking page.
  { name: "plan", heading: "Who is travelling?", says: "Nobody is waiting" },
  { name: "plan-early", heading: "Opens at 11:30", says: "no need to be first", set: (w) => { w.run.opens_at = at(20); w.status!.state = "scheduled"; } },
  { name: "plan-account", heading: "Who is travelling?", says: "Save these passengers", set: account },
  { name: "closed", heading: "Booking has closed", set: (w) => { w.run.closes_at = at(-5); } },
  { name: "waiting", heading: "Opens at 11:30", says: "You are in", set: (w) => { w.run.opens_at = at(20); w.place.state = "waiting"; } },
  { name: "queued", heading: "You are in the queue", says: "1,240", set: (w) => { w.place = { state: "queued", ahead: 1240, verified: false }; } },
  { name: "queued-hopeless", heading: "You are in the queue", says: "You can leave now", set: (w) => { w.place = { state: "queued", ahead: 1240, verified: false }; w.status!.free_berths = 0; } },
  { name: "admitted-code", heading: "Your turn", says: "We sent a code to", set: (w) => { w.place = { ...admitted, verified: false }; } },
  { name: "admitted", heading: "Your turn", says: "One-time code checked", set: (w) => { w.place = { ...admitted }; } },
  { name: "admitted-picked", heading: "Your turn", says: "You picked", set: (w) => { w.place = { ...admitted }; }, act: async (page) => {
    await page.locator("#grid .berth.free").nth(1).click();
    await page.locator("#grid .berth.free").nth(2).click();
  } },
  { name: "full", heading: "No berths for this journey", says: "Or wait for a berth", set: full },
  { name: "lapsed", heading: "Your turn has passed", set: (w) => { w.place.state = "lapsed"; } },
  { name: "held", heading: "These berths are yours for now", says: "Held until", set: has("held", "none") },
  { name: "held-failed", heading: "That payment failed", says: "No money was taken", set: has("held", "failed") },
  { name: "held-processing", heading: "Payment sent. We are confirming it.", says: "safe to close", set: has("held", "processing") },
  { name: "held-last-minute", heading: "These berths are yours for now", says: "too late to start a payment", set: has("held", "none", { pay_by: at(0.6) }) },
  { name: "waitlist-offered", heading: "A waitlist place is kept for you", set: has("wl_offered", "none") },
  { name: "waitlisted", heading: "Waitlist 3. It may not be confirmed.", set: has("waitlisted", "paid", { wl_number: 3 }) },
  { name: "booked", heading: "Ticket confirmed", says: PNR, set: has("booked", "paid", { pnr: PNR }) },
  { name: "cancelled", heading: "Ticket cancelled", says: "has no refund", set: has("cancelled", "paid", { pnr: PNR }) },
  { name: "unconfirmed", heading: "Not confirmed", set: (w) => { has("chart_cancelled", "refunding", { wl_number: 3 })(w); w.run.closes_at = at(-5); w.run.chart_at = at(-5); } },
  { name: "expired", heading: "Your hold ended", says: "You were not charged", set: has("expired", "none") },
  { name: "late", heading: "Your booking ended before payment arrived", set: has("expired", "refunding") },
  { name: "review", heading: "We are checking your payment", set: has("expired", "review") },
  { name: "trouble", heading: "We are having trouble", says: "The queue is resting", set: (w) => { w.status = null; } },
  { name: "unreachable", heading: "These berths are yours for now", says: "We cannot reach the server", set: has("held", "none"), act: async (_, w) => { w.down = true; } },
  { name: "news", heading: "Who is travelling?", says: "A payment arrived that we could not use", set: (w) => { w.news = [{ booking_id: BOOKING, run_id: "other", kind: "payment_refunded", at: NOW }]; } },
  // The others.
  { name: "search", path: "/search", heading: "Where are you going?", says: "Opens next", set: (w) => { w.saved.recent = [{ from: "BCT", to: "KOTA" }]; } },
  { name: "search-wrong", path: "/search", heading: "Where are you going?", says: "No station is called", act: async (page) => {
    await page.getByLabel("To", { exact: true }).fill("Atlantis");
    await page.getByRole("button", { name: "Find trains" }).click();
  } },
  { name: "trains", path: "/trains?from=BCT&to=NDLS&date=2026-07-16", heading: "Trains", says: "Next train with berths" },
  { name: "trains-none", path: "/trains?from=BCT&to=NDLS&date=2026-07-16", heading: "Trains", says: "No direct train", set: (w) => { w.trains = []; } },
  { name: "train", path: `/trains/${RUN}`, heading: /Sahyadri Express/ },
  { name: "train-lost", path: "/trains/55555555-5555-4555-8555-555555555555", heading: /./, says: /train/i },
  { name: "ticket", path: `/tickets/${PNR}`, heading: "Confirmed", set: (w) => {
    has("booked", "paid", { pnr: PNR })(w);
    w.ticket = ticketOf(w, [{ at: at(-9), kind: "reserved" }, { at: at(-8), kind: "payment_failed", amount_paise: 421000, reference: "pay_Qa81" }, { at: at(-7), kind: "paid", amount_paise: 421000, reference: "pay_Qa82" }]);
  } },
  { name: "ticket-refunding", path: `/tickets/${BOOKING}`, heading: "Cancelled", says: "Not yet", set: (w) => {
    has("cancelled", "refunding", { wl_number: 3 })(w);
    w.ticket = ticketOf(w, [{ at: at(-9), kind: "reserved" }, { at: at(-7), kind: "paid", amount_paise: 421000, reference: "pay_Qa82" }, { at: at(-2), kind: "ended" }, { at: at(-2), kind: "refund_started", amount_paise: 409000, reference: "rfnd_Qa83" }]);
  } },
  { name: "ticket-cancelling", path: `/tickets/${BOOKING}`, heading: "On the waitlist", says: "You get ₹4,090 back", set: (w) => {
    has("waitlisted", "paid", { wl_number: 3 })(w);
    w.ticket = ticketOf(w, [{ at: at(-9), kind: "reserved" }, { at: at(-7), kind: "paid", amount_paise: 421000, reference: "pay_Qa82" }]);
  }, act: async (page) => { await page.getByRole("button", { name: "Cancel this ticket" }).click(); } },
  { name: "ticket-lost", path: `/tickets/${BOOKING}`, heading: "This trip is not here" },
  { name: "trips", path: "/trips", heading: "My trips", says: "Refunds under way", set: (w) => { account(w); w.bookings = [booking("booked", "paid", { pnr: PNR }), booking("expired", "refunding", { id: "66666666-6666-4666-8666-666666666666" })]; } },
  { name: "trips-none", path: "/trips", heading: "No trips yet", set: (w) => { w.user = null; } },
  { name: "sign-in", path: "/account", heading: "Sign in", set: (w) => { w.user = null; } },
  { name: "account", path: "/account", heading: "Asha Rao", says: "Safari on iPhone", set: account },
  { name: "lost", path: "/nowhere", heading: "There is no such page" },
];

const WIDTHS = [[320, 700], [768, 1024], [1440, 900]] as const;

for (const { name, path = book, heading, says, set, act } of CASES) {
  test(name, async ({ page }) => {
    const w = world();
    set?.(w);
    await answerWith(page, w);
    const looksRight = async () => {
      await expect(page.locator("#page h1")).toHaveText(heading);
      await act?.(page, w);
      if (says) await expect(page.locator("body")).toContainText(says);
    };
    await page.setViewportSize({ width: 320, height: 700 });
    await page.goto(path);
    await looksRight();
    w.down = false;
    await page.reload();
    await looksRight();
    const isTrouble = name === "trouble";
    if ((path === book && !isTrouble) || path.startsWith("/trains/1")) await expect(page.locator("#chart .coach").first()).toBeVisible();
    for (const [width, height] of WIDTHS) {
      await page.setViewportSize({ width, height });
      const wide = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
      expect(wide, `nothing sticks out at ${width} px`).toBeLessThanOrEqual(0);
      await page.evaluate(() => scrollTo(0, 0));
      const { violations, incomplete } = await new AxeBuilder({ page }).analyze();
      // axe is only unsure about words in the very colour behind them. We are not.
      const unseen = incomplete.flatMap((v) => v.nodes).filter((n) => n.any.some((c) => c.data?.messageKey === "equalRatio")).map((n) => n.target.join(" "));
      expect(unseen, `invisible words at ${width} px`).toEqual([]);
      const serious = violations.filter((v) => ["serious", "critical"].includes(v.impact ?? "")).map((v) => `${v.id}: ${v.nodes.map((n) => n.target.join(" ")).slice(0, 3).join(", ")}`);
      expect(serious, `accessibility at ${width} px`).toEqual([]);
      // The coach plan is the same in every state of a booking: one picture of it will do.
      const file = `${name}-${width}.png`;
      if (path !== book || ["plan", "news"].includes(name)) await expect(page).toHaveScreenshot(file, { fullPage: true });
      else if (width < 1000) await expect(page.locator("#panel")).toHaveScreenshot(file);
      else await expect(page).toHaveScreenshot(file);
    }
  });
}

test("the recorded rush plays without a server", async ({ page }) => {
  const asked: string[] = [];
  page.on("request", (r) => { if (/\/(api|auth)\//.test(r.url())) asked.push(r.url()); });
  await page.setViewportSize({ width: 320, height: 700 });
  await page.goto(RECORDING);
  await expect(page.getByText("Recording, not live.")).toBeVisible();
  await expect(page.locator("#proof strong").first()).toHaveText("0");
  await expect(page.locator("#lines li").first()).toBeVisible({ timeout: 45_000 });
  await page.getByRole("button", { name: "Try to sell a berth twice" }).click();
  await expect(page.getByText("Postgres refused:")).toBeVisible();
  expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBeLessThanOrEqual(0);
  const { violations } = await new AxeBuilder({ page }).analyze();
  expect(violations.filter((v) => ["serious", "critical"].includes(v.impact ?? "")).map((v) => v.id)).toEqual([]);
  expect(asked).toEqual([]);
});
