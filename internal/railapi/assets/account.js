// Signing in, and what an account can do: see its devices, download what we
// keep, and delete it.

import { $, h } from "./dom.js";
import { call, forget, moment, session, whoAmI } from "./api.js";

const page = $("page");
const asks = new URLSearchParams(location.search);

const PROBLEMS = {
  google: "Signing in with Google did not finish. Start again, or use an email code.",
  google_down: "Google sign-in is not working right now. Use an email code, or go on as a guest.",
  cancelled: "You stopped signing in. Nothing has changed.",
};

// back is the page of ours to return to, whatever the address bar says.
function back() {
  try {
    const url = new URL(asks.get("next") ?? "", location.origin);
    if (asks.has("next") && url.origin === location.origin) return url.pathname + url.search;
  } catch { /* not an address */ }
  return "/account";
}

let notice = asks.has("problem") ? PROBLEMS[asks.get("problem")] ?? "" : "";
let good = false; // whether the notice is good news
const say = (text, isGood = false) => { notice = text; good = isGood; };

const noticeLine = () => (notice ? h("p", { className: good ? "promise" : "error", role: good ? "status" : "alert" }, notice) : null);

// act runs one action, then draws the page again with what it had to say.
const act = (fn) => async (e) => {
  e.preventDefault();
  say("");
  for (const b of page.querySelectorAll("button")) b.disabled = true;
  try {
    await fn(e);
  } catch (err) {
    say(err.message);
  }
  await show();
};

const plain = (label, onclick) => h("button", { type: "button", className: "plain", onclick }, label);

// --- Signing in ---

let sent = null; // the email code that is on its way: { id, email }
let typed = ""; // an address, if sending failed

const emailForm = () => {
  const email = h("input", { type: "email", name: "email", autocomplete: "email", required: true, maxLength: 254, value: typed });
  return h("form", { className: "narrow", onsubmit: act(async () => {
    typed = email.value.trim();
    sent = { ...(await call("/auth/email", { method: "POST", body: { email: typed } })), email: typed };
  }) }, h("label", {}, "Email address", email), h("button", { className: "main" }, "Email me a code"));
};

const codeForm = () => {
  const code = h("input", { name: "code", inputMode: "numeric", autocomplete: "one-time-code", maxLength: 6, required: true });
  return [
    h("form", { className: "narrow", onsubmit: act(async () => {
      await call("/auth/email/verify", { method: "POST", body: { id: sent.id, code: code.value.trim() } });
      sent = null;
      if (back() !== "/account") location.replace(back());
    }) },
    h("p", {}, `If ${sent.email} is right, a code is on its way. It works for ten minutes.`),
    h("label", {}, "Six-digit code", code), h("button", { className: "main" }, "Sign in")),
    plain("Use another address", () => { sent = null; say(""); show(); }),
  ];
};

function signInPage(guest) {
  const google = session.ways.includes("google");
  const email = session.ways.includes("email");
  return [
    h("h1", {}, "Sign in"),
    noticeLine(),
    h("p", {}, "When a train is busy, people who signed in wait in front of guests.", guest ? " Your guest bookings come with you." : ""),
    google && !sent ? h("a", { className: "main", href: `/auth/google?next=${encodeURIComponent(back())}` }, "Continue with Google") : null,
    ...(!email ? [] : sent ? codeForm() : [h("h2", {}, google ? "Or with an email code" : "With an email code"), emailForm()]),
    google || email ? null : h("p", {}, "Signing in is not set up here. You can book as a guest."),
    h("h2", {}, guest ? "Your guest bookings" : "Or go on as a guest"),
    ...(guest ? guestPart() : [h("p", {}, "You need no account to book. ", h("a", { href: "/" }, "Find a train"))]),
    ...recoverPart(),
  ];
}

// --- Guests ---

let recovery = ""; // shown once

const guestPart = () => [
  h("p", {}, "They are kept in this browser. To open them somewhere else, sign in, or take a recovery code with you."),
  recovery ? h("p", {}, "Your code is ", h("code", { className: "pnr" }, recovery), ". Write it down: we show it once and it works once.")
    : plain("Make a recovery code", act(async () => { recovery = (await call("/api/account/recovery-code", { method: "POST" })).recovery_code; })),
  h("div", { className: "row" }, dataLink(), removeButton()),
  confirmRemoval(),
];

const recoverPart = () => {
  const code = h("input", { name: "recovery", required: true, autocomplete: "off", spellcheck: false });
  return [
    h("h2", {}, "Booked as a guest somewhere else?"),
    h("form", { className: "narrow", onsubmit: act(async () => {
      await call("/auth/recover", { method: "POST", body: { recovery_code: code.value } });
      recovery = "";
      say("Those bookings are here now, under My trips.", true);
    }) }, h("label", {}, "Recovery code", code), h("button", { className: "plain" }, "Open those bookings")),
  ];
};

// --- An account ---

const WAYS = { google: "Google", email: "a code by email" };

function accountPage(me) {
  const device = (d) => h("li", {},
    h("span", {}, h("b", {}, d.device), d.current ? " (this one)" : ""),
    h("span", {}, `Last used ${moment(d.seen_at)}`),
    plain("Sign out", act(() => (d.current ? leave() : call(`/api/account/devices/${d.id}`, { method: "DELETE" })))));
  return [
    h("h1", {}, me.display_name),
    noticeLine(),
    h("p", {}, me.email ? `${me.email}. ` : "", `You sign in with ${me.ways.map((w) => WAYS[w]).join(" or ")}.`),
    h("a", { className: "main", href: "/trips" }, "My trips"),
    h("h2", {}, "Where you are signed in"),
    h("ul", { className: "devices" }, me.devices.map(device)),
    me.devices.length > 1 ? plain("Sign out everywhere", act(async () => { await call("/api/account/devices", { method: "DELETE" }); forget(); })) : null,
    h("h2", {}, "Your data"),
    h("div", { className: "row" }, dataLink(), removeButton()),
    confirmRemoval(),
    ...recoverPart(),
  ];
}

async function leave() {
  await call("/auth/sign-out", { method: "POST" });
  forget();
}

const dataLink = () => h("a", { href: "/api/account/data", download: "my-data.json" }, "Download my data");

let removing = false;
const removeButton = () => (removing ? null : plain("Delete my account", () => { removing = true; show(); }));
const confirmRemoval = () => (!removing ? null : h("section", { className: "terms", ariaLabel: "Delete my account" },
  h("p", {}, "This cannot be undone. Your past bookings will no longer be yours to open."),
  h("div", { className: "row" },
    plain("Yes, delete it", act(async () => {
      removing = false;
      await call("/api/account", { method: "DELETE" });
      forget();
      say("Your account is deleted.", true);
    })),
    plain("Keep it", () => { removing = false; show(); }))));

async function show() {
  try {
    await whoAmI();
    const { account } = session;
    const parts = account?.account ? accountPage(await call("/api/account"))
      : signInPage(account !== null && (await call("/api/bookings")).bookings.length > 0);
    page.replaceChildren(...parts.filter(Boolean));
  } catch (e) {
    page.replaceChildren(h("h1", {}, "We are having trouble"), h("p", { className: "error" }, e.message),
      h("button", { type: "button", className: "main", onclick: show }, "Try again"));
  }
  if (sent) page.querySelector("input[name=code]")?.focus();
  else if (notice && !asks.has("problem")) page.focus();
}

show();
