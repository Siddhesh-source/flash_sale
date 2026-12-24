import { h } from "./dom.js";

// drawChart shows one line per berth. outline(berth, part) marks a part as the
// viewer's own; marked is the name of a line to point out.
export function drawChart(into, run, grid, { outline = () => false, marked = "" } = {}) {
  const legs = run.stations.length - 1;
  const at = (position) => `${(position / legs) * 100}%`;
  const stops = h("div", { className: "line stops", ariaHidden: "true" }, h("span"), h("span"),
    h("div", { className: "track" }, run.stations.map((s) => {
      const el = h("span", {}, s.code);
      el.style.left = at(s.position);
      return el;
    })));
  into.replaceChildren(stops, ...grid.list().map((b) => {
    const parts = b.taken.map((t) => {
      const el = h("i", { className: `part ${t.status}${outline(b.berth, t) ? " yours" : ""}` });
      el.style.left = at(t.from);
      el.style.width = at(t.to - t.from);
      return el;
    });
    const words = b.taken.map((t) => `${t.status} ${run.stations[t.from].name} to ${run.stations[t.to].name}`).join(", ") || "free";
    const bay = Math.floor((Number(b.berth.split("-")[1]) - 1) / 8);
    return h("div", { className: `line${bay % 2 ? " band" : ""}${b.berth === marked ? " marked" : ""}` },
      h("span", {}, b.berth), h("span", { className: "kind", ariaHidden: "true" }, b.kind),
      h("div", { className: "track", role: "img", ariaLabel: `${b.berth}: ${words}` }, parts));
  }));
}
