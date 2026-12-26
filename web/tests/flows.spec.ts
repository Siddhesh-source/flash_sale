import { expect, type Page } from "@playwright/test";
import { address, aRun, checkCode, comesFrom, crowd, fillIn, hold, openPayment, pay, sameAfterReload, SITE, test, title } from "./setup.ts";

test("from a search to a ticket, with a reload at every step", async ({ page, db }) => {
  await page.goto("/");
  await expect(page).toHaveURL(/\/search$/);
  await page.getByLabel("From", { exact: true }).fill("bct");
  await page.getByLabel("To", { exact: true }).fill("delhi");
  await page.getByRole("button", { name: "Find trains" }).click();
  await expect(page).toHaveURL(/\/trains\?from=BCT&to=NDLS&date=/);
  await expect(page.locator("#found")).toContainText("departure");
  await page.reload();
  await expect(page.locator("#found")).toContainText("departure");
  await page.getByRole("link", { name: /^Stops and berths of/ }).first().click();
  await expect(page).toHaveURL(/\/trains\/[0-9a-f-]{36}/);
  await page.reload();
  await expect(page.getByRole("table")).toBeVisible();

  const run = await aRun(db);
  await page.goto(`/book/${run}`);
  await sameAfterReload(page, "Who is travelling?");
  await fillIn(page);
  await page.reload();
  await expect(page.getByRole("textbox", { name: "Name" })).toHaveValue("Asha Rao");
  await page.getByRole("button", { name: "Continue" }).click();
  await sameAfterReload(page, "Your turn");
  await checkCode(page);
  await page.reload();
  await page.getByRole("button", { name: "Book", exact: true }).click();
  await sameAfterReload(page, "These berths are yours for now");
  await pay(page);
  await sameAfterReload(page, "Ticket confirmed");
  await page.getByRole("link", { name: "Open the ticket" }).click();
  await expect(page).toHaveURL(/\/tickets\/DEMO-\w+$/);
  await page.reload();
  await expect(page.getByRole("heading", { name: "Confirmed" })).toBeVisible();
  await expect(page.locator(".money")).toContainText("Paid ₹");

  await page.getByRole("button", { name: "Cancel this ticket" }).click();
  await expect(page.getByText("you get no refund")).toBeVisible();
  await page.getByRole("button", { name: "Yes, cancel it" }).click();
  await expect(page.getByRole("heading", { name: "Cancelled", exact: true })).toBeVisible();
  await page.goto(`/book/${run}`);
  await sameAfterReload(page, "Ticket cancelled");
  await page.goto("/trips");
  await expect(page.locator(".trips")).toContainText("Cancelled");
});

test("the whole booking with the keyboard alone", async ({ page, db }) => {
  await page.goto(`/book/${await aRun(db)}`);
  await title(page, "Who is travelling?");
  // press moves to the first thing that matches by Tab alone, as a person would.
  const reach = async (name: string | RegExp, role: "button" | "textbox" | "checkbox" | "spinbutton" | "combobox" = "button") => {
    const target = page.getByRole(role, typeof name === "string" ? { name, exact: true } : { name }).first();
    await expect(target).toBeEnabled();
    for (let i = 0; i < 60; i++) {
      if (await target.evaluate((el) => el === document.activeElement)) return;
      await page.keyboard.press("Tab");
    }
    throw new Error(`Tab never reached ${name}`);
  };
  await reach("Name", "textbox");
  await page.keyboard.type("Ravi Iyer");
  await reach("Age", "spinbutton");
  await page.keyboard.type("61");
  await reach("Gender", "combobox");
  await page.keyboard.press("m");
  await reach("Continue");
  await page.keyboard.press("Enter");
  await title(page, "Your turn");
  const code = /code is (\d{6})/.exec(await page.getByText(/Simulated message/).innerText())![1]!;
  await reach("One-time code", "textbox");
  await page.keyboard.type(code);
  await page.keyboard.press("Enter");
  await expect(page.getByText("One-time code checked.")).toBeVisible();
  await reach("Book");
  await page.keyboard.press("Enter");
  await title(page, "These berths are yours for now");
  await reach(/no refund/, "checkbox");
  await page.keyboard.press("Space");
  await reach(/^Pay ₹/);
  await page.keyboard.press("Enter");
  await expect(page.getByRole("dialog")).toBeVisible();
  await reach("Pay");
  await page.keyboard.press("Enter");
  await title(page, "Ticket confirmed");
});

test("joining before opening, then a turn", async ({ page, db }) => {
  const run = await aRun(db, { opensIn: 14 });
  await page.goto(`/book/${run}`);
  await title(page, /^Opens at/);
  await fillIn(page);
  await page.getByRole("button", { name: "Join the queue" }).click();
  await expect(page.getByText("Your place is drawn at random")).toBeVisible();
  await page.reload();
  await expect(page.getByText("Your place is drawn at random")).toBeVisible();
  await expect(page.locator("#panel h1")).toHaveText("Your turn", { timeout: 40_000 });
});

test("the network goes away in the queue and comes back", async ({ page, context, db }) => {
  const run = await aRun(db, { opensIn: 12 });
  await page.goto(`/book/${run}`);
  await fillIn(page);
  await page.getByRole("button", { name: "Join the queue" }).click();
  await expect(page.getByText("Your place is drawn at random")).toBeVisible();
  await crowd(run, 90);
  await expect(page.locator("#panel h1")).toHaveText(/You are in the queue|Your turn/, { timeout: 30_000 });
  test.skip((await page.locator("#panel h1").innerText()) === "Your turn", "drawn among the first");
  await sameAfterReload(page, "You are in the queue");
  await expect(page.getByText("it matches the fingerprint")).toBeVisible();
  await context.setOffline(true);
  await expect(page.getByText("We cannot reach the server")).toBeVisible({ timeout: 30_000 });
  await title(page, "You are in the queue"); // what we knew stays
  await context.setOffline(false);
  await expect(page.getByText("We cannot reach the server")).toBeHidden();
  await expect(page.locator("#panel h1")).toHaveText("Your turn", { timeout: 45_000 });
});

test("a payment fails, and the next one works", async ({ page, db }) => {
  await hold(page, await aRun(db));
  await openPayment(page);
  await page.getByRole("button", { name: "Make this payment fail" }).click();
  await page.getByRole("button", { name: "Close" }).click();
  await sameAfterReload(page, "That payment failed");
  await expect(page.getByText("No money was taken")).toBeVisible();
  await pay(page);
  await title(page, "Ticket confirmed");
  await page.getByRole("link", { name: "Open the ticket" }).click();
  await expect(page.locator(".money")).toContainText("Payment failed, nothing taken");
});

// payment holds back what the browser would tell our server about a payment, as
// if it stopped in the same moment. The provider's own message still arrives.
const loseTheAnswer = (page: Page) => page.route("**/payment/check", (route) => route.abort());

test("pay, close the tab, and come back to a ticket", async ({ page, context, db }) => {
  const run = await aRun(db);
  await hold(page, run);
  await loseTheAnswer(page);
  await openPayment(page);
  const paid = page.waitForResponse(/\/pay$/);
  await page.getByRole("button", { name: "Pay", exact: true }).click();
  await paid;
  await page.close();
  const later = await context.newPage();
  await later.goto(`/book/${run}`);
  await title(later, "Ticket confirmed");
});

test("the hold runs out while paying, and the money comes back", async ({ page, db }) => {
  const run = await aRun(db);
  await hold(page, run);
  await openPayment(page);
  await db.query("UPDATE bookings SET pay_by = now() - interval '1 minute', hold_expires_at = now() WHERE run_id = $1", [run]);
  await expect.poll(async () => (await db.query("SELECT status FROM bookings WHERE run_id = $1", [run])).rows[0].status, { timeout: 40_000 }).toBe("expired");
  await page.getByRole("button", { name: "Pay", exact: true }).click();
  await sameAfterReload(page, "Your booking ended before payment arrived");
  const { rows } = await db.query("SELECT id FROM bookings WHERE run_id = $1", [run]);
  await page.goto(`/tickets/${rows[0].id}`);
  await expect(page.locator(".money")).toContainText("Refund done", { timeout: 40_000 });
  await expect(page.locator(".money")).not.toContainText("Not yet", { timeout: 40_000 });
  await page.goto(`/book/${run}`);
  await page.getByRole("button", { name: "Start again" }).click();
  await title(page, "Your turn");
});

test("a hold that nobody pays ends, and nothing is charged", async ({ page, db }) => {
  const run = await aRun(db);
  await hold(page, run);
  await db.query("UPDATE bookings SET pay_by = now(), hold_expires_at = now() WHERE run_id = $1", [run]);
  await expect(page.locator("#panel h1")).toHaveText("Your hold ended", { timeout: 40_000 });
  await sameAfterReload(page, "Your hold ended");
  await expect(page.getByText("You were not charged")).toBeVisible();
});

test("two tabs show the same booking", async ({ page, context, db }) => {
  const run = await aRun(db);
  await hold(page, run);
  const second = await context.newPage();
  await second.goto(`/book/${run}`);
  await title(second, "These berths are yours for now");
  await second.getByRole("button", { name: "Release berths" }).click();
  await title(second, "Your turn");
  await title(page, "Your turn"); // without a touch
  await page.getByRole("button", { name: "Book", exact: true }).click();
  await title(page, "These berths are yours for now");
  await title(second, "These berths are yours for now");
});

test("berths picked on the plan are the berths you get", async ({ page, db }) => {
  await page.goto(`/book/${await aRun(db)}`);
  await fillIn(page);
  await page.getByRole("button", { name: "Continue" }).click();
  await title(page, "Your turn");
  await checkCode(page);
  const berth = page.locator("#grid .berth.free").nth(9);
  await berth.click();
  const picked = await page.locator(".picks b").innerText();
  await page.getByRole("button", { name: "Book", exact: true }).click();
  await title(page, "These berths are yours for now");
  await expect(page.locator(".berths li b")).toHaveText(picked);
});

test("a full train: the waitlist, a berth that comes free, and a refund", async ({ page, browser, db }) => {
  const run = await aRun(db, { berths: 1 });
  await hold(page, run);
  await pay(page);
  await title(page, "Ticket confirmed");

  const wait = async (name: string) => {
    const context = await browser.newContext({ baseURL: SITE });
    await comesFrom(context, address());
    const other = await context.newPage();
    await other.goto(`/book/${run}`);
    await fillIn(other, name);
    await other.getByRole("button", { name: "Continue" }).click();
    await title(other, "Your turn");
    await checkCode(other);
    await other.getByRole("button", { name: "Book", exact: true }).click();
    await sameAfterReload(other, "No berths for this journey");
    await expect(other.getByRole("heading", { name: "Other ways to go" })).toBeVisible();
    await other.getByRole("button", { name: "Join the waitlist" }).click();
    await sameAfterReload(other, "A waitlist place is kept for you");
    await pay(other);
    await sameAfterReload(other, /^Waitlist \d+\. It may not be confirmed\.$/);
    return other;
  };
  const first = await wait("Meera Das");
  const second = await wait("Kabir Sen");
  await page.getByRole("button", { name: "Cancel ticket" }).click();
  await page.getByRole("button", { name: "Yes, cancel it" }).click();
  await title(page, "Ticket cancelled");
  await sameAfterReload(first, "Your waitlist ticket is confirmed");

  await second.getByRole("button", { name: "Cancel", exact: true }).click();
  await expect(second.getByText(/You get ₹.* back/)).toBeVisible();
  await second.getByRole("button", { name: "Yes, cancel it" }).click();
  await sameAfterReload(second, "Ticket cancelled");
});

test("an account keeps the people you book for", async ({ page, db }) => {
  const run = await aRun(db);
  await page.goto(`/book/${run}`);
  await page.getByRole("link", { name: "Sign in", exact: true }).click();
  await page.getByRole("link", { name: "Continue with Google" }).click();
  await page.waitForURL(`**/book/${run}*`);
  await title(page, "Who is travelling?");
  await fillIn(page, "Leela Nair");
  await page.getByLabel("Save these passengers for next time").check();
  await page.getByRole("button", { name: "Continue" }).click();
  await title(page, "Your turn");
  await page.goto("/trips");
  await expect(page.getByText("Leela Nair")).toBeVisible();
  await page.evaluate(() => localStorage.clear());
  await page.goto(`/book/${await aRun(db)}`);
  await page.getByRole("button", { name: "Leela Nair" }).click();
  await expect(page.getByRole("textbox", { name: "Name" })).toHaveValue("Leela Nair");
  await page.goto("/trips");
  await page.getByRole("button", { name: "Remove Leela Nair" }).click();
  await expect(page.getByText("None yet.")).toBeVisible();
  await page.goto("/account");
  await expect(page.getByText("(this one)")).toBeVisible();
  await page.getByRole("listitem").filter({ hasText: "(this one)" }).getByRole("button", { name: "Sign out" }).click();
  await expect(page.getByRole("heading", { name: "Sign in", exact: true })).toBeVisible();
});

test("the opening rush draws what the bots do", async ({ page }) => {
  await page.goto("/rush");
  await expect(page.locator("#proof")).toContainText("berths sold twice");
  await expect(page.locator("#proof strong").first()).toHaveText("0", { timeout: 40_000 });
  await expect(page.locator("#lines li").first()).toBeVisible({ timeout: 50_000 });
});
