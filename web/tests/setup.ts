// What the flows share: people, trains, and a hand on the clock.

import { randomInt, randomUUID } from "node:crypto";
import { expect, test as base, type BrowserContext, type Page } from "@playwright/test";
import pg from "pg";

export const SITE = "http://127.0.0.1:18080";
export const DATABASE_URL = process.env.TEST_DATABASE_URL ?? "postgres://postgres@127.0.0.1:55432/rail_web?sslmode=disable";

type Fixtures = { db: pg.Client };
export const test = base.extend<Fixtures>({
  db: async ({}, use) => {
    const db = new pg.Client({ connectionString: DATABASE_URL });
    await db.connect();
    await use(db);
    await db.end();
  },
  context: async ({ context }, use) => {
    await comesFrom(context, address());
    await use(context);
  },
  // Every flow also proves that the page breaks no rule of its own policy, and
  // never asks so often that the server tells it to slow down.
  page: async ({ page }, use) => {
    const problems: string[] = [];
    page.on("pageerror", (e) => problems.push(e.message));
    page.on("console", (m) => { if (/Content Security Policy|Minified React|Warning:/.test(m.text())) problems.push(m.text()); });
    page.on("response", (r) => { if (r.status() === 429) problems.push(`too many requests: ${r.url()}`); });
    await use(page);
    expect(problems).toEqual([]);
  },
});
// comesFrom gives a browser an address of its own, for our server only: the
// payment provider is another origin and takes no such header.
export const comesFrom = (context: BrowserContext, ip: string) =>
  context.route(`${SITE}/**`, (route) => route.continue({ headers: { ...route.request().headers(), "x-forwarded-for": ip } }));
export const address = () => `10.${randomInt(256)}.${randomInt(256)}.${randomInt(1, 255)}`;

// aRun gives a test a run that nobody has booked, on sale for hours yet.
// opensIn moves its opening, in seconds from now.
export async function aRun(db: pg.Client, { opensIn = -60, berths = 0 } = {}) {
  const { rows } = await db.query(
    `UPDATE runs SET opens_at = now() + make_interval(secs => $1), created_at = 'epoch'
     WHERE id = (SELECT id FROM runs r WHERE kind = 'visitor' AND timetabled AND has_berths AND charted_at IS NULL AND created_at > 'epoch'
       AND closes_at > now() + interval '3 hours' ORDER BY random() LIMIT 1 FOR UPDATE SKIP LOCKED) RETURNING id`, [opensIn]);
  expect(rows, "a run that is free for this test").toHaveLength(1);
  const id = rows[0].id as string;
  if (berths) await db.query(`DELETE FROM berths WHERE run_id = $1 AND id NOT IN (SELECT id FROM berths WHERE run_id = $1 ORDER BY coach, number LIMIT $2)`, [id, berths]);
  return id;
}

export const title = (page: Page, words: string | RegExp) => expect(page.locator("#panel h1")).toHaveText(words);

// sameAfterReload is the promise of the booking page: the server knows where you are.
export async function sameAfterReload(page: Page, words: string | RegExp) {
  await title(page, words);
  await page.reload();
  await title(page, words);
}

export async function fillIn(page: Page, name = "Asha Rao") {
  await page.getByRole("textbox", { name: "Name" }).fill(name);
  await page.getByRole("spinbutton", { name: "Age" }).fill("34");
  await page.getByRole("combobox", { name: "Gender" }).selectOption("F");
}

export async function checkCode(page: Page) {
  const code = /code is (\d{6})/.exec(await page.getByText(/Simulated message/).innerText())![1]!;
  await page.getByLabel("One-time code").fill(code);
  await page.getByRole("button", { name: "Check code" }).click();
  await expect(page.getByText("One-time code checked.")).toBeVisible();
}

// hold takes someone from the train to berths that are kept for them.
export async function hold(page: Page, run: string) {
  await page.goto(`/book/${run}`);
  await fillIn(page);
  await page.getByRole("button", { name: "Continue" }).click();
  await title(page, "Your turn");
  await checkCode(page);
  await page.getByRole("button", { name: "Book", exact: true }).click();
  await title(page, "These berths are yours for now");
}

export async function openPayment(page: Page) {
  await page.getByRole("checkbox", { name: /no refund/ }).check();
  await page.getByRole("button", { name: /^Pay ₹|Try again/ }).click();
  await expect(page.getByRole("dialog", { name: "Simulated payment" })).toBeVisible();
}
export async function pay(page: Page) {
  await openPayment(page);
  await page.getByRole("button", { name: "Pay", exact: true }).click();
}

// crowd joins the queue as so many other people.
export async function crowd(run: string, size: number) {
  const { solve } = await import("../src/book/proof.ts");
  const { request } = await import("@playwright/test");
  await Promise.all(Array.from({ length: size }, async () => {
    const someone = await request.newContext({ baseURL: SITE, extraHTTPHeaders: { "X-Forwarded-For": address(), Origin: SITE } });
    const guest = await someone.post("/auth/guest", { data: { display_name: "Guest" } });
    expect(guest.status()).toBe(201);
    const { user_id } = await guest.json();
    const { proof_bits } = await (await someone.get(`/api/runs/${run}/status?from=0&to=1`)).json();
    const joined = await someone.post(`/api/runs/${run}/queue`, { data: { proof: await solve(`${run}.${user_id}`, proof_bits) }, headers: { "Idempotency-Key": randomUUID() } });
    expect(joined.ok()).toBe(true);
    await someone.dispose();
  }));
}
