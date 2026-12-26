import { renameSync } from "node:fs";
import { resolve } from "node:path";
import react from "@vitejs/plugin-react";
import { defineConfig, type Plugin } from "vite";

const here = import.meta.dirname;

// "vite build" makes the pages that the Go binary carries. "vite build --mode
// recording" makes only the rush page, for a site without a server.
const site = resolve(here, "../_site");
const playsRecording: Plugin = {
  name: "plays-recording",
  apply: "build",
  transformIndexHtml(html) {
    const next = html.replace('data-source="live"', 'data-source="recording"');
    if (next === html) throw new Error("rush.html has no data-source to change");
    return next;
  },
  closeBundle: () => renameSync(resolve(site, "rush.html"), resolve(site, "index.html")),
};

export default defineConfig(({ mode }) => {
  const recording = mode === "recording";
  const input: Record<string, string> = { rush: resolve(here, "rush.html") };
  if (!recording) input.app = resolve(here, "index.html");
  return {
    plugins: [react(), ...(recording ? [playsRecording] : [])],
    publicDir: recording ? resolve(here, "../site") : false,
    base: recording ? "./" : "/",
    build: {
      outDir: recording ? site : resolve(here, "dist/app"),
      emptyOutDir: true,
      assetsInlineLimit: 0, // the content security policy allows no data: addresses
      rolldownOptions: { input },
    },
    server: { proxy: Object.fromEntries(["/api", "/auth", "/admin"].map((path) => [path, process.env.API ?? "http://localhost:8080"])) },
  };
});
