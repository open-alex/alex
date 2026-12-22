import { defineConfig } from "@playwright/test";
import { resolve } from "node:path";

const results = resolve(process.env.UX_RESULTS || "../../.alex-test/ux");
export default defineConfig({
  outputDir: results + "/artifacts",
  forbidOnly: !!process.env.ALEX_UX_STRICT,
  reporter: [
    ["list"],
    ["html", { outputFolder: results + "/report", open: "never" }],
    ["./required.js", { results, strict: !!process.env.ALEX_UX_STRICT }],
  ],
  timeout: 25000,
  expect: { timeout: 7000 },
  workers: "33%", // each one also runs its own Hub and device
  projects: [
    { name: "本机" },
    // Specs join this list once they pass for an owner signed in through HTTPS.
    { name: "域名", use: { entry: "domain" }, testMatch: /\/(chat|conversation|owner-words|feishu-access)\.spec/ },
  ],
  use: {
    viewport: { width: 1440, height: 900 },
    locale: "zh-CN",
    video: "on",
    trace: "retain-on-failure",
    screenshot: "only-on-failure",
  },
});
