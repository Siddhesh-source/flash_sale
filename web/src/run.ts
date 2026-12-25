// One train on one date, with its other classes, and its live berths.

import { useEffect, useState } from "react";
import { asProblem, call, type Problem, type Run } from "./api.ts";
import { follow, Grid, type Feed } from "./live.ts";

// readRun returns the run and its sisters, one for each class.
export async function readRun(id: string): Promise<{ run: Run; runs: Run[] }> {
  const run = await call("get", "/api/runs/{id}", { path: { id }, shared: true });
  const others = (run.classes ?? []).filter((c) => c.run_id !== run.id);
  const runs = [run, ...(await Promise.all(others.map((c) => call("get", "/api/runs/{id}", { path: { id: c.run_id }, shared: true }))))];
  return { run, runs: runs.sort((a, b) => (a.class < b.class ? -1 : 1)) };
}

export function useRun(id: string) {
  const [found, setFound] = useState<{ run: Run; runs: Run[] } | null>(null);
  const [problem, setProblem] = useState<Problem | null>(null);
  const [turn, setTurn] = useState(0);
  useEffect(() => {
    let gone = false;
    readRun(id).then((r) => { if (!gone) setFound(r); }, (e) => { if (!gone) setProblem(asProblem(e)); });
    return () => { gone = true; };
  }, [id, turn]);
  return { found: found?.run.id === id ? found : null, problem, again: () => { setProblem(null); setTurn(turn + 1); } };
}

// Trains stop at different places, so a journey is kept by station code and
// turned into positions on the train on screen.
export function journeyOn(run: Run, from: string | null | undefined, to: string | null | undefined): { from: number; to: number } {
  const at = (code: string | null | undefined) => run.stations.findIndex((s) => s.code === code);
  const [a, b] = [at(from), at(to)];
  return a >= 0 && b > a ? { from: a, to: b } : { from: 0, to: run.stations.length - 1 };
}

export type Live = { grid?: Grid; revision: number; note: string };

// Watcher follows one run's berths. In a crowd they come from a cache, not from
// a stream per person. Many changes a second need only one drawing.
export class Watcher {
  private feed: Feed | null = null;
  private due: ReturnType<typeof setTimeout> | undefined;
  private crowded: boolean | null = null;
  private live: Live = { revision: -1, note: "" };
  private readonly run: string;
  private readonly tell: (live: Live) => void;

  constructor(run: string, tell: (live: Live) => void) {
    this.run = run;
    this.tell = tell;
    document.addEventListener("visibilitychange", this.shown);
  }

  // watch chooses the way, and reads a new snapshot each time in a crowd.
  watch(crowded: boolean) {
    if (crowded) {
      this.feed?.close();
      this.feed = null;
      if (!document.hidden) this.snapshot();
    } else if (this.crowded !== false) {
      this.feed = follow(this.run, {
        grid: (grid) => this.change({ grid, revision: grid.revision }),
        live: (on) => this.change({ note: on ? "" : "Connecting to the chart. It may be a few seconds old." }),
      });
      if (document.hidden) this.feed.pause();
    }
    this.crowded = crowded;
  }

  close() {
    clearTimeout(this.due);
    this.due = undefined;
    this.feed?.close();
    this.feed = null;
    document.removeEventListener("visibilitychange", this.shown);
    this.crowded = null;
  }

  private shown = () => { if (document.hidden) this.feed?.pause(); else this.feed?.resume(); };

  private async snapshot() {
    const snap = await call("get", "/api/runs/{id}/snapshot", { path: { id: this.run }, shared: true }).catch(() => null);
    if (snap && this.crowded) this.change({ grid: new Grid(snap), revision: snap.revision, note: "Many people are here, so the chart is a few seconds behind." });
  }

  private change(next: Partial<Live>) {
    this.live = { ...this.live, ...next };
    this.due ??= setTimeout(() => { this.due = undefined; this.tell(this.live); }, 120);
  }
}

export function useLive(run: string | undefined, crowded: boolean | undefined): Live {
  const [live, setLive] = useState<Live>({ revision: -1, note: "" });
  useEffect(() => {
    if (!run || crowded === undefined) return;
    const watcher = new Watcher(run, setLive);
    watcher.watch(crowded);
    const timer = setInterval(() => { if (crowded) watcher.watch(true); }, 5000);
    return () => { clearInterval(timer); watcher.close(); setLive({ revision: -1, note: "" }); };
  }, [run, crowded]);
  return live;
}
