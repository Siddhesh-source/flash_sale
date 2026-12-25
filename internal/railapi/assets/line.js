import { h } from "./dom.js";

// journeyLine draws a route as a line of stops, with your stretch filled in.
export function journeyLine(stations, from, to) {
  const last = stations.length - 1;
  const at = (position) => `${(position / last) * 100}%`;
  const stretch = h("i", { className: "stretch" });
  stretch.style.left = at(from);
  stretch.style.width = at(to - from);
  // On a narrow screen only stops with room for their name are named.
  const named = (p) => p === from || p === to || [0, last].includes(p) && Math.min(Math.abs(p - from), Math.abs(p - to)) > last / 5;
  return h("div", { className: `route${last > 6 ? " many" : ""}`, role: "img",
    ariaLabel: `${stations[0].name} to ${stations[last].name}. You travel from ${stations[from].name} to ${stations[to].name}.` },
  stretch, stations.map((s) => {
    const el = h("span", { className: `${s.position >= from && s.position <= to ? "on" : ""}${named(s.position) ? " named" : ""}` }, s.code);
    el.style.left = at(s.position);
    return el;
  }));
}
