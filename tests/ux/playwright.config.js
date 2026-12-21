import { defineConfig } from "@playwright/test";
import { resolve } from "node:path";

const results = resolve(process.env.UX_RESULTS || "../../.alex-test/ux");
export default defineConfig({
  outputDir: results + "/artifacts",
  forbidOnly: !!process.env.ALEX_UX_STRICT,
  reporter: [
    ["list"],
    ["html", { outputFolder: results + "/report", open: "never" }],
    ...(process.env.ALEX_UX_STRICT ? [["./required.js", { results }]] : []),
  ],
  timeout: 25000,
  expect: { timeout: 7000 },
  workers: 2,
  use: {
    viewport: { width: 1440, height: 900 },
    locale: "zh-CN",
    video: "on",
    trace: "retain-on-failure",
    screenshot: "only-on-failure",
  },
});
