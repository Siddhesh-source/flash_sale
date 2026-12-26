// A server that says what a test wants. The answers are typed by the same
// document as the real ones, so they cannot drift apart from it.

import type { Page } from "@playwright/test";
import type { components } from "../src/schema.d.ts";

type S = components["schemas"];
type Way = "google" | "email";
export type World = {
  user: S["Account"] | null;
  ways: Way[];
  run: S["Run"];
  status: S["Status"] | null; // null while the queue is broken
  place: S["Queue"];
  terms: S["Availability"];
  bookings: S["Booking"][];
  ticket: S["Ticket"] | null;
  news: S["Notification"][];
  people: S["Passenger"][];
  trains: S["Trains"]["trains"];
  profile: S["Profile"];
  code: S["CodeSent"];
  saved: Record<string, unknown>; // what the browser remembers
  down: boolean; // whether the API is broken
};

export const RECORDING = "http://127.0.0.1:4174/"; // the site without a server
export const NOW = "2026-07-15T05:40:00Z"; // 11:10 in India
export const at = (minutes: number) => new Date(Date.parse(NOW) + minutes * 60_000).toISOString();
export const RUN = "11111111-1111-4111-8111-111111111111";
const SLEEPER = "22222222-2222-4222-8222-222222222222";
export const BOOKING = "33333333-3333-4333-8333-333333333333";
export const PNR = "DEMO-K7Q2MX";
const GUEST = "44444444-4444-4444-8444-444444444444";

const STOPS = [["BCT", "Mumbai", 0], ["ST", "Surat", 263], ["BRC", "Vadodara", 392], ["RTM", "Ratlam", 652], ["KOTA", "Kota", 918], ["NDLS", "Delhi", 1384]] as const;
const LEAVES = 21 * 60; // the train leaves the next morning
const stations: S["Run"]["stations"] = STOPS.map(([code, name, km], position) => ({ position, code, name, distance_km: km, arrives_at: at(LEAVES + km * 0.8), departs_at: at(LEAVES + km * 0.8 + (position ? 5 : 0)) }));

const KINDS = ["LB", "MB", "UB", "LB", "MB", "UB", "SL", "SU"] as const;
// Berths fill in a fixed pattern, so that pictures never differ by chance.
export const berths: S["Snapshot"]["berths"] = Array.from({ length: 64 }, (_, n) => ({
  berth: `B1-${n + 1}`, kind: KINDS[n % 8]!,
  taken: [
    ...(n % 3 === 0 ? [{ from: 0, to: 2, status: "booked" as const }] : []),
    ...(n % 5 === 0 ? [{ from: 2, to: 5, status: "booked" as const }] : []),
    ...(n % 7 === 1 ? [{ from: 3, to: 4, status: "held" as const }] : []),
  ],
}));

const classes = (free: number, sleeper: number): S["Trains"]["trains"][number]["classes"] => [
  { run_id: RUN, class: "3A", opens_at: at(-70), free_berths: free, fare_paise: 210500, waitlist_places: free ? 0 : 7 },
  { run_id: SLEEPER, class: "SL", opens_at: at(-10), free_berths: sleeper, fare_paise: 81500, waitlist_places: 0 },
];
const train = (number: string, name: string, leaves: number, lasts: number, free: number, sleeper: number): S["Trains"]["trains"][number] => ({
  number, train: name, origin_date: "2026-07-16", from: 0, to: 5, departs_at: at(leaves), arrives_at: at(leaves + lasts), classes: classes(free, sleeper),
});

export function world(): World {
  return {
    user: { user_id: GUEST, display_name: "Guest", account: false }, ways: ["google", "email"],
    run: {
      id: RUN, kind: "visitor", train: "Sahyadri Express", number: "92951", class: "3A", provider: "razorpay", origin_date: "2026-07-16", status: "open",
      classes: [{ run_id: RUN, class: "3A" }, { run_id: SLEEPER, class: "SL" }], opens_at: at(-70), closes_at: at(LEAVES - 240), chart_at: at(LEAVES - 240), stations,
    },
    status: {
      now: NOW, state: "open", opens_at: at(-70), queue: { epoch: 7, fingerprint: "00", seed: "00", lanes: [{ drawn: 0, late: 0, line: 0 }], per_second: 100 },
      crowded: true, proof_bits: 1, free_berths: 38, fare_paise: 210500, waitlist_places: 0,
    },
    place: { state: "absent", ahead: 0, verified: false },
    terms: { free_berths: 0, fare_paise: 210500, waitlist_ahead: 2, waitlist_places: 7, waitlist_deduction_paise: 6000 },
    bookings: [], ticket: null, news: [], people: [],
    trains: [train("92951", "Sahyadri Express", LEAVES, 1110, 38, 4), train("92903", "Narmada Mail", LEAVES + 300, 1320, 0, 0), train("92925", "Paschim Superfast", LEAVES + 540, 1205, 12, 51)],
    profile: {
      user_id: GUEST, display_name: "Asha Rao", email: "asha@example.com", ways: ["google"], since: at(-90_000),
      devices: [
        { id: "a", device: "Chrome on Windows", since: at(-90_000), seen_at: at(-1), current: true },
        { id: "b", device: "Safari on iPhone", since: at(-50_000), seen_at: at(-1500), current: false },
      ],
    },
    code: { sent_to: "a••••@example.com", show_after_seconds: 60 },
    saved: { journey: { passengers: [{ name: "Asha Rao", age: "34", gender: "F" }, { name: "Dev Rao", age: "67", gender: "M", needs_lower: true }] }, ticket: btoa("\0".repeat(60)), whose: GUEST },
    down: false,
  };
}

export function booking(status: S["Booking"]["status"], payment: S["Payment"]["state"], more: Partial<S["Booking"]> = {}): S["Booking"] {
  const seated = ["held", "booked"].includes(status);
  return { id: BOOKING, run_id: RUN, from: 0, to: 5, status, berths: seated ? ["B1-12", "B1-13"] : [], ...(seated ? { seating: "together" as const } : {}), fare_paise: 421000, pay_by: at(6.5), payment: { state: payment, amount_paise: 421000 }, ...more };
}

export function ticketOf(w: World, history: S["Ticket"]["history"]): S["Ticket"] {
  const b = w.bookings[0]!;
  const [one, two] = b.berths;
  return {
    ...b, run: w.run, history,
    passengers: [
      { name: "Asha Rao", age: 34, gender: "F", ...(one ? { berth: one, kind: "LB" } : {}) },
      { name: "Dev Rao", age: 67, gender: "M", needs_lower: true, ...(two ? { berth: two, kind: "MB", reason: "lower_not_free" } : {}) },
    ],
  };
}

// answerWith answers every call from w. Change w, and the next answer changes.
export async function answerWith(page: Page, w: World) {
  await page.clock.setFixedTime(NOW);
  await page.addInitScript(([id, saved]) => {
    for (const [name, value] of Object.entries(saved)) {
      const key = ["ticket"].includes(name) ? `rail:${name}:${id}` : `rail:${name}`;
      if (localStorage.getItem(key) === null) localStorage.setItem(key, JSON.stringify(value));
    }
  }, [RUN, w.saved] as const);
  const problem = (status: number, code: S["Problem"]["code"], detail: string) => ({ status, contentType: "application/problem+json", body: JSON.stringify({ type: "about:blank", title: detail, status, detail, code } satisfies S["Problem"]) });
  await page.route(/\/(api|auth)\//, async (route) => {
    const url = new URL(route.request().url());
    const path = url.pathname;
    const json = (body: unknown) => route.fulfill({ contentType: "application/json", body: JSON.stringify(body) });
    if (w.down) return route.fulfill(problem(500, "internal", "Something went wrong on our side. Your booking, if any, is safe."));
    if (path === "/auth/session") return json({ user: w.user, ways: w.ways });
    if (path === "/api/stations") return json({ stations: STOPS.map(([code, name]) => ({ code, name })) });
    if (path === "/api/openings") return json({ openings: [{ run_id: SLEEPER, class: "SL", number: "92925", train: "Paschim Superfast", from: "Mumbai", to: "Delhi", origin_date: "2026-07-17", opens_at: at(1310) }] satisfies S["Opening"][] });
    if (path === "/api/search") return json({ as_of: NOW, trains: w.trains } satisfies S["Trains"]);
    if (path === "/api/bookings") return json({ bookings: w.bookings });
    if (path === "/api/notifications") return json({ notifications: w.news });
    if (path === "/api/account/passengers") return json({ passengers: w.people });
    if (path === "/api/account") return json(w.profile);
    if (path === `/api/pnr/${PNR}` && w.ticket) return json({ id: BOOKING });
    if (path.endsWith("/ticket") && w.ticket) return json(w.ticket);
    if (path.endsWith("/cancellation-quote")) return json({ status: "waitlisted", refund_paise: 409000, deduction_paise: 12000 } satisfies S["Quote"]);
    if (path.endsWith("/otp")) return json(w.code);
    if (path.endsWith("/status")) return w.status ? json(w.status) : route.fulfill(problem(503, "not_ready", "The queue is resting. Try again in a moment."));
    if (path.endsWith("/queue")) return json(w.place);
    if (path.endsWith("/availability")) return json(w.terms);
    if (path.endsWith("/snapshot")) return json({ revision: 1, berths } satisfies S["Snapshot"]);
    if (path.endsWith("/stream")) return route.fulfill({ contentType: "text/event-stream", body: `event: snapshot\ndata: ${JSON.stringify({ revision: 1, berths } satisfies S["Snapshot"])}\n\n` });
    if (path === `/api/runs/${RUN}`) return json(w.run);
    if (path === `/api/runs/${SLEEPER}`) return json({ ...w.run, id: SLEEPER, class: "SL" });
    return route.fulfill(problem(404, "not_found", "There is no such thing here."));
  });
}
