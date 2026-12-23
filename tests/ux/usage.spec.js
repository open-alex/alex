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

async function runBy(page, executor) {
  await page.locator("[data-model-node-trigger]").click();
  for (const [name, value] of [["覆盖设备", "office"], ["覆盖执行器", executor]]) {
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
  await turn(page, "看一下 README", { input_tokens: 1000, cached_tokens: 9000, output_tokens: 500, cost_usd: 0.1, context_tokens: 10_000, context_window: 200_000 });
  await turn(page, "再看一遍", { input_tokens: 1000, cached_tokens: 19_000, output_tokens: 500, cost_usd: 0.25, context_tokens: 20_000, context_window: 200_000 });
  await expect(foot(page)).toHaveText("31.0K tok·缓存 93%·估 $0.25");
  await page.locator("[data-context-ring] button").click();
  const context = page.locator("[data-context-popover]");
  await expect(context).toContainText("已用 20.0K，上限 200.0K（10%）");
  await expect(context).not.toContainText("压缩");
  await widths(page, "context");
  await page.keyboard.press("Escape");

  await runBy(page, "Antigravity");
  await turn(page, "换个执行器看", { input_tokens: 2000, output_tokens: 100 });
  await turn(page, "再看最后一段", { input_tokens: 2500, cached_tokens: 1500, output_tokens: 200 });
  await expect(foot(page)).toHaveText("35.2K tok·缓存 87%·估 $0.25");
  await expect(page.locator("[data-context-ring]")).toHaveCount(0);
  await widths(page, "both");
});

test("预算按真花掉的停，恢复后再花满一份才停；用量页先看 token 和缓存，累计变小过会写明", async ({ page }) => {
  await page.goto("/telemetry");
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
  const fell = page.getByText("Claude Code 报的累计用量变小过 1 次，已从那里重新算起。经常出现时，这里的数可能不准。");
  await expect(fell).toBeVisible();
  const order = await page.getByText(/^(总计 Token|输入缓存命中率|用量记录|预估费用)$/).allTextContents();
  expect(order).toEqual(["总计 Token", "输入缓存命中率", "用量记录", "预估费用"]);
  await widths(page, "usage");
  await widths(page, "fell", fell);
});
