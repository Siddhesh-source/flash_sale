// Signing in, and what an account can do: see its devices, download what we
// keep, and delete it.

import { useEffect, useRef, useState, type FormEvent, type ReactNode } from "react";
import { asProblem, call, type Profile } from "./api.ts";
import { Busy, Main, Plain } from "./book/parts.tsx";
import { moment } from "./format.ts";
import { Link, navigate, useQuery, useTitle } from "./router.tsx";
import { forget, session, useSession, whoAmI } from "./session.ts";

const PROBLEMS: Record<string, string> = {
  google: "Signing in with Google did not finish. Start again, or use an email code.",
  google_down: "Google sign-in is not working right now. Use an email code, or go on as a guest.",
  cancelled: "You stopped signing in. Nothing has changed.",
};
const WAYS = { google: "Google", email: "a code by email" };

// wayBack is the page of ours to return to, whatever the address bar says.
function wayBack(next: string | null) {
  try {
    const url = new URL(next ?? "", location.origin);
    if (next && url.origin === location.origin) return url.pathname + url.search;
  } catch { /* not an address */ }
  return "/account";
}

type Act = (fn: () => Promise<unknown>, good?: string) => Promise<void>;

export default function AccountPage() {
  const query = useQuery();
  const { user, ways } = useSession();
  const [me, setMe] = useState<Profile | null>(null);
  const [hasBookings, setHasBookings] = useState(false);
  const [notice, setNotice] = useState({ text: PROBLEMS[query.get("problem") ?? ""] ?? "", good: false });
  const [busy, setBusy] = useState(false);
  const [turn, setTurn] = useState(0);
  const isAccount = Boolean(user?.account);
  useTitle(isAccount ? "Your account" : "Sign in");

  useEffect(() => {
    let gone = false;
    const fail = (e: unknown) => { if (!gone) setNotice({ text: asProblem(e).message, good: false }); };
    if (isAccount) call("get", "/api/account").then((p) => { if (!gone) setMe(p); }, fail);
    else if (user) call("get", "/api/bookings").then((a) => { if (!gone) setHasBookings(a.bookings.length > 0); }, fail);
    if (!isAccount) setMe(null);
    if (!user) setHasBookings(false);
    return () => { gone = true; };
  }, [user?.user_id, isAccount, turn]);

  const act: Act = async (fn, good = "") => {
    setBusy(true);
    setNotice({ text: "", good: false });
    try {
      await fn();
      if (good) setNotice({ text: good, good: true });
    } catch (e) {
      setNotice({ text: asProblem(e).message, good: false });
    }
    await whoAmI();
    setTurn((n) => n + 1);
    setBusy(false);
  };
  const says = notice.text && <p className={notice.good ? "promise" : "error"} role={notice.good ? "status" : "alert"}>{notice.text}</p>;
  return (
    <main id="page" className="mine account" tabIndex={-1}>
      <Busy value={busy}>
        {isAccount ? <Yours me={me} says={says} act={act} /> : <SignIn guest={hasBookings} says={says} act={act} back={wayBack(query.get("next"))} ways={ways} />}
        <Recover act={act} />
      </Busy>
    </main>
  );
}

function SignIn({ guest, says, act, back, ways }: { guest: boolean; says: ReactNode; act: Act; back: string; ways: string[] }) {
  const [sent, setSent] = useState<{ id: string; email: string } | null>(null);
  const [google, email] = [ways.includes("google"), ways.includes("email")];
  return (
    <>
      <h1>Sign in</h1>
      {says}
      <p>When a train is busy, people who signed in wait in front of guests.{guest ? " Your guest bookings come with you." : ""}</p>
      {google && !sent && <a className="main" href={`/auth/google?next=${encodeURIComponent(back)}`}>Continue with Google</a>}
      {email && (sent ? <CodeForm sent={sent} act={act} back={back} other={() => setSent(null)} /> : <><h2>{google ? "Or with an email code" : "With an email code"}</h2><EmailForm act={act} sent={setSent} /></>)}
      {!google && !email && <p>Signing in is not set up here. You can book as a guest.</p>}
      <h2>{guest ? "Your guest bookings" : "Or go on as a guest"}</h2>
      {guest ? <GuestPart act={act} /> : <p>You need no account to book. <Link href="/search">Find a train</Link></p>}
    </>
  );
}

function EmailForm({ act, sent }: { act: Act; sent: (s: { id: string; email: string }) => void }) {
  const [email, setEmail] = useState("");
  const send = (e: FormEvent) => {
    e.preventDefault();
    act(async () => sent({ ...(await call("post", "/auth/email", { body: { email: email.trim() } })), email: email.trim() }));
  };
  return (
    <form className="narrow" onSubmit={send}>
      <label>Email address<input type="email" name="email" autoComplete="email" required maxLength={254} value={email} onChange={(e) => setEmail(e.target.value)} /></label>
      <Main>Email me a code</Main>
    </form>
  );
}

function CodeForm({ sent, act, back, other }: { sent: { id: string; email: string }; act: Act; back: string; other: () => void }) {
  const [code, setCode] = useState("");
  const input = useRef<HTMLInputElement>(null);
  useEffect(() => input.current?.focus(), []);
  const check = async (e: FormEvent) => {
    e.preventDefault();
    await act(() => call("post", "/auth/email/verify", { body: { id: sent.id, code: code.trim() } }));
    if (session().user?.account && back !== "/account") navigate(back, { replace: true });
  };
  return (
    <>
      <form className="narrow" onSubmit={check}>
        <p>If {sent.email} is right, a code is on its way. It works for ten minutes.</p>
        <label>Six-digit code<input ref={input} name="code" inputMode="numeric" autoComplete="one-time-code" maxLength={6} required value={code} onChange={(e) => setCode(e.target.value)} /></label>
        <Main>Sign in</Main>
      </form>
      <Plain onClick={other}>Use another address</Plain>
    </>
  );
}

function GuestPart({ act }: { act: Act }) {
  const [recovery, setRecovery] = useState("");
  return (
    <>
      <p>They are kept in this browser. To open them somewhere else, sign in, or take a recovery code with you.</p>
      {recovery ? <p>Your code is <code className="pnr">{recovery}</code>. Write it down: we show it once and it works once.</p>
        : <Plain onClick={() => act(async () => setRecovery((await call("post", "/api/account/recovery-code")).recovery_code))}>Make a recovery code</Plain>}
      <YourData act={act} />
    </>
  );
}

function Recover({ act }: { act: Act }) {
  const [code, setCode] = useState("");
  const open = (e: FormEvent) => {
    e.preventDefault();
    act(async () => { await call("post", "/auth/recover", { body: { recovery_code: code } }); setCode(""); }, "Those bookings are here now, under My trips.");
  };
  return (
    <>
      <h2>Booked as a guest somewhere else?</h2>
      <form className="narrow" onSubmit={open}>
        <label>Recovery code<input name="recovery" required autoComplete="off" spellCheck={false} value={code} onChange={(e) => setCode(e.target.value)} /></label>
        <Plain>Open those bookings</Plain>
      </form>
    </>
  );
}

function Yours({ me, says, act }: { me: Profile | null; says: ReactNode; act: Act }) {
  if (!me) return <><h1>Your account</h1>{says || <p role="status">Looking up your account…</p>}</>;
  const leave = (d: Profile["devices"][number]) => act(async () => {
    if (!d.current) return call("delete", "/api/account/devices/{id}", { path: { id: d.id } });
    await call("post", "/auth/sign-out");
    forget();
  });
  return (
    <>
      <h1>{me.display_name}</h1>
      {says}
      <p>{me.email && `${me.email}. `}You sign in with {me.ways.map((w) => WAYS[w]).join(" or ")}.</p>
      <Link className="main" href="/trips">My trips</Link>
      <h2>Where you are signed in</h2>
      <ul className="devices">
        {me.devices.map((d) => <li key={d.id}><span><b>{d.device}</b>{d.current ? " (this one)" : ""}</span><span>Last used {moment(d.seen_at)}</span><Plain onClick={() => leave(d)}>Sign out</Plain></li>)}
      </ul>
      {me.devices.length > 1 && <Plain onClick={() => act(async () => { await call("delete", "/api/account/devices"); forget(); })}>Sign out everywhere</Plain>}
      <h2>Your data</h2>
      <YourData act={act} />
    </>
  );
}

function YourData({ act }: { act: Act }) {
  const [removing, setRemoving] = useState(false);
  const remove = () => act(async () => { setRemoving(false); await call("delete", "/api/account"); forget(); }, "Your account is deleted.");
  return (
    <>
      <div className="row"><a href="/api/account/data" download="my-data.json">Download my data</a>{!removing && <Plain onClick={() => setRemoving(true)}>Delete my account</Plain>}</div>
      {removing && (
        <section className="terms" aria-label="Delete my account">
          <p>This cannot be undone. Your past bookings will no longer be yours to open.</p>
          <div className="row"><Plain onClick={remove}>Yes, delete it</Plain><Plain onClick={() => setRemoving(false)}>Keep it</Plain></div>
        </section>
      )}
    </>
  );
}
