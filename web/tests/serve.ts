// Serves two built sites without a server of ours: the pages, whose calls the
// tests answer, and the recorded rush.

import { createReadStream, existsSync } from "node:fs";
import { createServer } from "node:http";
import { extname, join, normalize, resolve } from "node:path";

const TYPES: Record<string, string> = { ".html": "text/html", ".js": "text/javascript", ".css": "text/css", ".svg": "image/svg+xml", ".json": "application/json" };

function serve(site: string, port: number) {
  const root = resolve(import.meta.dirname, site);
  if (!existsSync(join(root, "index.html"))) throw new Error(`${root} is empty: run npm run build and npm run site first`);
  createServer((req, res) => {
    const path = normalize(new URL(req.url!, "http://localhost").pathname);
    const type = TYPES[extname(path)];
    const file = join(root, type ? path : "index.html"); // every page is index.html, as on the real server
    if (!existsSync(file)) return res.writeHead(404).end();
    res.writeHead(200, { "Content-Type": type ?? "text/html" });
    createReadStream(file).pipe(res);
  }).listen(port, "127.0.0.1");
}

serve("../dist/app", 4173);
serve("../../_site", 4174);
