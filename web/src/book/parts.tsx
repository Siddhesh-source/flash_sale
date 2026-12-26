// Buttons and words that several booking screens share.

import { createContext, useContext, useEffect, useState, type ReactNode } from "react";
import { call, asProblem, type Booking, type Quote } from "../api.ts";
import { refundWords, rupees } from "../format.ts";
import { berthWords, together, whyWords, type Seat } from "../seating.ts";

// Busy turns every button off while an action is on its way.
export const Busy = createContext(false);
type ButtonProps = { children: ReactNode; onClick?: () => void; disabled?: boolean };
export function Main({ children, onClick, disabled = false }: ButtonProps) {
  const busy = useContext(Busy);
  return <button type={onClick ? "button" : "submit"} className="main" onClick={onClick} disabled={disabled || busy}>{children}</button>;
}
export function Plain({ children, onClick, disabled = false }: ButtonProps) {
  const busy = useContext(Busy);
  return <button type={onClick ? "button" : "submit"} className="plain" onClick={onClick} disabled={disabled || busy}>{children}</button>;
}

export function BerthList({ booking, people }: { booking: Booking; people: Seat[] }) {
  return (
    <div className="berths">
      <ul>{people.map((p, n) => <li key={n}><b>{p.berth ? berthWords(p.berth) : ""}</b><span>{p.name}</span>{whyWords(p) && <small>{whyWords(p)}</small>}</li>)}</ul>
      {booking.seating === "split" ? <p className="split">{together(booking.berths)} No bay had room for all of you.</p>
        : booking.berths.length > 0 && <p className="quiet">{together(booking.berths)}</p>}
    </div>
  );
}

export function ExtraRefund({ booking }: { booking: Booking }) {
  const extra = booking.payment?.extra_refund;
  return extra ? <p>You paid twice. {refundWords(extra)}</p> : null;
}

// Cancelling takes two steps: read the terms, then send the same terms back. If
// the booking changed in between, the server cancels nothing.
export function Cancellation({ booking, label, done }: { booking: Booking; label: string; done: () => void }) {
  const [quote, setQuote] = useState<Quote | null>(null);
  const [problem, setProblem] = useState("");
  const [busy, setBusy] = useState(false);
  useEffect(() => setQuote(null), [booking.id, booking.status]);
  const act = async (fn: () => Promise<unknown>) => {
    setBusy(true);
    setProblem("");
    await fn().catch((e) => { setProblem(asProblem(e).message); setQuote(null); });
    setBusy(false);
  };
  const path = { id: booking.id };
  return (
    <Busy value={busy}>
      {problem && <p className="error" role="alert">{problem}</p>}
      {!quote ? <Plain onClick={() => act(async () => setQuote(await call("get", "/api/bookings/{id}/cancellation-quote", { path })))}>{label}</Plain> : (
        <section className="terms" aria-label="Cancel this ticket">
          <h2>Cancel this ticket?</h2>
          <p role="status">{quote.refund_paise ? `You get ${rupees(quote.refund_paise)} back. We keep ${rupees(quote.deduction_paise)}.` : "It is confirmed, so you get no refund. Your berths go to someone else."}</p>
          <div className="row">
            <Main onClick={() => act(async () => { await call("post", "/api/bookings/{id}/cancel", { path, body: quote }); setQuote(null); done(); })}>Yes, cancel it</Main>
            <Plain onClick={() => setQuote(null)}>Keep my ticket</Plain>
          </div>
        </section>
      )}
    </Busy>
  );
}
