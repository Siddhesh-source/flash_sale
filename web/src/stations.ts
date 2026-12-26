// Cities by name or code.

import { useEffect, useState } from "react";
import { asProblem, call } from "./api.ts";
import { saved } from "./session.ts";

export type Place = { code: string; name: string };
let known: Promise<Place[]> | null = null;

const read = () => {
  known ??= call("get", "/api/stations", { shared: true }).then((a) => a.stations);
  known.catch(() => { known = null; }); // ask again next time
  return known;
};

export function useStations() {
  const [stations, setStations] = useState<Place[] | null>(null);
  const [problem, setProblem] = useState("");
  const [turn, setTurn] = useState(0);
  useEffect(() => {
    let gone = false;
    read().then((s) => { if (!gone) setStations(s); }, (e) => { if (!gone) setProblem(asProblem(e).message); });
    return () => { gone = true; };
  }, [turn]);
  return { stations, problem, again: () => { setProblem(""); setTurn(turn + 1); } };
}

// find reads what someone typed: a code, a name, or the start of just one name.
export function find(stations: Place[], text: string): Place | undefined {
  const typed = text.trim().toLowerCase().replace(/\s*\(\w+\)$/, "");
  if (!typed) return undefined;
  const exact = stations.find((s) => s.code.toLowerCase() === typed || s.name.toLowerCase() === typed);
  const starts = stations.filter((s) => s.name.toLowerCase().startsWith(typed));
  return exact ?? (starts.length === 1 ? starts[0] : undefined);
}

export type Way = { from: string; to: string };
const MOST = 4;
export const recentRoutes = () => saved.get<Way[]>("recent", []);
export function remember(way: Way) {
  saved.set("route", way);
  saved.set("recent", [way, ...recentRoutes().filter((r) => r.from !== way.from || r.to !== way.to)].slice(0, MOST));
}
