// How money, times and names are written.

import type { Payment, RunClass } from "./api.ts";

const inIndia = (options: Intl.DateTimeFormatOptions) => {
  const format = new Intl.DateTimeFormat("en-IN", { timeZone: "Asia/Kolkata", hourCycle: "h23", ...options });
  return (at: string | number) => format.format(new Date(at));
};
export const time = inIndia({ hour: "2-digit", minute: "2-digit", second: "2-digit" });
export const shortTime = inIndia({ hour: "2-digit", minute: "2-digit" });
export const day = inIndia({ weekday: "short", day: "numeric", month: "short" });
export const moment = inIndia({ day: "numeric", month: "short", hour: "2-digit", minute: "2-digit" });

const DAY = 24 * 60 * 60 * 1000;
// dateIn writes the day of a moment in India as 2027-01-31, some days later if asked.
export const dateIn = (at: string | number, later = 0) => new Date(new Date(at).getTime() + later * DAY + 5.5 * 60 * 60 * 1000).toISOString().slice(0, 10);
export const dayOf = (date: string) => day(`${date}T12:00:00+05:30`);

const money = new Intl.NumberFormat("en-IN", { style: "currency", currency: "INR", maximumFractionDigits: 0 });
export const rupees = (paise = 0) => money.format(paise / 100);
export const number = (n: number) => n.toLocaleString("en-IN");
export const some = (n: number, one: string, many: string) => `${number(n)} ${n === 1 ? one : many}`;

export const clock = (ms: number) => {
  const s = Math.max(0, Math.ceil(ms / 1000));
  const two = (n: number) => String(n).padStart(2, "0");
  return s >= 3600 ? `${Math.floor(s / 3600)}:${two(Math.floor(s / 60) % 60)}:${two(s % 60)}` : `${Math.floor(s / 60)}:${two(s % 60)}`;
};

export const lasts = (from: string, to: string) => {
  const minutes = Math.round((Date.parse(to) - Date.parse(from)) / 60_000);
  return `${Math.floor(minutes / 60)} h ${minutes % 60} min`;
};

export const className = (cls: RunClass) => ({ "3A": "Three-tier AC", SL: "Sleeper" })[cls];
export const shortClass = (cls: RunClass) => ({ "3A": "3A", SL: "Sleeper" })[cls];

export const refundWords = ({ state, amount_paise, reference }: Payment) => {
  const words: Partial<Record<Payment["state"], string>> = {
    refunding: `${rupees(amount_paise)} is being refunded.`,
    refunded: `${rupees(amount_paise)} was refunded.`,
    refund_delayed: `Your refund needs our attention. ${rupees(amount_paise)} is still owed to you.`,
    review: `We received ${rupees(amount_paise)} and a person has to check it.`,
  };
  return `${words[state] ?? ""}${words[state] && reference ? ` Reference ${reference}.` : ""}`;
};
