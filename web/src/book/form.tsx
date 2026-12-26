// Who is travelling, and from where to where.

import { useEffect, useState, type FormEvent, type ReactNode } from "react";
import { call, type Passenger } from "../api.ts";
import { rupees } from "../format.ts";
import { useSession } from "../session.ts";
import { berthWords } from "../seating.ts";
import { asPassenger, canPick, complete, left, MOST, NOBODY, type Engine, type State, type Traveller } from "./engine.ts";
import { Main, Plain } from "./parts.tsx";

const GENDERS = [["", "Choose"], ["F", "Female"], ["M", "Male"], ["X", "Other"]] as const;
const WISHES = [["", "Any"], ["lower", "Lower"], ["upper", "Upper"], ["side", "Side"]] as const;

const isEmpty = (p: Traveller) => !p.name && !p.age && !p.gender;
const sameName = (a: string, b: string) => a.trim().toLowerCase() === b.trim().toLowerCase();

export function JourneyForm({ engine, state, label, submit, wait = "" }: { engine: Engine; state: State; label: string; submit: () => void; wait?: string }) {
  const { journey, run } = state;
  const { user } = useSession();
  const [saved, setSaved] = useState<Passenger[]>([]);
  const [keep, setKeep] = useState(false);
  const isAccount = Boolean(user?.account);
  useEffect(() => {
    if (!isAccount) return setSaved([]);
    let gone = false;
    call("get", "/api/account/passengers").then((a) => { if (!gone) setSaved(a.passengers); }, () => {}); // the form works without them
    return () => { gone = true; };
  }, [isAccount]);

  const people = journey.passengers;
  const edit = (n: number, next: Partial<Traveller>) => engine.change({ passengers: people.map((p, i) => (i === n ? { ...p, ...next } : p)) });
  const add = (s: Passenger) => {
    const one: Traveller = { ...s, age: String(s.age) };
    const gap = people.findIndex(isEmpty);
    engine.change({ passengers: gap >= 0 ? people.map((p, i) => (i === gap ? one : p)) : [...people, one] });
  };
  const send = (e: FormEvent) => {
    e.preventDefault();
    engine.submitted();
    if (keep && isAccount) {
      // The newest first; the server keeps eight.
      const now = people.map(asPassenger);
      const all = [...now, ...saved.filter((s) => !now.some((p) => sameName(p.name, s.name)))].slice(0, 8);
      call("put", "/api/account/passengers", { body: { passengers: all } }).then(() => setSaved(all), () => {});
    }
    submit();
  };
  const stops = (name: "from" | "to", title: string) => (
    <label>{title}
      <select name={name} value={journey[name]} onChange={(e) => engine.change({ [name]: Number(e.target.value) })}
        ref={(el) => el?.setCustomValidity(name === "from" || journey.to > journey.from ? "" : "Choose a station further along the line.")}>
        {run.stations.map((s) => <option key={s.code} value={s.position}>{s.name}</option>)}
      </select>
    </label>
  );
  const others = saved.filter((s) => !people.some((p) => sameName(p.name, s.name)));
  const room = people.length < MOST || people.some(isEmpty);
  return (
    <form onSubmit={send}>
      <div className="journey">{stops("from", "From")}{stops("to", "To")}</div>
      {others.length > 0 && room && (
        <div className="row" role="group" aria-label="Your saved passengers"><span className="quiet">Add</span>{others.map((s) => <Plain key={s.name} onClick={() => add(s)}>{s.name}</Plain>)}</div>
      )}
      {people.map((p, n) => (
        <fieldset key={n}>
          <legend>Passenger {n + 1}</legend>
          <label>Name<input name={`name${n}`} value={p.name} required maxLength={60} autoComplete="off" onChange={(e) => edit(n, { name: e.target.value })} /></label>
          <label>Age<input name={`age${n}`} value={p.age} required type="number" min={0} max={125} onChange={(e) => edit(n, { age: e.target.value })} /></label>
          <label>Gender<select name={`gender${n}`} value={p.gender} required onChange={(e) => edit(n, { gender: e.target.value as "F" })}>{GENDERS.map(([v, t]) => <option key={v} value={v}>{t}</option>)}</select></label>
          <label className="wish">Berth wish<select name={`wish${n}`} value={p.wish ?? ""} onChange={(e) => edit(n, { wish: e.target.value as "lower" })}>{WISHES.map(([v, t]) => <option key={v} value={v}>{t}</option>)}</select></label>
          <label className="needs"><input type="checkbox" name={`needs${n}`} checked={Boolean(p.needs_lower)} onChange={(e) => edit(n, { needs_lower: e.target.checked })} />Needs a lower berth</label>
        </fieldset>
      ))}
      <div className="row">
        {people.length < MOST && <Plain onClick={() => engine.change({ passengers: [...people, NOBODY] })}>Add a passenger</Plain>}
        {people.length > 1 && <Plain onClick={() => engine.change({ passengers: people.slice(0, -1) })}>Remove the last one</Plain>}
      </div>
      {isAccount && complete(journey) && <label className="needs"><input type="checkbox" name="keep" checked={keep} onChange={(e) => setKeep(e.target.checked)} />Save these passengers for next time</label>}
      <p id="fare" className="quiet">{fareWords(state)}</p>
      <Picks engine={engine} state={state} />
      <Main disabled={Boolean(wait)}>{label}</Main>
      {wait && <p className="quiet">{wait}</p>}
    </form>
  );
}

function fareWords(state: State): ReactNode {
  const { journey, status } = state;
  if (journey.to <= journey.from) return "";
  const now = left(state);
  if (now) return `${now.free_berths} berths free right now. ${rupees(now.fare_paise * journey.passengers.length)} in all.`;
  return status ? "Looking up the fare…" : "Fare not available right now.";
}

export function Picks({ engine, state }: { engine: Engine; state: State }) {
  const { picks, journey } = state;
  if (!canPick(state)) return null;
  const missing = journey.passengers.length - picks.length;
  return (
    <div className="picks">
      {!picks.length ? <p className="quiet">We seat you together and give lower berths to those who need them. Or pick free berths on the plan.</p> : (
        <>
          <p>You picked <b>{picks.map(berthWords).join(", ")}</b>{missing > 0 ? `. Pick ${missing} more, or we choose all of them.` : "."}</p>
          <Plain onClick={engine.letUsChoose}>Let us choose</Plain>
        </>
      )}
    </div>
  );
}
