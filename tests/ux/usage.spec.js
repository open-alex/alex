import { test, expect, capture, stopLearning } from "./fixture.js";
import { connect, pair } from "./device.js";
import { runBy, info } from "./home.js";

// What the owner reads about usage. The device below says what Claude Code and
// Antigravity say: totals of the whole conversation, again after every turn.
test.use({ entry: "domain" });
const spent = (page) => page.locator("[data-budget-spent]"), stopped = (page) => page.locator("[data-budget-stopped]");
/** 没停的时候上面没有那一条，预算那一行也不写暂停。 */
async function runs(page) {
  await expect(spent(page)).toBeVisible();
  await expect(stopped(page)).toHaveCount(0);
  await expect(spent(page)).not.toContainText("已暂停");
}
const button = (page, name) => page.getByRole("button", { name, exact: true });
const box = (page) => page.locator("main .composer-editor [role=textbox]:visible");
/** 资料里的「上下文」，摊开来看。 */
const usedBy = async (page) => {
  const side = await info(page), part = side.getByRole("button", { name: /^上下文/ });
  if ((await part.getAttribute("aria-expanded")) !== "true") await part.click();
  return part.locator("..");
};

const foot = async (page, total, cached, cost) => {
  const part = await usedBy(page);
  for (const words of [total, cached, cost]) await expect(part).toContainText(words);
};

let office, answers;
test.beforeEach(async ({ site, request }) => {
  answers = {};
  office = await connect(site.hub, "office", await pair(request, "office"), {
    answers,
    harnesses: [{ Harness: "cc", Status: "ready" }, { Harness: "agy", Status: "ready" }],
  });
});
test.afterEach(() => office?.leave());

async function startTurn(page, text) {
  await box(page).fill(text);
  await button(page, "发送消息").click();
  return office.turn();
}

async function turn(page, text, ...reports) {
  await finishTurn(page, await startTurn(page, text), text, ...reports);
}

async function finishTurn(page, turn, text, ...reports) {
  for (const used of reports) office.report(turn, "usage.reported", used);
  office.report(turn, "assistant.message", { text: "答完：" + text });
  office.report(turn, "session.completed", {});
  await expect(page.getByText("答完：" + text)).toBeVisible();
}

async function widths(page, name, part) {
  for (const width of [390, 1066, 1440]) {
    await page.setViewportSize({ width, height: 860 });
    await part?.scrollIntoViewIfNeeded();
    await page.evaluate(() => Promise.all(document.getAnimations().filter((a) => a.timeline === document.timeline && a.effect.getTiming().iterations < Infinity).map((a) => a.finished.catch(() => {}))));
    await capture(page, name + "-" + width);
  }
}

test("对话底部每一轮只算一次，换了执行器两家都在；上下文写清用了多少和上限，没报就不显示", async ({ page }) => {
  await page.goto("/c");
  await runBy(page, { on: "office", by: "Claude Code" });
  // The last two turns of a conversation recorded with Claude 2.1.354 on 2026-12-23.
  const claude = { model: "claude-opus-5-6", prefix_reused: true, context_window: 1_000_000 };
  await turn(page, "看一下 README", { ...claude, input_tokens: 2, cached_tokens: 27_139, cache_write: 1081, output_tokens: 4, cost_usd: 0.09555, context_tokens: 28_222 });
  await turn(page, "再看一遍", { ...claude, input_tokens: 8, cached_tokens: 85_526, cache_write: 547, output_tokens: 114, cost_usd: 0.1177022, context_tokens: 28_769 });
  let context = await usedBy(page);
  for (const words of ["用了 3%", "已用 28.8K，上限 1.00M", "114.4K", "99%", "$0.12"]) await expect(context).toContainText(words);
  await expect(context).not.toContainText("压缩");
  await widths(page, "context");
  await page.keyboard.press("Escape");

  await runBy(page, { on: "office", by: "Antigravity" });
  await turn(page, "换个执行器看", { input_tokens: 2000, output_tokens: 100 });
  await turn(page, "再看最后一段", { input_tokens: 2500, cached_tokens: 1500, output_tokens: 200 });
  context = await usedBy(page);
  for (const words of ["118.6K", "97%", "$0.12", "费用已报 2/4 条"]) await expect(context).toContainText(words);
  await expect(context, "没报上限的不写用了几成").not.toContainText("上限");
  await widths(page, "both");
});

test("预算按真花掉的停，恢复后再花满一份才停；用量先看输入输出和缓存，累计变小过会写明", async ({ page, request }) => {
  test.setTimeout(60_000);
  // One independent, priced title. The conversation reports cumulative
  // totals, so its first three reports are worth 30 cents, not 60.
  const titles = [];
  answers["hub.ask_once"] = (q) => {
    titles.push(q);
    return { text: JSON.stringify({ title: "多轮费用核对" }), input_tokens: 20, output_tokens: 5, cost_usd: 0.02 };
  };
  const tier = await request.put("/api/v1/tiers/fast", { data: {
    candidates: [{ harness: "cc", model: "title-test", allowed_node_ids: ["office"] }],
  } });
  expect(tier.ok(), await tier.text()).toBeTruthy();
  await stopLearning(request);
  await page.goto("/health?view=use");
  await button(page, "改上限").click();
  const dialog = page.getByRole("dialog", { name: "每日预算" });
  await expect(dialog).toContainText(/Codex 和 Antigravity 不报价格/); // so nobody counts on the limit there
  await dialog.getByLabel("每日费用上限（美元）").fill("0.35");
  await button(dialog, "保存").click();
  await expect(spent(page)).toContainText("今天 — / $0.35");
  await expect(page.getByText(/变小过/)).toHaveCount(0);

  await page.goto("/c");
  await runBy(page, { on: "office", by: "Claude Code" });
  const said = (cost_usd) => ({ input_tokens: 10, cached_tokens: 90, output_tokens: 5, cost_usd, prefix_reused: true });
  // Let the initial title land before the reply, or the end of the turn
  // can independently ask for a second title.
  const first = await startTurn(page, "第一遍");
  await expect.poll(async () => (await (await request.get("/api/v1/threads/" + first.thread_id)).json()).thread.Title).toBe("多轮费用核对");
  await finishTurn(page, first, "第一遍", said(0.1));
  expect(titles).toMatchObject([{ harness: "cc", model: "title-test" }]);
  await turn(page, "第二遍", said(0.2));
  await turn(page, "第三遍", said(0.3));
  const here = page.url();
  await page.goto("/health?view=use");
  const report = await (await request.get("/api/v1/telemetry/usage?range=7d")).json();
  expect(report.by_work.find(r => r.key === first.thread_id).cost_usd).toBeCloseTo(0.30, 6);
  expect(report.by_work.find(r => r.key === "thread-title")).toMatchObject({ cost_usd: 0.02, runs: 1 });
  await expect(spent(page)).toContainText("今天 $0.3200 / $0.35");
  await runs(page);

  await page.goto(here);
  // 34 cents alone would not pause. With the title it crosses the limit.
  await turn(page, "第四遍", said(0.34));
  await page.goto("/health?view=use");
  await expect(spent(page)).toContainText("今天 $0.3600 / $0.35");
  await expect(stopped(page)).toContainText("已自动暂停");
  await button(page, "恢复自动派发").click();
  await runs(page);

  await page.goto(here);
  await turn(page, "第五遍", said(0.05));
  await page.goto("/health?view=use");
  await runs(page);
  await expect(spent(page)).toContainText("今天 $0.4100 / $0.35");
  const fell = page.getByText("Claude Code 报的累计用量变小过 1 次，已从能对上的那次接着算。经常出现时，这里的数可能不准。");
  await expect(fell).toBeVisible();
  expect((await page.locator("[data-totals] dt").allTextContents()).slice(0, 4)).toEqual(["输入", "输出", "费用", "结果"]);
  await expect(page.locator("[data-totals] dl > div").first()).toContainText("缓存命中");
  await expect(page.locator("[data-totals] dl > div").nth(1)).toContainText("条用量记录");
  await widths(page, "usage");
  await widths(page, "fell", fell);

  // After resuming, only the next 35 cents count towards a second pause.
  for (const [text, cost, total, paused] of [["第六遍", 0.34, "0.7000", false], ["第七遍", 0.36, "0.7200", true]]) {
    await page.goto(here);
    await turn(page, text, said(cost));
    await page.goto("/health?view=use");
    await expect(spent(page)).toContainText(`今天 $${total} / $0.35`);
    if (paused) await expect(stopped(page)).toContainText("已自动暂停"); else await runs(page);
  }
  expect(titles).toHaveLength(1);
});

// 左栏的用量每一页都挂着，报表读一次要把记录全加一遍。一轮里会报很多次用量，
// 不能报一次就读一次。
test("一轮里连着报用量，左栏不跟着重读；它的数在下次读的时候对上", async ({ page }) => {
  await page.goto("/c");
  await runBy(page, { on: "office", by: "Claude Code" });
  const turn = await startTurn(page, "看一下用量");
  await expect(page.locator(".sb-dock .hm-usage")).toBeVisible();
  await page.waitForTimeout(2500); // 开头的几次变化先读完

  const reads = [];
  page.on("request", (r) => r.method() === "GET" && /^\/api\/v1\/(telemetry|status)/.test(new URL(r.url()).pathname) && reads.push(new URL(r.url()).pathname));
  for (let n = 1; n <= 6; n++) {
    office.report(turn, "usage.reported", { model: "claude-opus-4-6", input_tokens: 10 * n, output_tokens: n });
    await page.waitForTimeout(500);
  }
  expect(reads.length, "最多碰上一次定时读：" + reads).toBeLessThan(2);

  await finishTurn(page, turn, "看一下用量");
  await page.reload();
  await page.locator(".sb-dock .hm-usage").click();
  await expect(page.getByRole("dialog", { name: "近 24 小时用量" })).toContainText("231 · 6 条记录");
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
    await runBy(page, { on: "local", by: "Claude Code" });
    await say("看一下 README");
    await expect(page.getByText("第 1 轮答完")).toBeVisible();
    await foot(page, "26.7K", "55%", "$0.06");
    await say("再看一遍");
    // 右栏也写着执行器最近说的那句，这里只看对话里的。
    await expect(page.getByRole("region", { name: "对话记录" }).getByText("看到一半")).toBeVisible();
    await button(page, "停止执行").click();
    await expect(page.locator("[data-system-notice]")).toHaveText("已停止。");
    await foot(page, "53.7K", "77%", "$0.07");
    await say("只看第一段");
    await expect(page.getByText("第 3 轮答完")).toBeVisible();
    await foot(page, "81.0K", "84%", "$0.08");
    await widths(page, "stopped");
  });
});
