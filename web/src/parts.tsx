// Small parts that several pages share.

import { useEffect, useState, type ReactNode } from "react";
import { now, type Station } from "./api.ts";
import { day, lasts, shortTime } from "./format.ts";
import { useTitle } from "./router.tsx";

// useNow draws a component again on every tick, for clocks and deadlines.
export function useNow(every = 1000) {
  const [, tick] = useState(0);
  useEffect(() => {
    const timer = setInterval(() => tick((n) => n + 1), every);
    return () => clearInterval(timer);
  }, [every]);
  return now();
}

// useSoon runs fn now and again after it is done, until the page is left. A
// hidden tab waits.
export function useSoon(fn: () => Promise<unknown>, every: number, key: string) {
  useEffect(() => {
    let timer: ReturnType<typeof setTimeout> | undefined;
    let gone = false;
    const run = async () => {
      clearTimeout(timer);
      await fn();
      if (!gone && !document.hidden) timer = setTimeout(run, every);
    };
    const shown = () => { if (document.hidden) clearTimeout(timer); else run(); };
    document.addEventListener("visibilitychange", shown);
    run();
    return () => {
      gone = true;
      clearTimeout(timer);
      document.removeEventListener("visibilitychange", shown);
    };
  }, [key]);
}

export function Trouble({ title = "We are having trouble", message, again, children }: { title?: string; message?: string; again?: () => void; children?: ReactNode }) {
  useTitle(title);
  return (
    <>
      <h1>{title}</h1>
      {message && <p className="error" role="alert">{message}</p>}
      {children}
      {again && <button type="button" className="main" onClick={again}>Try again</button>}
    </>
  );
}

// JourneyLine draws a route as a line of stops, with your stretch filled in.
export function JourneyLine({ stations, from, to }: { stations: Station[]; from: number; to: number }) {
  const last = stations.length - 1;
  const at = (position: number) => `${(position / last) * 100}%`;
  // On a narrow screen only stops with room for their name are named.
  const named = (p: number) => p === from || p === to || [0, last].includes(p) && Math.min(Math.abs(p - from), Math.abs(p - to)) > last / 5;
  return (
    <div className={`route${last > 6 ? " many" : ""}`} role="img"
      aria-label={`${stations[0]!.name} to ${stations[last]!.name}. You travel from ${stations[from]!.name} to ${stations[to]!.name}.`}>
      <i className="stretch" style={{ left: at(from), width: at(to - from) }} />
      {stations.map((s) => (
        <span key={s.code} className={`${s.position >= from && s.position <= to ? "on" : ""}${named(s.position) ? " named" : ""}`} style={{ left: at(s.position) }}>{s.code}</span>
      ))}
    </div>
  );
}

// When shows a departure and an arrival, with the time between them.
export function When({ departs, arrives, from, to, stops }: { departs: string; arrives: string; from?: string; to?: string; stops?: number }) {
  const nextDay = day(arrives) === day(departs) ? "Same day" : day(arrives);
  return (
    <p className="when">
      <span><b>{shortTime(departs)}</b><small>{from ? `${from}, ` : ""}{day(departs)}</small></span>
      <span className="span"><small>{lasts(departs, arrives)}</small><i />{stops !== undefined && <small>{stops ? `${stops} ${stops === 1 ? "stop" : "stops"}` : "No stops"}</small>}</span>
      <span><b>{shortTime(arrives)}</b><small>{to ? `${to}, ${day(arrives)}` : nextDay}</small></span>
    </p>
  );
}

// Switch is a row of buttons of which one is pressed.
export function Switch<T extends string>({ label, options, value, choose }: { label: string; options: readonly (readonly [T, string])[]; value: T; choose: (value: T) => void }) {
  return (
    <div className="switch" role="group" aria-label={label}>
      {options.map(([name, words]) => <button key={name} type="button" aria-pressed={name === value} onClick={() => choose(name)}>{words}</button>)}
    </div>
  );
}
