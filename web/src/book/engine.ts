// The booking of one run. It shows one state at a time, always taken from the
// server, so a reload or a second tab gives the same screen. Only the queue
// ticket, the journey form and an unanswered attempt are kept in the browser.
// There is no page code here: the screens draw what get() returns.

import { asProblem, call, now, Problem, type Availability, type Booking, type News, type Run, type Status } from "../api.ts";
import { fits, locate } from "../draw.ts";
import { journeyOn, Watcher, type Live } from "../run.ts";
import { stateOf, type Seat } from "../seating.ts";
import { onSession, saved, session, signIn } from "../session.ts";
import { TERMS, openCheckout } from "./checkout.ts";
import { solve } from "./proof.ts";

export type Traveller = { name: string; age: string; gender: "" | "F" | "M" | "X"; needs_lower?: boolean; wish?: "" | "lower" | "upper" | "side" };
export type Journey = { from: number; to: number; passengers: Traveller[] };
export type Place = {
  state: "absent" | "due" | "waiting" | "queued" | "admitted" | "lapsed";
  ahead?: number;
  books_from?: string;
  expires_at?: string;
  verified?: boolean;
  checked?: boolean; // whether the draw matches its fingerprint
};
type WithPlace = { place: Place; past?: Booking | null };
type WithBooking = { booking: Booking; people: Seat[] };
// Is gives each name its own member, so a check of the name tells the rest.
type Is<N extends string, T> = N extends string ? { name: N } & T : never;
export type View =
  | Is<"loading", unknown>
  | Is<"trouble", { message: string }>
  | Is<"plan" | "closed", { past?: Booking | null }>
  | Is<"waiting" | "queued" | "lapsed", WithPlace>
  | Is<"admitted", WithPlace & { terms?: Availability }>
  | Is<"held" | "waitlisted" | "booked", WithBooking>
  | Is<"wl_offered", WithBooking & { terms: Availability }>
  | Is<"cancelled" | "unconfirmed" | "expired" | "late", { booking: Booking; place: Place }>;

export type SentCode = { sent_to?: string; show_after_seconds?: number; code?: string; email_failed?: boolean; at?: number };

export type State = {
  run: Run;
  view: View;
  status: (Status & { journey: string }) | null;
  journey: Journey;
  picks: string[];
  notice: string; // an error to show once
  say: string; // for screen readers
  busy: boolean;
  stale: number; // since when the server cannot be reached
  live: Live;
  news: News[];
};

const LIVE = ["held", "wl_offered", "waitlisted", "booked"];
export const isLive = (b: Booking | undefined) => LIVE.includes(b?.status ?? "");
export const captured = (b: Booking | undefined) => ["refunding", "refund_delayed", "refunded", "review", "paid"].includes(b?.payment?.state ?? "");
export const isOver = (run: Run) => Date.parse(run.closes_at) <= now();
export const isEarly = (run: Run) => Date.parse(run.opens_at) > now();
export const complete = (j: Journey) => j.passengers.every((p) => p.name.trim() && p.age !== "" && p.gender);
export const NOBODY: Traveller = { name: "", age: "", gender: "" };
export const MOST = 4; // people in one booking

// The screen for a booking that has ended, if its end needs explaining.
function endOf(b: Booking) {
  const late = captured(b) ? "late" : null;
  return ({ cancelled: "cancelled", chart_cancelled: "unconfirmed", expired: late ?? "expired", released: late } as const)[b.status as "cancelled"] ?? null;
}

// Things worked out from a state.
export const key = (j: Journey) => `${j.from}-${j.to}`;
export const left = (s: State) => (s.status?.journey === key(s.journey) ? s.status : null); // what is left for the journey on the form
export const waitingNow = (s: State) => (s.status?.queue.lanes ?? []).reduce((n, l) => n + Math.max(0, l.drawn + l.late - l.line), 0);
export const isFull = (s: State) => saved.get(`full:${s.run.id}`, "") === key(s.journey);
// Nothing left to try for: no berths for this party, and no waitlist place.
export const hopeless = (s: State) => Boolean(left(s)) && !isEarly(s.run) && left(s)!.free_berths < s.journey.passengers.length && !left(s)!.waitlist_places;
// Nobody can book in the first seconds of a turn, so that being fast wins nothing.
export const tooSoon = (v: View) => v.name === "admitted" && Date.parse(v.place.books_from ?? "") > now();
// Berths are picked on the plan. While anyone waits the engine chooses, because
// picking would only be a race for the same berths.
export const canPick = (s: State) => Boolean(s.status) && !isEarly(s.run) && !isOver(s.run) && !waitingNow(s) && !isFull(s) && ["plan", "admitted"].includes(s.view.name) && s.journey.to > s.journey.from;
export function deadline({ run, view }: State): string | undefined {
  switch (view.name) {
    case "plan": case "waiting": return run.opens_at;
    case "admitted": return view.place.expires_at;
    case "held": case "wl_offered": return view.booking.pay_by;
    default: return undefined;
  }
}
const urgent = (v: View) => ["held", "wl_offered", "admitted"].includes(v.name);

export class Engine {
  private state: State;
  private listeners = new Set<() => void>();
  private stops: (() => void)[] = [];
  private looking: ReturnType<typeof setTimeout> | undefined;
  private reading = 0;
  private asked = false; // whether we have read this user's bookings
  private lastLeft = Infinity;
  private people = { key: "", list: [] as Seat[] };
  private watcher: Watcher | null = null;
  private readonly id: string;

  constructor(run: Run, from: string | null, to: string | null) {
    this.id = run.id;
    const route = from && to ? { from, to } : saved.get<{ from?: string; to?: string }>("route", {});
    const old = saved.get<Partial<Journey>>("journey", {});
    const journey = { ...journeyOn(run, route.from, route.to), passengers: old.passengers?.length ? old.passengers : [NOBODY] };
    this.state = { run, view: { name: "loading" }, status: null, journey, picks: [], notice: "", say: "", busy: false, stale: 0, live: { revision: -1, note: "" }, news: [] };
  }

  get = () => this.state;
  subscribe = (fn: () => void) => {
    this.listeners.add(fn);
    return () => { this.listeners.delete(fn); };
  };
  private set(next: Partial<State>) {
    this.state = { ...this.state, ...next };
    for (const fn of this.listeners) fn();
  }

  start = () => {
    this.watcher = new Watcher(this.id, (live) => { this.set({ live }); this.dropLostPicks(); });
    const clock = setInterval(this.tick, 1000);
    const user = session().user?.user_id;
    let last = user;
    const off = onSession(() => {
      const next = session().user?.user_id;
      if (next === last) return;
      last = next;
      this.asked = false;
      if (!this.state.busy) this.refresh();
    });
    const online = () => { this.refresh(); };
    addEventListener("online", online);
    this.stops = [() => clearInterval(clock), off, () => removeEventListener("online", online), () => this.watcher?.close(), () => clearTimeout(this.looking)];
    this.refresh();
    return () => {
      this.reading++;
      for (const stop of this.stops) stop();
      this.stops = [];
    };
  };

  // --- What a person does ---

  private act = async (fn: () => Promise<unknown>) => {
    if (this.state.busy) return;
    this.set({ busy: true, notice: "" });
    try {
      await fn();
    } catch (e) {
      this.set({ notice: asProblem(e).message });
    }
    this.set({ busy: false });
    await this.refresh();
  };

  join = () => this.act(async () => {
    const { run } = this.state;
    if (!session().user) signIn(await call("post", "/auth/guest", { body: { display_name: "Guest" } }));
    const status = await this.readStatus();
    const proof = await solve(`${run.id}.${session().user!.user_id}`, status.proof_bits);
    const { ticket } = await call("post", "/api/runs/{id}/queue", { path: { id: run.id }, body: { proof } });
    saved.set(`ticket:${run.id}`, ticket);
    if (!status.queue.seed) saved.set(`print:${run.id}`, status.queue.fingerprint);
    saved.drop(`ended:${run.id}`);
    saved.drop(`code:${run.id}`);
  });

  // The code goes by email to people who signed in. show asks for it on the
  // page, when the email is slow.
  private sendCode = async (show = false) => {
    const sent = await call("post", "/api/runs/{id}/otp", { path: { id: this.id }, ...(show ? { body: { show } } : {}) });
    saved.set(`code:${this.id}`, { ...sent, at: now() });
  };
  newCode = () => this.act(() => this.sendCode());
  showCode = () => this.act(() => this.sendCode(true));
  sentCode = () => saved.get<SentCode>(`code:${this.id}`, {});

  checkCode = (code: string) => this.act(async () => {
    try {
      await call("post", "/api/runs/{id}/otp/verify", { path: { id: this.id }, body: { code } });
      saved.drop(`code:${this.id}`);
    } catch (e) {
      if (asProblem(e).code === "code_expired") await this.sendCode();
      throw e;
    }
  });

  // The attempt is saved before it is sent. If the reply is lost, the same key
  // goes out again and the server answers with the same booking.
  book = (waitlist = false) => this.act(async () => {
    const { journey, picks, run } = this.state;
    type Attempt = { waitlist: boolean; key: string; body: { from: number; to: number; passengers: ReturnType<typeof asPassenger>[]; berths?: string[] } };
    const slot = `attempt:${run.id}`;
    const passengers = journey.passengers.map(asPassenger);
    let attempt = saved.get<Attempt | null>(slot, null);
    if (!attempt) {
      const berths = !waitlist && canPick(this.state) && picks.length === passengers.length ? { berths: picks } : {};
      attempt = { waitlist, key: crypto.randomUUID(), body: { from: journey.from, to: journey.to, passengers, ...berths } };
      saved.set(slot, attempt);
    }
    const ask = { path: { id: run.id }, headers: { "Idempotency-Key": attempt.key }, body: attempt.body };
    try {
      await (attempt.waitlist ? call("post", "/api/runs/{id}/waitlist", ask) : call("post", "/api/runs/{id}/bookings", ask));
      saved.drop(slot);
      saved.drop(`full:${run.id}`);
      this.set({ picks: [] });
    } catch (e) {
      const { code, offer = [], message } = asProblem(e);
      if (!["offline", "internal", "booking_paused", "rate_limited"].includes(code)) saved.drop(slot);
      if (code === "no_berths") return saved.set(`full:${run.id}`, key(journey)); // the screen says so
      if (code === "berths_taken") {
        this.set({ picks: offer });
        throw new Problem(code, offer.length ? `${message} We marked the nearest free berths instead. Press Book to hold them.` : message);
      }
      if (code === "picking_closed") this.set({ picks: [] });
      if (code === "berths_available") saved.drop(`full:${run.id}`);
      throw e;
    }
  });

  release = (id: string) => this.act(() => call("post", "/api/bookings/{id}/release", { path: { id } }));

  // The provider's answer only starts a check on the server. If it never gets
  // there, the server finds the payment by itself.
  pay = (id: string) => this.act(async () => {
    const order = await call("post", "/api/bookings/{id}/payment", { path: { id }, body: { terms_version: TERMS } });
    await openCheckout(order, `${this.state.run.train}, fictional ticket`, {
      paid: (body) => this.act(() => call("post", "/api/bookings/{id}/payment/check", { path: { id }, body })),
      closed: this.refresh,
    });
  });

  startAgain = (id: string) => {
    saved.set(`ended:${this.id}`, id);
    const { view } = this.state;
    if ("place" in view && view.place.state === "admitted") return this.refresh();
    return this.join();
  };

  change = (next: Partial<Journey>) => {
    const journey = { ...this.state.journey, ...next };
    const moved = key(journey) !== key(this.state.journey);
    saved.set("journey", journey);
    saved.drop(`attempt:${this.id}`);
    if (moved && journey.to > journey.from) {
      const { stations } = this.state.run;
      saved.set("route", { from: stations[journey.from]!.code, to: stations[journey.to]!.code });
    }
    this.set({ journey, picks: moved ? [] : this.state.picks.slice(0, journey.passengers.length) });
    if (moved) this.lookSoon();
  };

  submitted = () => saved.drop(`full:${this.id}`);

  pick = (berth: string) => {
    if (!canPick(this.state)) return;
    const { picks, journey } = this.state;
    saved.drop(`attempt:${this.id}`);
    this.set({ picks: picks.includes(berth) ? picks.filter((p) => p !== berth) : [...picks, berth].slice(-journey.passengers.length) });
  };
  letUsChoose = () => {
    saved.drop(`attempt:${this.id}`);
    this.set({ picks: [] });
  };
  private dropLostPicks() {
    const { picks, live, journey } = this.state;
    const kept = picks.filter((p) => stateOf(live.grid?.berths.get(p)?.taken ?? [], journey.from, journey.to) === "free");
    if (kept.length < picks.length) this.set({ picks: kept, say: "A berth you picked was just taken." });
  }

  hideNews = () => {
    if (this.state.news[0]) saved.set("read", this.state.news[0].at);
    this.set({ news: [] });
  };

  // --- Where are we? ---

  // The status is asked for the journey on the form, or for the whole route
  // while that makes no sense.
  private async readStatus() {
    const { journey, run } = this.state;
    const [from, to] = journey.to > journey.from ? [journey.from, journey.to] : [0, run.stations.length - 1];
    const status = { ...(await call("get", "/api/runs/{id}/status", { path: { id: run.id }, query: { from, to }, shared: true })), journey: `${from}-${to}` };
    this.set({ status });
    return status;
  }

  // Someone who only waits sends nothing but the shared status request, which a
  // cache can answer. Their own requests start when their turn comes.
  private async readView(): Promise<View> {
    let trouble: unknown = null;
    const { run, view } = this.state;
    const id = run.id;
    const status = await this.readStatus().catch((e) => { trouble = e; return this.state.status; });
    if (status && !trouble) this.watcher?.watch(status.crowded && !isEarly(run));

    const user = session().user;
    const ticket = user && saved.get(`ticket:${id}`, "");
    const own: Place | null = ticket && status && !trouble ? await locate(ticket, status.queue) : null;
    if (own?.state === "queued") {
      const print = saved.get(`print:${id}`, "");
      if (print) own.checked = await fits(status!.queue.seed!, print);
    }
    if (!user) {
      if (trouble) throw trouble;
      return { name: isOver(run) ? "closed" : "plan" };
    }
    const placed = (place: Place, past?: Booking | null): View => (place.state === "absent" || place.state === "due" ? { name: "plan", past } : { name: place.state, place, past });
    const idle = own ? own.state !== "due" : !ticket;
    if (idle && !trouble && this.asked && !("booking" in view) && !("past" in view && view.past)) {
      return isOver(run) ? { name: "closed" } : own ? placed(own) : { name: "plan" };
    }
    const findPlace = async (): Promise<Place> => {
      if (trouble) throw trouble;
      if (own && own.state !== "due") return own;
      const place = await call("get", "/api/runs/{id}/queue", { path: { id }, headers: ticket ? { "Queue-Ticket": ticket } : {} });
      if (ticket && place.state === "absent") saved.drop(`ticket:${id}`); // that queue was lost
      if (place.state === "admitted" && !place.verified && !this.sentCode().at) await this.sendCode();
      return place;
    };
    this.readNews();
    const { bookings } = await call("get", "/api/bookings");
    const mine = bookings.filter((b) => b.run_id === id);
    this.asked = true;
    const live = mine.find(isLive);
    if (live) {
      const people = await this.peopleOf(live);
      if (live.status === "wl_offered") return { name: "wl_offered", booking: live, people, terms: await this.waitlistTerms(live) };
      return { name: live.status as "held", booking: live, people };
    }
    const last = mine[0];
    const place = await findPlace();
    const end = last && endOf(last);
    if (last && end && saved.get(`ended:${id}`, "") !== last.id && (isOver(run) || ["absent", "lapsed", "admitted"].includes(place.state))) {
      return { name: end, booking: last, place };
    }
    const past = last && captured(last) && last.payment?.state !== "paid" ? last : null; // money still on its way back
    if (isOver(run)) return { name: "closed", past };
    if (place.state === "admitted" && isFull(this.state)) return { name: "admitted", place, past, terms: await this.waitlistTerms(this.state.journey) };
    return placed(place, past);
  }

  private waitlistTerms = ({ from, to }: { from: number; to: number }) => call("get", "/api/runs/{id}/availability", { path: { id: this.id }, query: { from, to } });

  // Who has which berth, and why. It changes only with the booking's status.
  private async peopleOf(b: Booking) {
    if (!b.berths.length) return [];
    const k = `${b.id} ${b.status}`;
    if (this.people.key !== k) this.people = { key: k, list: (await call("get", "/api/bookings/{id}/ticket", { path: { id: b.id } })).passengers };
    return this.people.list;
  }

  private async readNews() {
    const answer = await call("get", "/api/notifications").catch(() => null);
    if (answer) this.set({ news: answer.notifications.filter((n) => n.at > saved.get("read", "")) });
  }

  // How long until the page looks again. The spread keeps a crowd from asking
  // in step, above all at opening.
  private nextLook() {
    const { run, view, status, stale } = this.state;
    const spread = (ms: number) => ms * (0.75 + Math.random() / 2);
    if (stale) return spread(4000);
    if (["plan", "waiting"].includes(view.name) && isEarly(run)) {
      return Math.min(spread(20_000), Date.parse(run.opens_at) - now() + 1000 + Math.random() * 2000);
    }
    if (view.name === "queued" && status) {
      const due = (1000 * (view.place.ahead ?? 0)) / Math.max(status.queue.per_second, 1); // a slow line is rounded down to 0
      if (due < 3000) return 300 + due + Math.random() * 300; // look again just as the turn starts
      return spread(Math.min(Math.max(due / 10, 2500), 30_000));
    }
    if (view.name === "admitted" && tooSoon(view)) return Math.min(spread(2500), Date.parse(view.place.books_from!) - now() + 50);
    return spread(["plan", "closed"].includes(view.name) ? 10_000 : 2500);
  }

  // lookSoon looks again once the form has been left alone for a moment.
  private lookSoon() {
    clearTimeout(this.looking);
    this.looking = setTimeout(this.refresh, 300);
  }

  refresh = async () => {
    if (!this.stops.length) return;
    const turn = this.state.busy ? 0 : ++this.reading;
    if (turn) {
      let next: Partial<State>;
      try {
        next = { view: await this.readView(), stale: 0 };
      } catch (e) {
        const problem = asProblem(e);
        const known = !["loading", "trouble"].includes(this.state.view.name);
        // What we knew is worth more than an error, as long as we say its age.
        next = known && ["offline", "rate_limited", "internal"].includes(problem.code) ? { stale: this.state.stale || now() } : { view: { name: "trouble", message: problem.message } };
      }
      if (turn !== this.reading || this.state.busy) return; // a newer read or an action took over
      this.set(next);
    }
    clearTimeout(this.looking);
    if (this.stops.length) this.looking = setTimeout(this.refresh, this.nextLook());
  };

  private tick = () => {
    const { view } = this.state;
    const at = deadline(this.state);
    if (!urgent(view) || !at) {
      this.lastLeft = Infinity;
      return;
    }
    const rest = Date.parse(at) - now();
    for (const [ms, words] of [[300_000, "5 minutes left"], [120_000, "2 minutes left"], [30_000, "30 seconds left"]] as const) {
      if (this.lastLeft > ms && rest <= ms && rest > ms - 5000) this.set({ say: words });
    }
    if (this.lastLeft > 0 && rest <= 0) this.refresh();
    this.lastLeft = rest;
  };
}

// asPassenger is a traveller as the server wants them.
export const asPassenger = (p: Traveller) => ({ name: p.name.trim(), age: Number(p.age), gender: p.gender as "F", ...(p.needs_lower ? { needs_lower: true } : {}), ...(p.wish ? { wish: p.wish } : {}) });
