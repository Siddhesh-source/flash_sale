// Who is here, as the server told us, and what this browser remembers. The
// session itself is a cookie that no script can read.

import { useSyncExternalStore } from "react";
import { call, Problem, type Account } from "./api.ts";

export const saved = {
  get: <T>(key: string, fallback: T): T => {
    try {
      return (JSON.parse(localStorage.getItem(`rail:${key}`) ?? "null") as T) ?? fallback;
    } catch {
      return fallback;
    }
  },
  set: (key: string, value: unknown) => localStorage.setItem(`rail:${key}`, JSON.stringify(value)),
  drop: (key: string) => localStorage.removeItem(`rail:${key}`),
};

// forget removes what this browser keeps: everything, or what starts so.
export function forget(starts = [""]) {
  for (const key of Object.keys(localStorage)) {
    if (starts.some((s) => key.startsWith(`rail:${s}`))) localStorage.removeItem(key);
  }
}

type Session = { asked: boolean; user: Account | null; ways: ("google" | "email")[]; problem: string };
let current: Session = { asked: false, user: null, ways: [], problem: "" };
const listeners = new Set<() => void>();
const change = (next: Partial<Session>) => {
  current = { ...current, ...next };
  for (const fn of listeners) fn();
};

export const session = () => current;
export const onSession = (fn: () => void) => {
  listeners.add(fn);
  return () => { listeners.delete(fn); };
};
export const useSession = () => useSyncExternalStore(onSession, session);

export function signIn(user: Account | null) {
  // A place in a queue belongs to one user, so it is of no use to another.
  if (user && saved.get("whose", user.user_id) !== user.user_id) forget(["ticket:", "print:", "code:"]);
  if (user) saved.set("whose", user.user_id);
  change({ user });
}

// whoAmI asks who the cookie belongs to. Older pages kept the session where any
// script could read it: that one is exchanged for a cookie and removed.
export async function whoAmI() {
  change({ problem: "" });
  try {
    const old = saved.get<{ token: string } | null>("account", null);
    if (old) {
      await call("post", "/auth/move", { body: { token: old.token } }).catch((e) => { if (e.code === "offline") throw e; });
      saved.drop("account");
    }
    const { user, ways } = await call("get", "/auth/session");
    change({ asked: true, ways });
    signIn(user);
  } catch (e) {
    change({ problem: e instanceof Problem ? e.message : "Something went wrong." });
  }
}
