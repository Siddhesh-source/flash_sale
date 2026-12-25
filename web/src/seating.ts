// What a berth is called and how a party sits. A coach is nine bays of eight
// berths, numbered through.

import type { Ticket } from "./api.ts";
import type { Part } from "./live.ts";

const KINDS = { LB: "Lower", MB: "Middle", UB: "Upper", SL: "Side lower", SU: "Side upper" };
type Kind = keyof typeof KINDS;
const IN_BAY: Kind[] = ["LB", "MB", "UB", "LB", "MB", "UB", "SL", "SU"];

export const split = (berth: string) => {
  const [coach = "", text] = berth.split("-");
  const number = Number(text);
  return { coach, number, bay: Math.floor((number - 1) / 8) + 1, nth: (number - 1) % 8 };
};
export const kindOf = (berth: string) => IN_BAY[split(berth).nth]!;
export const kindWords = (berth: string) => KINDS[kindOf(berth)].toLowerCase();
export const berthWords = (berth: string) => `${berth} ${kindWords(berth)}`;

// together says how the party sits.
export function together(berths: string[]) {
  const coaches = Map.groupBy(berths.map(split), (b) => b.coach);
  const places = [...coaches].map(([coach, list]) => {
    const bays = [...new Set(list.map((b) => b.bay))];
    return `${bays.length > 1 ? "bays" : "bay"} ${bays.join(" and ")} of coach ${coach}`;
  });
  const apart = coaches.size > 1 || places[0]!.startsWith("bays");
  return `${apart ? "Split over" : berths.length > 1 ? "Together in" : "In"} ${places.join(", ")}.`;
}

export type Seat = Ticket["passengers"][number];
const WHY: Record<NonNullable<Seat["reason"]>, (p: Seat) => string> = {
  lower_by_age: () => "Lower berth, because of age",
  lower_as_needed: () => "Lower berth, as needed",
  lower_not_free: () => "Needs a lower berth, but no other was free",
  lower_apart: () => "Needs a lower berth. One was free, but only away from the rest of you",
  as_wished: (p) => `${p.wish === "side" ? "Side" : p.wish === "upper" ? "Upper" : "Lower"} berth, as wished`,
  wish_not_free: (p) => `No other ${p.wish} berth was free`,
  wish_apart: (p) => `Wished for ${p.wish}. One was free, but only away from the rest of you`,
};
// whyWords says why a passenger got their berth, or nothing.
export const whyWords = (p: Seat) => (p.reason ? WHY[p.reason](p) : "");

// stateOf looks only at the part of the berth that the journey needs.
export function stateOf(taken: Part[], from: number, to: number): "free" | "booked" | "held" {
  const inTheWay = taken.filter((t) => t.from < to && t.to > from);
  if (!inTheWay.length) return "free";
  return inTheWay.some((t) => t.status === "booked") ? "booked" : "held";
}
