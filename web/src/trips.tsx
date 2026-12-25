// Your bookings on every train, refunds under way, and the people you book for.

import { useState } from "react";
import { asProblem, call, now, type Booking, type News, type Passenger, type Run } from "./api.ts";
import { day, refundWords, shortTime } from "./format.ts";
import { NewsBar } from "./news.tsx";
import { Trouble, useSoon } from "./parts.tsx";
import { Link, useTitle } from "./router.tsx";
import { saved, useSession } from "./session.ts";
import { Elsewhere, LIVE, STATUS } from "./ticket.tsx";

type Found = { bookings: Booking[]; runs: Map<string, Run>; news: News[]; people: Passenger[] };

async function read(isAccount: boolean): Promise<Found> {
  const [{ bookings }, { notifications }, { passengers }] = await Promise.all([
    call("get", "/api/bookings"), call("get", "/api/notifications"),
    isAccount ? call("get", "/api/account/passengers") : { passengers: [] },
  ]);
  const ids = [...new Set(bookings.map((b) => b.run_id))];
  const runs = new Map(await Promise.all(ids.map(async (id) => [id, await call("get", "/api/runs/{id}", { path: { id }, shared: true })] as const)));
  return { bookings, runs, news: notifications.filter((n) => n.at > saved.get("read", "")), people: passengers };
}

export default function TripsPage() {
  const { user } = useSession();
  const [found, setFound] = useState<Found | null>(null);
  const [problem, setProblem] = useState("");
  const look = async () => {
    if (!user) return;
    await read(user.account).then((f) => { setFound(f); setProblem(""); }, (e) => setProblem(asProblem(e).message));
  };
  useSoon(look, 30_000, user?.user_id ?? "");
  useTitle("My trips");
  const none = !user || (found && !found.bookings.length);
  if (!none && !found) return <main id="page" className="mine" tabIndex={-1}>{problem ? <Trouble message={problem} again={look} /> : <><h1>My trips</h1><p role="status">Looking up your trips…</p></>}</main>;

  const { bookings = [], runs, news = [], people = [] } = (user && found) || {};
  const arrives = (b: Booking) => Date.parse(runs!.get(b.run_id)!.stations[b.to]!.arrives_at);
  const coming = bookings.filter((b) => LIVE.includes(b.status) && arrives(b) > now());
  const owed = bookings.filter((b) => ["refunding", "refund_delayed", "review"].includes(b.payment?.state ?? ""));
  const past = bookings.filter((b) => !coming.includes(b));
  return (
    <>
      <NewsBar news={news} hide={() => { saved.set("read", news[0]!.at); setFound({ ...found!, news: [] }); }} />
      <main id="page" className="mine" tabIndex={-1}>
        <h1>{none ? "No trips yet" : "My trips"}</h1>
        {problem && <p className="error" role="alert">{problem}</p>}
        {none && <><p>Tickets you book on this device appear here.</p><p><Link className="main" href="/search">Find a train</Link></p></>}
        <List title="Coming up" bookings={coming} runs={runs} />
        {owed.length > 0 && <section aria-labelledby="owed"><h2 id="owed">Refunds under way</h2><ul className="links">{owed.map((b) => <li key={b.id}><Link href={`/tickets/${b.pnr ?? b.id}`}>{runs!.get(b.run_id)!.train}</Link>: {refundWords(b.payment!)}</li>)}</ul></section>}
        <List title="Earlier" bookings={past} runs={runs} />
        {user?.account && <People people={people} change={(p) => setFound({ ...found!, people: p })} />}
        {none && <Elsewhere />}
      </main>
    </>
  );
}

function List({ title, bookings, runs }: { title: string; bookings: Booking[]; runs?: Map<string, Run> }) {
  if (!bookings.length) return null;
  return (
    <section aria-label={title}>
      <h2>{title}</h2>
      <ul className="trips">
        {bookings.map((b) => {
          const run = runs!.get(b.run_id)!;
          const [from, to] = [run.stations[b.from]!, run.stations[b.to]!];
          return (
            <li key={b.id}><Link href={`/tickets/${b.pnr ?? b.id}`}>
              <b>{from.name} to {to.name}</b><span>{day(from.departs_at)}, {shortTime(from.departs_at)}</span><span>{run.number} {run.train}</span>
              <span className="left">{STATUS[b.status]}{b.berths.length ? `, ${b.berths.join(" ")}` : ""}</span>
            </Link></li>
          );
        })}
      </ul>
    </section>
  );
}

function People({ people, change }: { people: Passenger[]; change: (people: Passenger[]) => void }) {
  const [problem, setProblem] = useState("");
  const remove = (gone: Passenger) => {
    const passengers = people.filter((p) => p !== gone);
    call("put", "/api/account/passengers", { body: { passengers } }).then(() => { change(passengers); setProblem(""); }, (e) => setProblem(asProblem(e).message));
  };
  return (
    <section aria-labelledby="people">
      <h2 id="people">Saved passengers</h2>
      {problem && <p className="error" role="alert">{problem}</p>}
      {!people.length ? <p>None yet. Tick “Save these passengers” when you book.</p> : (
        <ul className="devices">
          {people.map((p) => <li key={p.name}><span><b>{p.name}</b>, {p.age}{p.needs_lower ? ", needs a lower berth" : ""}</span><button type="button" className="plain" aria-label={`Remove ${p.name}`} onClick={() => remove(p)}>Remove</button></li>)}
        </ul>
      )}
    </section>
  );
}
