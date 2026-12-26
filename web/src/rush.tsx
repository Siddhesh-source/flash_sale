// The rush screen. A recording goes through the same code as a live run: only
// the clock and the source of events differ.

import { StrictMode, useEffect, useState, type FormEvent, type ReactNode } from "react";
import { createRoot } from "react-dom/client";
import { asProblem, call, now as serverNow, type Run } from "./api.ts";
import { Chart } from "./berths.tsx";
import { clock, number, some } from "./format.ts";
import { follow, type Berth, type Change, type Feed, type Grid, type Proof, type Source } from "./live.ts";
import type { components } from "./schema.d.ts";
import "./styles.css";

type Faults = components["schemas"]["Faults"];
type Results = { attempts: number; no_berth: number; double_sold: number; paid: number; tickets: number; waiting: number; returned: number; in_review: number; confirming: number; lost: number; faults: Faults };
type Answer = components["schemas"]["DoubleSell"] & { recorded?: boolean };
type Line = { id: number; change: Change & { wl_number?: number } };
type Tape = { started_at_ms: number; commit: string; run: Run; next_at: string; double_sell: Answer; messages: { ms: number; event: string; data: string }[] };

const FAULTS: Record<keyof Faults, string> = {
  lose_webhooks: "Lose every payment message",
  repeat_webhooks: "Send every payment message twice",
  delay_webhooks: "Delay payment messages, so they arrive out of order",
  fail_payments: "Make most payments fail",
  pause_expiry: "Stop ending unpaid holds",
};
const NAMES = Object.keys(FAULTS) as (keyof Faults)[];
const recorded = document.documentElement.dataset.source === "recording";

// --- Where the events come from ---

type Screen = { run: Run | null; nextAt: number; grid: Grid | null; revision: number; proof: Results | null | undefined; lines: Line[]; live: boolean; trouble: { title: string; words: string } | null };
const EMPTY: Screen = { run: null, nextAt: 0, grid: null, revision: -1, proof: undefined, lines: [], live: false, trouble: null };
const LINES = 14;

// Rush is the state of the screen, and what fills it.
class Rush {
  screen = EMPTY;
  now = serverNow;
  paused = false;
  tape: Tape | null = null;
  private feed: Feed | null = null;
  private due: ReturnType<typeof setTimeout> | undefined;
  private looking = 0;
  private lineId = 0;
  private readonly draw: () => void;

  constructor(draw: () => void) { this.draw = draw; }

  private set(next: Partial<Screen>) {
    this.screen = { ...this.screen, ...next };
    this.due ??= setTimeout(() => { this.due = undefined; this.draw(); }, 120); // many changes a second need only one drawing
  }

  private show(run: Run, nextAt: number, open?: (url: string) => Source) {
    this.feed?.close();
    this.set({ ...EMPTY, run, nextAt });
    this.feed = follow(run.id, {
      grid: (grid, rev) => {
        const more = rev && !this.paused ? rev.changes.map((change) => ({ id: ++this.lineId, change })).reverse() : [];
        this.set({ grid, revision: grid.revision, lines: [...more, ...this.screen.lines].slice(0, LINES) });
      },
      proof: (p: Proof) => this.set({ proof: p as unknown as Results }),
      live: (live) => this.set({ live }),
    }, open);
  }

  look = async () => {
    if (document.hidden || this.now() < this.looking) return;
    this.looking = this.now() + 3000;
    try {
      const { run, next_at } = await call("get", "/api/rush", { shared: true });
      if (run.id !== this.screen.run?.id) this.show(run, Date.parse(next_at));
      else this.set({ run, nextAt: Date.parse(next_at) }); // an operator may have ended it early
    } catch (e) {
      if (this.screen.run) return; // the clock and the feed say enough
      const { code, message } = asProblem(e);
      this.set({ trouble: code === "no_rush" ? { title: "No rush", words: "Rushes are switched off on this server." } : { title: "Offline", words: message } });
    }
  };
  lookNow = () => { this.looking = 0; };

  play = async () => {
    this.tape ??= (await (await fetch("recording.json")).json()) as Tape;
    const tape = this.tape;
    const start = Date.now();
    this.now = () => tape.started_at_ms + (Date.now() - start);
    this.show(tape.run, Date.parse(tape.next_at), () => {
      const listeners: Record<string, (e: { data: string }) => void> = {};
      const timers = tape.messages.map((m) => setTimeout(() => {
        listeners[m.event]?.({ data: m.data });
        if (m === tape.messages.at(-1)) this.feed?.close(); // the last picture stays
      }, m.ms));
      return { addEventListener: (name, fn) => { listeners[name] = fn; }, close: () => timers.forEach(clearTimeout) };
    });
  };

  start() {
    if (recorded) {
      this.play().catch(() => this.set({ trouble: { title: "", words: "The recording did not load. Reload the page." } }));
      return () => this.feed?.close();
    }
    const shown = () => { if (document.hidden) this.feed?.pause(); else this.feed?.resume(); };
    document.addEventListener("visibilitychange", shown);
    const timer = setInterval(this.look, 1000);
    this.lookNow();
    this.look();
    return () => {
      clearInterval(timer);
      document.removeEventListener("visibilitychange", shown);
      this.feed?.close();
      this.screen = EMPTY;
    };
  }
}

// --- The page ---

const sold = (b: Berth) => b.taken.filter((t) => t.status === "booked");

function RushPage() {
  const [, draw] = useState(0);
  const again = () => draw((n) => n + 1);
  const [rush] = useState(() => new Rush(again));
  const [example, setExample] = useState("");
  useEffect(() => rush.start(), [rush]);
  useEffect(() => { const timer = setInterval(again, 250); return () => clearInterval(timer); }, []);

  const { run, grid, revision, proof, lines, live } = rush.screen;
  // One berth that carries at least two tickets, kept while it still does.
  const all = grid?.list() ?? [];
  const shared = all.find((b) => b.berth === example && sold(b).length > 1) ?? all.find((b) => sold(b).length > 1);
  if ((shared?.berth ?? "") !== example) setExample(shared?.berth ?? "");
  const station = (p: number) => run!.stations[p]!.name;
  return (
    <>
      <a className="skip" href="#proof">Skip to the results</a>
      <header>
        <p className="train">{run?.train ?? "The opening rush"}</p>
        <p id="where">{run && `${run.class}, demo clock, ${run.provider}`}</p>
        <p className="sandbox">Fictional train, booked by bots with pretend money.</p>
        {!recorded && <a href="/search">Book a berth yourself</a>}
      </header>
      {recorded && rush.tape && <AboutTape tape={rush.tape} play={rush.play} />}
      <main>
        <section className="claim">
          <h1>One berth, two passengers, never on the same stretch</h1>
          <p id="example">{shared ? `Right now berth ${shared.berth} carries ${sold(shared).length} parties, one after the other: ${sold(shared).map((t) => `${station(t.from)} to ${station(t.to)}`).join(", then ")}. Each gets on when the last one has left.`
            : "Asha leaves at Surat. Ravi boards there and takes the same berth. Nobody can buy it while Asha is in it."}</p>
        </section>
        <Proofs rush={rush} />
        <FaultWords proof={proof} />
        <section id="chart" aria-labelledby="chart-title">
          <h2 id="chart-title">Reservation chart</h2>
          <p className="promise">{live ? "Every change, as it is saved." : run ? "Connecting. This may be a few seconds old." : ""}</p>
          <DoubleSell run={run} berths={all.filter((b) => sold(b).length).map((b) => b.berth)} example={example} tape={rush.tape} />
          <ul className="key"><li><i className="swatch booked" />Booked</li><li><i className="swatch held" />Held, not paid yet</li><li><i className="swatch" />Free</li></ul>
          {run && grid ? <Chart run={run} grid={grid} revision={revision} marked={example} /> : <div className="blank plan" aria-hidden="true" />}
        </section>
        <LiveList run={run} lines={lines} pause={(p) => { rush.paused = p; }} />
      </main>
      <footer>
        <p>The clock is shortened: selling lasts one minute and each hold 14 seconds. Bots skip the queue, but use the same booking and payment code as people do.</p>
        {!recorded && <Operator faults={proof?.faults} restarted={rush.lookNow} />}
      </footer>
    </>
  );
}

function AboutTape({ tape, play }: { tape: Tape; play: () => void }) {
  const made = new Intl.DateTimeFormat("en-IN", { dateStyle: "long", timeStyle: "short", timeZone: "Asia/Kolkata" }).format(tape.started_at_ms);
  return <section id="tape" aria-label="About this recording"><b>Recording, not live.</b> A real run on {made} IST, code version {tape.commit.slice(0, 7)}. <button type="button" className="plain" onClick={play}>Play it again</button></section>;
}

function Proofs({ rush }: { rush: Rush }) {
  const { run, nextAt, proof, trouble } = rush.screen;
  const now = rush.now();
  const count = (value: number | undefined) => (proof === undefined ? "…" : proof === null ? "Unknown:" : number(value!));
  const places: [number, string][] = proof ? [[proof.tickets, "bought a ticket"], [proof.waiting, "on the waitlist"], [proof.returned, "with money back"], [proof.in_review, "with a person"], [proof.confirming, "being confirmed"]] : [];
  const where = places.filter(([n]) => n).map(([n, words]) => `${number(n)} ${words}`).join(", ");
  const until = (at: string | number) => new Date(at).getTime() - now;
  const [left, words, more]: [string, string, string] = !run ? [trouble?.title ?? "…", "", trouble?.words ?? ""]
    : until(run.opens_at) > 0 ? [clock(until(run.opens_at)), "until booking opens", "Every berth is free."]
    : until(run.closes_at) > 0 ? [clock(until(run.closes_at)), "left to book", "Most bots come in the first seconds."]
    : until(run.chart_at) > 0 ? [clock(until(run.chart_at)), "until the chart", "Last payments. Freed berths go to the waitlist."]
    : recorded ? ["Done", "", "The chart was prepared, and whoever still waited got their money back."]
    : [clock(until(nextAt)), "until the next rush", "The chart is prepared. Whoever still waited gets their money back."];
  const unchecked = proof === null ? "The check did not run. We will try again." : "";
  return (
    <section id="proof" aria-label="Results" tabIndex={-1}>
      <div><p className="count"><strong className={proof?.double_sold ? "bad" : ""}>{count(proof?.double_sold)}</strong> berths sold twice</p>
        <p>{proof ? `in ${some(proof.attempts, "attempt", "attempts")} to book. ${number(proof.no_berth)} found no berth.` : unchecked}</p></div>
      <div><p className="count"><strong className={proof?.lost ? "bad" : ""}>{count(proof?.lost)}</strong> payments lost</p>
        <p>{proof ? `of ${some(proof.paid, "payment", "payments")} by bots${where && `: ${where}`}.` : unchecked}</p></div>
      <div><p className="count"><strong>{left}</strong> {words}</p><p>{more}</p></div>
    </section>
  );
}

function FaultWords({ proof }: { proof: Results | null | undefined }) {
  const on = NAMES.filter((f) => proof?.faults[f]);
  return <p id="faults" className="error" role="status" hidden={!on.length}>{on.length > 0 && `Switched on by an operator: ${on.map((f) => FAULTS[f].toLowerCase()).join("; ")}.`}</p>;
}

function DoubleSell({ run, berths, example, tape }: { run: Run | null; berths: string[]; example: string; tape: Tape | null }) {
  const [trying, setTrying] = useState(false);
  const [answer, setAnswer] = useState<Answer | string>("");
  useEffect(() => setAnswer(""), [run?.id]);
  const sell = async () => {
    setTrying(true);
    try {
      const [coach = "", seat] = (example || berths[Math.floor(Math.random() * berths.length)]!).split("-");
      setAnswer(tape ? { ...tape.double_sell, recorded: true } : await call("post", "/api/runs/{id}/double-sell", { path: { id: run!.id }, body: { coach, number: Number(seat) } }));
    } catch (e) {
      setAnswer(asProblem(e).message);
    }
    setTrying(false);
  };
  const station = (p: number) => run!.stations[p]!.name;
  let words: ReactNode = answer as string;
  if (typeof answer !== "string") {
    words = <>We tried to sell {answer.berth} again, {station(answer.from)} to {station(answer.to)}, skipping our own checks. {answer.refused
      ? <span><b>Postgres refused: </b><code>{answer.message}</code></span>
      : <b className="bad">Postgres accepted it. The promise is broken; please report this.</b>}{answer.recorded && " This answer is part of the recording."}</>;
  }
  return <><div className="row"><button type="button" className="main" disabled={trying || !berths.length} onClick={sell}>Try to sell a berth twice</button></div><p id="answer" role="status">{words}</p></>;
}

const WORDS: Record<string, string> = {
  held: "Held", booked: "Paid, ticket issued", released: "Given up", expired: "Time ran out", cancelled: "Cancelled",
  wl_offered: "Offered a waitlist place", waitlisted: "Paid, on the waitlist", chart_cancelled: "Not confirmed, money back",
};

function LiveList({ run, lines, pause }: { run: Run | null; lines: Line[]; pause: (paused: boolean) => void }) {
  const [paused, setPaused] = useState(false);
  return (
    <section id="live" aria-labelledby="live-title">
      <div className="row"><h2 id="live-title">Live</h2>
        <button id="pause" type="button" className="plain" aria-pressed={paused} onClick={() => { setPaused(!paused); pause(!paused); }}>Pause the list</button></div>
      <ol id="lines">
        {lines.map(({ id, change: c }) => (
          <li key={id}><b>{c.kind === "booked" && c.wl_number ? "Moved up from the waitlist" : WORDS[c.kind]}</b> {[c.berths?.join(", "), c.wl_number ? `waitlist ${c.wl_number}` : ""].filter(Boolean).join(", ")} <span className="quiet">{run!.stations[c.from]!.code} to {run!.stations[c.to]!.code}</span></li>
        ))}
      </ol>
    </section>
  );
}

function Operator({ faults, restarted }: { faults: Faults | undefined; restarted: () => void }) {
  const [signedIn, setSignedIn] = useState(false);
  const [wanted, setWanted] = useState<Faults | null>(null); // while the server is told
  const [problem, setProblem] = useState("");
  const operate = async (fn: () => Promise<unknown>) => {
    setProblem("");
    await fn().catch((e) => setProblem(asProblem(e).message));
  };
  const enter = (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    const form = new FormData(e.currentTarget);
    operate(async () => {
      await call("post", "/auth/operator", { body: { password: String(form.get("password")), code: String(form.get("code")).trim() } });
      setSignedIn(true);
    });
  };
  const set = (name: keyof Faults, on: boolean) => {
    const next = { ...(faults ?? { lose_webhooks: false, repeat_webhooks: false, delay_webhooks: false, fail_payments: false, pause_expiry: false }), [name]: on };
    setWanted(next);
    operate(() => call("put", "/admin/rush/faults", { body: next })).then(() => setTimeout(() => setWanted(null), 1500)); // the next proof has it
  };
  return (
    <details id="operator">
      <summary>Operator</summary>
      {!signedIn ? (
        <form onSubmit={enter}>
          <label>Password <input name="password" type="password" autoComplete="current-password" required /></label>
          <label>Authenticator code <input name="code" inputMode="numeric" autoComplete="one-time-code" maxLength={6} required /></label>
          <button className="plain">Sign in</button>
        </form>
      ) : (
        <div>
          <fieldset id="switches">
            <legend>Faults, for this rush only</legend>
            {NAMES.map((name) => <label key={name} className="consent"><input type="checkbox" name={name} disabled={wanted !== null} checked={(wanted ?? faults)?.[name] ?? false} onChange={(e) => set(name, e.target.checked)} /><span>{FAULTS[name]}</span></label>)}
          </fieldset>
          <button type="button" className="plain" onClick={() => operate(async () => { await call("post", "/admin/rush/restart"); restarted(); })}>End this rush and start a new one</button>
        </div>
      )}
      {problem && <p className="error" role="alert">{problem}</p>}
    </details>
  );
}

createRoot(document.getElementById("app")!).render(<StrictMode><RushPage /></StrictMode>);
