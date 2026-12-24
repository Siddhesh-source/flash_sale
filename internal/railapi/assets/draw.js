// Works out a place in the queue from a ticket and the public status, as the
// server does. This file has no page code, so the tests run it as it is.

const unhex = (text) => Uint8Array.from(text.match(/../g) ?? [], (pair) => parseInt(pair, 16));
const unbase64 = (text) => Uint8Array.from(atob(text.replaceAll("-", "+").replaceAll("_", "/")), (c) => c.charCodeAt(0));

// locate returns waiting before opening, queued with how many are ahead, or due
// when it is time to ask the server for the turn. If the queue is not the one
// this ticket is for, only the server can tell, so that is due too.
export async function locate(ticket, queue) {
  const raw = unbase64(ticket);
  const fields = new DataView(raw.buffer);
  if (fields.getUint32(32) !== queue.epoch) return { state: "due" };
  if (!queue.seed) return { state: "waiting" };
  const [front] = queue.lanes;
  const lane = queue.lanes[raw[36]];
  const late = fields.getUint32(37);
  let place = lane.drawn + late - 1;
  if (!late) {
    const key = await crypto.subtle.importKey("raw", unhex(queue.seed), { name: "HMAC", hash: "SHA-256" }, false, ["sign"]);
    const mac = await crypto.subtle.sign("HMAC", key, raw.slice(0, 32));
    place = Number((new DataView(mac).getBigUint64(0) * BigInt(lane.drawn)) >> 64n);
  }
  if (place < lane.line) return { state: "due" };
  const before = raw[36] ? front.drawn + front.late - front.line : 0;
  return { state: "queued", ahead: place - lane.line + before };
}

// fits reports whether the seed is the one whose fingerprint was published.
export async function fits(seed, fingerprint) {
  const hash = new Uint8Array(await crypto.subtle.digest("SHA-256", unhex(seed)));
  return [...hash].map((b) => b.toString(16).padStart(2, "0")).join("") === fingerprint;
}
