// What every page of the site shares: the session, calls to the server, its
// clock, and how money and times are written.

export const saved = {
  get: (key, fallback) => JSON.parse(localStorage.getItem(`rail:${key}`) ?? "null") ?? fallback,
  set: (key, value) => localStorage.setItem(`rail:${key}`, JSON.stringify(value)),
  drop: (key) => localStorage.removeItem(`rail:${key}`),
};

// Who is here, as the server told us. The session itself is a cookie that no
// script can read.
export const session = { account: null, ways: [], onchange: () => {} };

export function signIn(account) {
  // A place in a queue belongs to one user, so it is of no use to another.
  if (account && saved.get("whose", account.user_id) !== account.user_id) forget(["ticket:", "print:", "code:"]);
  if (account) saved.set("whose", account.user_id);
  session.account = account;
  session.onchange();
}

// forget removes what this browser keeps: everything, or what starts so.
export function forget(starts = [""]) {
  for (const key of Object.keys(localStorage)) {
    if (starts.some((s) => key.startsWith(`rail:${s}`))) localStorage.removeItem(key);
  }
}

// whoAmI asks who the cookie belongs to. Older pages kept the session where any
// script could read it: that one is exchanged for a cookie and removed.
export async function whoAmI() {
  const old = saved.get("account", null);
  if (old) {
    await call("/auth/move", { method: "POST", body: { token: old.token } }).catch((e) => { if (e.code === "offline") throw e; });
    saved.drop("account");
  }
  const { user, ways } = await call("/auth/session");
  session.ways = ways;
  signIn(user);
}

export class Problem extends Error {
  constructor(code, detail, offer) {
    super(detail);
    this.code = code;
    this.offer = offer; // berths to pick instead
  }
}

let clockOffset = 0; // server clock minus ours
export const now = () => Date.now() + clockOffset;

// call sends the session, unless the answer is shared and a cache may give it.
export async function call(path, { method = "GET", body, headers = {}, shared = false } = {}) {
  if (body !== undefined) headers["Content-Type"] = "application/json";
  let res;
  try {
    res = await fetch(path, { method, headers, credentials: shared ? "omit" : "same-origin", body: body === undefined ? undefined : JSON.stringify(body), signal: AbortSignal.timeout(10_000) });
  } catch {
    throw new Problem("offline", "We could not reach the server. Your booking, if any, is safe.");
  }
  const date = Date.parse(res.headers.get("Date"));
  if (date) clockOffset = Math.abs(date - Date.now()) > 2000 ? date - Date.now() : 0;
  const reply = res.status === 204 ? null : await res.json().catch(() => null);
  if (res.ok) return reply;
  if (res.status === 401 && session.account && path.startsWith("/api/")) {
    signIn(null);
    throw new Problem("unauthorized", "You are signed out. Sign in on the Account page to go on.");
  }
  throw new Problem(reply?.code ?? "internal", reply?.detail ?? "Something went wrong. Try again.", reply?.offer);
}

const inIndia = (options) => {
  const format = new Intl.DateTimeFormat("en-IN", { timeZone: "Asia/Kolkata", hourCycle: "h23", ...options });
  return (at) => format.format(new Date(at));
};
export const time = inIndia({ hour: "2-digit", minute: "2-digit", second: "2-digit" });
export const shortTime = inIndia({ hour: "2-digit", minute: "2-digit" });
export const day = inIndia({ weekday: "short", day: "numeric", month: "short" });
export const moment = inIndia({ day: "numeric", month: "short", hour: "2-digit", minute: "2-digit" });

const money = new Intl.NumberFormat("en-IN", { style: "currency", currency: "INR", maximumFractionDigits: 0 });
export const rupees = (paise) => money.format(paise / 100);

export const clock = (ms) => {
  const s = Math.max(0, Math.ceil(ms / 1000));
  const two = (n) => String(n).padStart(2, "0");
  return s >= 3600 ? `${Math.floor(s / 3600)}:${two(Math.floor(s / 60) % 60)}:${two(s % 60)}` : `${Math.floor(s / 60)}:${two(s % 60)}`;
};

export const lasts = (from, to) => {
  const minutes = Math.round((Date.parse(to) - Date.parse(from)) / 60_000);
  return `${Math.floor(minutes / 60)} h ${minutes % 60} min`;
};

export const className = (cls) => ({ "3A": "Three-tier AC", SL: "Sleeper" })[cls];

export const refundWords = ({ state, amount_paise, reference }) => ({
  refunding: `${rupees(amount_paise)} is being refunded.`,
  refunded: `${rupees(amount_paise)} was refunded.`,
  refund_delayed: `Your refund needs our attention. ${rupees(amount_paise)} is still owed to you.`,
  review: `We received ${rupees(amount_paise)} and a person has to check it.`,
})[state] + ` Reference ${reference}.`;
