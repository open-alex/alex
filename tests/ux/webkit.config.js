import { readFileSync } from "node:fs";
import { defineConfig } from "@playwright/test";
import { resolve } from "node:path";

// Supplement the release suite with WebKit on the same binary. Use a separate
// evidence directory. These are WebKit viewports, not Safari or physical iOS.
// UX_BIN=/path/to/alex UX_RESULTS=/path/to/webkit ./node_modules/.bin/playwright test -c webkit.config.js
const results = resolve(process.env.UX_RESULTS || "../../.alex-test/webkit");
// The standalone runner freezes a real project-level inventory before
// launching WebKit. Reuse the same attempt and missing-ID audit as Chromium.
const inventory = process.env.ALEX_WEBKIT_CASES
  ? JSON.parse(readFileSync(process.env.ALEX_WEBKIT_CASES, "utf8"))
  : undefined;
export default defineConfig({
  outputDir: results + "/artifacts",
  reporter: [
    ["list"],
    ...(inventory ? [["./required.js", { results, strict: true, selected: inventory.files, retryIds: inventory.ids }]] : []),
    ["json", { outputFile: results + "/results.json" }],
    ["html", { outputFolder: results + "/report", open: "never" }],
  ],
  forbidOnly: true,
  workers: 2,
  retries: 0,
  timeout: 45000,
  expect: { timeout: 10000 },
  use: {
    browserName: "webkit",
    locale: "zh-CN",
    entry: "domain",
    viewport: { width: 1440, height: 900 },
    trace: "retain-on-failure",
    screenshot: "only-on-failure",
  },
  projects: [
    {
      name: "WebKit",
      testMatch: /\/(chat|reading|rereads|permission-receipt|task-session|work-flow|composer-hints|skin|settings|restart|task-pane|partial-table)\.spec\.js$/,
      grep: [
        /刷新前停止旧会话回读/,
        /Claude 同一对话三轮|Antigravity 未回报/,
        /发送、追问、刷新后同一对话|会话正文使用阅读栏全宽/,
        /从对话和任务详情回看两次真实执行|从主对话停止当前分工|手机一支失败后停止其余分工/,
        /主问题分开核查，回看两个分支|回看多次分工，四个分支/,
        /结论和待核对项优先，技术细节展开后再读|短表被截断或只写了一半/,
        /手机进行中补充会立即送达|手机区分下轮送达/,
        /浅深预设各自保存|高对比度和临界前景色下/,
        /侧栏进入设置，编辑称呼|手机更多、命令面板和深链接|从设置启用本机档案/,
      ],
    },
    ...[390, 320].map(width => ({
      name: "WebKit-" + width,
      testMatch: /\/words\.spec\.js$/,
      grep: /长回答写完后和刷新后都是全文/,
      use: { viewport: { width, height: 844 }, isMobile: true, hasTouch: true },
    })),
  ],
});
