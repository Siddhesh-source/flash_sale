// One booking in full: the ticket, what happened to it, and where its money is.

import { useEffect, useState } from "react";
import { asProblem, call, now, type Problem, type Ticket } from "./api.ts";
import { Cancellation } from "./book/parts.tsx";
import { className, moment, refundWords, rupees } from "./format.ts";
import { JourneyLine, Trouble, useSoon, When } from "./parts.tsx";
import { Link, navigate, useTitle } from "./router.tsx";
import { berthWords, together, whyWords } from "./seating.ts";
import { useSession } from "./session.ts";

export const STATUS: Record<Ticket["status"], string> = {
  held: "Held, not paid", wl_offered: "Waitlist place, not paid", waitlisted: "On the waitlist", booked: "Confirmed",
  released: "Given up", expired: "Ran out of time", cancelled: "Cancelled", chart_cancelled: "Not confirmed",
};
export const LIVE: Ticket["status"][] = ["held", "wl_offered", "waitlisted", "booked"];
const GENDER = { F: "Female", M: "Male", X: "Other" };

export const Elsewhere = () => <p className="quiet">Booked somewhere else? <Link href="/account?next=/trips">Sign in or use a recovery code</Link>.</p>;

const isId = (ref: string) => /^[0-9a-f]{8}-[0-9a-f-]{27}$/i.test(ref);
const readTicket = async (ref: string): Promise<Ticket> => {
  const id = isId(ref) ? ref : (await call("get", "/api/pnr/{pnr}", { path: { pnr: ref } })).id;
  return (await call("get", "/api/bookings/{id}/ticket", { path: { id } })) as Ticket;
};
// Something will still change by itself, so the page keeps looking.
const moving = (t: Ticket | null) => !t || ["processing", "refunding"].includes(t.payment.state) || t.status === "waitlisted";

export default function TicketPage({ reference }: { reference: string }) {
  const { user } = useSession();
  const [ticket, setTicket] = useState<Ticket | null>(null);
  const [problem, setProblem] = useState<Problem | null>(null);
  const look = () => readTicket(reference).then((t) => { setTicket(t); setProblem(null); }, (e) => setProblem(asProblem(e)));
  useSoon(async () => { if (user) await look(); }, moving(ticket) ? 5000 : 60_000, `${reference} ${user?.user_id} ${moving(ticket)}`);
  useEffect(() => {
    if (ticket?.pnr && isId(reference)) navigate(`/tickets/${ticket.pnr}`, { replace: true }); // the address people know
  }, [ticket?.pnr, reference]);
  useTitle(ticket ? STATUS[ticket.status] : "Your ticket");

  const lost = !user || problem?.code === "not_found" || problem?.code === "unauthorized";
  if (lost) return <main id="page" className="mine" tabIndex={-1}><Trouble title="This trip is not here"><p>It may belong to another account or device.</p><Elsewhere /></Trouble></main>;
  if (!ticket) return <main id="page" className="mine" tabIndex={-1}>{problem ? <Trouble message={problem.message} again={look} /> : <><h1>Your ticket</h1><p role="status">Looking up your ticket…</p></>}</main>;
  const { run } = ticket;
  const live = LIVE.includes(ticket.status);
  const open = live && Date.parse(run.chart_at) > now();
  const toPay = ticket.status === "held" || ticket.status === "wl_offered";
  return (
    <main id="page" className="mine" tabIndex={-1}>
      <p className="back"><Link href="/trips">All trips</Link></p>
      {problem && <p className="error" role="alert">{problem.message}</p>}
      <TicketCard ticket={ticket} live={live} />
      <div className="history">
        <MoneyLine ticket={ticket} />
        <h2>What happened</h2>
        <ol>{ticket.history.filter((s) => !MONEY[s.kind]).map((s, n) => <li key={n}><time dateTime={s.at}>{moment(s.at)}</time><span>{happened(ticket, s.kind)}</span></li>)}</ol>
        {toPay && <p><Link className="main" href={`/book/${run.id}`}>{ticket.status === "held" ? "Pay for these berths" : "Pay for this place"}</Link></p>}
        {ticket.status === "booked" && <div className="row"><button type="button" className="plain" onClick={() => print()}>Print</button></div>}
        {open && !toPay && <Cancellation booking={ticket} label="Cancel this ticket" done={look} />}
      </div>
    </main>
  );
}

function TicketCard({ ticket: t, live }: { ticket: Ticket; live: boolean }) {
  const { run } = t;
  const [from, to] = [run.stations[t.from]!, run.stations[t.to]!];
  return (
    <article className="ticket">
      <header>
        <h1>{STATUS[t.status]}</h1>
        {t.pnr && <p>PNR <strong className="pnr">{t.pnr}</strong></p>}
        {t.status === "waitlisted" && <p>Waitlist number <strong className="pnr">{t.wl_number}</strong></p>}
      </header>
      <p>{run.number} {run.train}, {className(run.class)}</p>
      <When departs={from.departs_at} arrives={to.arrives_at} from={from.name} to={to.name} />
      <JourneyLine stations={run.stations} from={t.from} to={t.to} />
      <table>
        <thead><tr><th scope="col">Name</th><th scope="col">Age</th><th scope="col">Berth</th></tr></thead>
        <tbody>
          {t.passengers.map((p, n) => (
            <tr key={n}><td>{p.name}</td><td>{p.age}, {GENDER[p.gender]}</td>
              <td className="pnr">{p.berth ? berthWords(p.berth) : live ? "Waiting" : "None"}{p.berth && whyWords(p) && <small>{whyWords(p)}</small>}</td></tr>
          ))}
        </tbody>
      </table>
      {t.berths.length > 1 && <p className="quiet">{together(t.berths)}</p>}
      <p>Fare {rupees(t.fare_paise)}</p>
      <p className="quiet">This is a fictional ticket. It is not valid for travel.</p>
    </article>
  );
}

type Kind = Ticket["history"][number]["kind"];
const MONEY: Partial<Record<Kind, string>> = { paid: "Paid", payment_failed: "Payment failed, nothing taken", refund_started: "Refund started", refunded: "Refund done" };

function happened(t: Ticket, kind: Kind) {
  if (kind === "reserved") return t.wl_number || ["wl_offered", "waitlisted"].includes(t.status) ? "Waitlist place kept" : "Berths held";
  return kind === "confirmed" ? "Berths came free and are yours" : STATUS[t.status];
}

// MoneyLine shows each step of your money, and the one that is still to come.
function MoneyLine({ ticket: t }: { ticket: Ticket }) {
  const steps = t.history.filter((s) => MONEY[s.kind]);
  const state = t.payment.state;
  const next = state === "refunding" || state === "refund_delayed" ? "Refund done" : state === "processing" ? "We are confirming your payment" : state === "review" ? "A person checks it" : LIVE.includes(t.status) && state !== "paid" ? "To pay" : "";
  return (
    <section aria-labelledby="money">
      <h2 id="money">Your money</h2>
      {!steps.length && !next ? <p>Nothing was paid.</p> : (
        <ol className="money">
          {steps.map((s, n) => <li key={n} className={s.kind === "payment_failed" ? "failed" : "done"}><b>{MONEY[s.kind]}</b> {rupees(s.amount_paise)}<small><time dateTime={s.at}>{moment(s.at)}</time>{s.reference && <>, <span className="code">{s.reference}</span></>}</small></li>)}
          {next && <li className="next-step"><b>{next}</b><small>Not yet</small></li>}
        </ol>
      )}
      {(state === "refund_delayed" || state === "review") && <p>{refundWords(t.payment)}</p>}
    </section>
  );
}
