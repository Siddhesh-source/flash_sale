// The booking page: where you are on one side, the berths on the other.

import { useEffect, useMemo, useRef, useState, useSyncExternalStore } from "react";
import type { Run } from "../api.ts";
import { Berths } from "../berths.tsx";
import { dateIn, day, refundWords, shortClass, shortTime, time } from "../format.ts";
import { NewsBar } from "../news.tsx";
import { JourneyLine, Switch, Trouble, useNow } from "../parts.tsx";
import { Link, navigate, useQuery, useTitle } from "../router.tsx";
import { useRun } from "../run.ts";
import { session } from "../session.ts";
import { LostTrain } from "../train.tsx";
import { canPick, Engine, isLive, type State } from "./engine.ts";
import { Busy } from "./parts.tsx";
import { screenOf } from "./screens.tsx";

export default function BookPage({ id }: { id: string }) {
  const { found, problem, again } = useRun(id);
  if (problem) return <main id="page" className="find" tabIndex={-1}>{problem.code === "not_found" ? <LostTrain /> : <Trouble message={problem.message} again={again} />}</main>;
  if (!found) return <main id="page" className="find" tabIndex={-1}><h1>Your booking</h1><p role="status">Looking up this train…</p></main>;
  return <Booking key={id} run={found.run} runs={found.runs} />;
}

const STEPS = ["Passengers", "Your turn", "Pay", "Ticket"];
const stepOf: Partial<Record<State["view"]["name"], number>> = { plan: 0, lapsed: 0, waiting: 1, queued: 1, admitted: 1, held: 2, wl_offered: 2, booked: 3, waitlisted: 3 };
const NONE = new Set<string>();

function Booking({ run, runs }: { run: Run; runs: Run[] }) {
  const query = useQuery();
  const [engine] = useState(() => new Engine(run, query.get("from"), query.get("to")));
  useEffect(() => engine.start(), [engine]);
  const state = useSyncExternalStore(engine.subscribe, engine.get);
  useNow(); // clocks and deadlines
  useTitle(`${run.train}: book a berth`);

  const { view, journey, busy, stale, live } = state;
  const { title, body } = screenOf(engine, state);
  const panel = useRef<HTMLElement>(null);
  useEffect(() => {
    // The button that brought us here may be gone; the keyboard must not be.
    if (document.activeElement === document.body && view.name !== "loading") panel.current?.focus({ preventScroll: true });
  }, [title]);

  const booking = "booking" in view && isLive(view.booking) ? view.booking : null;
  const mine = useMemo(() => (booking ? new Set(booking.berths) : NONE), [booking?.berths.join()]);
  const picking = canPick(state);
  const chosen = useMemo(() => (picking ? new Set(state.picks) : NONE), [picking, state.picks]);
  const { from, to } = booking ?? (journey.to > journey.from ? journey : { from: 0, to: run.stations.length - 1 });
  const step = stepOf[view.name];
  const past = "past" in view ? view.past : null;
  const news = state.news.filter((n) => !("booking" in view) || n.booking_id !== view.booking.id);
  return (
    <>
      <Strip run={run} runs={runs} from={from} to={to} />
      <NewsBar news={news} here={run.id} hide={engine.hideNews} />
      <main id="page" tabIndex={-1}>
        <section id="panel" aria-label="Your booking" tabIndex={-1} ref={panel} aria-busy={busy} data-state={view.name}>
          {step !== undefined && <ol className="steps">{STEPS.map((words, n) => <li key={words} className={n < step ? "done" : ""} aria-current={n === step ? "step" : undefined}>{words}</li>)}</ol>}
          <h1>{title}</h1>
          {state.notice && <p className="error" role="alert">{state.notice}</p>}
          {stale > 0 && <p className="offline" role="alert">We cannot reach the server. This is what we knew at {time(stale)}. We keep trying, and nothing you hold is lost.</p>}
          <Busy value={busy}>{body}</Busy>
          {past && <p className="quiet">Your earlier booking: {refundWords(past.payment!)}</p>}
        </section>
        <Berths run={run} {...live} from={from} to={to} mine={mine} chosen={chosen} onPick={engine.pick} />
      </main>
      <Who />
      <p className="unseen" role="status">{title}</p>
      <p className="unseen" role="status">{state.say}</p>
    </>
  );
}

// Strip says which train this is, and lets you change class.
function Strip({ run, runs, from, to }: { run: Run; runs: Run[]; from: number; to: number }) {
  const [a, b] = [run.stations[from]!, run.stations[to]!];
  const asks = `?from=${a.code}&to=${b.code}`;
  const nextDay = day(a.departs_at) === day(b.arrives_at) ? "" : `, ${day(b.arrives_at)}`;
  return (
    <section id="run" aria-label="Your train">
      <div>
        <p className="name"><Link href={`/trains/${run.id}${asks}`}>{run.train}</Link> <span className="number">{run.number}</span></p>
        <p className="quiet">{day(a.departs_at)}, {a.name} {shortTime(a.departs_at)} to {b.name} {shortTime(b.arrives_at)}{nextDay}</p>
      </div>
      <JourneyLine stations={run.stations} from={from} to={to} />
      <Switch label="Class" options={runs.map((r) => [r.id, shortClass(r.class)] as const)} value={run.id} choose={(r) => navigate(`/book/${r}${asks}`, { replace: true })} />
      <Link href={`/trains${asks}&date=${dateIn(a.departs_at)}`}>Change train</Link>
    </section>
  );
}

function Who() {
  const { user } = session();
  return (
    <footer>
      {!user ? <p>Booked somewhere else? <Link href="/account">Sign in or use a recovery code</Link>.</p>
        : user.account ? <p>Signed in as {user.display_name}. <Link href="/account">Your account</Link>.</p>
        : <p>You are booking as a guest. <Link href="/account">Sign in or make a recovery code</Link> to open your bookings on another device.</p>}
    </footer>
  );
}
