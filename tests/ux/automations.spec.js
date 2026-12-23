import { DatabaseSync } from "node:sqlite";
import { join } from "node:path";
import { test, expect, capture } from "./fixture.js";

const button = (p, name) => p.getByRole("button", { name, exact: true });
const row = (page, name) => page.locator(`[data-trigger-row="${name}"]`);
const drawer = (page) => page.getByRole("dialog", { name: /触发器$/ });

// Rows an earlier version left behind, which this one no longer lets anybody make.
function change(home, sql, ...values) {
  const db = new DatabaseSync(join(home, "alex.db"));
  try {
    expect(db.prepare(sql).run(...values).changes).toBe(1);
  } finally {
    db.close();
  }
}

async function post(request, path, data) {
  const res = await request.post("/api/v1/" + path, { data });
  expect(res.ok(), await res.text()).toBeTruthy();
  return res.json();
}

const task = (request, more) =>
  post(request, "triggers", { name: "晨报", kind: "cron", schedule_expr: "0 9 * * *", prompt: "写晨报", tier: "workhorse", enabled: true, ...more });

const limit = async (request, usd) =>
  expect((await request.patch("/api/v1/budget", { data: { daily_cost_limit_usd: usd, max_consecutive_usage_unknown: 3 } })).ok()).toBeTruthy();

const fits = async (page) =>
  expect(await page.locator("main").evaluate((el) => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(1);

for (const [width, entry] of [[1440, "domain"], [390, "local"]])
  test.describe(entry === "domain" ? "域名入口" : "本机入口", () => {
    test.use({ entry });

    test(width + "px 花到每日上限，首页和自动化页都写明原因，恢复后定时任务接着跑", async ({ page, request }) => {
      test.setTimeout(70_000);
      await page.setViewportSize({ width, height: 844 });
      await limit(request, 0.002);
      await page.goto("/");
      await expect(page.getByText("现在的进度")).toBeVisible();
      const paused = page.locator("[data-budget-paused]");
      await expect(paused).toHaveCount(0);
      // Each turn of the stand-in costs $0.001. The page hears of it without a reload.
      for (const prompt of ["整理值班手册", "核对发布清单"]) await post(request, "chat/send", { prompt, harness: "fake" });
      await expect(paused).toContainText("今天已经花了 $0.002，每天的上限是 $0.002");
      await expect(paused).toContainText("你自己发的照常处理");
      await fits(page);
      await capture(page, "home-paused");

      await task(request, { name: "巡检", kind: "interval", schedule_expr: "2s", prompt: "巡检服务" });
      await page.goto("/automations");
      await expect(paused).toContainText("每天的上限是 $0.002");
      await button(row(page, "巡检"), "触发").click();
      await expect(page.getByText(/触发失败: 自动任务先停着：今天已经花了/)).toBeVisible();
      await expect(row(page, "巡检")).toContainText("已运行 0 次");
      await fits(page);
      await capture(page, "automations-paused");

      await button(page, "恢复自动任务").click();
      await expect(paused).toHaveCount(0);
      // The Hub looks every ten seconds. Two runs, so going on did not end with the first one.
      await expect(row(page, "巡检")).toContainText("已运行 2 次", { timeout: 35_000 });
      await expect(paused).toContainText("今天已经花了 $0.004");
    });

    test(width + "px 时间写错当场提示且原设置不变，过了点的单次任务改好时间就启用", async ({ page, request, hubHome }) => {
      await page.setViewportSize({ width, height: 844 });
      await task(request);
      const once = await task(request, { name: "交周报", kind: "once", schedule_expr: "2037-01-02 20:00", enabled: false });
      change(hubHome, "UPDATE triggers SET schedule_expr='2026-01-02 20:00', next_run_at='2026-01-02T12:00:00Z' WHERE id=?", once.id);
      await page.goto("/automations");
      await fits(page);
      await capture(page, "list");

      await button(page, "编辑 晨报").click();
      const time = drawer(page).getByLabel("调度表达式");
      await expect(time).toHaveValue("0 9 * * *");
      await drawer(page).getByLabel("触发器名称").fill("早报");
      await time.fill("每天九点");
      await button(drawer(page), "保存").click();
      await expect(drawer(page).getByRole("alert")).toContainText("看不懂时间 \"每天九点\"");
      await capture(page, "wrong-time");
      await page.reload();
      await expect(row(page, "晨报")).toContainText("0 9 * * *");
      await expect(row(page, "晨报")).toContainText(/下次 (今天|明天) 09:00/);

      await button(page, "编辑 晨报").click();
      await time.fill("30 8 * * *");
      await button(drawer(page), "保存").click();
      await expect(drawer(page)).toHaveCount(0);
      await expect(row(page, "晨报")).toContainText(/下次 (今天|明天) 08:30/);

      await button(row(page, "交周报"), "启用").click();
      await expect(drawer(page).getByRole("alert")).toContainText("2026-01-02 20:00 已经过了");
      await time.fill("2037-01-03 20:00");
      await button(drawer(page), "保存并启用").click();
      await expect(row(page, "交周报")).toContainText("下次 2037年1月3日");
      await expect(button(row(page, "交周报"), "停用")).toBeVisible();
    });
  });

test("连续几轮拿不到用量只提醒，任务照样能跑", async ({ page, request, hubHome }) => {
  await task(request);
  await post(request, "chat/send", { prompt: "整理值班手册", harness: "fake" });
  await expect.poll(async () => (await (await request.get("/api/v1/budget")).json()).daily_spend_usd).toBeGreaterThan(0);
  change(hubHome, "UPDATE system_state SET value=json_set(value,'$.consecutive_usage_unknown',3) WHERE key='budget_state'");
  await page.goto("/automations");
  await expect(page.locator("[data-usage-missing]")).toContainText("最近连续 3 轮没有报告用量");
  await capture(page, "usage-missing");
  await button(row(page, "晨报"), "触发").click();
  await expect(row(page, "晨报")).toContainText("已运行 1 次");
  await expect(page.locator("[data-usage-missing]")).toHaveCount(0); // this turn did report
});

test("新建里没有事件，早先建的写明不会自动运行，只能手动触发和删除", async ({ page, request, hubHome }) => {
  const old = await task(request, { name: "构建失败时" });
  change(hubHome, "UPDATE triggers SET kind='event', event_topic='ci.failed', schedule_expr='', enabled=1 WHERE id=?", old.id);
  await page.goto("/");
  await expect(page.getByText("0 启用")).toBeVisible();
  await page.goto("/automations");
  const event = row(page, "构建失败时");
  await expect(event).toContainText("不会自动运行");
  await expect(event).toContainText("ci.failed");
  for (const name of ["启用", "停用", "编辑 构建失败时"]) await expect(button(event, name)).toHaveCount(0);
  await capture(page, "old-event");
  await button(event, "触发").click();
  await expect(event).toContainText("已运行 1 次");
  await button(event, "删除 构建失败时").click();
  await expect(event).toHaveCount(0);

  await button(page, "新建触发器").first().click();
  await drawer(page).getByRole("combobox", { name: "触发器类型" }).click();
  await expect(page.getByRole("option")).toHaveText([/cron/, /once/, /interval/]);
  const refused = await request.post("/api/v1/triggers", { data: { kind: "event", prompt: "x" } });
  expect(refused.status()).toBe(400);
  expect(await refused.text()).toContain("只能按时间运行");
});

test("接着上次对话的任务只进自己那条，正在聊的不受影响", async ({ page, request }) => {
  await page.goto("/c");
  await page.locator("main textarea:visible").fill("巡检服务");
  await button(page, "发送消息").click();
  await expect(page.getByText("ack: 巡检服务")).toBeVisible();
  const chat = new URL(page.url()).pathname;
  const { id } = await task(request, { name: "巡检", prompt: "巡检服务", mode: "enqueue" });
  const threads = async () => ((await (await request.get("/api/v1/threads")).json()).threads ?? []).map((t) => t.ID);
  const said = async (id) => (await (await request.get("/api/v1/threads/" + id)).json()).messages.length;
  await post(request, `triggers/${id}/fire`, {});
  await expect.poll(async () => (await threads()).length).toBe(2);
  const own = (await threads()).find((id) => "/c/" + id !== chat);
  await expect.poll(() => said(own)).toBe(2);
  await post(request, `triggers/${id}/fire`, {});
  await expect.poll(() => said(own)).toBe(4);
  expect(await threads()).toHaveLength(2);
  await expect(page.getByText("ack: 巡检服务")).toHaveCount(1);
  await page.goto("/c/" + own);
  await expect(page.getByText("ack: 巡检服务")).toHaveCount(2);
  // Nobody sorted this sentence, so there is nothing to move elsewhere.
  await page.getByText("巡检服务", { exact: true }).first().hover();
  await expect(button(page, "改到别的对话")).toHaveCount(0);
  await capture(page, "own-chat");
});
