// Reads {tickets, queue} and prints where the page puts each ticket.
import { readFileSync } from "node:fs";
import { fits, locate } from "../../../web/src/draw.ts";

const { tickets, queue } = JSON.parse(readFileSync(0, "utf8"));
const places = await Promise.all(tickets.map((t) => locate(t, queue)));
console.log(JSON.stringify({ places, fits: await fits(queue.seed, queue.fingerprint) }));
