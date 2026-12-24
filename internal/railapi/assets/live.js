// Follows one run. The server sends the grid, then every change in order. This
// file has no page code, so the tests run it as it is.

// Grid is who sits where, up to one revision.
export class Grid {
  constructor({ revision, berths }) {
    this.revision = revision;
    this.berths = new Map(berths.map((b) => [b.berth, { ...b, taken: [...b.taken] }]));
  }

  // apply takes one revision once, and only if none before it is missing.
  apply({ revision, changes }) {
    if (revision <= this.revision) return "old";
    if (revision > this.revision + 1) return "gap";
    for (const c of changes) {
      for (const name of c.berths ?? []) {
        const berth = this.berths.get(name);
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

  list() {
    return [...this.berths.values()];
  }
}

const SILENCE = 12_000; // the server sends something at least every five seconds
const RETRY = 2_000;

// follow keeps a grid up to date until close is called. It connects again
// after an error, a gap or a silence, and asks only for what it missed.
export function follow(run, on, open = (url) => new EventSource(url)) {
  let grid = null;
  let source = null;
  let timer = 0;
  let live = false;

  const setLive = (value) => {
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
    const listen = (name, fn) => mine.addEventListener(name, (e) => {
      if (source !== mine) return; // left over from an earlier connection
      heard();
      fn(JSON.parse(e.data));
    });
    listen("snapshot", (snap) => {
      grid = new Grid(snap);
      setLive(true);
      on.grid(grid, null);
    });
    listen("change", (rev) => {
      const result = grid ? grid.apply(rev) : "gap";
      if (result === "gap") return reconnect();
      setLive(true);
      if (result === "applied") on.grid(grid, rev);
    });
    listen("proof", (proof) => on.proof?.(proof));
    listen("beat", ({ revision }) => {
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
