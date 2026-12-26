// The two pictures of a train: the coach plan shows space, the chart shows
// time. Both draw the same live grid.

import { memo, useState, type ReactNode } from "react";
import type { Station } from "./api.ts";
import type { Berth, Grid, Part } from "./live.ts";
import { Switch } from "./parts.tsx";
import { berthWords, kindOf, kindWords, split, stateOf } from "./seating.ts";
import { saved } from "./session.ts";

type Route = { stations: Station[] };
// revision changes with the grid, which is changed in place.
type Picture = { run: Route; grid: Grid; revision: number };

const NOBODY = new Set<string>();
const KEYS = {
  plan: [["free", "Free for you"], ["booked", "Taken on your stretch"], ["held", "Held"], ["chosen", "Your pick"], ["yours", "Yours"]],
  chart: [["swatch", "Free"], ["swatch booked", "Booked"], ["swatch held", "Held"], ["swatch yours", "Yours"]],
} as const;
type View = keyof typeof KEYS;

type BerthsProps = Partial<Picture> & {
  from: number; to: number; note?: ReactNode; mine?: Set<string>; mineFrom?: number; mineTo?: number; chosen?: Set<string>; onPick?: (berth: string) => void;
};

// Berths is the panel with both pictures.
export function Berths({ run, grid, revision = 0, from, to, note, mine = NOBODY, chosen = NOBODY, onPick }: BerthsProps) {
  const [view, setView] = useState<View>(() => saved.get("view", "plan"));
  return (
    <section id="chart" aria-labelledby="chart-title">
      <div className="chart-head">
        <h2 id="chart-title">Berths</h2>
        <Switch label="View" options={[["plan", "Coach plan"], ["chart", "By journey"]]} value={view} choose={(v) => { setView(v); saved.set("view", v); }} />
      </div>
      <ul className="key">
        {KEYS[view].map(([cls, words]) => <li key={cls}><i className={view === "plan" ? `berth sample ${cls}` : cls}><span className="mark" /></i>{words}</li>)}
      </ul>
      <p className="promise" role="status">{note}</p>
      {!run || !grid ? <div className="blank plan" aria-hidden="true" />
        : view === "plan" ? <CoachPlan {...{ run, grid, revision, from, to, mine, chosen, onPick }} />
        : <Chart run={run} grid={grid} revision={revision} outline={(berth, t) => mine.has(berth) && t.from === from && t.to === to} />}
    </section>
  );
}

const AS_SEEN = [3, 6, 2, 5, 1, 4, 7, 8]; // top row first, the side pair last
const SAYS = { free: "free on your stretch", booked: "taken on your stretch", held: "held by someone on your stretch", yours: "yours", chosen: "free, and picked by you" };

type PlanProps = Picture & { from: number; to: number; mine: Set<string>; chosen: Set<string>; onPick?: (berth: string) => void };

// CoachPlan is the coach from above. It answers one question, "is this berth
// free on my stretch?", and each berth keeps its line, because one berth can
// carry several people on different stretches.
const CoachPlan = memo(function CoachPlan({ run, grid, from, to, mine, chosen, onPick }: PlanProps) {
  const names = grid.list().map((b) => b.berth);
  const coaches = [...new Set(names.map((b) => split(b).coach))];
  const [wanted, setWanted] = useState("");
  const [picked, setPicked] = useState("");
  const coach = coaches.includes(wanted) ? wanted : [...mine][0] ? split([...mine][0]!).coach : coaches[0]!;
  const here = names.filter((b) => split(b).coach === coach);

  const stateAt = (berth: string) => {
    if (mine.has(berth)) return "yours";
    const state = stateOf(grid.berths.get(berth)!.taken, from, to);
    return state === "free" && chosen.has(berth) ? "chosen" : state;
  };
  const press = (berth: string) => {
    setPicked(picked === berth ? "" : berth);
    if (["free", "chosen"].includes(stateAt(berth))) onPick?.(berth);
  };
  const free = here.filter((b) => ["free", "chosen"].includes(stateAt(b))).length;
  const name = (position: number) => run.stations[position]!.name;
  const about = grid.berths.get(picked);
  const parts = about?.taken.map((t) => `${t.status === "booked" ? "Taken" : "Held"} ${name(t.from)} to ${name(t.to)}.`).join(" ");

  return (
    <div id="grid">
      {coaches.length > 1 && <Switch label="Coach" options={coaches.map((c) => [c, c] as const)} value={coach} choose={(c) => { setWanted(c); setPicked(""); }} />}
      <p className="count-free">{free} of {here.length} free in coach {coach}, {name(from)} to {name(to)}</p>
      <p className="detail" role="status">{about ? `${berthWords(picked)}: ${SAYS[stateAt(picked)]}. ${parts || "Nobody has any part of it."}` : "Pick a berth to see where it is taken."}</p>
      <div className="coach">
        {[...Map.groupBy(here, (b) => split(b).bay)].map(([bay, berths]) => (
          <section key={bay} className={`bay${bay % 2 ? "" : " band"}`} aria-label={`Bay ${bay}`}>
            <h3>Bay {bay}</h3>
            <div className="bunks">
              {AS_SEEN.map((nth) => {
                const berth = berths.find((b) => split(b).nth === nth - 1);
                if (!berth) return <span key={nth} />;
                const state = stateAt(berth);
                return (
                  <button key={nth} type="button" className={`berth ${state}`} aria-pressed={berth === picked} onClick={() => press(berth)}>
                    <b>{split(berth).number}</b> <span className="kind">{kindOf(berth)}</span><span className="unseen">, {kindWords(berth)}, {SAYS[state]}</span><span className="mark" aria-hidden="true" />
                    <span className="mini"><Parts run={run} taken={grid.berths.get(berth)!.taken} /></span>
                  </button>
                );
              })}
            </div>
          </section>
        ))}
      </div>
    </div>
  );
}, (a, b) => a.run === b.run && a.grid === b.grid && a.revision === b.revision && a.from === b.from && a.to === b.to && a.mine === b.mine && a.chosen === b.chosen && a.onPick === b.onPick);

function Parts({ run, taken, outline }: { run: Route; taken: Part[]; outline?: (t: Part) => boolean }) {
  const legs = run.stations.length - 1;
  return taken.map((t) => (
    <i key={`${t.from}-${t.to}`} className={`part ${t.status}${outline?.(t) ? " yours" : ""}`} style={{ left: `${(t.from / legs) * 100}%`, width: `${((t.to - t.from) / legs) * 100}%` }} />
  ));
}

// Chart shows one line per berth. outline marks a part as the viewer's own;
// marked is the name of a line to point out.
export function Chart({ run, grid, outline, marked = "" }: Picture & { outline?: (berth: string, t: Part) => boolean; marked?: string }) {
  const legs = run.stations.length - 1;
  const says = (b: Berth) => b.taken.map((t) => `${t.status} ${run.stations[t.from]!.name} to ${run.stations[t.to]!.name}`).join(", ") || "free";
  return (
    <div id="grid">
      <div className="line stops" aria-hidden="true">
        <span /><span />
        <div className="track">{run.stations.map((s) => <span key={s.code} style={{ left: `${(s.position / legs) * 100}%` }}>{s.code}</span>)}</div>
      </div>
      {grid.list().map((b) => (
        <div key={b.berth} className={`line${split(b.berth).bay % 2 ? "" : " band"}${b.berth === marked ? " marked" : ""}`}>
          <span>{b.berth}</span><span className="kind" aria-hidden="true">{b.kind}</span>
          <div className="track" role="img" aria-label={`${b.berth}: ${says(b)}`}><Parts run={run} taken={b.taken} outline={outline && ((t) => outline(b.berth, t))} /></div>
        </div>
      ))}
    </div>
  );
}
