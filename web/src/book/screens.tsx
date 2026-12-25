// One screen for each state of a booking, each with its own words.

import { useState, type ReactNode } from "react";
import { call, now, type Availability, type Payment, type Train } from "../api.ts";
import { clock, dateIn, day, moment, number, refundWords, rupees, shortTime, some, time } from "../format.ts";
import { useSoon } from "../parts.tsx";
import { Link } from "../router.tsx";
import { useSession } from "../session.ts";
import { captured, complete, deadline, hopeless, isEarly, isFull, isOver, left, tooSoon, waitingNow, type Engine, type State, type View } from "./engine.ts";
import { JourneyForm, Picks } from "./form.tsx";
import { BerthList, Cancellation, ExtraRefund, Main, Plain } from "./parts.tsx";

type Is<N extends View["name"]> = { engine: Engine; state: State; view: Extract<View, { name: N }> };
type Screen = { title: string; body: ReactNode };

const station = (state: State, position: number) => state.run.stations[position]!.name;
const Quiet = ({ children }: { children: ReactNode }) => <p className="quiet">{children}</p>;

function Clock({ state }: { state: State }) {
  const rest = Date.parse(deadline(state) ?? "") - now();
  const urgent = state.view.name !== "plan" && state.view.name !== "waiting";
  return <p className={`clock${urgent && rest < 60_000 ? " late" : ""}`} id="clock">{clock(rest)}</p>;
}

// Said before joining, because a place in the queue cannot change lanes.
function AsGuest() {
  const { user, ways } = useSession();
  if (user?.account || !ways.length) return null;
  return <Quiet>When a train is busy, people who signed in go first. <Link href={`/account?next=${encodeURIComponent(location.pathname + location.search)}`}>Sign in</Link>, or go on as a guest.</Quiet>;
}

// Instead shows what to do when a train is full: others of the same day, once,
// and the way to other days.
function Instead({ state }: { state: State }) {
  const { run, journey } = state;
  const [trains, setTrains] = useState<Train[] | null>(null);
  const [a, b] = [run.stations[journey.from]!, run.stations[journey.to]!];
  const query = { from: a.code, to: b.code, date: dateIn(a.departs_at) };
  useSoon(() => call("get", "/api/search", { query, shared: true }).then((found) => setTrains(found.trains), () => {}), 5 * 60_000, `${a.code} ${b.code}`);
  const free = (trains ?? []).flatMap((t) => t.classes.filter((c) => c.free_berths >= journey.passengers.length && c.run_id !== run.id && Date.parse(c.opens_at) <= now()).slice(0, 1).map((c) => ({ t, c }))).slice(0, 3);
  return (
    <section className="terms" aria-labelledby="instead">
      <h2 id="instead">Other ways to go</h2>
      <ul>
        {free.map(({ t, c }) => <li key={c.run_id}><Link href={`/book/${c.run_id}?from=${a.code}&to=${b.code}`}>{shortTime(t.departs_at)}, {t.train}</Link>, {c.free_berths} free</li>)}
        <li><Link href={`/trains?from=${a.code}&to=${b.code}&date=${query.date}`}>All trains and other days</Link></li>
      </ul>
    </section>
  );
}

const Hopeless = ({ state }: { state: State }) => (
  <>
    <p>No berths are left for your journey, and the waitlist is full. You can leave now. A berth may still come free if someone does not pay.</p>
    <Instead state={state} />
  </>
);

function plan({ engine, state }: Is<"plan">): Screen {
  const soon = isEarly(state.run);
  const busy = waitingNow(state) > 0;
  return {
    title: soon ? `Opens at ${shortTime(state.run.opens_at)}` : "Who is travelling?",
    body: <>
      <p>{soon ? "Join now if you like. Everyone who joins before opening gets a random place, so there is no need to be first."
        : busy ? "Join the queue and book when it is your turn." : "Nobody is waiting. A one-time code comes next, then your berths."}</p>
      {hopeless(state) && <Hopeless state={state} />}
      <AsGuest />
      {soon && <Clock state={state} />}
      <JourneyForm engine={engine} state={state} label={soon || busy ? "Join the queue" : "Continue"} submit={engine.join} />
    </>,
  };
}

const closed = ({ state }: Is<"closed">): Screen => ({
  title: "Booking has closed",
  body: <><p>{now() < Date.parse(state.run.chart_at) ? "The chart is about to be prepared for this train." : "The chart for this train is prepared."}</p><p><Link className="main" href="/search">Find another train</Link></p></>,
});

const waiting = ({ state }: Is<"waiting">): Screen => ({
  title: `Opens at ${shortTime(state.run.opens_at)}`,
  body: <><p>You are in. Your place is drawn at random and shown at opening.</p><Clock state={state} /></>,
});

function queued({ state, view: { place } }: Is<"queued">): Screen {
  const free = left(state);
  return {
    title: "You are in the queue",
    body: <>
      <p className="clock" id="ahead">{number(place.ahead ?? 0)}</p>
      <Quiet>people ahead of you, at most. You can close this page, but come back for your turn.</Quiet>
      {hopeless(state) ? <Hopeless state={state} /> : <Quiet>{free ? `${some(free.free_berths, "berth is", "berths are")} free for your journey.` : ""}</Quiet>}
      {place.checked !== undefined && <p className={place.checked ? "quiet" : "error"}>{place.checked
        ? "The draw was not changed: it matches the fingerprint published before booking opened."
        : "The draw does not match the fingerprint published before booking opened."}</p>}
    </>,
  };
}

function admitted({ engine, state, view }: Is<"admitted">): Screen {
  const { journey } = state;
  const full = isFull(state);
  const wait = !view.place.verified ? "Check your one-time code first."
    : tooSoon(view) ? `Everyone can book from ${time(view.place.books_from!)}, a few seconds into their turn. You lose nothing by reading this.` : "";
  return {
    title: full ? "No berths for this journey" : "Your turn",
    body: <>
      <Clock state={state} />
      <Quiet>{full ? "left in your turn. A shorter journey or a smaller party may still fit." : "left to book."}</Quiet>
      <CodeStep engine={engine} verified={Boolean(view.place.verified)} />
      {full && complete(journey) && view.terms && <WaitlistOffer engine={engine} state={state} terms={view.terms} verified={Boolean(view.place.verified)} />}
      {full && <Instead state={state} />}
      {full || !complete(journey) ? <JourneyForm engine={engine} state={state} label="Book" submit={() => engine.book()} wait={wait} /> : <>
        <p>{station(state, journey.from)} to {station(state, journey.to)}, {journey.passengers.map((p) => p.name).join(", ")}</p>
        <Picks engine={engine} state={state} />
        <Main onClick={() => engine.book()} disabled={Boolean(wait)}>Book</Main>
        {wait && <Quiet>{wait}</Quiet>}
      </>}
    </>,
  };
}

function CodeStep({ engine, verified }: { engine: Engine; verified: boolean }) {
  const [code, setCode] = useState("");
  if (verified) return <Quiet>One-time code checked.</Quiet>;
  const sent = engine.sentCode();
  const slow = sent.sent_to && now() > (sent.at ?? 0) + 1000 * (sent.show_after_seconds ?? 0) + 500;
  return (
    <form onSubmit={(e) => { e.preventDefault(); engine.checkCode(code.trim()); }}>
      <p>{sent.sent_to ? `We sent a code to ${sent.sent_to}.`
        : sent.email_failed ? `We could not send the email, so here is your code: ${sent.code}.`
        : sent.code ? `Simulated message: your code is ${sent.code}.` : "Ask for a new code to go on."}</p>
      <label>One-time code<input name="code" inputMode="numeric" autoComplete="one-time-code" maxLength={6} required value={code} onChange={(e) => setCode(e.target.value)} /></label>
      <div className="row">
        <Plain>Check code</Plain>
        <Plain onClick={engine.newCode}>Send a new code</Plain>
        {slow && <Plain onClick={engine.showCode}>No email yet? Show the code here</Plain>}
      </div>
    </form>
  );
}

const parties = (n: number) => ({ 0: "Nobody is", 1: "1 party is" })[n] ?? `${number(n)} parties are`;

function WaitlistOffer({ engine, state, terms, verified }: { engine: Engine; state: State; terms: Availability; verified: boolean }) {
  const n = state.journey.passengers.length;
  if (terms.free_berths >= n) return <p>Berths have just come free for this journey. Book them below.</p>;
  if (!terms.waitlist_places) return <p>The waitlist is full too.</p>;
  return (
    <section className="terms" aria-label="Waitlist">
      <h2>Or wait for a berth</h2>
      <ul>
        <li>{parties(terms.waitlist_ahead)} on the waitlist now.</li>
        <li>You pay the full fare first: {rupees(terms.fare_paise * n)}.</li>
        <li>Berths that come free go down the list until {moment(state.run.chart_at)}. Nobody can say if one will.</li>
        <li>If you cancel while waiting, or get no berth, we keep {rupees(terms.waitlist_deduction_paise * n)} and return the rest.</li>
      </ul>
      <Main onClick={() => engine.book(true)} disabled={!verified}>Join the waitlist</Main>
    </section>
  );
}

const lapsed = ({ engine, state }: Is<"lapsed">): Screen => ({
  title: "Your turn has passed",
  body: <><p>Each turn lasts five minutes. Join again to get a new place at the back.</p><JourneyForm engine={engine} state={state} label="Join again" submit={engine.join} /></>,
});

const payTitle = (state: Payment["state"], usual: string) => ({ processing: "Payment sent. We are confirming it.", failed: "That payment failed", review: "We are checking your payment" } as Partial<Record<Payment["state"], string>>)[state] ?? usual;

function held({ engine, state, view }: Is<"held">): Screen {
  const b = view.booking;
  return {
    title: payTitle(b.payment!.state, "These berths are yours for now"),
    body: <>
      <BerthList booking={b} people={view.people} />
      <p>{station(state, b.from)} to {station(state, b.to)}, {rupees(b.fare_paise)}. Held until {time(b.pay_by)}.</p>
      <PayStep key={b.id} engine={engine} state={state} view={view} />
    </>,
  };
}

function offered({ engine, state, view }: Is<"wl_offered">): Screen {
  const b = view.booking;
  return {
    title: payTitle(b.payment!.state, "A waitlist place is kept for you"),
    body: <>
      <p>{station(state, b.from)} to {station(state, b.to)}, {rupees(b.fare_paise)}. Pay by {time(b.pay_by)} to join the waitlist.</p>
      <PayStep key={b.id} engine={engine} state={state} view={view} />
    </>,
  };
}

function PayStep({ engine, state, view }: { engine: Engine; state: State; view: Is<"held">["view"] | Is<"wl_offered">["view"] }) {
  const [agreed, setAgreed] = useState(false);
  const b = view.booking;
  const payment = b.payment!;
  if (payment.state === "processing") return <p>It is safe to close this page. Your ticket will be here when you come back.</p>;
  if (payment.state === "review") return <p>{refundWords(payment)}</p>;
  const isPlace = view.name === "wl_offered";
  const giveUp = <Plain onClick={() => engine.release(b.id)}>{isPlace ? "Give up this place" : "Release berths"}</Plain>;
  // The provider takes one payment per order, so this hold cannot be paid again.
  if (captured(b)) return <><p>{refundWords(payment)}</p><p>Give this up to start again.</p>{giveUp}</>;
  // No payment may start in the last minute, so a slow one still finds the hold.
  if (Date.parse(b.pay_by) - now() < 60_000) return <><Clock state={state} /><p>It is too late to start a payment. Your time will run out.</p>{giveUp}</>;
  const failed = payment.state === "failed";
  return (
    <>
      <Clock state={state} />
      {failed && <p>{isPlace ? "No money was taken. Your place is still kept." : "No money was taken. Your berths are still held."}</p>}
      <label className="consent">
        <input type="checkbox" name="agree" checked={agreed} onChange={(e) => setAgreed(e.target.checked)} />
        <span>{isPlace
          ? `I understand that this may not be confirmed, that ${rupees(view.terms.waitlist_deduction_paise)} per passenger is kept if I cancel or get no berth, and that once a berth is confirmed there is no refund.`
          : "I understand that a confirmed Tatkal ticket has no refund."}</span>
      </label>
      <Main onClick={() => engine.pay(b.id)} disabled={!agreed}>{failed ? "Try again" : `Pay ${rupees(b.fare_paise)}`}</Main>
      <Quiet>You pay with {state.run.provider === "razorpay" ? "Razorpay Test Mode" : "fakepay, a pretend provider"}. No real money moves.</Quiet>
      {giveUp}
    </>
  );
}

function waitlisted({ engine, state, view: { booking: b } }: Is<"waitlisted">): Screen {
  return {
    title: `Waitlist ${b.wl_number}. It may not be confirmed.`,
    body: <>
      <p>{station(state, b.from)} to {station(state, b.to)}, leaving {day(state.run.origin_date)}. Paid {rupees(b.fare_paise)}.</p>
      <p>When a berth comes free, it goes to the first party it fits. We stop at {moment(state.run.chart_at)}, when the chart is prepared. If you have no berth by then, your money comes back, minus a charge.</p>
      <p>You can close this page.</p>
      <ExtraRefund booking={b} />
      <Cancellation booking={b} label="Cancel" done={engine.refresh} />
    </>,
  };
}

function booked({ engine, state, view: { booking: b, people } }: Is<"booked">): Screen {
  return {
    title: b.wl_number ? "Your waitlist ticket is confirmed" : "Ticket confirmed",
    body: <>
      <BerthList booking={b} people={people} />
      <p>PNR <strong className="pnr">{b.pnr}</strong></p>
      <p>{station(state, b.from)} to {station(state, b.to)}, leaving {day(state.run.origin_date)}. Paid {rupees(b.fare_paise)}.</p>
      <ExtraRefund booking={b} />
      <Quiet>This is a fictional ticket. It is not valid for travel.</Quiet>
      <p><Link className="main" href={`/tickets/${b.pnr}`}>Open the ticket</Link></p>
      {now() < Date.parse(state.run.chart_at) && <Cancellation booking={b} label="Cancel ticket" done={engine.refresh} />}
    </>,
  };
}

type Ended = Is<"cancelled" | "unconfirmed" | "expired" | "late">;
const again = ({ engine, state, view }: Ended) => (isOver(state.run) ? null : <Main onClick={() => engine.startAgain(view.booking.id)}>Start again</Main>);
const money = ({ view }: Ended) => refundWords(view.booking.payment!);

const cancelled = (is: Ended): Screen => ({
  title: "Ticket cancelled",
  body: <><p>{is.view.booking.payment?.state === "paid" ? "A confirmed Tatkal ticket has no refund." : money(is)}</p>{again(is)}</>,
});
const unconfirmed = (is: Ended): Screen => ({
  title: "Not confirmed",
  body: <><p>The chart is prepared and no berth came free for waitlist {is.view.booking.wl_number}.</p><p>{money(is)}</p></>,
});
const expired = (is: Ended): Screen => ({
  title: "Your hold ended",
  body: <><p>{is.view.booking.payment?.state === "processing" ? "It took too long. If your payment still arrives, all of it will be refunded." : "The time to pay ran out. You were not charged."}</p>{again(is)}</>,
});
const late = (is: Ended): Screen => ({
  title: is.view.booking.payment?.state === "review" ? "We are checking your payment" : "Your booking ended before payment arrived",
  body: <><p>{money(is)}</p>{again(is)}</>,
});

export function screenOf(engine: Engine, state: State): Screen {
  const { view } = state;
  switch (view.name) {
    case "loading": return { title: "Your booking", body: <p role="status">Looking up where you are…</p> };
    case "trouble": return { title: "We are having trouble", body: <><p className="error">{view.message}</p><Main onClick={engine.refresh}>Try again</Main></> };
    case "plan": return plan({ engine, state, view });
    case "closed": return closed({ engine, state, view });
    case "waiting": return waiting({ engine, state, view });
    case "queued": return queued({ engine, state, view });
    case "admitted": return admitted({ engine, state, view });
    case "lapsed": return lapsed({ engine, state, view });
    case "held": return held({ engine, state, view });
    case "wl_offered": return offered({ engine, state, view });
    case "waitlisted": return waitlisted({ engine, state, view });
    case "booked": return booked({ engine, state, view });
    case "cancelled": return cancelled({ engine, state, view });
    case "unconfirmed": return unconfirmed({ engine, state, view });
    case "expired": return expired({ engine, state, view });
    case "late": return late({ engine, state, view });
  }
}
