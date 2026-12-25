import { test, expect, capture } from "./fixture.js";
import { connect, pair } from "./device.js";

// What the owner reads about usage. The device below says what Claude Code and
// Antigravity say: totals of the whole conversation, again after every turn.
test.use({ entry: "domain" });
const button = (page, name) => page.getByRole("button", { name, exact: true });
const box = (page) => page.locator("main textarea:visible");
const foot = (page) => page.getByTitle("查看可观测", { exact: true });

let office;
test.beforeEach(async ({ site, request }) => {
  office = await connect(site.hub, "office", await pair(request, "office"), {
    harnesses: [{ Harness: "cc", Status: "ready" }, { Harness: "agy", Status: "ready" }],
  });
});
test.afterEach(() => office?.leave());

async function runBy(page, executor, device = "office") {
  await page.locator("[data-model-node-trigger]").click();
  for (const [name, value] of [["覆盖设备", device], ["覆盖执行器", executor]]) {
    await page.getByRole("combobox", { name }).click();
    await page.getByRole("option", { name: value, exact: true }).click();
  }
  await page.keyboard.press("Escape");
}

async function turn(page, text, ...reports) {
  await box(page).fill(text);
  await button(page, "发送消息").click();
  const turn = await office.turn();
  for (const used of reports) office.report(turn, "usage.reported", used);
  office.report(turn, "assistant.message", { text: "答完：" + text });
  office.report(turn, "session.completed", {});
  await expect(page.getByText("答完：" + text)).toBeVisible();
}

async function widths(page, name, part) {
  for (const width of [390, 1066, 1440]) {
    await page.setViewportSize({ width, height: 860 });
    await part?.scrollIntoViewIfNeeded();
    await page.evaluate(() => Promise.all(document.getAnimations().filter((a) => a.effect.getTiming().iterations < Infinity).map((a) => a.finished.catch(() => {}))));
    await capture(page, name + "-" + width);
  }
}

test("对话底部每一轮只算一次，换了执行器两家都在；上下文写清用了多少和上限，没报就不显示", async ({ page }) => {
  await page.goto("/c");
  await runBy(page, "Claude Code");
  // The last two turns of a conversation recorded with Claude 2.1.354 on 2026-12-23.
  const claude = { model: "claude-opus-5-6", prefix_reused: true, context_window: 1_000_000 };
  await turn(page, "看一下 README", { ...claude, input_tokens: 2, cached_tokens: 27_139, cache_write: 1081, output_tokens: 4, cost_usd: 0.09555, context_tokens: 28_222 });
  await turn(page, "再看一遍", { ...claude, input_tokens: 8, cached_tokens: 85_526, cache_write: 547, output_tokens: 114, cost_usd: 0.1177022, context_tokens: 28_769 });
  await expect(foot(page)).toHaveText("114.4K tok·缓存 99%·估 $0.12");
  await page.locator("[data-context-ring] button").click();
  const context = page.locator("[data-context-popover]");
  await expect(context).toContainText("已用 28.8K，上限 1.00M（3%）");
  await expect(context).not.toContainText("压缩");
  await widths(page, "context");
  await page.keyboard.press("Escape");

  await runBy(page, "Antigravity");
  await turn(page, "换个执行器看", { input_tokens: 2000, output_tokens: 100 });
  await turn(page, "再看最后一段", { input_tokens: 2500, cached_tokens: 1500, output_tokens: 200 });
  await expect(foot(page)).toHaveText("118.6K tok·缓存 97%·估 $0.12");
  await expect(page.locator("[data-context-ring]")).toHaveCount(0);
  await widths(page, "both");
});

test("预算按真花掉的停，恢复后再花满一份才停；用量页先看 token 和缓存，累计变小过会写明", async ({ page }) => {
  test.setTimeout(60_000); // five turns, and to and fro between them
  await page.goto("/telemetry");
  await expect(page.getByText(/Codex 和 Antigravity 不报价格/)).toBeVisible(); // so nobody counts on the limit there
  await button(page, "调整上限").click();
  await page.getByLabel("每日费用上限").fill("0.35");
  await button(page, "保存上限").click();
  await expect(page.getByText("$0.0000 / $0.35")).toBeVisible();
  await expect(page.getByText(/变小过/)).toHaveCount(0);

  await page.goto("/c");
  await runBy(page, "Claude Code");
  const said = (cost_usd) => ({ input_tokens: 10, cached_tokens: 90, output_tokens: 5, cost_usd, prefix_reused: true });
  await turn(page, "第一遍", said(0.1));
  await turn(page, "第二遍", said(0.2));
  await turn(page, "第三遍", said(0.3));
  const here = page.url();
  await page.goto("/telemetry");
  await expect(page.getByText("$0.3000 / $0.35")).toBeVisible();
  await expect(page.getByText("护栏正常")).toBeVisible();

  await page.goto(here);
  await turn(page, "第四遍", said(0.4));
  await page.goto("/telemetry");
  await expect(page.getByText("已自动暂停")).toBeVisible();
  await button(page, "恢复自动派发").click();
  await expect(page.getByText("护栏正常")).toBeVisible();

  await page.goto(here);
  await turn(page, "第五遍", said(0.05));
  await page.goto("/telemetry");
  await expect(page.getByText("护栏正常")).toBeVisible();
  await expect(page.getByText("$0.4500 / $0.35")).toBeVisible();
  const fell = page.getByText("Claude Code 报的累计用量变小过 1 次，已从能对上的那次接着算。经常出现时，这里的数可能不准。");
  await expect(fell).toBeVisible();
  const order = await page.getByText(/^(总计 Token|输入缓存命中率|用量记录|预估费用)$/).allTextContents();
  expect(order).toEqual(["总计 Token", "输入缓存命中率", "用量记录", "预估费用"]);
  await widths(page, "usage");
  await widths(page, "fell", fell);
});

// What Claude 2.1.354 said about three turns on 2026-12-23, the second of them
// stopped: like the real one, this program closes that turn only when it is told to.
const claude = `#!${process.execPath}
if (process.argv.includes("--version")) process.exit(0);
if (process.argv.includes("--no-session-persistence")) { console.log(JSON.stringify({ type: "result", result: "" })); process.exit(0); } // what to call the conversation is no turn of it
const fs = require("node:fs");
const line = (v) => console.log(JSON.stringify(v));
fs.appendFileSync(__filename + ".turns", ".");
const n = fs.statSync(__filename + ".turns").size;
const [input_tokens, cache_read_input_tokens, cache_creation_input_tokens, output_tokens, total_cost_usd] =
  [[2, 14552, 12108, 12, 0.0636984], [4, 26660, 99, 234, 0.0742214], [4, 26759, 380, 157, 0.0846292]][n - 1];
const usage = { input_tokens, cache_read_input_tokens, cache_creation_input_tokens, output_tokens };
line({ type: "system", subtype: "init", session_id: "native" });
if (n === 2) {
  process.on("SIGINT", () => {
    line({ type: "result", subtype: "error_during_execution", is_error: true, terminal_reason: "aborted_tools", total_cost_usd, usage });
    process.exit(1);
  });
  line({ type: "assistant", message: { content: [{ type: "text", text: "看到一半" }] } });
  setTimeout(() => {}, 60_000);
} else line({ type: "result", subtype: "success", is_error: false, terminal_reason: "completed", result: "第 " + n + " 轮答完", total_cost_usd, usage });
`;

test.describe("本机的 Claude", () => {
  test.use({ claude });
  test("停掉的一轮用了多少也算，接着聊不会重复算", async ({ page }) => {
    const say = async (text) => {
      await box(page).fill(text);
      await button(page, "发送消息").click();
    };
    await page.goto("/c");
    await runBy(page, "Claude Code", "local");
    await say("看一下 README");
    await expect(page.getByText("第 1 轮答完")).toBeVisible();
    await expect(foot(page)).toHaveText("26.7K tok·缓存 55%·估 $0.06");
    await say("再看一遍");
    await expect(page.getByText("看到一半")).toBeVisible();
    await button(page, "停止执行").click();
    await expect(page.locator("[data-system-notice]")).toHaveText("已停止。");
    await expect(foot(page)).toHaveText("53.7K tok·缓存 77%·估 $0.07");
    await say("只看第一段");
    await expect(page.getByText("第 3 轮答完")).toBeVisible();
    await expect(foot(page)).toHaveText("81.0K tok·缓存 84%·估 $0.08");
    await widths(page, "stopped");
  });
});
