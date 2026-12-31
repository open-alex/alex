import { readdirSync, readFileSync } from "node:fs";
import { resolve } from "node:path";
import { lingui } from "@lingui/vite-plugin";
import tailwindcss from "@tailwindcss/vite";
import react from "@vitejs/plugin-react";
import { defineConfig, type Plugin, type Rollup } from "vite";

const hub = process.env.ALEX_HUB ?? "http://127.0.0.1:9740";

// What a PDF asks for by name while it is drawn: the characters of Chinese, Japanese and Korean
// fonts that it does not bring along, the fonts every reader has, and how scans are packed.
// They change with the library only, so its version is in their name and a browser may keep them.
const forPdf = (): Plugin => ({
  name: "for-pdf",
  apply: "build",
  generateBundle() {
    const { version } = JSON.parse(readFileSync(resolve(import.meta.dirname, "node_modules/pdfjs-dist/package.json"), "utf8")) as { version: string };
    for (const dir of ["cmaps", "standard_fonts", "wasm"]) {
      const from = resolve(import.meta.dirname, "node_modules/pdfjs-dist", dir);
      for (const name of readdirSync(from)) if (!/quickjs|fallback/.test(name)) this.emitFile({ type: "asset", fileName: `assets/pdf-${version}/${dir}/${name}`, source: readFileSync(resolve(from, name)) });
    }
  },
});

// A page waits for its words before it loads itself. Named in the page, the program is on its way meanwhile.
const early = (base: string): Plugin => ({
  name: "early",
  apply: "build",
  transformIndexHtml: {
    order: "post",
    handler(_, { bundle, chunk }) {
      const main = chunk!.dynamicImports.map((name) => bundle![name] as Rollup.OutputChunk).find((c) => c.name === "main")!;
      const link = (rel: string) => (name: string) => ({ tag: "link", attrs: { rel, crossorigin: true, href: base + name }, injectTo: "head" as const });
      return [main.fileName, ...main.imports.filter((name) => name !== chunk!.fileName)].map(link("modulepreload")).concat([...main.viteMetadata!.importedCss].map(link("stylesheet")));
    },
  },
});

export default defineConfig(({ mode }) => {
  const reader = mode === "review", base = reader ? "/review/" : "/";
  return {
    base,
    ...(reader ? { root: resolve(import.meta.dirname, "src/review") } : {}),
    plugins: [react({ babel: { plugins: ["@lingui/babel-plugin-lingui-macro"] } }), lingui({ failOnMissing: true, failOnCompileError: true }), early(base), ...(!reader ? [tailwindcss(), forPdf()] : [])],
    resolve: {
      alias: [
        { find: "@", replacement: resolve(import.meta.dirname, "./src") },
        // The module build of 6.0.0 breaks when it is minified again: it stops drawing once a program asks which modes there are.
        { find: /^@xterm\/xterm$/, replacement: resolve(import.meta.dirname, "./node_modules/@xterm/xterm/lib/xterm.js") },
      ],
    },
    server: {
      port: 5178,
      proxy: {
        "/api": { target: hub, changeOrigin: false },
        "/healthz": { target: hub, changeOrigin: false },
      },
    },
    build: {
      outDir: resolve(import.meta.dirname, "../internal/webui/dist", reader ? "review" : "."),
      emptyOutDir: true,
    },
  };
});
