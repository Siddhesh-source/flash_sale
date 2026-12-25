// One train: where it stops, what it costs, and its berths as they are sold.

import { useState } from "react";
import { call, now, type Status } from "./api.ts";
import { Berths } from "./berths.tsx";
import { className, dateIn, day, moment, rupees, shortClass, shortTime, some, time } from "./format.ts";
import { JourneyLine, Switch, Trouble, useSoon, When } from "./parts.tsx";
import { Link, navigate, useQuery, useTitle } from "./router.tsx";
import { journeyOn, useLive, useRun } from "./run.ts";

export function LostTrain() {
  return <Trouble title="This train is not here"><p>It may have left long ago. <Link href="/search">Find a train</Link></p></Trouble>;
}

export default function TrainPage({ id }: { id: string }) {
  const query = useQuery();
  const { found, problem, again } = useRun(id);
  const [seen, setSeen] = useState<{ status: Status; journey: string } | null>(null);
  const run = found?.run;
  const { from, to } = run ? journeyOn(run, query.get("from"), query.get("to")) : { from: 0, to: 1 };
  const journey = `${id} ${from} ${to}`;
  useSoon(async () => {
    if (!run) return;
    await call("get", "/api/runs/{id}/status", { path: { id }, query: { from, to }, shared: true }).then((status) => setSeen({ status, journey }), () => {});
  }, 10_000, run ? journey : "");
  const status = seen?.journey === journey ? seen.status : null;
  const live = useLive(run?.id, seen?.status.crowded);
  useTitle(run ? `${run.train} ${run.number}` : "Train");

  if (problem) return <main id="page" className="find" tabIndex={-1}>{problem.code === "not_found" ? <LostTrain /> : <Trouble message={problem.message} again={again} />}</main>;
  if (!run || !found) return <main id="page" className="find" tabIndex={-1}><h1>Train</h1><p role="status">Looking up this train…</p></main>;
  const [a, b] = [run.stations[from]!, run.stations[to]!];
  const asks = `?from=${a.code}&to=${b.code}`;
  const closed = Date.parse(run.closes_at) <= now();
  const soon = Date.parse(run.opens_at) > now();
  return (
    <main id="page" className="train-page" tabIndex={-1}>
      <section>
        <p className="back"><Link href={`/trains${asks}&date=${dateIn(a.departs_at)}`}>All trains, {a.name} to {b.name}</Link></p>
        <h1>{run.train} <span className="number">{run.number}</span></h1>
        <When departs={a.departs_at} arrives={b.arrives_at} from={a.name} to={b.name} />
        <JourneyLine stations={run.stations} from={from} to={to} />
        <Switch label="Class" options={found.runs.map((r) => [r.id, shortClass(r.class)] as const)} value={run.id} choose={(r) => navigate(`/trains/${r}${asks}`, { replace: true })} />
        <p>{className(run.class)}. {status ? `${rupees(status.fare_paise)} for one passenger. ` : ""}
          {closed ? "Booking has closed." : soon ? `Booking opens ${moment(run.opens_at)}.` : !status ? "" : status.free_berths ? `${some(status.free_berths, "berth", "berths")} free at ${time(status.now)}.` : `Full, with ${some(status.waitlist_places, "waitlist place", "waitlist places")} left.`}</p>
        {!closed && <p><Link className="main" href={`/book/${run.id}${asks}`}>{soon ? "Get ready to book" : "Book this train"}</Link></p>}
        <h2>Stops</h2>
        <table className="stops-table">
          <thead><tr><th scope="col">Station</th><th scope="col">Arrives</th><th scope="col">Leaves</th></tr></thead>
          <tbody>
            {run.stations.map((s, n) => (
              <tr key={s.code} className={n >= from && n <= to ? "on" : ""}>
                <th scope="row">{s.name} <span className="number">{s.code}</span></th>
                <td>{n === 0 ? "" : shortTime(s.arrives_at)}</td>
                <td>{n === run.stations.length - 1 ? "" : shortTime(s.departs_at)}{n > 0 && n < run.stations.length - 1 && day(s.departs_at) !== day(run.stations[n - 1]!.departs_at) ? <small> {day(s.departs_at)}</small> : null}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </section>
      <Berths run={run} {...live} from={from} to={to} />
    </main>
  );
}
