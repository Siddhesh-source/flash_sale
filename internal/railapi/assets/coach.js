// The coach from above: nine bays of eight berths. It answers one question,
// "is this berth free on my stretch?", and each berth keeps its line, because
// one berth can carry several people on different stretches.

import { h } from "./dom.js";

const KINDS = { LB: "Lower", MB: "Middle", UB: "Upper", SL: "Side lower", SU: "Side upper" };
const IN_BAY = ["LB", "MB", "UB", "LB", "MB", "UB", "SL", "SU"];
const AS_SEEN = [3, 6, 2, 5, 1, 4, 7, 8]; // top row first, the side pair last

const split = (berth) => {
  const [coach, number] = berth.split("-");
  return { coach, number: Number(number), bay: Math.floor((number - 1) / 8) + 1 };
};
const kindOf = (berth) => IN_BAY[(split(berth).number - 1) % 8];

export const berthWords = (berth) => `${berth} ${KINDS[kindOf(berth)].toLowerCase()}`;

// together says how the party sits.
export function together(berths) {
  const coaches = Map.groupBy(berths.map(split), (b) => b.coach);
  const places = [...coaches].map(([coach, list]) => {
    const bays = [...new Set(list.map((b) => b.bay))];
    return `${bays.length > 1 ? "bays" : "bay"} ${bays.join(" and ")} of coach ${coach}`;
  });
  const apart = coaches.size > 1 || places[0].startsWith("bays");
  return `${apart ? "Split over" : berths.length > 1 ? "Together in" : "In"} ${places.join(", ")}.`;
}

const WHY = {
  lower_by_age: () => "Lower berth, because of age",
  lower_as_needed: () => "Lower berth, as needed",
  lower_not_free: () => "Needs a lower berth, but no other was free",
  lower_apart: () => "Needs a lower berth. One was free, but only away from the rest of you",
  as_wished: (p) => `${p.wish === "side" ? "Side" : p.wish === "upper" ? "Upper" : "Lower"} berth, as wished`,
  wish_not_free: (p) => `No other ${p.wish} berth was free`,
  wish_apart: (p) => `Wished for ${p.wish}. One was free, but only away from the rest of you`,
};
// whyWords says why a passenger got their berth, or nothing.
export const whyWords = (p) => WHY[p.reason]?.(p) ?? "";

// stateOf looks only at the part of the berth that the journey needs.
export function stateOf(taken, from, to) {
  const inTheWay = taken.filter((t) => t.from < to && t.to > from);
  if (!inTheWay.length) return "free";
  return inTheWay.some((t) => t.status === "booked") ? "booked" : "held";
}

const SAYS = { free: "free on your stretch", booked: "taken on your stretch", held: "held by someone on your stretch", yours: "yours", chosen: "free, and picked by you" };

export class CoachPlan {
  // onpick is told when someone presses a berth that is free for them.
  constructor(into, onpick = () => {}) {
    this.into = into;
    this.onpick = onpick;
    this.coach = "";
    this.picked = "";
    this.key = "";
  }

  // draw changes the buttons in place, so a live change does not take the
  // keyboard away from someone who is reading a berth.
  draw(run, grid, { from, to, mine, chosen = new Set() }) {
    Object.assign(this, { run, grid, from, to, mine, chosen });
    const coaches = [...new Set(grid.list().map((b) => split(b.berth).coach))];
    if (!coaches.includes(this.coach)) this.coach = coaches[0];
    const key = `${run.id} ${this.coach}`;
    if (this.key !== key) {
      this.key = key;
      this.build(coaches);
    }
    let free = 0;
    for (const [name, button] of this.buttons) {
      const { taken } = grid.berths.get(name);
      const state = this.stateAt(name);
      if (state === "free" || state === "chosen") free++;
      button.className = `berth ${state}`;
      button.ariaLabel = `Berth ${split(name).number}, ${KINDS[kindOf(name)].toLowerCase()}, ${SAYS[state]}`;
      button.ariaPressed = String(name === this.picked);
      this.drawLine(button.lastChild, taken);
    }
    this.count.textContent = `${free} of ${this.buttons.size} free in coach ${this.coach}, ${run.stations[from].name} to ${run.stations[to].name}`;
    this.describe();
  }

  stateAt(name) {
    if (this.mine.has(name)) return "yours";
    const state = stateOf(this.grid.berths.get(name).taken, this.from, this.to);
    return state === "free" && this.chosen.has(name) ? "chosen" : state;
  }

  press(name) {
    this.picked = this.picked === name ? "" : name;
    if (["free", "chosen"].includes(this.stateAt(name))) this.onpick(name);
    this.draw(this.run, this.grid, this);
  }

  build(coaches) {
    const names = this.grid.list().map((b) => b.berth).filter((b) => split(b).coach === this.coach);
    this.picked = "";
    this.buttons = new Map();
    this.count = h("p", { className: "count-free" });
    this.detail = h("p", { className: "detail", role: "status" });
    const bays = Map.groupBy(names, (n) => split(n).bay);
    const again = () => { this.key = ""; this.draw(this.run, this.grid, this); };
    this.into.replaceChildren(
      coaches.length < 2 ? "" : h("div", { className: "switch", role: "group", ariaLabel: "Coach" }, coaches.map((c) =>
        h("button", { type: "button", ariaPressed: String(c === this.coach), onclick: () => { this.coach = c; again(); } }, c))),
      this.count, this.detail,
      h("div", { className: "coach" }, [...bays].map(([bay, berths]) => h("section", { className: `bay${bay % 2 ? "" : " band"}`, ariaLabel: `Bay ${bay}` },
        h("h3", {}, `Bay ${bay}`),
        h("div", { className: "bunks" }, AS_SEEN.map((nth) => {
          const name = berths.find((b) => (split(b).number - 1) % 8 === nth - 1);
          if (!name) return h("span");
          const button = h("button", { type: "button", onclick: () => this.press(name) },
            h("b", {}, String(split(name).number)), h("span", { className: "kind" }, kindOf(name)), h("span", { className: "mark" }), h("span", { className: "mini" }));
          this.buttons.set(name, button);
          return button;
        }))))));
  }

  drawLine(into, taken) {
    const key = JSON.stringify(taken);
    if (into.dataset.key === key) return;
    into.dataset.key = key;
    const legs = this.run.stations.length - 1;
    into.replaceChildren(...taken.map((t) => {
      const el = h("i", { className: `part ${t.status}` });
      el.style.left = `${(t.from / legs) * 100}%`;
      el.style.width = `${((t.to - t.from) / legs) * 100}%`;
      return el;
    }));
  }

  describe() {
    const berth = this.grid.berths.get(this.picked);
    const name = (position) => this.run.stations[position].name;
    let words = "Pick a berth to see where it is taken.";
    if (berth) {
      const state = this.stateAt(this.picked);
      const parts = berth.taken.map((t) => `${t.status === "booked" ? "Taken" : "Held"} ${name(t.from)} to ${name(t.to)}.`);
      words = `${berthWords(this.picked)}: ${SAYS[state]}. ${parts.join(" ") || "Nobody has any part of it."}`;
    }
    if (this.detail.textContent !== words) this.detail.textContent = words;
  }
}
