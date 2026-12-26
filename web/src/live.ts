// Follows one run. The server sends the grid, then every change in order. This
// file has no page code, so the Go tests run it as it is.

export type Part = { from: number; to: number; status: "held" | "booked" };
export type Berth = { berth: string; kind: string; taken: Part[] };
export type Snapshot = { revision: number; berths: Berth[] };
export type Change = { kind: string; from: number; to: number; berths?: string[] };
export type Revision = { revision: number; changes: Change[] };
export type Proof = Record<string, number>;

// Grid is who sits where, up to one revision.
export class Grid {
  revision: number;
  berths: Map<string, Berth>;

  constructor({ revision, berths }: Snapshot) {
    this.revision = revision;
    this.berths = new Map(berths.map((b) => [b.berth, { ...b, taken: [...b.taken] }]));
  }

  // apply takes one revision once, and only if none before it is missing.
  apply({ revision, changes }: Revision): "old" | "gap" | "applied" {
    if (revision <= this.revision) return "old";
    if (revision > this.revision + 1) return "gap";
    for (const c of changes) {
      for (const name of c.berths ?? []) {
        const berth = this.berths.get(name)!;
        berth.taken = berth.taken.filter((t) => t.from !== c.from || t.to !== c.to);
        if (c.kind === "held" || c.kind === "booked") {
          berth.taken.push({ from: c.from, to: c.to, status: c.kind });
          berth.taken.sort((a, b) => a.from - b.from);
        }
      }
    }
    this.revision = revision;
    return "applied";
  }

  list(): Berth[] {
    return [...this.berths.values()];
  }
}

const SILENCE = 12_000; // the server sends something at least every five seconds
const RETRY = 2_000;

type Listener = (e: { data: string }) => void;
export type Source = { addEventListener(name: string, fn: Listener): void; close(): void };
export type Handlers = {
  grid(grid: Grid, change: Revision | null): void;
  live?(on: boolean): void;
  proof?(proof: Proof): void;
};
export type Feed = { close(): void; pause(): void; resume(): void };

// follow keeps a grid up to date until close is called. It connects again
// after an error, a gap or a silence, and asks only for what it missed.
export function follow(run: string, on: Handlers, open: (url: string) => Source = (url) => new EventSource(url) as Source): Feed {
  let grid: Grid | null = null;
  let source: Source | null = null;
  let timer: ReturnType<typeof setTimeout> | undefined;
  let live = false;

  const setLive = (value: boolean) => {
    if (live !== value) on.live?.((live = value));
  };
  const heard = () => {
    clearTimeout(timer);
    timer = setTimeout(reconnect, SILENCE);
  };
  const disconnect = () => {
    clearTimeout(timer);
    source?.close();
    source = null;
  };
  const reconnect = (wait = 0) => {
    disconnect();
    setLive(false);
    timer = setTimeout(connect, wait);
  };

  function connect() {
    const mine = open(`/api/runs/${run}/stream${grid ? `?after=${grid.revision}` : ""}`);
    source = mine;
    const listen = <T>(name: string, fn: (data: T) => void) => mine.addEventListener(name, (e) => {
      if (source !== mine) return; // left over from an earlier connection
      heard();
      fn(JSON.parse(e.data) as T);
    });
    listen<Snapshot>("snapshot", (snap) => {
      grid = new Grid(snap);
      setLive(true);
      on.grid(grid, null);
    });
    listen<Revision>("change", (rev) => {
      const result = grid ? grid.apply(rev) : "gap";
      if (result === "gap") return reconnect();
      setLive(true);
      if (result === "applied") on.grid(grid!, rev);
    });
    listen<Proof>("proof", (proof) => on.proof?.(proof));
    listen<{ revision: number }>("beat", ({ revision }) => {
      if (!grid || revision > grid.revision) return reconnect(); // the last change was lost
      setLive(true);
    });
    mine.addEventListener("error", () => {
      if (source === mine) reconnect(RETRY);
    });
    heard();
  }

  connect();
  return {
    close: disconnect,
    // A hidden tab lets go of its connection and catches up when shown.
    pause: () => { disconnect(); setLive(false); },
    resume: () => { if (!source) reconnect(); },
  };
}
