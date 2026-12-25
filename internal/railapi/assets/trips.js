// Your bookings on every train, and one of them in full.

import { $, h } from "./dom.js";
import { call, className, day, lasts, moment, now, refundWords, rupees, session, shortTime, signIn } from "./api.js";
import { berthWords, together, whyWords } from "./coach.js";
import { journeyLine } from "./line.js";

const page = $("page");
const wanted = () => new URLSearchParams(location.search).get("id");

const STATUS = {
  held: "Held, not paid", wl_offered: "Waitlist place, not paid", waitlisted: "On the waitlist", booked: "Confirmed",
  released: "Given up", expired: "Ran out of time", cancelled: "Cancelled", chart_cancelled: "Not confirmed",
};
const LIVE = ["held", "wl_offered", "waitlisted", "booked"];
const GENDER = { F: "Female", M: "Male", X: "Other" };

const HISTORY = {
  reserved: (t) => (t.wl_number || ["wl_offered", "waitlisted"].includes(t.status) ? "Waitlist place kept" : "Berths held"),
  paid: () => "Payment received",
  payment_failed: () => "A payment failed. No money was taken",
  confirmed: () => "Berths came free and are yours",
  ended: (t) => STATUS[t.status],
  refund_started: () => "Refund started",
  refunded: () => "Refund done",
};

function recover() {
  const code = h("input", { name: "recovery", required: true, autocomplete: "off" });
  const problem = h("p", { className: "error", role: "alert", hidden: true });
  return h("form", {
    className: "narrow",
    onsubmit: async (e) => {
      e.preventDefault();
      try {
        signIn(await call("/auth/recover", { method: "POST", body: { recovery_code: code.value } }));
        show();
      } catch (err) {
        problem.textContent = err.message;
        problem.hidden = false;
      }
    },
  }, h("label", {}, "Booked on another device? Enter your recovery code", code), h("button", { className: "main" }, "Open my bookings"), problem);
}

const nothing = () => [h("h1", {}, "No trips yet"), h("p", {}, "Tickets you book on this device appear here."), h("p", {}, h("a", { className: "main", href: "/" }, "Find a train"))];

async function list() {
  const { bookings } = await call("/api/bookings");
  if (!bookings.length) return nothing();
  const ids = [...new Set(bookings.map((b) => b.run_id))];
  const runs = new Map(await Promise.all(ids.map(async (id) => [id, await call(`/api/runs/${id}`, { shared: true })])));
  const row = (b) => {
    const run = runs.get(b.run_id);
    const [from, to] = [run.stations[b.from], run.stations[b.to]];
    return h("li", {}, h("a", { href: `/trips?id=${b.id}` },
      h("b", {}, `${from.name} to ${to.name}`),
      h("span", {}, `${day(from.departs_at)}, ${shortTime(from.departs_at)}`),
      h("span", {}, `${run.number} ${run.train}`),
      h("span", { className: "left" }, STATUS[b.status], b.berths.length ? `, ${b.berths.join(" ")}` : "")));
  };
  const coming = bookings.filter((b) => LIVE.includes(b.status) && Date.parse(runs.get(b.run_id).stations[b.to].arrives_at) > now());
  const past = bookings.filter((b) => !coming.includes(b));
  const part = (title, rows) => (rows.length ? [h("h2", {}, title), h("ul", { className: "trips" }, rows.map(row))] : []);
  return [h("h1", {}, "My trips"), ...part("Coming up", coming), ...part("Earlier", past)];
}

async function ticket(id) {
  const t = await call(`/api/bookings/${id}/ticket`);
  const { run } = t;
  const [from, to] = [run.stations[t.from], run.stations[t.to]];
  const live = LIVE.includes(t.status);
  const todo = { held: "Pay for these berths", wl_offered: "Pay for this place", waitlisted: "Open the booking to cancel", booked: "Open the booking to cancel" }[t.status];
  return [
    h("p", { className: "back" }, h("a", { href: "/trips" }, "All trips")),
    h("article", { className: "ticket" },
      h("header", {},
        h("h1", {}, STATUS[t.status]),
        t.pnr ? h("p", {}, "PNR ", h("strong", { className: "pnr" }, t.pnr)) : null,
        t.status === "waitlisted" ? h("p", {}, "Waitlist number ", h("strong", { className: "pnr" }, t.wl_number)) : null),
      h("p", {}, `${run.number} ${run.train}, ${className(run.class)}`),
      h("p", { className: "when" },
        h("span", {}, h("b", {}, shortTime(from.departs_at)), h("small", {}, `${from.name}, ${day(from.departs_at)}`)),
        h("span", { className: "span" }, h("small", {}, lasts(from.departs_at, to.arrives_at))),
        h("span", {}, h("b", {}, shortTime(to.arrives_at)), h("small", {}, `${to.name}, ${day(to.arrives_at)}`))),
      journeyLine(run.stations, t.from, t.to),
      h("table", {}, h("thead", {}, h("tr", {}, ["Name", "Age", "Berth"].map((x) => h("th", { scope: "col" }, x)))),
        h("tbody", {}, t.passengers.map((p) => h("tr", {}, h("td", {}, p.name), h("td", {}, `${p.age}, ${GENDER[p.gender]}`),
          h("td", { className: "pnr" }, p.berth ? berthWords(p.berth) : live ? "Waiting" : "None",
            p.berth && whyWords(p) ? h("small", {}, whyWords(p)) : null))))),
      t.berths.length > 1 ? h("p", { className: "quiet" }, together(t.berths)) : null,
      h("p", {}, `Fare ${rupees(t.fare_paise)}`),
      h("p", { className: "quiet" }, "This is a fictional ticket. It is not valid for travel.")),
    h("section", { className: "history" },
      h("h2", {}, "What happened"),
      h("ol", {}, t.history.map((s) => h("li", {}, h("time", { dateTime: s.at }, moment(s.at)),
        h("span", {}, HISTORY[s.kind](t), s.amount_paise ? `, ${rupees(s.amount_paise)}` : "", s.reference ? h("small", {}, s.reference) : null)))),
      ["refunding", "refund_delayed", "review"].includes(t.payment.state) ? h("p", {}, refundWords(t.payment)) : null,
      h("div", { className: "row" },
        live && Date.parse(run.chart_at) > now() ? h("a", { href: `/book?run=${run.id}` }, todo) : null,
        t.status === "booked" ? h("button", { type: "button", className: "plain", onclick: () => window.print() }, "Print") : null)),
  ];
}

async function show() {
  const id = wanted();
  try {
    if (!session.account) return page.replaceChildren(...nothing(), recover());
    page.replaceChildren(...(id ? await ticket(id) : await list()));
    document.title = page.querySelector("h1").textContent;
  } catch (e) {
    const lost = e.code === "not_found" || e.code === "unauthorized";
    page.replaceChildren(h("h1", {}, lost ? "This trip is not here" : "We are having trouble"), h("p", { className: "error" }, e.message),
      lost ? recover() : h("button", { type: "button", className: "main", onclick: show }, "Try again"));
  }
}

show();
