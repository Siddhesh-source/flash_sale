// The page shows one state at a time, always taken from the server. Only the
// session, the journey form and an unanswered booking attempt are kept here.

const $ = (id) => document.getElementById(id);
const panel = $("panel");

function h(tag, props = {}, ...children) {
  const el = document.createElement(tag);
  for (const [name, value] of Object.entries(props)) {
    if (name.startsWith("on")) el.addEventListener(name.slice(2), value);
    else if (name in el && name !== "list") el[name] = value;
    else el.setAttribute(name, value);
  }
  el.append(...children.flat().filter((c) => c !== null && c !== undefined));
  return el;
}

const saved = {
  get: (key, fallback) => JSON.parse(localStorage.getItem(`rail:${key}`) ?? "null") ?? fallback,
  set: (key, value) => localStorage.setItem(`rail:${key}`, JSON.stringify(value)),
  drop: (key) => localStorage.removeItem(`rail:${key}`),
};

let account = saved.get("account", null);
let journey = saved.get("journey", { from: 0, to: 6, passengers: [{ name: "", age: "", gender: "" }] });
let runs = [];
let run = null; // the run on screen
let view = {}; // what the panel shows
let shown = ""; // identifies the panel already drawn
let notice = ""; // an error to show once in the panel
let clockOffset = 0; // server clock minus ours
let busy = false;

const now = () => Date.now() + clockOffset;
const rupees = (paise) => new Intl.NumberFormat("en-IN", { style: "currency", currency: "INR", maximumFractionDigits: 0 }).format(paise / 100);
const time = (at) => new Intl.DateTimeFormat("en-IN", { timeStyle: "medium", timeZone: "Asia/Kolkata", hour12: false }).format(new Date(at));
const day = (date) => new Intl.DateTimeFormat("en-IN", { day: "numeric", month: "short", timeZone: "UTC" }).format(new Date(date));
const station = (position) => run.stations[position].name;
const clock = (ms) => {
  const s = Math.max(0, Math.ceil(ms / 1000));
  const two = (n) => String(n).padStart(2, "0");
  return s >= 3600 ? `${Math.floor(s / 3600)}:${two(Math.floor(s / 60) % 60)}:${two(s % 60)}` : `${Math.floor(s / 60)}:${two(s % 60)}`;
};

class Problem extends Error {
  constructor(code, detail) {
    super(detail);
    this.code = code;
  }
}

async function call(path, { method = "GET", body, headers = {} } = {}) {
  if (account) headers.Authorization = `Bearer ${account.token}`;
  if (body !== undefined) headers["Content-Type"] = "application/json";
  let res;
  try {
    res = await fetch(path, { method, headers, body: body === undefined ? undefined : JSON.stringify(body), signal: AbortSignal.timeout(10_000) });
  } catch {
    throw new Problem("offline", "We could not reach the server. Your booking, if any, is safe.");
  }
  const date = Date.parse(res.headers.get("Date"));
  if (date) clockOffset = Math.abs(date - Date.now()) > 2000 ? date - Date.now() : 0;
  const reply = res.status === 204 ? null : await res.json().catch(() => null);
  if (res.ok) return reply;
  if (res.status === 401 && account && path.startsWith("/api/")) {
    signOut();
    throw new Problem("unauthorized", "Your session ended. Use your recovery code below to get back in.");
  }
  throw new Problem(reply?.code ?? "internal", reply?.detail ?? "Something went wrong. Try again.");
}

function signIn(reply) {
  account = reply;
  saved.set("account", account);
  drawAccount();
}

function signOut() {
  account = null;
  saved.drop("account");
  drawAccount();
}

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
  if (!account) signIn(await call("/auth/guest", { method: "POST", body: { display_name: "Guest" } }));
  const at = `/api/runs/${run.id}/queue`;
  const place = await call(at);
  if (place.challenge) await call(at, { method: "POST", body: { proof: await solve(place.challenge) } });
  saved.drop(`ended:${run.id}`);
  if (!place.verified) await sendCode();
});

const sendCode = async () => saved.set(`code:${run.id}`, (await call(`/api/runs/${run.id}/otp`, { method: "POST" })).code);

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
    const passengers = journey.passengers.map((p) => ({ name: p.name, age: Number(p.age), gender: p.gender }));
    attempt = { path: waitlist ? "waitlist" : "bookings", key: crypto.randomUUID(), body: { from: journey.from, to: journey.to, passengers } };
    saved.set(slot, attempt);
  }
  try {
    await call(`/api/runs/${run.id}/${attempt.path ?? "bookings"}`, { method: "POST", body: attempt.body, headers: { "Idempotency-Key": attempt.key } });
    saved.drop(slot);
    saved.drop(`full:${run.id}`);
  } catch (e) {
    if (!["offline", "internal", "booking_paused", "rate_limited"].includes(e.code)) saved.drop(slot);
    if (e.code === "no_berths") saved.set(`full:${run.id}`, `${journey.from}-${journey.to}`);
    if (e.code === "no_berths") return; // the panel says so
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
    key: c.key_id, order_id: c.order_id, amount: c.amount_paise, currency: c.currency, name: "Demo Express",
    description: "Fictional train ticket",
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

async function readView() {
  if (account) {
    const { bookings } = await call("/api/bookings");
    const mine = bookings.filter((b) => b.run_id === run.id);
    const live = mine.find((b) => LIVE.includes(b.status));
    if (live) return { name: live.status, booking: live, terms: live.status === "wl_offered" ? await waitlistTerms(live) : null };
    const last = mine[0];
    const place = await call(`/api/runs/${run.id}/queue`);
    if (endOf(last) && saved.get(`ended:${run.id}`) !== last.id && (isOver() || ["absent", "lapsed", "admitted"].includes(place.state))) {
      return { name: endOf(last), booking: last, place };
    }
    const past = captured(last) && last.payment.state !== "paid" ? last : null; // money still on its way back
    if (isOver()) return { name: "closed", past };
    if (place.state === "admitted" && isFull()) return { name: "admitted", place, past, terms: await waitlistTerms(journey) };
    return { name: place.state === "absent" ? "plan" : place.state, place, past };
  }
  return { name: isOver() ? "closed" : "plan" };
}

let reading = 0;
async function refresh() {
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
  const id = JSON.stringify([run.id, view.name, view.booking?.id, view.booking?.payment, view.past?.payment, view.terms, quote, tooLate(), view.place?.verified, view.message, notice, saved.get(`code:${run.id}`, "")]);
  if (id !== shown) {
    shown = id;
    drawPanel();
  }
  tick();
  drawChart();
  drawNews();
}

// --- Panel ---

const main = (label, onclick, disabled = false) => h("button", { type: "button", className: "main", onclick, disabled }, label);
const plain = (label, onclick) => h("button", { type: "button", className: "plain", onclick }, label);
const trip = () => `${station(journey.from)} to ${station(journey.to)}`;

const screens = {
  plan: () => {
    const opens = Date.parse(run.opens_at);
    const early = opens > now();
    return [
      early ? `Opens at ${time(run.opens_at)}` : "Booking is open",
      h("p", {}, early
        ? "Join now if you like. Everyone who joins before opening gets a random place, so there is no need to be first."
        : `${run.class === "3A" ? "Three-tier AC" : "Sleeper"}, leaving ${day(run.origin_date)}. Join the queue and book when it is your turn.`),
      early ? h("p", { className: "clock", id: "clock" }) : null,
      journeyForm("Join the queue", joinQueue),
    ];
  },
  closed: () => ["Booking has closed", h("p", {}, now() < Date.parse(run.chart_at) ? "The chart is about to be prepared for this train." : "The chart for this train is prepared.")],
  waiting: () => [
    `Opens at ${time(run.opens_at)}`,
    h("p", {}, "You are in. Your place is drawn at random and shown at opening."),
    h("p", { className: "clock", id: "clock" }),
    ...codeStep(),
  ],
  queued: () => [
    "You are in the queue",
    h("p", { className: "clock", id: "ahead" }),
    h("p", { className: "quiet" }, "people ahead of you, roughly. You can close this page; your place is kept."),
    ...codeStep(),
  ],
  admitted: () => {
    const full = isFull();
    return [
      full ? "No berths for this journey" : "Your turn",
      h("p", { className: "clock", id: "clock" }),
      h("p", { className: "quiet" }, full ? "left in your turn. A shorter journey or a smaller party may still fit." : "left to book."),
      ...codeStep(),
      full && complete() ? waitlistOffer() : null,
      full || !complete() ? journeyForm("Book", () => book(), !view.place.verified) : [
        h("p", {}, `${trip()}, ${journey.passengers.map((p) => p.name).join(", ")}`),
        main("Book", () => book(), !view.place.verified),
        view.place.verified ? null : h("p", { className: "quiet" }, "Check your one-time code first."),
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
    h("p", { className: "berths" }, view.booking.berths.join("  ")),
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
    h("p", { className: "berths" }, view.booking.berths.join("  ")),
    h("p", {}, "PNR ", h("strong", { className: "pnr" }, view.booking.pnr)),
    h("p", {}, `${station(view.booking.from)} to ${station(view.booking.to)}, leaving ${day(run.origin_date)}. Paid ${rupees(view.booking.fare_paise)}.`),
    extraRefund(),
    h("p", { className: "quiet" }, "This is a fictional ticket. It is not valid for travel."),
    now() < Date.parse(run.chart_at) ? plain("Cancel ticket", () => askToCancel(view.booking.id)) : null,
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

const refundWords = ({ state, amount_paise, reference }) => ({
  refunding: `${rupees(amount_paise)} is being refunded.`,
  refunded: `${rupees(amount_paise)} was refunded.`,
  refund_delayed: `Your refund needs our attention. ${rupees(amount_paise)} is still owed to you.`,
  review: `We received ${rupees(amount_paise)} and a person has to check it.`,
})[state] + ` Reference ${reference}.`;

const extraRefund = () => view.booking.payment.extra_refund ? h("p", {}, `You paid twice. ${refundWords(view.booking.payment.extra_refund)}`) : null;

const isFull = () => saved.get(`full:${run.id}`) === `${journey.from}-${journey.to}`;
const moment = (at) => new Intl.DateTimeFormat("en-IN", { day: "numeric", month: "short", hour: "2-digit", minute: "2-digit", hourCycle: "h23", timeZone: "Asia/Kolkata" }).format(new Date(at));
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

function drawPanel() {
  const [headline, ...body] = screens[view.name]();
  const focused = panel.contains(document.activeElement);
  panel.replaceChildren(h("h1", {}, headline), ...body.flat().filter(Boolean));
  if (notice) panel.querySelector("h1").after(h("p", { className: "error", role: "alert" }, notice));
  if (view.past) panel.append(h("p", { className: "quiet" }, `Your earlier booking: ${refundWords(view.past.payment)}`));
  if (focused) panel.focus({ preventScroll: true });
  announce(headline);
}

function codeStep() {
  if (view.place.verified) return [h("p", { className: "quiet" }, "One-time code checked.")];
  const code = saved.get(`code:${run.id}`, "");
  const input = h("input", { inputMode: "numeric", autocomplete: "one-time-code", maxLength: 6, required: true, name: "code" });
  return [
    h("form", { onsubmit: (e) => { e.preventDefault(); checkCode(input.value.trim()); } },
      h("p", {}, code ? `Simulated message: your code is ${code}.` : "Ask for a new code to go on."),
      h("label", {}, "One-time code", input),
      h("div", { className: "row" },
        h("button", { className: "plain" }, "Check code"),
        plain("Send a new code", () => act(sendCode)))),
  ];
}

const complete = () => journey.passengers.every((p) => p.name.trim() && p.age !== "" && p.gender);

function journeyForm(label, submit, disabled = false) {
  const keep = () => { saved.set("journey", journey); saved.drop(`attempt:${run.id}`); };
  const redraw = () => { keep(); shown = ""; drawPanel(); showFare(); };
  const stops = (name, title) => h("label", {}, title,
    h("select", { name, onchange: (e) => { journey[name] = Number(e.target.value); keep(); check(); showFare(); } },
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
        [["", "Choose"], ["F", "Female"], ["M", "Male"], ["X", "Other"]].map(([value, text]) => h("option", { value, selected: value === p.gender }, text)))));
  });
  check();
  showFare();
  return h("form", { onsubmit: (e) => { e.preventDefault(); saved.drop(`full:${run.id}`); submit(); } },
    h("div", { className: "journey" }, stops("from", "From"), to),
    people,
    h("div", { className: "row" },
      journey.passengers.length < 4 ? plain("Add a passenger", () => { journey.passengers.push({ name: "", age: "", gender: "" }); redraw(); }) : null,
      journey.passengers.length > 1 ? plain("Remove the last one", () => { journey.passengers.pop(); redraw(); }) : null),
    h("p", { id: "fare", className: "quiet" }),
    h("button", { className: "main", disabled }, label),
    disabled ? h("p", { className: "quiet" }, "Check your one-time code first.") : null);
}

async function showFare() {
  const { from, to } = journey;
  let text = "";
  if (to > from) {
    try {
      const a = await call(`/api/runs/${run.id}/availability?from=${from}&to=${to}`);
      text = `${a.free_berths} berths free right now. ${rupees(a.fare_paise * journey.passengers.length)} in all.`;
    } catch {
      text = "Fare not available right now.";
    }
  }
  if ($("fare") && from === journey.from && to === journey.to) $("fare").textContent = text;
}

// --- Clock ---

const deadline = () => ({
  plan: run.opens_at, waiting: run.opens_at, admitted: view.place?.expires_at, held: view.booking?.pay_by, wl_offered: view.booking?.pay_by,
})[view.name];

let lastLeft = Infinity;
function tick() {
  if (view.name === "queued" && $("ahead")) $("ahead").textContent = view.place.ahead.toLocaleString("en-IN");
  const el = $("clock");
  if (!el || !deadline()) return;
  const left = Date.parse(deadline()) - now();
  el.textContent = clock(left);
  const urgent = unpaid() || view.name === "admitted";
  el.classList.toggle("late", urgent && left < 60_000);
  if (urgent) {
    for (const [ms, words] of [[300_000, "5 minutes left"], [120_000, "2 minutes left"], [30_000, "30 seconds left"]]) {
      if (lastLeft > ms && left <= ms && left > ms - 5000) announce(words);
    }
  }
  if (lastLeft > 0 && left <= 0) refresh();
  lastLeft = left;
}

function announce(text) {
  $("announce").textContent = text;
}

// --- Chart ---

let revision = "";
async function drawChart() {
  const id = run.id;
  let snap;
  try {
    snap = await call(`/api/runs/${id}/snapshot`);
  } catch {
    return; // the panel reports trouble; the last chart stays
  }
  const mine = new Set(view.booking && ["held", "booked"].includes(view.booking.status) ? view.booking.berths : []);
  const next = `${id}:${snap.revision}:${[...mine]}`;
  if (id !== run.id || next === revision) return;
  revision = next;
  const legs = run.stations.length - 1;
  const stops = h("div", { className: "line stops", ariaHidden: "true" }, h("span"), h("span"),
    h("div", { className: "track" }, run.stations.map((s) => h("span", { className: `at${s.position}` }, s.code))));
  stops.querySelectorAll(".track span").forEach((el, i) => { el.style.left = `${(i / legs) * 100}%`; });
  $("grid").replaceChildren(stops, ...snap.berths.map((b) => {
    const parts = b.taken.map((t) => {
      const own = mine.has(b.berth) && t.from === view.booking.from && t.to === view.booking.to;
      const el = h("i", { className: `part ${t.status}${own ? " yours" : ""}` });
      el.style.left = `${(t.from / legs) * 100}%`;
      el.style.width = `${((t.to - t.from) / legs) * 100}%`;
      return el;
    });
    const words = b.taken.map((t) => `${t.status} ${station(t.from)} to ${station(t.to)}`).join(", ") || "free";
    const bay = Math.floor((Number(b.berth.split("-")[1]) - 1) / 8);
    return h("div", { className: bay % 2 ? "line band" : "line" },
      h("span", {}, b.berth), h("span", { className: "kind", ariaHidden: "true" }, b.kind),
      h("div", { className: "track", role: "img", ariaLabel: words }, parts));
  }));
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
    if (account) news = (await call("/api/notifications")).notifications;
  } catch {
    return;
  }
  const unread = news.filter((n) => n.booking_id !== view.booking?.id && n.at > saved.get("read", ""));
  const id = JSON.stringify(unread);
  if ($("news").dataset.shown === id) return;
  $("news").dataset.shown = id;
  $("news").hidden = !unread.length;
  $("news").replaceChildren(...unread.map((n) => h("p", {}, NEWS[n.kind], " ", n.run_id === run.id ? null : h("a", { href: `/?run=${n.run_id}` }, "Open it"))),
    plain("Hide", () => { saved.set("read", news[0].at); drawNews(); }));
}

// --- Frame ---

function drawRuns() {
  $("runs").replaceChildren(...runs.map((r) => h("button", {
    type: "button", ariaPressed: String(r.id === run?.id), onclick: () => choose(r),
  }, r.class === "3A" ? "3A" : "Sleeper")));
}

function choose(r) {
  run = r;
  notice = "";
  quote = null;
  shown = "";
  lastLeft = Infinity;
  history.replaceState(null, "", `?run=${r.id}`);
  drawRuns();
  refresh();
}

function drawAccount() {
  if (account) {
    $("account").replaceChildren(h("p", {}, "Your recovery code is ", h("code", {}, account.recovery_code),
      ". Keep it to open this booking on another device. It works once."));
    return;
  }
  const code = h("input", { name: "recovery", required: true, autocomplete: "off" });
  const problem = h("p", { className: "error", role: "alert", hidden: true });
  $("account").replaceChildren(h("form", {
    onsubmit: async (e) => {
      e.preventDefault();
      try {
        signIn(await call("/auth/recover", { method: "POST", body: { recovery_code: code.value } }));
        shown = "";
        refresh();
      } catch (err) {
        problem.textContent = err.message;
        problem.hidden = false;
      }
    },
  }, h("label", {}, "Booked on another device? Enter your recovery code", code), h("button", { className: "plain" }, "Open my booking"), problem));
}

async function start() {
  drawAccount();
  try {
    const wanted = new URLSearchParams(location.search).get("run");
    // One tab per class: the run in the link, else the first that is open.
    const all = (await call("/api/runs")).runs;
    if (wanted && !all.some((r) => r.id === wanted)) {
      const linked = await call(`/api/runs/${wanted}`).catch(() => null);
      if (linked) all.unshift(linked);
    }
    const pick = (cls) => all.find((r) => r.class === cls && r.id === wanted) ?? all.findLast((r) => r.class === cls && r.status === "open") ?? all.find((r) => r.class === cls);
    runs = ["3A", "SL"].map(pick).filter(Boolean);
    if (!runs.length) {
      panel.replaceChildren(h("h1", {}, "No trains right now"), h("p", {}, "Check back in a minute."));
      return;
    }
    choose(runs.find((r) => r.id === wanted) ?? runs[0]);
  } catch (e) {
    panel.replaceChildren(h("h1", {}, "We are having trouble"), h("p", { className: "error" }, e.message), main("Try again", start));
  }
}

setInterval(tick, 1000);
setInterval(refresh, 2500);
start();
