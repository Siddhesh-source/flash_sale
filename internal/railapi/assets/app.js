// The page shows one state at a time, always taken from the server. Only the
// queue ticket, the journey form and an unanswered booking attempt are kept here.

import { $, h } from "./dom.js";
import { call, className, clock, day, moment, now, Problem, refundWords, rupees, saved, session, shortTime, signIn, time, whoAmI } from "./api.js";
import { drawChart } from "./chart.js";
import { berthWords, CoachPlan, stateOf, together, whyWords } from "./coach.js";
import { fits, locate } from "./draw.js";
import { journeyLine } from "./line.js";
import { follow, Grid } from "./live.js";

const panel = $("panel");

let journey = saved.get("journey", { from: 0, to: 1, passengers: [{ name: "", age: "", gender: "" }] });
let runs = []; // this train on this date, one run per class
let run = null; // the run on screen
let status = null; // the queue and what is left, the same for everyone
let view = {}; // what the panel shows
let shown = ""; // identifies the panel already drawn
let notice = ""; // an error to show once in the panel
let busy = false;

const station = (position) => run.stations[position].name;

// signedIn runs after a sign-in, a recovery or a session that ended.
session.onchange = () => {
  if (!session.account) asked = "";
  drawAccount();
};

// Finds a string whose hash, with the challenge, starts with enough zero bits.
async function solve({ text, bits }) {
  const encode = new TextEncoder();
  for (let n = 0; ; n++) {
    const hash = new Uint8Array(await crypto.subtle.digest("SHA-256", encode.encode(`${text}:${n}`)));
    let zeros = 0;
    for (const byte of hash) {
      zeros += byte ? Math.clz32(byte) - 24 : 8;
      if (byte) break;
    }
    if (zeros >= bits) return String(n);
  }
}

// --- Actions ---

async function act(fn) {
  if (busy) return;
  busy = true;
  notice = "";
  for (const b of panel.querySelectorAll("button")) b.disabled = true;
  try {
    await fn();
  } catch (e) {
    notice = e.message;
    if (!(e instanceof Problem)) console.error(e);
  }
  busy = false;
  shown = "";
  await refresh();
}

const joinQueue = () => act(async () => {
  if (!session.account) signIn(await call("/auth/guest", { method: "POST", body: { display_name: "Guest" } }));
  const at = `/api/runs/${run.id}/queue`;
  status = await readStatus();
  const proof = await solve({ text: `${run.id}.${session.account.user_id}`, bits: status.proof_bits });
  const { ticket } = await call(at, { method: "POST", body: { proof } });
  saved.set(`ticket:${run.id}`, ticket);
  if (!status.queue.seed) saved.set(`print:${run.id}`, status.queue.fingerprint);
  saved.drop(`ended:${run.id}`);
  saved.drop(`code:${run.id}`);
});

// The status is asked for the journey on the form, or for the whole route while
// that makes no sense.
async function readStatus() {
  const [from, to] = journey.to > journey.from ? [journey.from, journey.to] : [0, run.stations.length - 1];
  return { ...(await call(`/api/runs/${run.id}/status?from=${from}&to=${to}`, { shared: true })), journey: `${from}-${to}` };
}
// What is left for the journey on the form, once we know.
const left = () => (status?.journey === journeyKey() ? status : null);

// The code goes by email to people who signed in. show asks for it on the page,
// when the email is slow.
const sendCode = async (show = false) => saved.set(`code:${run.id}`,
  { ...(await call(`/api/runs/${run.id}/otp`, { method: "POST", ...(show ? { body: { show } } : {}) })), at: now() });

const checkCode = (code) => act(async () => {
  try {
    await call(`/api/runs/${run.id}/otp/verify`, { method: "POST", body: { code } });
    saved.drop(`code:${run.id}`);
  } catch (e) {
    if (e.code === "code_expired") await sendCode();
    throw e;
  }
});

// The attempt is saved before it is sent. If the reply is lost, the same key
// goes out again and the server answers with the same booking.
const book = (waitlist = false) => act(async () => {
  const slot = `attempt:${run.id}`;
  let attempt = saved.get(slot, null);
  if (!attempt) {
    const passengers = journey.passengers.map((p) => ({ name: p.name, age: Number(p.age), gender: p.gender,
      ...(p.needs_lower ? { needs_lower: true } : {}), ...(p.wish ? { wish: p.wish } : {}) }));
    attempt = { path: waitlist ? "waitlist" : "bookings", key: crypto.randomUUID(), body: { from: journey.from, to: journey.to, passengers, ...(!waitlist && canPick() && picks.length === passengers.length ? { berths: picks } : {}) } };
    saved.set(slot, attempt);
  }
  try {
    await call(`/api/runs/${run.id}/${attempt.path ?? "bookings"}`, { method: "POST", body: attempt.body, headers: { "Idempotency-Key": attempt.key } });
    saved.drop(slot);
    saved.drop(`full:${run.id}`);
    picks = [];
  } catch (e) {
    if (!["offline", "internal", "booking_paused", "rate_limited"].includes(e.code)) saved.drop(slot);
    if (e.code === "no_berths") saved.set(`full:${run.id}`, `${journey.from}-${journey.to}`);
    if (e.code === "no_berths") return; // the panel says so
    if (e.code === "berths_taken") {
      picks = e.offer ?? [];
      throw new Problem(e.code, picks.length ? `${e.message} We marked the nearest free berths instead. Press Book to hold them.` : e.message);
    }
    if (e.code === "picking_closed") picks = [];
    if (e.code === "berths_available") saved.drop(`full:${run.id}`);
    throw e;
  }
});

const release = (id) => act(async () => {
  await call(`/api/bookings/${id}/release`, { method: "POST" });
});

// Cancelling takes two steps: read the terms, then send the same terms back.
// If the booking changed in between, the server cancels nothing.
let quote = null;
const askToCancel = (id) => act(async () => {
  quote = { id, ...(await call(`/api/bookings/${id}/cancellation-quote`)) };
});
const cancel = () => act(async () => {
  const { id, ...seen } = quote;
  quote = null;
  await call(`/api/bookings/${id}/cancel`, { method: "POST", body: seen });
});

const loadScript = (src) => new Promise((done, failed) => {
  if (document.querySelector(`script[src="${src}"]`)) return done();
  const el = h("script", { src, onload: done, onerror: () => { el.remove(); failed(new Problem("payment_unavailable", "The payment window did not load. What you hold is still yours. Try again.")); } });
  document.head.append(el);
});

// Checkout's answer only starts a check on the server. If it never gets there,
// the server finds the payment by itself.
const pay = (id) => act(async () => {
  const c = await call(`/api/bookings/${id}/payment`, { method: "POST", body: { terms_version: TERMS } });
  await loadScript(c.script);
  const checkout = new window.Razorpay({
    key: c.key_id, order_id: c.order_id, amount: c.amount_paise, currency: c.currency, name: "Tatkal booking",
    description: `${run.train}, fictional ticket`,
    handler: ({ razorpay_payment_id, razorpay_order_id, razorpay_signature }) => act(() =>
      call(`/api/bookings/${id}/payment/check`, { method: "POST", body: { razorpay_payment_id, razorpay_order_id, razorpay_signature } })),
    modal: { ondismiss: refresh },
  });
  checkout.on("payment.failed", refresh);
  checkout.open();
});

// --- Where are we? ---

const TERMS = "2026-12-24.2";
const LIVE = ["held", "wl_offered", "waitlisted", "booked"];
const isOver = () => Date.parse(run.closes_at) <= now();
const waitlistTerms = ({ from, to }) => call(`/api/runs/${run.id}/availability?from=${from}&to=${to}`);
// The screen for a booking that has ended, if its end needs explaining.
const endOf = (b) => ({ cancelled: "cancelled", chart_cancelled: "unconfirmed", expired: captured(b) ? "late" : "expired", released: captured(b) ? "late" : "" })[b?.status];
const captured = (b) => ["refunding", "refund_delayed", "refunded", "review", "paid"].includes(b?.payment.state);

// People with a ticket whose turn has not come.
const waitingNow = () => (status?.queue.lanes ?? []).reduce((n, l) => n + Math.max(0, l.drawn + l.late - l.line), 0);
const early = () => Date.parse(run.opens_at) > now();
const journeyKey = () => `${journey.from}-${journey.to}`;
// Nothing left to try for: no berths for this party, and no waitlist place.
const hopeless = () => Boolean(left()) && !early() && left().free_berths < journey.passengers.length && !left().waitlist_places;

// Someone who only waits sends nothing but the shared status request, which a
// cache can answer. Their own requests start when their turn comes.
let asked = ""; // the run whose bookings we have read since the page opened
async function readView() {
  let trouble = null;
  const id = run.id;
  try {
    const next = await readStatus();
    if (run.id === id) status = next;
  } catch (e) {
    trouble = e;
  }
  if (run.id !== id) return view;
  if (status && Boolean(feed) === status.crowded) watchChart();
  if (status?.crowded && !early() && !document.hidden) showSnapshot(id);

  const ticket = session.account && saved.get(`ticket:${id}`, null);
  const own = ticket && !trouble ? await locate(ticket, status.queue) : null;
  if (own?.state === "queued") {
    const print = saved.get(`print:${id}`, "");
    if (print) own.checked = await fits(status.queue.seed, print);
  }
  const idle = own ? own.state !== "due" : !ticket;
  if (session.account && idle && !trouble && asked === id && !view.booking && !view.past) {
    if (isOver()) return { name: "closed" };
    return own ? { name: own.state, place: own } : { name: "plan" };
  }
  const findPlace = async () => {
    if (trouble) throw trouble;
    if (own && own.state !== "due") return own;
    const place = await call(`/api/runs/${id}/queue`, { headers: ticket ? { "Queue-Ticket": ticket } : {} });
    if (ticket && place.state === "absent") saved.drop(`ticket:${id}`); // that queue was lost
    if (place.state === "admitted" && !place.verified && !saved.get(`code:${id}`, "")) await sendCode();
    return place;
  };
  if (session.account) {
    drawNews();
    const { bookings } = await call("/api/bookings");
    const mine = bookings.filter((b) => b.run_id === run.id);
    asked = id;
    const live = mine.find((b) => LIVE.includes(b.status));
    if (live) return { name: live.status, booking: live, people: await peopleOf(live), terms: live.status === "wl_offered" ? await waitlistTerms(live) : null };
    const last = mine[0];
    const place = await findPlace();
    if (endOf(last) && saved.get(`ended:${run.id}`) !== last.id && (isOver() || ["absent", "lapsed", "admitted"].includes(place.state))) {
      return { name: endOf(last), booking: last, place };
    }
    const past = captured(last) && last.payment.state !== "paid" ? last : null; // money still on its way back
    if (isOver()) return { name: "closed", past };
    if (place.state === "admitted" && isFull()) return { name: "admitted", place, past, terms: await waitlistTerms(journey) };
    return { name: place.state === "absent" ? "plan" : place.state, place, past };
  }
  if (trouble) throw trouble;
  return { name: isOver() ? "closed" : "plan" };
}

// Who has which berth, and why. It changes only with the booking's status.
let people = { key: "" };
async function peopleOf(b) {
  if (!b.berths.length) return [];
  const key = `${b.id} ${b.status}`;
  if (people.key !== key) people = { key, list: (await call(`/api/bookings/${b.id}/ticket`)).passengers };
  return people.list;
}

// How long until the page looks again. The spread keeps a crowd from asking in
// step, above all at opening.
function nextLook() {
  const spread = (ms) => ms * (0.75 + Math.random() / 2);
  if (!run) return spread(2500);
  if (["plan", "waiting"].includes(view.name) && early()) {
    return Math.min(spread(20_000), Date.parse(run.opens_at) - now() + 1000 + Math.random() * 2000);
  }
  if (view.name === "queued") {
    const due = 1000 * view.place.ahead / status.queue.per_second;
    if (due < 3000) return 300 + due + Math.random() * 300; // look again just as the turn starts
    return spread(Math.min(Math.max(due / 10, 2500), 30_000));
  }
  if (tooSoon()) return Math.min(spread(2500), Date.parse(view.place.books_from) - now() + 50);
  return spread(["plan", "closed"].includes(view.name) ? 10_000 : 2500);
}

// Nobody can book in the first seconds of a turn, so that being fast wins nothing.
const tooSoon = () => view.name === "admitted" && Date.parse(view.place.books_from) > now();

// lookSoon looks again once the form has been left alone for a moment.
const lookSoon = () => { clearTimeout(looking); looking = setTimeout(refresh, 300); };

let looking = 0;
let reading = 0;
async function refresh() {
  try {
    await look();
  } finally {
    clearTimeout(looking);
    looking = setTimeout(refresh, nextLook());
  }
}

async function look() {
  if (!run || busy) return;
  const turn = ++reading;
  let next;
  try {
    next = await readView();
  } catch (e) {
    next = { name: "trouble", message: e.message };
  }
  if (turn !== reading || busy) return; // a newer read or an action took over
  view = next;
  const id = JSON.stringify([run.id, view.name, view.booking?.id, view.booking?.payment, view.past?.payment, view.terms, quote, tooLate(), view.place?.verified, view.place?.checked, early(), hopeless(), tooSoon(), view.message, notice, canPick(), saved.get(`code:${run.id}`, "")]);
  if (id !== shown) {
    shown = id;
    drawPanel();
  }
  tick();
  drawSoon();
}

// --- Panel ---

const main = (label, onclick, disabled = false) => h("button", { type: "button", className: "main", onclick, disabled }, label);
const plain = (label, onclick) => h("button", { type: "button", className: "plain", onclick }, label);
const trip = () => `${station(journey.from)} to ${station(journey.to)}`;

const FULL = "No berths are left for your journey, and the waitlist is full. You can leave now. A berth may still come free if someone does not pay.";

// Said before joining, because a place in the queue cannot change lanes.
const asGuest = () => session.account?.account || !session.ways.length ? null
  : h("p", { className: "quiet" }, "When a train is busy, people who signed in go first. ",
    h("a", { href: `/account?next=${encodeURIComponent(location.pathname + location.search)}` }, "Sign in"), ", or go on as a guest.");

const screens = {
  plan: () => {
    const soon = early();
    return [
      soon ? `Opens at ${time(run.opens_at)}` : "Who is travelling?",
      h("p", {}, soon
        ? "Join now if you like. Everyone who joins before opening gets a random place, so there is no need to be first."
        : waitingNow() ? "Join the queue and book when it is your turn." : "Nobody is waiting. A one-time code comes next, then your berths."),
      hopeless() ? h("p", {}, FULL) : null,
      asGuest(),
      soon ? h("p", { className: "clock", id: "clock" }) : null,
      journeyForm(soon || waitingNow() ? "Join the queue" : "Continue", joinQueue),
    ];
  },
  closed: () => ["Booking has closed", h("p", {}, now() < Date.parse(run.chart_at) ? "The chart is about to be prepared for this train." : "The chart for this train is prepared.")],
  waiting: () => [
    `Opens at ${time(run.opens_at)}`,
    h("p", {}, "You are in. Your place is drawn at random and shown at opening."),
    h("p", { className: "clock", id: "clock" }),
  ],
  queued: () => [
    "You are in the queue",
    h("p", { className: "clock", id: "ahead" }),
    h("p", { className: "quiet" }, "people ahead of you, at most. You can close this page, but come back for your turn."),
    hopeless() ? h("p", {}, FULL) : h("p", { className: "quiet", id: "left" }),
    view.place.checked === undefined ? null : h("p", { className: view.place.checked ? "quiet" : "error" }, view.place.checked
      ? "The draw was not changed: it matches the fingerprint published before booking opened."
      : "The draw does not match the fingerprint published before booking opened."),
  ],
  admitted: () => {
    const full = isFull();
    const wait = !view.place.verified ? "Check your one-time code first."
      : tooSoon() ? `Everyone can book from ${time(view.place.books_from)}, a few seconds into their turn. You lose nothing by reading this.` : "";
    return [
      full ? "No berths for this journey" : "Your turn",
      h("p", { className: "clock", id: "clock" }),
      h("p", { className: "quiet" }, full ? "left in your turn. A shorter journey or a smaller party may still fit." : "left to book."),
      ...codeStep(),
      full && complete() ? waitlistOffer() : null,
      full || !complete() ? journeyForm("Book", () => book(), wait) : [
        h("p", {}, `${trip()}, ${journey.passengers.map((p) => p.name).join(", ")}`),
        picksLine(),
        main("Book", () => book(), Boolean(wait)),
        wait ? h("p", { className: "quiet" }, wait) : null,
      ],
    ];
  },
  lapsed: () => [
    "Your turn has passed",
    h("p", {}, "Each turn lasts five minutes. Join again to get a new place at the back."),
    journeyForm("Join again", joinQueue),
  ],
  held: () => [
    { processing: "Payment sent. We are confirming it.", failed: "That payment failed", review: "We are checking your payment" }[view.booking.payment.state]
      ?? "These berths are yours for now",
    berthList(),
    h("p", {}, `${station(view.booking.from)} to ${station(view.booking.to)}, ${rupees(view.booking.fare_paise)}. Held until ${time(view.booking.pay_by)}.`),
    ...payStep(),
  ],
  wl_offered: () => [
    { processing: "Payment sent. We are confirming it.", failed: "That payment failed", review: "We are checking your payment" }[view.booking.payment.state]
      ?? "A waitlist place is kept for you",
    h("p", {}, `${station(view.booking.from)} to ${station(view.booking.to)}, ${rupees(view.booking.fare_paise)}. Pay by ${time(view.booking.pay_by)} to join the waitlist.`),
    ...payStep(),
  ],
  waitlisted: () => quote ? cancelStep() : [
    `Waitlist ${view.booking.wl_number}. It may not be confirmed.`,
    h("p", {}, `${station(view.booking.from)} to ${station(view.booking.to)}, leaving ${day(run.origin_date)}. Paid ${rupees(view.booking.fare_paise)}.`),
    h("p", {}, `When a berth comes free, it goes to the first party it fits. We stop at ${moment(run.chart_at)}, when the chart is prepared. If you have no berth by then, your money comes back, minus a charge.`),
    h("p", {}, "You can close this page."),
    extraRefund(),
    plain("Cancel", () => askToCancel(view.booking.id)),
  ],
  booked: () => quote ? cancelStep() : [
    view.booking.wl_number ? "Your waitlist ticket is confirmed" : "Ticket confirmed",
    berthList(),
    h("p", {}, "PNR ", h("strong", { className: "pnr" }, view.booking.pnr)),
    h("p", {}, `${station(view.booking.from)} to ${station(view.booking.to)}, leaving ${day(run.origin_date)}. Paid ${rupees(view.booking.fare_paise)}.`),
    extraRefund(),
    h("p", { className: "quiet" }, "This is a fictional ticket. It is not valid for travel."),
    h("div", { className: "row" }, h("a", { href: `/trips?id=${view.booking.id}` }, "Open the ticket"),
      now() < Date.parse(run.chart_at) ? plain("Cancel ticket", () => askToCancel(view.booking.id)) : null),
  ],
  cancelled: () => [
    "Ticket cancelled",
    h("p", {}, view.booking.payment.state === "paid" ? "A confirmed Tatkal ticket has no refund." : refundWords(view.booking.payment)),
    startAgain(),
  ],
  unconfirmed: () => [
    "Not confirmed",
    h("p", {}, `The chart is prepared and no berth came free for waitlist ${view.booking.wl_number}.`),
    h("p", {}, refundWords(view.booking.payment)),
  ],
  expired: () => [
    "Your hold ended",
    h("p", {}, view.booking.payment.state === "processing"
      ? "It took too long. If your payment still arrives, all of it will be refunded."
      : "The time to pay ran out. You were not charged."),
    startAgain(),
  ],
  late: () => [
    view.booking.payment.state === "review" ? "We are checking your payment" : "Your booking ended before payment arrived",
    h("p", {}, refundWords(view.booking.payment)),
    startAgain(),
  ],
  trouble: () => [
    "We are having trouble",
    h("p", { className: "error" }, view.message),
    main("Try again", () => { shown = ""; refresh(); }),
  ],
};

const startAgain = () => isOver() ? null : main("Start again", () => {
  saved.set(`ended:${run.id}`, view.booking.id);
  if (view.place.state === "admitted") refresh();
  else joinQueue();
});

const berthList = () => h("div", { className: "berths" },
  h("ul", {}, view.people.map((p) => h("li", {}, h("b", {}, berthWords(p.berth)), h("span", {}, p.name), whyWords(p) ? h("small", {}, whyWords(p)) : null))),
  view.booking.seating === "split"
    ? h("p", { className: "split" }, `${together(view.booking.berths)} No bay had room for all of you.`)
    : h("p", { className: "quiet" }, together(view.booking.berths)));

// Berths picked on the plan. While anyone waits the engine chooses, because
// picking would only be a race for the same berths.
let picks = [];
const canPick = () => Boolean(status) && !early() && !isOver() && !waitingNow() && !isFull() && ["plan", "admitted"].includes(view.name) && journey.to > journey.from;

function pick(berth) {
  if (!canPick()) return;
  if (picks.includes(berth)) picks = picks.filter((p) => p !== berth);
  else picks = [...picks, berth].slice(-journey.passengers.length);
  saved.drop(`attempt:${run.id}`);
  plan.chosen = new Set(picks);
  drawPicks();
}

const picksLine = () => h("div", { id: "picks", className: "picks" });
function drawPicks() {
  if (!$("picks")) return;
  const missing = journey.passengers.length - picks.length;
  $("picks").replaceChildren(...!canPick() ? [] : !picks.length
    ? [h("p", { className: "quiet" }, "We seat you together and give lower berths to those who need them. Or pick free berths on the plan.")]
    : [h("p", {}, "You picked ", h("b", {}, picks.map(berthWords).join(", ")), missing > 0 ? `. Pick ${missing} more, or we choose all of them.` : "."),
      plain("Let us choose", () => { picks = []; saved.drop(`attempt:${run.id}`); drawPicks(); drawSoon(); $("panel").focus(); })]);
}

const extraRefund = () => view.booking.payment.extra_refund ? h("p", {}, `You paid twice. ${refundWords(view.booking.payment.extra_refund)}`) : null;

const isFull = () => saved.get(`full:${run.id}`) === `${journey.from}-${journey.to}`;
const parties = (n) => ({ 0: "Nobody is", 1: "1 party is" })[n] ?? `${n} parties are`;

function waitlistOffer() {
  const { waitlist_ahead: ahead, waitlist_places: places, waitlist_deduction_paise: charge, fare_paise: fare, free_berths: free } = view.terms;
  const n = journey.passengers.length;
  if (free >= n) return h("p", {}, "Berths have just come free for this journey. Book them below.");
  if (!places) return h("p", {}, "The waitlist is full too.");
  return h("section", { className: "terms", ariaLabel: "Waitlist" },
    h("h2", {}, "Or wait for a berth"),
    h("ul", {},
      h("li", {}, `${parties(ahead)} on the waitlist now.`),
      h("li", {}, `You pay the full fare first: ${rupees(fare * n)}.`),
      h("li", {}, `Berths that come free go down the list until ${moment(run.chart_at)}. Nobody can say if one will.`),
      h("li", {}, `If you cancel while waiting, or get no berth, we keep ${rupees(charge * n)} and return the rest.`)),
    main("Join the waitlist", () => book(true), !view.place.verified));
}

function cancelStep() {
  const refund = quote.refund_paise;
  return [
    "Cancel this ticket?",
    h("p", {}, refund ? `You get ${rupees(refund)} back. We keep ${rupees(quote.deduction_paise)}.` : "It is confirmed, so you get no refund. Your berths go to someone else."),
    h("div", { className: "row" },
      main("Yes, cancel it", cancel),
      plain("Keep my ticket", () => { quote = null; shown = ""; refresh(); })),
  ];
}

const providerName = () => (run.provider === "razorpay" ? "Razorpay Test Mode" : "fakepay, a pretend provider");
// No payment may start in the last minute, so a slow one still finds the hold.
const unpaid = () => view.name === "held" || view.name === "wl_offered";
const tooLate = () => unpaid() && Date.parse(view.booking.pay_by) - now() < 60_000;

let agreed = ""; // the booking whose terms were ticked on this page
function payStep() {
  const { id, payment } = view.booking;
  if (payment.state === "processing") return [h("p", {}, "It is safe to close this page. Your ticket will be here when you come back.")];
  if (payment.state === "review") return [h("p", {}, refundWords(payment))];
  const waiting = view.name === "wl_offered";
  const giveUp = plain(waiting ? "Give up this place" : "Release berths", () => release(id));
  const timer = h("p", { className: "clock", id: "clock" });
  // The provider takes one payment per order, so this hold cannot be paid again.
  if (captured(view.booking)) return [h("p", {}, refundWords(payment)), h("p", {}, "Give this up to start again."), giveUp];
  if (tooLate()) return [timer, h("p", {}, "It is too late to start a payment. Your time will run out."), giveUp];
  const button = main(payment.state === "failed" ? "Try again" : `Pay ${rupees(view.booking.fare_paise)}`, () => pay(id), agreed !== id);
  const tick = h("input", { type: "checkbox", checked: agreed === id, onchange: () => { agreed = tick.checked ? id : ""; button.disabled = !tick.checked; } });
  return [
    timer,
    payment.state === "failed" ? h("p", {}, waiting ? "No money was taken. Your place is still kept." : "No money was taken. Your berths are still held.") : null,
    h("label", { className: "consent" }, tick, h("span", {}, waiting
      ? `I understand that this may not be confirmed, that ${rupees(view.terms.waitlist_deduction_paise)} per passenger is kept if I cancel or get no berth, and that once a berth is confirmed there is no refund.`
      : "I understand that a confirmed Tatkal ticket has no refund.")),
    button,
    h("p", { className: "quiet" }, `You pay with ${providerName()}. No real money moves.`),
    giveUp,
  ];
}

const STEPS = ["Passengers", "Your turn", "Pay", "Ticket"];
const stepOf = (name) => ({ plan: 0, lapsed: 0, waiting: 1, queued: 1, admitted: 1, held: 2, wl_offered: 2, booked: 3, waitlisted: 3 })[name];

function steps() {
  const at = stepOf(view.name);
  if (at === undefined) return null;
  return h("ol", { className: "steps" }, STEPS.map((words, i) => {
    const li = h("li", { className: i < at ? "done" : "" }, words);
    if (i === at) li.setAttribute("aria-current", "step");
    return li;
  }));
}

function drawPanel() {
  const [headline, ...body] = screens[view.name]();
  const focused = panel.contains(document.activeElement);
  panel.replaceChildren(...[steps(), h("h1", {}, headline), ...body.flat()].filter(Boolean));
  if (notice) panel.querySelector("h1").after(h("p", { className: "error", role: "alert" }, notice));
  if (view.past) panel.append(h("p", { className: "quiet" }, `Your earlier booking: ${refundWords(view.past.payment)}`));
  showFare();
  drawPicks();
  if (focused) panel.focus({ preventScroll: true });
  announce(headline);
}

function codeStep() {
  if (view.place.verified) return [h("p", { className: "quiet" }, "One-time code checked.")];
  const sent = saved.get(`code:${run.id}`, {});
  const slow = sent.sent_to ? plain("No email yet? Show the code here", () => act(() => sendCode(true))) : null;
  if (slow) {
    const wait = sent.at + 1000 * sent.show_after_seconds + 500 - now();
    slow.hidden = wait > 0;
    setTimeout(() => { slow.hidden = false; }, wait);
  }
  const input = h("input", { inputMode: "numeric", autocomplete: "one-time-code", maxLength: 6, required: true, name: "code" });
  return [
    h("form", { onsubmit: (e) => { e.preventDefault(); checkCode(input.value.trim()); } },
      h("p", {}, sent.sent_to ? `We sent a code to ${sent.sent_to}.`
        : sent.email_failed ? `We could not send the email, so here is your code: ${sent.code}.`
        : sent.code ? `Simulated message: your code is ${sent.code}.` : "Ask for a new code to go on."),
      h("label", {}, "One-time code", input),
      h("div", { className: "row" },
        h("button", { className: "plain" }, "Check code"),
        plain("Send a new code", () => act(() => sendCode())), slow)),
  ];
}

const complete = () => journey.passengers.every((p) => p.name.trim() && p.age !== "" && p.gender);

function journeyForm(label, submit, wait = "") {
  const keep = () => { saved.set("journey", journey); saved.drop(`attempt:${run.id}`); };
  const redraw = () => { keep(); shown = ""; drawPanel(); showFare(); };
  const stops = (name, title) => h("label", {}, title,
    h("select", { name, onchange: (e) => { journey[name] = Number(e.target.value); picks = []; keepRoute(); keep(); check(); showFare(); drawPicks(); drawStrip(); drawSoon(); lookSoon(); } },
      run.stations.map((s) => h("option", { value: s.position, selected: s.position === journey[name] }, s.name))));
  const to = stops("to", "To");
  const check = () => to.querySelector("select").setCustomValidity(journey.to > journey.from ? "" : "Choose a station further along the line.");
  const people = journey.passengers.map((p, i) => {
    const field = (name, props) => h("input", { name: `${name}${i}`, value: p[name], required: true, oninput: (e) => { p[name] = e.target.value; keep(); }, ...props });
    return h("fieldset", {},
      h("legend", {}, `Passenger ${i + 1}`),
      h("label", {}, "Name", field("name", { maxLength: 60, autocomplete: "off" })),
      h("label", {}, "Age", field("age", { type: "number", min: 0, max: 125 })),
      h("label", {}, "Gender", h("select", { required: true, onchange: (e) => { p.gender = e.target.value; keep(); } },
        [["", "Choose"], ["F", "Female"], ["M", "Male"], ["X", "Other"]].map(([value, text]) => h("option", { value, selected: value === p.gender }, text)))),
      h("label", { className: "wish" }, "Berth wish", h("select", { name: `wish${i}`, onchange: (e) => { p.wish = e.target.value; keep(); } },
        [["", "Any"], ["lower", "Lower"], ["upper", "Upper"], ["side", "Side"]].map(([value, text]) => h("option", { value, selected: value === (p.wish ?? "") }, text)))),
      h("label", { className: "needs" }, h("input", { type: "checkbox", name: `needs${i}`, checked: Boolean(p.needs_lower), onchange: (e) => { p.needs_lower = e.target.checked; keep(); } }), "Needs a lower berth"));
  });
  check();
  return h("form", { onsubmit: (e) => { e.preventDefault(); saved.drop(`full:${run.id}`); submit(); } },
    h("div", { className: "journey" }, stops("from", "From"), to),
    people,
    h("div", { className: "row" },
      journey.passengers.length < 4 ? plain("Add a passenger", () => { journey.passengers.push({ name: "", age: "", gender: "" }); redraw(); }) : null,
      journey.passengers.length > 1 ? plain("Remove the last one", () => { journey.passengers.pop(); picks = picks.slice(0, journey.passengers.length); redraw(); drawSoon(); }) : null),
    h("p", { id: "fare", className: "quiet" }),
    picksLine(),
    h("button", { className: "main", disabled: Boolean(wait) }, label),
    wait ? h("p", { className: "quiet" }, wait) : null);
}

function showFare() {
  const { from, to } = journey;
  let text = "";
  if (to > from) {
    text = left()
      ? `${left().free_berths} berths free right now. ${rupees(left().fare_paise * journey.passengers.length)} in all.`
      : status ? "Looking up the fare…" : "Fare not available right now.";
  }
  if ($("fare") && from === journey.from && to === journey.to) $("fare").textContent = text;
}

// --- Clock ---

const deadline = () => ({
  plan: run.opens_at, waiting: run.opens_at, admitted: view.place?.expires_at, held: view.booking?.pay_by, wl_offered: view.booking?.pay_by,
})[view.name];

let lastLeft = Infinity;
function tick() {
  showFare();
  if (view.name === "queued" && $("ahead")) $("ahead").textContent = view.place.ahead.toLocaleString("en-IN");
  if (view.name === "queued" && $("left")) $("left").textContent = left() ? `${left().free_berths} berths are free for your journey.` : "";
  const el = $("clock");
  if (!el || !deadline()) return;
  const rest = Date.parse(deadline()) - now();
  el.textContent = clock(rest);
  const urgent = unpaid() || view.name === "admitted";
  el.classList.toggle("late", urgent && rest < 60_000);
  if (urgent) {
    for (const [ms, words] of [[300_000, "5 minutes left"], [120_000, "2 minutes left"], [30_000, "30 seconds left"]]) {
      if (lastLeft > ms && rest <= ms && rest > ms - 5000) announce(words);
    }
  }
  if (urgent && lastLeft > 0 && rest <= 0) refresh();
  lastLeft = rest;
}

function announce(text) {
  $("announce").textContent = text;
}

// --- Chart ---

let grid = null;
let feed = null;
let due = 0;

function watchChart() {
  feed?.close();
  feed = null;
  grid = null;
  $("grid").replaceChildren();
  plan.key = "";
  if (status?.crowded) {
    $("chart-state").textContent = "Many people are here, so the chart is a few seconds behind.";
    return;
  }
  feed = follow(run.id, {
    grid: (g) => { grid = g; drawSoon(); },
    live: (on) => { $("chart-state").textContent = on ? "" : "Connecting to the chart. It may be a few seconds old."; },
  });
}

// In a crowd the chart comes from a cache, not from a stream per person.
async function showSnapshot(id) {
  const snap = await call(`/api/runs/${id}/snapshot`, { shared: true }).catch(() => null);
  if (!snap || run.id !== id || feed) return;
  grid = new Grid(snap);
  drawSoon();
}

// Many changes a second need only one drawing.
function drawSoon() {
  due ||= setTimeout(() => {
    due = 0;
    if (!grid) return;
    const b = ["held", "booked"].includes(view.booking?.status) ? view.booking : null;
    const mine = new Set(b?.berths);
    if (seen === "chart") {
      plan.key = "";
      drawChart($("grid"), run, grid, { outline: (berth, t) => mine.has(berth) && t.from === b.from && t.to === b.to });
      return;
    }
    const { from, to } = view.booking && LIVE.includes(view.booking.status) ? view.booking : journey;
    const kept = picks.filter((p) => stateOf(grid.berths.get(p)?.taken ?? [], journey.from, journey.to) === "free");
    if (kept.length < picks.length) {
      picks = kept;
      announce("A berth you picked was just taken.");
      drawPicks();
    }
    if (to > from) plan.draw(run, grid, { from, to, mine, chosen: new Set(canPick() ? picks : []) });
  }, 120);
}

// The plan shows space, the chart shows time. Both draw the same grid.
const plan = new CoachPlan($("grid"), pick);
let seen = saved.get("view", "plan");
const KEYS = {
  plan: [["free", "Free for you"], ["booked", "Taken on your stretch"], ["held", "Held"], ["chosen", "Your pick"], ["yours", "Yours"]],
  chart: [["swatch", "Free"], ["swatch booked", "Booked"], ["swatch held", "Held"], ["swatch yours", "Yours"]],
};

function drawViews() {
  $("views").replaceChildren(...[["plan", "Coach plan"], ["chart", "By journey"]].map(([name, words]) => h("button", {
    type: "button", ariaPressed: String(seen === name),
    onclick: () => { seen = name; saved.set("view", name); $("grid").replaceChildren(); plan.key = ""; drawViews(); drawSoon(); $("views").querySelector("[aria-pressed=true]").focus(); },
  }, words)));
  $("key").replaceChildren(...KEYS[seen].map(([cls, words]) => h("li", {}, h("i", { className: seen === "plan" ? `berth sample ${cls}` : cls }, h("span", { className: "mark" })), words)));
}

// --- News ---

const NEWS = {
  promoted: "Your waitlist ticket is confirmed.",
  not_confirmed: "Your waitlist ticket was not confirmed. Your money is on its way back.",
  payment_refunded: "A payment arrived that we could not use. We are returning it.",
  refund_problem: "A refund of yours needs our attention. We have not forgotten it.",
};

// News about bookings that are not on screen, until the passenger hides it.
async function drawNews() {
  let news = [];
  try {
    if (session.account) news = (await call("/api/notifications")).notifications;
  } catch {
    return;
  }
  const unread = news.filter((n) => n.booking_id !== view.booking?.id && n.at > saved.get("read", ""));
  const id = JSON.stringify(unread);
  if ($("news").dataset.shown === id) return;
  $("news").dataset.shown = id;
  $("news").hidden = !unread.length;
  $("news").replaceChildren(...unread.map((n) => h("p", {}, NEWS[n.kind], " ", n.run_id === run.id ? null : h("a", { href: `/book?run=${n.run_id}` }, "Open it"))),
    plain("Hide", () => { saved.set("read", news[0].at); drawNews(); }));
}

// --- Frame ---

// A day in India, as 2027-01-31.
const dateIn = (at) => new Date(Date.parse(at) + 5.5 * 60 * 60 * 1000).toISOString().slice(0, 10);

// The strip says which train this is, and lets you change class.
function drawStrip() {
  const { from, to } = journey.to > journey.from ? journey : { from: 0, to: run.stations.length - 1 };
  const [a, b] = [run.stations[from], run.stations[to]];
  $("run").replaceChildren(
    h("div", {}, h("p", { className: "name" }, run.train, " ", h("span", { className: "number" }, run.number)),
      h("p", { className: "quiet" }, `${day(a.departs_at)}, ${a.name} ${shortTime(a.departs_at)} to ${b.name} ${shortTime(b.arrives_at)}${day(a.departs_at) === day(b.arrives_at) ? "" : `, ${day(b.arrives_at)}`}`)),
    journeyLine(run.stations, from, to),
    h("div", { className: "switch", role: "group", ariaLabel: "Class" }, runs.map((r) => h("button", {
      type: "button", ariaPressed: String(r.id === run.id), title: className(r.class), onclick: () => choose(r),
    }, r.class === "3A" ? "3A" : "Sleeper"))),
    h("a", { href: `/?from=${a.code}&to=${b.code}&date=${dateIn(a.departs_at)}` }, "Change train"));
}

// Trains stop at different places, so the route is kept by station code and
// turned into positions on the train on screen.
const keepRoute = () => saved.set("route", { from: run.stations[journey.from].code, to: run.stations[journey.to].code });
function useRoute() {
  const route = saved.get("route", {});
  const at = (code) => run.stations.findIndex((s) => s.code === code);
  const [from, to] = [at(route.from), at(route.to)];
  [journey.from, journey.to] = from >= 0 && to > from ? [from, to] : [0, run.stations.length - 1];
  saved.set("journey", journey);
}

function choose(r) {
  run = r;
  status = null;
  view = {};
  asked = "";
  notice = "";
  quote = null;
  picks = [];
  shown = "";
  lastLeft = Infinity;
  history.replaceState(null, "", `/book?run=${r.id}`);
  document.title = `${run.train}: book a berth`;
  useRoute();
  drawStrip();
  drawViews();
  watchChart();
  refresh();
}

function drawAccount() {
  const { account } = session;
  $("account").replaceChildren(h("p", {}, ...!account
    ? ["Booked somewhere else? ", h("a", { href: "/account" }, "Sign in or use a recovery code"), "."]
    : account.account ? [`Signed in as ${account.display_name}. `, h("a", { href: "/account" }, "Your account"), "."]
      : ["You are booking as a guest. ", h("a", { href: "/account" }, "Sign in or make a recovery code"), " to open your bookings on another device."]));
}

async function start() {
  try {
    await whoAmI();
  } catch (e) {
    panel.replaceChildren(h("h1", {}, "We are having trouble"), h("p", { className: "error" }, e.message), main("Try again", start));
    return;
  }
  const asks = new URLSearchParams(location.search);
  const wanted = asks.get("run");
  if (!wanted) {
    location.replace("/");
    return;
  }
  if (asks.has("from") && asks.has("to")) saved.set("route", { from: asks.get("from"), to: asks.get("to") });
  try {
    const it = await call(`/api/runs/${wanted}`, { shared: true });
    const others = (it.classes ?? []).filter((c) => c.run_id !== it.id);
    runs = [it, ...(await Promise.all(others.map((c) => call(`/api/runs/${c.run_id}`, { shared: true }))))].sort((a, b) => (a.class < b.class ? -1 : 1));
    choose(it);
  } catch (e) {
    const lost = e.code === "not_found";
    panel.replaceChildren(h("h1", {}, lost ? "This train is not here" : "We are having trouble"),
      lost ? h("p", {}, h("a", { href: "/" }, "Find a train")) : h("p", { className: "error" }, e.message),
      lost ? "" : main("Try again", start));
  }
}

document.addEventListener("visibilitychange", () => (document.hidden ? feed?.pause() : feed?.resume()));
setInterval(tick, 1000);
start();
