// Search: which trains go there, when, for how much, and what is left. The
// address holds the search, so it can be shared and survives a reload.

import { $, h } from "./dom.js";
import { call, className, day, lasts, moment, now, rupees, saved, shortTime, time } from "./api.js";

const from = $("from");
const to = $("to");
const results = $("results");
let looking = 0;
let asked = 0;

function classLink(train, c) {
  const soon = Date.parse(c.opens_at) > now();
  const left = soon ? `Opens ${moment(c.opens_at)}`
    : c.free_berths ? `${c.free_berths} free`
    : c.waitlist_places ? `Full. ${c.waitlist_places} waitlist places` : "Full";
  return h("a", { className: `class${c.free_berths ? "" : " full"}`, href: `/book?run=${c.run_id}&from=${from.value}&to=${to.value}`,
    ariaLabel: `${train.train}, ${day(train.departs_at)}, ${className(c.class)}, ${rupees(c.fare_paise)}, ${left}` },
  h("b", {}, c.class === "3A" ? "3A" : "Sleeper"), h("span", {}, rupees(c.fare_paise)), h("span", { className: "left" }, left));
}

function row(train) {
  const stops = train.to - train.from - 1;
  const nextDay = day(train.arrives_at) === day(train.departs_at) ? "" : day(train.arrives_at);
  return h("li", {},
    h("h2", {}, train.train, " ", h("span", { className: "number" }, train.number)),
    h("p", { className: "when" },
      h("span", {}, h("b", {}, shortTime(train.departs_at)), h("small", {}, day(train.departs_at))),
      h("span", { className: "span" }, h("small", {}, lasts(train.departs_at, train.arrives_at)), h("i"),
        h("small", {}, stops ? `${stops} ${stops === 1 ? "stop" : "stops"}` : "No stops")),
      h("span", {}, h("b", {}, shortTime(train.arrives_at)), h("small", {}, nextDay || "Same day"))),
    h("div", { className: "classes" }, train.classes.map((c) => classLink(train, c))));
}

function say(headline, ...more) {
  $("found").textContent = headline;
  results.replaceChildren();
  $("more").replaceChildren(...more);
}

async function search() {
  clearTimeout(looking);
  const turn = ++asked;
  const names = `${from.selectedOptions[0].text} to ${to.selectedOptions[0].text}`;
  if (from.value === to.value) return say("Choose two different stations.");
  try {
    const { trains, as_of } = await call(`/api/search?from=${from.value}&to=${to.value}`, { shared: true });
    if (turn !== asked) return;
    if (!trains.length) {
      say(`No direct train goes from ${names} right now.`, h("button", { type: "button", className: "plain", onclick: swap }, "Look the other way"));
    } else {
      const focused = document.activeElement?.closest("#results a")?.href;
      $("found").textContent = `${trains.length} ${trains.length === 1 ? "departure" : "departures"}, ${names}`;
      results.replaceChildren(...trains.map(row));
      if (focused) [...results.querySelectorAll("a")].find((a) => a.href === focused)?.focus({ preventScroll: true });
      $("more").replaceChildren(`Fares are for one passenger. Berths left at ${time(as_of)}; only a hold is a promise.`);
    }
  } catch (e) {
    if (turn !== asked) return;
    say("We could not look up trains.", h("p", { className: "error" }, e.message), h("button", { type: "button", className: "main", onclick: search }, "Try again"));
  }
  if (!document.hidden) looking = setTimeout(search, 10_000);
}

function submit() {
  saved.set("route", { from: from.value, to: to.value });
  history.replaceState(null, "", `/?from=${from.value}&to=${to.value}`);
  $("found").textContent = "Looking for trains…";
  results.replaceChildren(h("li", { className: "blank" }), h("li", { className: "blank" }), h("li", { className: "blank" }));
  $("more").replaceChildren();
  return search();
}

function swap() {
  [from.value, to.value] = [to.value, from.value];
  submit();
}

async function start() {
  try {
    const { stations } = await call("/api/stations", { shared: true });
    const wanted = new URLSearchParams(location.search);
    const last = saved.get("route", { from: "ST", to: "KOTA" });
    for (const [select, name] of [[from, "from"], [to, "to"]]) {
      select.replaceChildren(...stations.map((s) => h("option", { value: s.code }, s.name)));
      select.value = wanted.get(name) ?? last[name];
      if (!select.value) select.value = last[name];
      select.addEventListener("change", submit);
    }
    $("swap").addEventListener("click", swap);
    submit();
  } catch (e) {
    say("We could not look up trains.", h("p", { className: "error" }, e.message), h("button", { type: "button", className: "main", onclick: start }, "Try again"));
  }
}

$("search").addEventListener("submit", (e) => { e.preventDefault(); submit(); });
document.addEventListener("visibilitychange", () => (document.hidden ? clearTimeout(looking) : from.value && search()));
start();
