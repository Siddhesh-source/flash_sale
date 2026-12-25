// Where are you going? The answer is an address, so a search can be shared.

import { useId, useState, type FormEvent } from "react";
import { call, now, type Opening } from "./api.ts";
import { className, clock, dateIn, dayOf } from "./format.ts";
import { Trouble, useNow, useSoon } from "./parts.tsx";
import { Link, navigate, useTitle } from "./router.tsx";
import { saved, useSession } from "./session.ts";
import { find, recentRoutes, remember, useStations, type Place, type Way } from "./stations.ts";

const DAYS = 5; // today and as far ahead as anything opens soon
export const datesOnSale = () => Array.from({ length: DAYS }, (_, n) => dateIn(now(), n));
export const trainsAt = (way: Way, date: string) => `/trains?from=${way.from}&to=${way.to}&date=${date}`;
const dateWords = (date: string, n: number) => (n === 0 ? "Today" : n === 1 ? "Tomorrow" : dayOf(date));

export function Dates({ value, choose }: { value: string; choose: (date: string) => void }) {
  return (
    <div id="dates" className="switch" role="group" aria-label="Day you leave">
      {datesOnSale().map((d, n) => <button key={d} type="button" aria-pressed={d === value} onClick={() => choose(d)}>{dateWords(d, n)}</button>)}
    </div>
  );
}

function City({ label, name, value, change, stations, problem }: { label: string; name: string; value: string; change: (text: string) => void; stations: Place[]; problem: string }) {
  const id = useId();
  return (
    <div>
      <label htmlFor={id}>{label}</label>
      <input id={id} name={name} list={`${id}-all`} value={value} required autoComplete="off" spellCheck={false} aria-invalid={Boolean(problem)} aria-describedby={problem ? `${id}-problem` : undefined}
        onChange={(e) => change(e.target.value)} onFocus={(e) => e.target.select()} />
      <datalist id={`${id}-all`}>{stations.map((s) => <option key={s.code} value={s.name}>{s.code}</option>)}</datalist>
      {problem && <p id={`${id}-problem`} className="error">{problem}</p>}
    </div>
  );
}

// SearchForm keeps what is typed and goes to the trains when it makes sense.
export function SearchForm({ stations, start, title }: { stations: Place[]; start: Way & { date: string }; title: string }) {
  const nameOf = (code: string) => stations.find((s) => s.code === code)?.name ?? "";
  const [from, setFrom] = useState(nameOf(start.from));
  const [to, setTo] = useState(nameOf(start.to));
  const [date, setDate] = useState(start.date);
  const [wrong, setWrong] = useState({ from: "", to: "" });

  const go = (a: string, b: string, on: string) => {
    const [x, y] = [find(stations, a), find(stations, b)];
    const lost = (text: string) => (text.trim() ? `No station is called “${text.trim()}”.` : "Choose a station.");
    const next = { from: x ? "" : lost(a), to: !y ? lost(b) : x === y ? "Choose a different station." : "" };
    setWrong(next);
    if (!x || !y || x === y) return;
    setFrom(x.name);
    setTo(y.name);
    remember({ from: x.code, to: y.code });
    navigate(trainsAt({ from: x.code, to: y.code }, on));
  };
  const submit = (e: FormEvent) => { e.preventDefault(); go(from, to, date); };
  const swap = () => { setFrom(to); setTo(from); if (location.pathname === "/trains") go(to, from, date); };
  return (
    <form id="search" onSubmit={submit} noValidate>
      <h1>{title}</h1>
      <City label="From" name="from" value={from} change={setFrom} stations={stations} problem={wrong.from} />
      <button id="swap" type="button" aria-label="Swap the two stations" onClick={swap}>⇄</button>
      <City label="To" name="to" value={to} change={setTo} stations={stations} problem={wrong.to} />
      <button className="main">Find trains</button>
      <Dates value={date} choose={(d) => { setDate(d); if (location.pathname === "/trains") go(from, to, d); }} />
    </form>
  );
}

// OpensNext counts down to the next run that goes on sale.
export function OpensNext() {
  const [next, setNext] = useState<Opening | null>(null);
  useSoon(() => call("get", "/api/openings", { shared: true }).then((a) => setNext(a.openings[0] ?? null), () => {}), 30_000, "");
  const left = Date.parse(next?.opens_at ?? "") - useNow();
  if (!next || !(left > 0)) return null;
  return (
    <p className="next">Opens next: <Link href={`/book/${next.run_id}`}>{next.train}, {next.from} to {next.to}</Link>, {className(next.class)}, {dayOf(next.origin_date)}, in <strong className="pnr">{clock(left)}</strong></p>
  );
}

export default function SearchPage() {
  useTitle("Find a train");
  const { stations, problem, again } = useStations();
  const { user } = useSession();
  const last = saved.get<Way>("route", { from: "BCT", to: "NDLS" });
  const recent = recentRoutes();
  if (problem) return <main id="page" className="find" tabIndex={-1}><Trouble title="We could not look up stations" message={problem} again={again} /></main>;
  if (!stations) return <main id="page" className="find" tabIndex={-1}><h1>Where are you going?</h1><p role="status">Looking up stations…</p></main>;
  const nameOf = (code: string) => stations.find((s) => s.code === code)?.name ?? code;
  return (
    <main id="page" className="find" tabIndex={-1}>
      <SearchForm stations={stations} start={{ ...last, date: datesOnSale()[1]! }} title="Where are you going?" />
      {recent.length > 0 && (
        <section aria-labelledby="recent">
          <h2 id="recent">Your last searches</h2>
          <ul className="links">
            {recent.map((r) => <li key={r.from + r.to}><Link href={trainsAt(r, datesOnSale()[1]!)}>{nameOf(r.from)} to {nameOf(r.to)}</Link></li>)}
          </ul>
        </section>
      )}
      <OpensNext />
      {user && <p><Link href="/trips">See your trips</Link></p>}
    </main>
  );
}
