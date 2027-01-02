import { defineConfig } from "@playwright/test";
import { resolve } from "node:path";

const selected = process.env.ALEX_UX_STRICT === "selected" ? (process.env.ALEX_UX_FILES || "").split(/\s+/).filter(Boolean) : undefined;
const retryIds = selected && process.env.ALEX_UX_RETRY_IDS ? JSON.parse(process.env.ALEX_UX_RETRY_IDS) : undefined;
const results = resolve(process.env.UX_RESULTS || "../../.alex-test/ux");
// UX_SHARD=1/2 runs one half, for two computers at the same time. A half proves nothing by
// itself: merge-reports puts them together and hands all of them to required.js.
const [part, parts] = (process.env.UX_SHARD || "").split("/").map(Number);
// 快速上线复跑没过的用例时用，GitHub 的机器小，一直用：机器忙时多等一会儿，分清是忙还是坏了。
const patient = process.env.ALEX_UX_PATIENT ? 3 : 1;
// A focused first run keeps only the picture of a failure. What failed is recorded when it runs again.
const record = process.env.ALEX_UX_RECORD !== "0";
export default defineConfig({
  outputDir: results + "/artifacts",
  globalSetup: process.env.ALEX_UX_STRICT === "1" || selected ? ["./browser-health.js", "./go-seed.js"] : undefined,
  forbidOnly: !!process.env.ALEX_UX_STRICT,
  shard: parts ? { current: part, total: parts } : null,
  reporter: parts ? [["list"], ["blob", { outputDir: results + "/blob" }]] : [
    ["list"],
    ["html", { outputFolder: results + "/report", open: "never" }],
    ["./required.js", { results, strict: !!process.env.ALEX_UX_STRICT, selected, retryIds, early: true }],
  ],
  timeout: 25000 * patient,
  expect: { timeout: 7000 * patient },
  workers: "33%", // each one also runs its own Hub and device
  projects: [
    { name: "本机" },
    // Specs join this list once they pass for an owner signed in through HTTPS.
    { name: "域名", use: { entry: "domain" }, testMatch: /\/(chat|conversation|owner-words|feishu-access|groups|permission)\.spec/ },
    // The daily paths once more, in a library with 300 conversations and four devices. See seed.js.
    { name: "有量", use: { volume: true }, testMatch: /\/(chat|conversation|workspace|progress|projects)\.spec/,
      grep: /发送、追问、刷新后|中断长任务后|会话搜索、清空、分组|搜中文和版本号|运行中未挂事项的会话|已有对话转为项目事项/ },
  ],
  use: {
    viewport: { width: 1440, height: 900 },
    locale: "zh-CN",
    video: record ? "on" : "off",
    trace: record ? "retain-on-failure" : "off",
    screenshot: "only-on-failure",
    // The domain in the tests has signed for itself. ignoreHTTPSErrors has only pages accept that: a
    // download that finds no connection open makes its own, and was then "canceled".
    launchOptions: { args: ["--ignore-certificate-errors"] },
  },
});
