// Runs the page's own live.ts against a real server over a bad connection:
// events are lost or repeated and connections break. It prints the grid once it
// has caught up with the revision it reads from standard input.
import { createInterface } from "node:readline";
import { follow } from "../../../web/src/live.ts";

const [base, run, seed] = process.argv.slice(2);
let state = Number(seed);
const chance = (p) => (state = (state * 48271) % 2147483647) / 2147483647 < p;

const seen = { opened: 0, lost: 0, repeated: 0, cut: 0, lostLast: false, skipped: 0 };
let target = Infinity;
let grid = null;

// The little of EventSource that live.ts uses, with faults. Until the target is
// known it is noisy; the event that carries the target is then lost once.
function open(url) {
  seen.opened++;
  const listeners = {};
  const stop = new AbortController();
  const emit = (name, data) => { if (!stop.signal.aborted) listeners[name]?.({ data }); };
  // Told of a later change than the next one, the page has to connect again.
  const change = (fields) => {
    const gap = grid && Number(fields.id) > grid.revision + 1;
    emit(fields.event, fields.data);
    if (gap && !stop.signal.aborted) seen.skipped++;
  };
  const fail = () => emit("error");
  (async () => {
    const res = await fetch(base + url, { signal: stop.signal });
    if (!res.ok) return fail();
    let text = "";
    for await (const chunk of res.body.pipeThrough(new TextDecoderStream())) {
      text += chunk;
      let end;
      while ((end = text.indexOf("\n\n")) >= 0) {
        const fields = Object.fromEntries(text.slice(0, end).split("\n").map((l) => [l.slice(0, l.indexOf(":")), l.slice(l.indexOf(":") + 2)]));
        text = text.slice(end + 2);
        if (fields.event === "change") {
          if (Number(fields.id) === target && !seen.lostLast) { seen.lostLast = true; continue; }
          if (target === Infinity) {
            if (chance(0.05)) { seen.lost++; continue; }
            if (chance(0.05)) { seen.repeated++; change(fields); }
            if (chance(0.03)) { seen.cut++; fail(); return; }
          }
          change(fields);
          continue;
        }
        emit(fields.event, fields.data);
      }
    }
    fail();
  })().catch(fail);
  return { addEventListener: (name, fn) => { listeners[name] = fn; }, close: () => stop.abort() };
}

const finish = () => {
  if (!grid || grid.revision < target) return;
  console.log(JSON.stringify({ revision: grid.revision, berths: grid.list(), seen }));
  process.exit(0);
};
follow(run, { grid: (g) => { grid = g; if (g.revision === 0 || seen.opened === 1) process.stderr.write("."); finish(); } }, open);
createInterface({ input: process.stdin }).once("line", (l) => { target = Number(l); finish(); });
