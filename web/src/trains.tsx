// The trains between two stations on one day. The search, the order and the
// filters are all in the address.

import { useState } from "react";
import { asProblem, call, now, type Train } from "./api.ts";
import { className, day, dayOf, moment, rupees, shortClass, shortTime, some, time } from "./format.ts";
import { Switch, Trouble, useSoon, When } from "./parts.tsx";
import { Link, navigate, useQuery, useTitle } from "./router.tsx";
import { datesOnSale, OpensNext, SearchForm, trainsAt } from "./search.tsx";
import { useStations, type Place, type Way } from "./stations.ts";

const SORTS = [["departs", "Departure"], ["lasts", "Duration"], ["price", "Price"]] as const;
const CLASSES = [["all", "Both"], ["3A", "3A"], ["SL", "Sleeper"]] as const;
const TIMES = [["any", "Any time"], ["morning", "Before 12"], ["afternoon", "12 to 17"], ["evening", "After 17"]] as const;
type Option<T extends readonly (readonly [string, string])[]> = T[number][0];
type Filter = { sort: Option<typeof SORTS>; cls: Option<typeof CLASSES>; at: Option<typeof TIMES> };

const oneOf = <T extends string>(options: readonly (readonly [T, string])[], value: string | null) => options.find(([name]) => name === value)?.[0] ?? options[0]![0];
const opened = (c: Train["classes"][number]) => Date.parse(c.opens_at) <= now();
const hasBerths = (t: Train) => t.classes.some((c) => opened(c) && c.free_berths > 0);
const soldOut = (t: Train) => t.classes.every((c) => opened(c) && !c.free_berths);
const cheapest = (t: Train) => Math.min(...t.classes.map((c) => c.fare_paise));
const duration = (t: Train) => Date.parse(t.arrives_at) - Date.parse(t.departs_at);

export function arrange(trains: Train[], { sort, cls, at }: Filter): Train[] {
  const during = (t: Train) => {
    const hour = Number(shortTime(t.departs_at).slice(0, 2));
    return at === "any" || at === (hour < 12 ? "morning" : hour < 17 ? "afternoon" : "evening");
  };
  const list = trains.filter(during).map((t) => ({ ...t, classes: t.classes.filter((c) => cls === "all" || c.class === cls) })).filter((t) => t.classes.length);
  const by = { departs: (t: Train) => Date.parse(t.departs_at), lasts: duration, price: cheapest }[sort];
  return list.sort((a, b) => by(a) - by(b));
}

function ClassLink({ train, c, way }: { train: Train; c: Train["classes"][number]; way: Way }) {
  const left = !opened(c) ? `Opens ${moment(c.opens_at)}` : c.free_berths ? `${c.free_berths} free` : c.waitlist_places ? `Full. ${some(c.waitlist_places, "waitlist place", "waitlist places")}` : "Full";
  return (
    <Link className={`class${c.free_berths ? "" : " full"}`} href={`/book/${c.run_id}?from=${way.from}&to=${way.to}`}>
      <span className="unseen">Book {train.train}, {day(train.departs_at)}, {className(c.class)}, </span>
      <b>{shortClass(c.class)}</b> <span>{rupees(c.fare_paise)}</span> <span className="left">{left}</span>
    </Link>
  );
}

function Row({ train, way, next }: { train: Train; way: Way; next: Train | undefined }) {
  return (
    <li>
      <div>
        <h2>{train.train} <span className="number">{train.number}</span></h2>
        <Link className="about" href={`/trains/${train.classes[0]!.run_id}?from=${way.from}&to=${way.to}`}>Stops and berths<span className="unseen"> of {train.train}</span></Link>
      </div>
      <When departs={train.departs_at} arrives={train.arrives_at} stops={train.to - train.from - 1} />
      <div className="classes">{train.classes.map((c) => <ClassLink key={c.run_id} train={train} c={c} way={way} />)}</div>
      {soldOut(train) && next && (
        <p className="instead">Next train with berths: <Link href={`/book/${next.classes.find((c) => c.free_berths)!.run_id}?from=${way.from}&to=${way.to}`}>{shortTime(next.departs_at)}, {next.train}</Link></p>
      )}
    </li>
  );
}

// OtherDays asks for the other dates once, and only when a train is full.
function OtherDays({ way, date }: { way: Way; date: string }) {
  const [days, setDays] = useState<{ date: string; free: number }[] | null>(null);
  useSoon(async () => {
    const others = datesOnSale().filter((d) => d !== date);
    const found = await Promise.all(others.map((d) => call("get", "/api/search", { query: { ...way, date: d }, shared: true })
      .then((a) => ({ date: d, free: a.trains.flatMap((t) => t.classes).reduce((n, c) => n + (opened(c) ? c.free_berths : 0), 0) }), () => null)));
    setDays(found.filter((f) => f !== null && f.free > 0) as { date: string; free: number }[]);
  }, 60_000, `${way.from} ${way.to} ${date}`);
  if (!days) return null;
  return (
    <section className="instead" aria-labelledby="other-days">
      <h2 id="other-days">Berths on other days</h2>
      {days.length ? <ul className="links">{days.map((d) => <li key={d.date}><Link href={trainsAt(way, d.date)}>{dayOf(d.date)}</Link>, {d.free} free</li>)}</ul>
        : <p>No other day on sale has berths for this journey.</p>}
    </section>
  );
}

function Results({ way, date, stations }: { way: Way; date: string; stations: Place[] }) {
  const query = useQuery();
  const filter: Filter = { sort: oneOf(SORTS, query.get("sort")), cls: oneOf(CLASSES, query.get("class")), at: oneOf(TIMES, query.get("time")) };
  const [answer, setAnswer] = useState<{ trains: Train[]; as_of: string } | null>(null);
  const [problem, setProblem] = useState("");
  const key = `${way.from} ${way.to} ${date}`;
  const look = () => call("get", "/api/search", { query: { ...way, date }, shared: true })
    .then((a) => { setAnswer(a); setProblem(""); }, (e) => setProblem(asProblem(e).message));
  useSoon(look, 10_000, key);

  const name = (code: string) => stations.find((s) => s.code === code)!.name;
  const names = `${name(way.from)} to ${name(way.to)}`;
  useTitle(`${names}, ${dayOf(date)}`);
  const set = (param: string, value: string, usual: string) => {
    if (value === usual) query.delete(param); else query.set(param, value);
    navigate(`/trains?${query}`, { replace: true });
  };

  if (!answer && problem) return <Problem message={problem} again={look} />;
  if (!answer) return <><p id="found" role="status">Looking for trains…</p><ul id="results" aria-hidden="true"><li className="blank" /><li className="blank" /><li className="blank" /></ul></>;
  if (!answer.trains.length) {
    return (
      <>
        <p id="found" role="status">No direct train from {names} has tickets on {dayOf(date)}.</p>
        <p>Try another day, or <Link href={trainsAt({ from: way.to, to: way.from }, date)}>look the other way</Link>.</p>
        <OtherDays way={way} date={date} />
      </>
    );
  }
  const list = arrange(answer.trains, filter);
  const byTime = answer.trains.filter(hasBerths);
  return (
    <>
      <div className="filters">
        <div><span aria-hidden="true">Sort by</span><Switch label="Sort by" options={SORTS} value={filter.sort} choose={(v) => set("sort", v, "departs")} /></div>
        <div><span aria-hidden="true">Class</span><Switch label="Class" options={CLASSES} value={filter.cls} choose={(v) => set("class", v, "all")} /></div>
        <div><span aria-hidden="true">Leaves</span><Switch label="Leaves" options={TIMES} value={filter.at} choose={(v) => set("time", v, "any")} /></div>
      </div>
      <p id="found" role="status">{some(list.length, "departure", "departures")}{list.length < answer.trains.length ? ` of ${answer.trains.length}` : ""}, {names}, {dayOf(date)}</p>
      {problem && <p className="error" role="alert">{problem} These berths may have changed since {time(answer.as_of)}.</p>}
      {list.length ? <ul id="results">{list.map((t) => <Row key={`${t.number} ${t.origin_date}`} train={t} way={way} next={byTime.find((n) => n.departs_at > t.departs_at)} />)}</ul>
        : <p>No train fits these filters. <button type="button" className="plain" onClick={() => navigate(trainsAt(way, date), { replace: true })}>Show all of them</button></p>}
      {answer.trains.some(soldOut) && <OtherDays way={way} date={date} />}
      <p className="quiet">Fares are for one passenger. Berths left at {time(answer.as_of)}; only a hold is a promise.</p>
    </>
  );
}

const Problem = ({ message, again }: { message: string; again: () => void }) => (
  <><p id="found" className="error" role="alert">{message}</p><button type="button" className="main" onClick={again}>Try again</button></>
);

export default function TrainsPage() {
  const query = useQuery();
  const { stations, problem, again } = useStations();
  const known = (code: string | null) => stations?.find((s) => s.code === code)?.code;
  const [from, to] = [known(query.get("from")), known(query.get("to"))];
  const dates = datesOnSale();
  const date = dates.find((d) => d === query.get("date")) ?? dates[1]!;
  useTitle("Trains");
  if (problem) return <main id="page" className="find" tabIndex={-1}><Trouble title="We could not look up trains" message={problem} again={again} /></main>;
  if (!stations) return <main id="page" className="find" tabIndex={-1}><h1>Trains</h1><p role="status">Looking for trains…</p></main>;
  const good = from && to && from !== to;
  return (
    <main id="page" className="find" tabIndex={-1}>
      <SearchForm key={`${from} ${to} ${date}`} stations={stations} start={{ from: from ?? "", to: to ?? "", date }} title="Trains" />
      {good ? <Results key={`${from} ${to} ${date}`} way={{ from, to }} date={date} stations={stations} /> : <p id="found" role="status">Choose two different stations.</p>}
      <OpensNext />
    </main>
  );
}
