import { h } from "./dom.js";

// journeyLine draws a route as a line of stops, with your stretch filled in.
export function journeyLine(stations, from, to) {
  const last = stations.length - 1;
  const at = (position) => `${(position / last) * 100}%`;
  const stretch = h("i", { className: "stretch" });
  stretch.style.left = at(from);
  stretch.style.width = at(to - from);
  return h("div", { className: "route", role: "img",
    ariaLabel: `${stations[0].name} to ${stations[last].name}. You travel from ${stations[from].name} to ${stations[to].name}.` },
  stretch, stations.map((s) => {
    const el = h("span", { className: s.position >= from && s.position <= to ? "on" : "" }, s.code);
    el.style.left = at(s.position);
    return el;
  }));
}
