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
    { name: "域名", use: { entry: "domain" }, testMatch: /\/(chat|conversation|owner-words|feishu-access|groups|permission)\.spec/ },
    // The daily paths once more, in a library with 300 conversations and four devices. See seed.js.
    { name: "有量", use: { volume: true }, testMatch: /\/(chat|conversation|workspace|progress|projects)\.spec/,
      grep: /发送、追问、刷新后|中断长任务后|会话搜索、清空、分组|搜中文和版本号|运行中未挂事项的会话|已有对话转为项目事项/ },
  ],
  use: {
    viewport: { width: 1440, height: 900 },
    locale: "zh-CN",
    video: "on",
    trace: "retain-on-failure",
    screenshot: "only-on-failure",
  },
});
