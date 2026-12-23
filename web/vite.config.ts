import { resolve } from "node:path";
import { lingui } from "@lingui/vite-plugin";
import tailwindcss from "@tailwindcss/vite";
import react from "@vitejs/plugin-react";
import { defineConfig } from "vite";

const hub = process.env.ALEX_HUB ?? "http://127.0.0.1:9740";

export default defineConfig({
  plugins: [react({ babel: { plugins: ["@lingui/babel-plugin-lingui-macro"] } }), lingui({ failOnMissing: true, failOnCompileError: true }), tailwindcss()],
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
