import { readdirSync, readFileSync } from "node:fs";
import { resolve } from "node:path";
import { lingui } from "@lingui/vite-plugin";
import tailwindcss from "@tailwindcss/vite";
import react from "@vitejs/plugin-react";
import { defineConfig, type Plugin } from "vite";

const hub = process.env.ALEX_HUB ?? "http://127.0.0.1:9740";

// What a PDF asks for by name while it is drawn: the characters of Chinese, Japanese and Korean
// fonts that it does not bring along, the fonts every reader has, and how scans are packed.
const forPdf = (): Plugin => ({
  name: "for-pdf",
  apply: "build",
  generateBundle() {
    for (const dir of ["cmaps", "standard_fonts", "wasm"]) {
      const from = resolve(import.meta.dirname, "node_modules/pdfjs-dist", dir);
      for (const name of readdirSync(from)) if (!/quickjs|fallback/.test(name)) this.emitFile({ type: "asset", fileName: `pdf/${dir}/${name}`, source: readFileSync(resolve(from, name)) });
    }
  },
});

export default defineConfig({
  plugins: [react({ babel: { plugins: ["@lingui/babel-plugin-lingui-macro"] } }), lingui({ failOnMissing: true, failOnCompileError: true }), tailwindcss(), forPdf()],
  resolve: {
    alias: [{ find: "@", replacement: resolve(import.meta.dirname, "./src") }],
  },
  server: {
    port: 5178,
    proxy: {
      "/api": { target: hub, changeOrigin: false },
      "/healthz": { target: hub, changeOrigin: false },
    },
  },
  build: {
    outDir: resolve(import.meta.dirname, "../internal/webui/dist"),
    emptyOutDir: true,
  },
});
