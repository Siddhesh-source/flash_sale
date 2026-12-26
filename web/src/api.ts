// Calls to the server. Paths, parameters and answers are typed by schema.d.ts,
// which is generated from api/rail.yaml, so a change there that breaks a page
// does not compile.

import type { components, paths } from "./schema.d.ts";
import { session, signIn } from "./session.ts";

type Schemas = components["schemas"];
export type Account = Schemas["Account"];
export type Booking = Schemas["Booking"];
export type Payment = Schemas["Payment"];
export type Passenger = Schemas["Passenger"];
export type Profile = Schemas["Profile"];
export type Quote = Schemas["Quote"];
export type Run = Schemas["Run"];
export type Station = Run["stations"][number];
export type RunClass = Run["class"];
export type Status = Schemas["Status"];
export type Ticket = Schemas["Ticket"] & { payment: Payment }; // always there, which allOf cannot say here
export type Train = Schemas["Trains"]["trains"][number];
export type Availability = Schemas["Availability"];
export type Opening = Schemas["Opening"];
export type News = Schemas["Notification"];
export type Code = Schemas["Problem"]["code"] | "offline";

type Method = "get" | "post" | "put" | "delete";
type Json<T> = T extends { content: { "application/json": infer B } } ? B : null;
type Good<R> = R extends { 200: infer A } ? Json<A> : R extends { 201: infer A } ? Json<A> : R extends { 202: infer A } ? Json<A> : null;
type Part<T, K extends string> = T extends { parameters: { [_ in K]: infer V } } ? V : unknown;
type Operation<P extends keyof paths, M extends Method> = paths[P][M];
type BodyOf<O> = O extends { requestBody?: infer B } ? Json<NonNullable<B>> : null;
type Options<P extends keyof paths, M extends Method> = {
  path?: Part<paths[P], "path"> & Part<Operation<P, M>, "path">;
  query?: Part<Operation<P, M>, "query">;
  headers?: Record<string, string>;
  body?: BodyOf<Operation<P, M>>;
  shared?: boolean; // the answer is the same for everyone, so a cache may give it
};

export class Problem extends Error {
  code: Code;
  offer: string[] | undefined; // berths to pick instead

  constructor(code: Code, detail: string, offer?: string[]) {
    super(detail);
    this.code = code;
    this.offer = offer;
  }
}

let clockOffset = 0; // server clock minus ours
export const now = () => Date.now() + clockOffset;

export async function call<P extends keyof paths, M extends Method>(method: M, path: P, options: Options<P, M> = {}): Promise<Good<NonNullable<Operation<P, M>> extends { responses: infer R } ? R : never>> {
  const values = (options.path ?? {}) as Record<string, string>;
  const asks = new URLSearchParams(Object.entries(options.query ?? {}).map(([k, v]) => [k, String(v)]));
  const address = path.replace(/\{(\w+)\}/g, (_, name: string) => encodeURIComponent(values[name]!)) + (asks.size ? `?${asks}` : "");
  const headers: Record<string, string> = { ...options.headers };
  if (options.body !== undefined) headers["Content-Type"] = "application/json";
  let res: Response;
  try {
    res = await fetch(address, { method: method.toUpperCase(), headers, credentials: options.shared ? "omit" : "same-origin",
      body: options.body === undefined ? undefined : JSON.stringify(options.body), signal: AbortSignal.timeout(10_000) });
  } catch {
    throw new Problem("offline", "We could not reach the server. Your booking, if any, is safe.");
  }
  const date = Date.parse(res.headers.get("Date") ?? "");
  if (date) clockOffset = Math.abs(date - Date.now()) > 2000 ? date - Date.now() : 0;
  const reply = res.status === 204 ? null : await res.json().catch(() => null);
  if (res.ok) return reply;
  if (res.status === 401 && session().user && path.startsWith("/api/")) {
    signIn(null);
    throw new Problem("unauthorized", "You are signed out. Sign in on the Account page to go on.");
  }
  throw new Problem(reply?.code ?? "internal", reply?.detail ?? "Something went wrong. Try again.", reply?.offer);
}

// asProblem gives any failure words for a person.
export function asProblem(e: unknown): Problem {
  if (e instanceof Problem) return e;
  console.error(e);
  return new Problem("internal", "Something went wrong. Try again.");
}
