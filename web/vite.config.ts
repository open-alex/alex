import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";
import tailwindcss from "@tailwindcss/vite";
import path from "node:path";

export default defineConfig({
  plugins: [react(), tailwindcss()],
  build: {
    outDir: path.resolve(__dirname, "../internal/server/webui/dist"),
    emptyOutDir: true,
    sourcemap: false,
    rollupOptions: {
      output: {
        manualChunks: {
          "react-vendor": ["react", "react-dom"],
          icons: ["lucide-react"],
        },
      },
    },
  },
  server: {
    port: 5173,
    proxy: {
      "/api": "http://127.0.0.1:9740",
      "/p": "http://127.0.0.1:9740",
      "/mcp": "http://127.0.0.1:9740",
      "/healthz": "http://127.0.0.1:9740",
      "/metrics": "http://127.0.0.1:9740",
    },
  },
});
