// The rush screen. A recording goes through the same code as a live run: only
// the clock and the source of events differ.
import { $, h } from "./dom.js";
import { drawChart } from "./chart.js";
import { follow } from "./live.js";

const recorded = document.documentElement.dataset.source === "recording";
const number = (n) => n.toLocaleString("en-IN");
const some = (n, one, many) => `${number(n)} ${n === 1 ? one : many}`;

let run = null;
let nextAt = 0;
let grid = null;
let proof; // undefined until told, null when the server could not read it
let feed = null;
let paused = false;
let clockOffset = 0;
let now = () => Date.now() + clockOffset;
let doubleSell = tryDoubleSell;

async function call(path, options = {}) {
  let res;
  try {
    res = await fetch(path, { ...options, signal: AbortSignal.timeout(10_000) });
  } catch {
    throw new Error("We could not reach the server. Try again.");
  }
  const date = Date.parse(res.headers.get("Date"));
  if (date) clockOffset = Math.abs(date - Date.now()) > 2000 ? date - Date.now() : 0;
  const reply = res.status === 204 ? null : await res.json().catch(() => null);
  if (!res.ok) throw Object.assign(new Error(reply?.detail ?? "Something went wrong. Try again."), { status: res.status });
  return reply;
}

// --- Chart and example ---

const station = (position) => run.stations[position].name;
let example = "";
let due = 0;

// One berth that carries at least two tickets, kept while it still does.
function findExample() {
  const shared = (b) => b.taken.filter((t) => t.status === "booked").length > 1;
  const all = grid.list();
  if (!all.some((b) => b.berth === example && shared(b))) example = all.find(shared)?.berth ?? "";
}

function draw() {
  due = 0;
  if (!grid) return;
  findExample();
  drawChart($("grid"), run, grid, { marked: example });
  if (example) {
    const trips = grid.berths.get(example).taken.filter((t) => t.status === "booked").map((t) => `${station(t.from)} to ${station(t.to)}`);
    $("example").textContent = `Right now berth ${example} carries ${trips.length} parties, one after the other: ${trips.join(", then ")}. Each gets on when the last one has left.`;
  }
  $("double-sell").disabled = trying || !grid.list().some((b) => b.taken.some((t) => t.status === "booked"));
}

// Many changes a second need only one drawing.
const drawSoon = () => { due ||= setTimeout(draw, 120); };

// --- Live list ---

const WORDS = {
  held: "Held",
  booked: "Paid, ticket issued",
  released: "Given up",
  expired: "Time ran out",
  cancelled: "Cancelled",
  wl_offered: "Offered a waitlist place",
  waitlisted: "Paid, on the waitlist",
  chart_cancelled: "Not confirmed, money back",
};

function line(c) {
  const promoted = c.kind === "booked" && c.wl_number;
  const words = promoted ? "Moved up from the waitlist" : WORDS[c.kind];
  const what = [c.berths?.join(", "), c.wl_number ? `waitlist ${c.wl_number}` : ""].filter(Boolean).join(", ");
  return h("li", {}, h("b", {}, words), " ", h("span", {}, what), " ",
    h("span", { className: "quiet" }, `${run.stations[c.from].code} to ${run.stations[c.to].code}`));
}

function addLines(changes) {
  if (paused) return;
  $("lines").prepend(...changes.map(line).reverse());
  while ($("lines").children.length > 14) $("lines").lastChild.remove();
}

$("pause").onclick = () => {
  paused = !paused;
  $("pause").setAttribute("aria-pressed", String(paused));
};

// --- Results ---

const FAULTS = {
  lose_webhooks: "Lose every payment message",
  repeat_webhooks: "Send every payment message twice",
  delay_webhooks: "Delay payment messages, so they arrive out of order",
  fail_payments: "Make most payments fail",
  pause_expiry: "Stop ending unpaid holds",
};

function setCount(id, value) {
  $(id).textContent = value === undefined ? "…" : value === null ? "Unknown:" : number(value);
  $(id).classList.toggle("bad", value > 0);
}

function drawProof() {
  setCount("double", proof ? proof.double_sold : proof);
  setCount("lost", proof ? proof.lost : proof);
  if (!proof) {
    $("double-of").textContent = $("lost-of").textContent = proof === null ? "The check did not run. We will try again." : "";
    return;
  }
  $("double-of").textContent = `in ${some(proof.attempts, "attempt", "attempts")} to book. ${number(proof.no_berth)} found no berth.`;
  const places = [
    [proof.tickets, "bought a ticket"], [proof.waiting, "on the waitlist"], [proof.returned, "with money back"],
    [proof.in_review, "with a person"], [proof.confirming, "being confirmed"],
  ].filter(([n]) => n).map(([n, words]) => `${number(n)} ${words}`);
  $("lost-of").textContent = `of ${some(proof.paid, "payment", "payments")} by bots${places.length ? `: ${places.join(", ")}` : ""}.`;
  const on = Object.keys(FAULTS).filter((f) => proof.faults[f]);
  $("faults").hidden = !on.length;
  const words = on.length && `Switched on by an operator: ${on.map((f) => FAULTS[f].toLowerCase()).join("; ")}.`;
  if (words && $("faults").textContent !== words) $("faults").textContent = words;
  for (const box of $("switches").querySelectorAll("input")) if (!box.disabled) box.checked = proof.faults[box.name];
}

// --- Clock ---

function tick() {
  if (!run) return;
  const left = (at) => {
    const s = Math.max(0, Math.ceil((new Date(at) - now()) / 1000));
    return `${Math.floor(s / 60)}:${String(s % 60).padStart(2, "0")}`;
  };
  const before = (at) => now() < Date.parse(at);
  const [clock, words, more] = before(run.opens_at) ? [left(run.opens_at), "until booking opens", "Every berth is free."]
    : before(run.closes_at) ? [left(run.closes_at), "left to book", "Most bots come in the first seconds."]
      : before(run.chart_at) ? [left(run.chart_at), "until the chart", "Last payments. Freed berths go to the waitlist."]
        : recorded ? ["Done", "", "The chart was prepared, and whoever still waited got their money back."]
          : [left(nextAt), "until the next rush", "The chart is prepared. Whoever still waited gets their money back."];
  $("clock").textContent = clock;
  $("phase").textContent = words;
  $("phase-more").textContent = more;
}

// --- Double-sell ---

let trying = false;

async function tryDoubleSell() {
  const sold = grid.list().filter((b) => b.taken.some((t) => t.status === "booked"));
  const berth = example || sold[Math.floor(Math.random() * sold.length)].berth;
  const [coach, seat] = berth.split("-");
  return call(`/api/runs/${run.id}/double-sell`, {
    method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ coach, number: Number(seat) }),
  });
}

$("double-sell").onclick = async () => {
  trying = $("double-sell").disabled = true;
  try {
    const a = await doubleSell();
    const asked = `We tried to sell ${a.berth} again, ${station(a.from)} to ${station(a.to)}, skipping our own checks.`;
    $("answer").replaceChildren(asked, " ", a.refused
      ? h("span", {}, h("b", {}, "Postgres refused: "), h("code", {}, a.message))
      : h("b", { className: "bad" }, "Postgres accepted it. The promise is broken; please report this."));
    if (a.recorded) $("answer").append(" This answer is part of the recording.");
  } catch (e) {
    $("answer").textContent = e.message;
  }
  trying = false;
  draw();
};

// --- Operator ---

let token = ""; // kept only until the page is closed
const asOperator = (path, method, body) => call(path, {
  method, headers: { Authorization: `Bearer ${token}`, "Content-Type": "application/json" }, body: body && JSON.stringify(body),
});

async function operate(fn) {
  $("operator-says").hidden = true;
  try {
    await fn();
  } catch (e) {
    $("operator-says").textContent = e.message;
    $("operator-says").hidden = false;
  }
}

$("sign-in").onsubmit = (e) => {
  e.preventDefault();
  operate(async () => {
    token = (await call("/auth/operator", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ password: e.target.password.value }) })).token;
    e.target.reset();
    e.target.hidden = true;
    $("controls").hidden = false;
  });
};

$("switches").append(...Object.entries(FAULTS).map(([name, words]) => h("label", { className: "consent" },
  h("input", { type: "checkbox", name, onchange: () => operate(setFaults) }), h("span", {}, words))));

async function setFaults() {
  const boxes = [...$("switches").querySelectorAll("input")];
  const wanted = Object.fromEntries(boxes.map((b) => [b.name, b.checked]));
  for (const b of boxes) b.disabled = true;
  try {
    await asOperator("/admin/rush/faults", "PUT", wanted);
    if (proof) proof.faults = wanted;
  } finally {
    for (const b of boxes) b.disabled = false;
    drawProof();
  }
}

$("restart").onclick = () => operate(async () => {
  await asOperator("/admin/rush/restart", "POST");
  nextAt = 0;
  looking = 0;
});

// --- Which run? ---

function show(next, at, open) {
  feed?.close();
  run = next;
  nextAt = at;
  grid = null;
  proof = undefined;
  example = "";
  $("lines").replaceChildren();
  $("answer").replaceChildren();
  $("where").textContent = `${run.class}, demo clock, ${run.provider}`;
  drawProof();
  tick();
  feed = follow(run.id, {
    grid: (g, rev) => { grid = g; if (rev) addLines(rev.changes); drawSoon(); },
    proof: (p) => { proof = p; drawProof(); },
    live: (on) => { $("state").textContent = on ? "Every change, as it is saved." : "Connecting. This may be a few seconds old."; },
  }, open);
}

let looking = 0;
async function look() {
  if (document.hidden || now() < looking) return;
  looking = now() + 3000;
  try {
    const rush = await call("/api/rush");
    if (rush.run.id !== run?.id) show(rush.run, Date.parse(rush.next_at));
    // An operator may have ended it early.
    else [run, nextAt] = [rush.run, Date.parse(rush.next_at)];
  } catch (e) {
    if (run) return; // the clock and the feed say enough
    $("phase").textContent = "";
    $("clock").textContent = e.status === 404 ? "No rush" : "Offline";
    $("phase-more").textContent = e.status === 404 ? "Rushes are switched off on this server." : e.message;
  }
}

// --- Recording ---

async function play() {
  const tape = await (await fetch("recording.json")).json();
  const begin = () => {
    const start = Date.now();
    now = () => tape.started_at_ms + (Date.now() - start);
    show(tape.run, Date.parse(tape.next_at), () => {
      const listeners = {};
      const timers = tape.messages.map((m) => setTimeout(() => {
        listeners[m.event]?.({ data: m.data });
        if (m === tape.messages.at(-1)) feed.close(); // the last picture stays
      }, m.ms));
      return { addEventListener: (name, fn) => { listeners[name] = fn; }, close: () => timers.forEach(clearTimeout) };
    });
  };
  doubleSell = async () => ({ ...tape.double_sell, recorded: true });
  $("operator").hidden = $("to-booking").hidden = true;
  const made = new Intl.DateTimeFormat("en-IN", { dateStyle: "long", timeStyle: "short", timeZone: "Asia/Kolkata" }).format(tape.started_at_ms);
  document.querySelector("header").after(h("section", { id: "tape", ariaLabel: "About this recording" }, h("b", {}, "Recording, not live."),
    ` A real run on ${made} IST, code version ${tape.commit.slice(0, 7)}. `, h("button", { type: "button", className: "plain", onclick: begin }, "Play it again")));
  begin();
}

setInterval(tick, 250);
if (recorded) {
  play().catch(() => { $("phase-more").textContent = "The recording did not load. Reload the page."; });
} else {
  document.addEventListener("visibilitychange", () => (document.hidden ? feed?.pause() : feed?.resume()));
  setInterval(look, 1000);
  look();
}
