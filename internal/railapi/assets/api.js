// What every page of the site shares: the session, calls to the server, its
// clock, and how money and times are written.

export const saved = {
  get: (key, fallback) => JSON.parse(localStorage.getItem(`rail:${key}`) ?? "null") ?? fallback,
  set: (key, value) => localStorage.setItem(`rail:${key}`, JSON.stringify(value)),
  drop: (key) => localStorage.removeItem(`rail:${key}`),
};

export const session = { account: saved.get("account", null), onchange: () => {} };

export function signIn(account) {
  session.account = account;
  saved.set("account", account);
  session.onchange();
}

export function signOut() {
  session.account = null;
  saved.drop("account");
  session.onchange();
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
  if (session.account && !shared) headers.Authorization = `Bearer ${session.account.token}`;
  if (body !== undefined) headers["Content-Type"] = "application/json";
  let res;
  try {
    res = await fetch(path, { method, headers, body: body === undefined ? undefined : JSON.stringify(body), signal: AbortSignal.timeout(10_000) });
  } catch {
    throw new Problem("offline", "We could not reach the server. Your booking, if any, is safe.");
  }
  const date = Date.parse(res.headers.get("Date"));
  if (date) clockOffset = Math.abs(date - Date.now()) > 2000 ? date - Date.now() : 0;
  const reply = res.status === 204 ? null : await res.json().catch(() => null);
  if (res.ok) return reply;
  if (res.status === 401 && session.account && path.startsWith("/api/")) {
    signOut();
    throw new Problem("unauthorized", "Your session ended. Use your recovery code to get back in.");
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
