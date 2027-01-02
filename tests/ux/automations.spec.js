import { useEnglish } from "./english.js";
import { openFixtureDatabase } from "./fixture-db.js";
import { join } from "node:path";
import { test, expect, capture, stopLearning } from "./fixture.js";
import { inGroup, itemRow } from "./items.js";

const button = (p, name) => p.getByRole("button", { name, exact: true });
const row = (page, name) => page.locator(`[data-trigger-row="${name}"]`);
const drawer = (page) => page.getByRole("dialog", { name: /定时任务$/ });

// 开关在行上，改完原地就是新的样子；删掉和全部暂停收在「更多操作」里。
const on = (page, name) => row(page, name).getByRole("switch", { name: "启用 " + name });
async function more(page, of, name) {
  // A run that ends just now moves its row to another section, and the open menu goes with it.
  const item = page.getByRole("menuitem", { name, exact: true });
  await expect(async () => {
    if (!await item.isVisible()) await button(page, of + "，更多操作").click({ timeout: 2000 });
    await item.click({ timeout: 2000 });
  }).toPass();
}

const sure = (page) => page.getByRole("alertdialog");

async function pick(page, label, name) {
  await drawer(page).getByRole("combobox", { name: label, exact: true }).click();
  await page.getByRole("option", { name }).click();
}

const saved = async (request, name) => (await (await request.get("/api/v1/triggers")).json()).triggers.find((t) => t.name === name);

// Rows an earlier version left behind, which this one no longer lets anybody make.
function change(home, sql, ...values) {
  const db = openFixtureDatabase(join(home, "alex.db"));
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
      await stopLearning(request);
      await page.goto("/");
      await expect(page.getByText("还没有说过话")).toBeVisible();
      const paused = page.locator("[data-budget-paused]");
      await expect(paused).toHaveCount(0);
      // Each answer of the stand-in costs $0.001: one for the turn, and one for the title
      // of the new conversation. The page hears of it without a reload.
      const { thread_id } = await post(request, "chat/send", { prompt: "整理值班手册 [FAKE:TITLE:值班手册]", harness: "fake" });
      await expect(paused).toContainText("今天已经花了 $0.002，每天的上限是 $0.002");
      await expect(paused).toContainText("你自己发的照常处理");
      const { by_work } = await (await request.get("/api/v1/telemetry/usage?range=24h")).json();
      expect(Object.fromEntries(by_work.map(({ key, runs }) => [key, runs])), "nothing else was asked of a model").toEqual({ [thread_id]: 1, "thread-title": 1 });
      await fits(page);
      await capture(page, "home-paused");

      await task(request, { name: "巡检", kind: "interval", schedule_expr: "2s", prompt: "巡检服务" });
      await page.goto("/automations");
      await expect(paused).toContainText("每天的上限是 $0.002");
      await button(row(page, "巡检"), "现在跑一次").click();
      await expect(page.getByText(/没跑成：自动任务先停着：今天已经花了/)).toBeVisible();
      await expect(row(page, "巡检")).toContainText("已运行 0 次");
      await fits(page);
      await capture(page, "automations-paused");

      await button(page, "恢复自动任务").click();
      await expect(paused).toHaveCount(0);
      // The Hub looks every ten seconds. Two runs, so going on did not end with the first one.
      // They have the name of their task, so no title is paid for.
      await expect(row(page, "巡检")).toContainText("已运行 2 次", { timeout: 35_000 });
      await expect(paused).toContainText("今天已经花了 $0.004");
    });

    test(width + "px 时间写错当场提示且原设置不变，过了点的单次任务改好时间就启用", async ({ page, request, hubHome }) => {
      await page.setViewportSize({ width, height: 844 });
      await task(request);
      const once = await task(request, { name: "交周报", kind: "once", schedule_expr: "2037-01-02 20:00", enabled: false });
      const past = "2026-01-02 20:00";
      const nextRun = new Date(past.replace(" ", "T") + ":00").toISOString();
      change(hubHome, "UPDATE triggers SET schedule_expr=?, next_run_at=? WHERE id=?", past, nextRun, once.id);
      await page.goto("/automations");
      await fits(page);
      await capture(page, "list");

      await button(page, "编辑 晨报").click();
      const own = drawer(page).getByLabel("调度表达式");
      await expect(drawer(page).getByLabel("几点")).toHaveValue("09:00");
      await pick(page, "什么时候跑", "自己写表达式");
      await expect(own).toHaveValue("0 9 * * *");
      await drawer(page).getByLabel("任务名称").fill("早报");
      await own.fill("每天九点");
      await expect(drawer(page).locator("[data-next-run]")).toContainText("看不懂时间 \"每天九点\"");
      await button(drawer(page), "保存").click();
      await expect(drawer(page).getByRole("alert")).toContainText("看不懂时间 \"每天九点\"");
      await capture(page, "wrong-time");
      await page.reload();
      await expect(row(page, "晨报")).toContainText("每天 09:00");
      await expect(row(page, "晨报")).toContainText(/下次 (今天|明天) 09:00/);

      await button(page, "编辑 晨报").click();
      await drawer(page).getByLabel("几点").fill("08:30");
      await expect(drawer(page).locator("[data-next-run]")).toContainText(/下次 (今天|明天) 08:30/);
      await button(drawer(page), "保存").click();
      await expect(drawer(page)).toHaveCount(0);
      await expect(row(page, "晨报")).toContainText(/下次 (今天|明天) 08:30/);

      await on(page, "交周报").click();
      await expect(drawer(page).getByRole("alert")).toContainText("2026-01-02 20:00 已经过了");
      await drawer(page).getByLabel("哪一天").fill("2037-01-03");
      await expect(drawer(page).getByLabel("几点")).toHaveValue("20:00");
      await button(drawer(page), "保存并启用").click();
      await expect(row(page, "交周报")).toContainText("下次 2037年1月3日");
      await expect(on(page, "交周报")).toBeChecked();
    });

    test(width + "px 错过的和跑完的单次任务，照提示重新定个时间就会再响", async ({ page, request, hubHome }) => {
      test.setTimeout(90_000);
      await page.setViewportSize({ width, height: 844 });
      const { id } = await task(request, { name: "交周报", kind: "once", schedule_expr: "2037-01-02 20:00", prompt: "提醒我交周报" });
      const due = (hours) => change(hubHome, "UPDATE triggers SET next_run_at=? WHERE id=?", new Date(Date.now() - hours * 36e5 - 1000).toISOString(), id);
      const again = async (day, next) => {
        await button(page, "编辑 交周报").click();
        await drawer(page).getByLabel("哪一天").fill(day);
        await button(drawer(page), "保存").click();
        await expect(drawer(page)).toHaveCount(0);
        await expect(row(page, "交周报")).toContainText("下次 " + next);
        await expect(on(page, "交周报")).toBeChecked();
      };

      due(25); // the Hub looks every ten seconds
      await page.goto("/missions");
      const card = page.locator("[data-next] [data-progress-card]"), listed = itemRow(page, "交周报");
      await expect(listed).toBeVisible({ timeout: 25_000 });
      await listed.getByRole("button").click();
      await expect(card).toContainText("重新定个时间");
      await page.goto("/automations");
      await expect(on(page, "交周报")).not.toBeChecked();
      await expect(row(page, "交周报")).toContainText("没跑成");
      await capture(page, "missed");
      await again("2037-01-03", "2037年1月3日");
      await expect(row(page, "交周报")).not.toContainText("没跑成");
      await capture(page, "given-another-time");
      await page.goto("/missions");
      await expect(page.getByText("没有待收尾的").or(page.getByText("还没有事项"))).toBeVisible();
      await expect(listed).toHaveCount(0);

      due(0);
      await page.goto("/automations");
      await expect(row(page, "交周报")).toContainText("做完了", { timeout: 25_000 });
      await expect(row(page, "交周报")).toContainText("已运行 1 次");
      await expect(on(page, "交周报")).not.toBeChecked();
      await again("2037-01-04", "2037年1月4日");
      await page.reload();
      await expect(row(page, "交周报")).toContainText("下次 2037年1月4日");
    });
  });

test("连续几轮拿不到用量只提醒，任务照样能跑", async ({ page, request, hubHome }) => {
  await task(request);
  change(hubHome, "INSERT INTO system_state(key,value) VALUES('budget_state','{\"consecutive_usage_unknown\":3}')");
  await page.goto("/automations");
  await expect(page.locator("[data-usage-missing]")).toContainText("最近连续 3 轮没有报告用量");
  await capture(page, "usage-missing");
  await button(row(page, "晨报"), "现在跑一次").click();
  await expect(row(page, "晨报")).toContainText("已运行 1 次");
  await expect(page.locator("[data-usage-missing]")).toHaveCount(0); // this turn did report
});

test("新建里没有事件，早先建的写明不会自动运行，只能手动触发和删除", async ({ page, request, hubHome }) => {
  const old = await task(request, { name: "构建失败时" });
  change(hubHome, "UPDATE triggers SET kind='event', event_topic='ci.failed', schedule_expr='', enabled=1 WHERE id=?", old.id);
  await page.goto("/automations");
  const event = row(page, "构建失败时");
  await expect(event).toContainText("不会自动运行");
  await expect(event).toContainText("ci.failed");
  await expect(event.getByRole("switch"), "不算启用着的").toHaveCount(0);
  await expect(button(event, "编辑 构建失败时")).toHaveCount(0);
  await capture(page, "old-event");
  await button(event, "现在跑一次").click();
  await expect(event).toContainText("已运行 1 次");
  await more(page, "构建失败时", "删掉");
  await button(sure(page), "删掉").click();
  await expect(event).toHaveCount(0);

  await button(page, "新建定时任务").first().click();
  await drawer(page).getByRole("combobox", { name: "什么时候跑" }).click();
  await expect(page.getByRole("option")).toHaveText(["每天", /工作日/, "每周几", "每隔多久", "只跑一次", "自己写表达式"]);
  const refused = await request.post("/api/v1/triggers", { data: { kind: "event", prompt: "x" } });
  expect(refused.status()).toBe(400);
  expect(await refused.text()).toContain("只能按时间运行");
});

test("接着上次对话的任务只进自己那条，正在聊的不受影响", async ({ page, request }) => {
  await page.goto("/c");
  await page.locator("main .composer-editor [role=textbox]:visible").fill("巡检服务");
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
  await page.locator("main").getByText("巡检服务", { exact: true }).first().hover();
  await expect(button(page, "改到别的对话")).toHaveCount(0);
  await capture(page, "own-chat");
});

test.describe("从页面交代一件定时的事", () => {
  test.use({ entry: "domain" });

  for (const width of [1440, 1066, 390])
    test(width + "px 选工作日九点、项目和发到飞书私聊，刷新后还在，做完能点到结果", async ({ page, request }) => {
      await page.setViewportSize({ width, height: 900 });
      await post(request, "projects", { name: "值班", description: "", folders: [] });
      await page.goto("/automations");
      await button(page, "新建定时任务").first().click();
      await drawer(page).getByLabel("任务名称").fill("晨报");
      await drawer(page).getByLabel("提示词").fill("看一遍昨晚的告警，写成三句话");
      await pick(page, "什么时候跑", /工作日/);
      await drawer(page).getByLabel("几点").fill("09:00");
      await expect(drawer(page).locator("[data-next-run]")).toContainText(/下次 .*09:00/);
      await expect(drawer(page).getByRole("combobox", { name: "做完后" })).toHaveText("只在网页看");
      await pick(page, "项目", "值班");
      await pick(page, "执行档位", /日常主力/);
      await pick(page, "做完后", "发到飞书私聊");
      await expect(drawer(page)).toContainText("飞书私聊还没接通");
      await expect(page.locator("body")).not.toContainText(/触发器|coalesce|cron（|interval（|once（/);
      await capture(page, "drawer");
      await button(drawer(page), "创建").click();
      await expect(row(page, "晨报")).toContainText("工作日 09:00");
      const made = await saved(request, "晨报");
      expect(made).toMatchObject({ kind: "cron", schedule_expr: "0 9 * * 1-5", report: "feishu", tier: "workhorse" });

      await page.reload();
      await expect(row(page, "晨报")).toContainText("值班");
      await expect(row(page, "晨报")).toContainText("做完发到飞书私聊");
      await button(page, "编辑 晨报").click();
      await expect(drawer(page).getByRole("combobox", { name: "项目" })).toHaveText("值班");
      await expect(drawer(page).getByRole("combobox", { name: "做完后" })).toHaveText("发到飞书私聊");
      await expect(drawer(page).getByRole("combobox", { name: "什么时候跑" })).toHaveText(/工作日/);
      await button(drawer(page), "取消").click();

      await button(row(page, "晨报"), "现在跑一次").click();
      await expect(row(page, "晨报")).toContainText(/上次 今天 \d\d:\d\d · 做完了/);
      await expect(row(page, "晨报")).toContainText("已运行 1 次");
      await fits(page);
      expect((await button(row(page, "晨报"), "现在跑一次").boundingBox()).height, "a button that wraps reads as two").toBeLessThan(width < 768 ? 38 : 30);
      await capture(page, "row");
      await row(page, "晨报").getByRole("link", { name: "看结果" }).click();
      await expect(page).toHaveURL(/\/c\/thr_/);
      await expect(page.getByText("ack: 看一遍昨晚的告警，写成三句话")).toBeVisible();
      await expect(page.getByText(/^晨报 · \d\d-\d\d \d\d:\d\d$/).first()).toBeAttached(); // which of the many runs it is
    });

  test("删除先问一句，删不掉时说明，删掉后刷新也没有", async ({ page, request }) => {
    await task(request);
    await page.goto("/automations");
    await more(page, "晨报", "删掉");
    await expect(sure(page)).toContainText("删掉「晨报」？");
    await expect(sure(page)).toContainText("它跑过的对话都还在");
    await capture(page, "sure");
    await button(sure(page), "取消").click();
    await expect(sure(page)).toBeHidden();
    await expect(row(page, "晨报")).toBeVisible();

    await page.route("**/api/v1/triggers/trg_*", (route) =>
      route.request().method() === "DELETE" ? route.fulfill({ status: 500, body: "磁盘写不进去" }) : route.fallback());
    await more(page, "晨报", "删掉");
    await button(sure(page), "删掉").click();
    await expect(sure(page).getByRole("alert")).toContainText("没删掉：磁盘写不进去");
    await capture(page, "not-deleted");
    expect(await saved(request, "晨报")).toBeTruthy();
    await page.unrouteAll();
    await button(sure(page), "删掉").click();
    await expect(row(page, "晨报")).toHaveCount(0);
    await page.reload();
    await expect(page.getByText("还没有定时任务")).toBeVisible();
  });

  test("全部暂停后一个都不触发，刷新后还停着，恢复后各回原来的开关，过了的点不补", async ({ page, request }) => {
    test.setTimeout(90_000);
    await task(request, { name: "巡检", kind: "interval", schedule_expr: "2s", prompt: "巡检服务" });
    await task(request, { name: "周报", enabled: false });
    await page.goto("/automations");
    await more(page, "自动化", "全部暂停");
    const paused = page.locator("[data-triggers-paused]");
    await expect(paused).toContainText("定时任务全部暂停着");
    await expect(button(page, "自动化，更多操作")).toHaveCount(0);
    await expect(button(row(page, "巡检"), "现在跑一次")).toBeDisabled();
    await expect(row(page, "巡检")).not.toContainText("下次");
    await capture(page, "all-paused");
    const { run_count: ran } = await saved(request, "巡检");
    await page.waitForTimeout(12_000); // the Hub looks every ten seconds
    expect((await saved(request, "巡检")).run_count).toBe(ran);
    const fired = await request.post(`/api/v1/triggers/${(await saved(request, "巡检")).id}/fire`);
    expect(fired.status()).toBe(400);
    expect(await fired.text()).toContain("全部暂停着");

    await page.goto("/");
    await expect(page.locator("[data-trouble]")).toContainText("定时任务全部暂停着");
    await page.setViewportSize({ width: 390, height: 844 });
    await page.goto("/automations");
    await expect(paused).toBeVisible();
    await fits(page);
    await capture(page, "all-paused-phone");
    await button(paused, "全部恢复").click();
    await expect(paused).toHaveCount(0);
    await expect(button(page, "自动化，更多操作")).toBeVisible();
    await fits(page);
    await expect(on(page, "巡检")).toBeChecked();
    await expect(on(page, "周报")).not.toBeChecked();
    expect((await saved(request, "周报")).enabled).toBe(false);
    await expect.poll(async () => (await saved(request, "巡检")).run_count, { timeout: 35_000 }).toBe(ran + 1); // one, not all that passed
  });

  test("带合并键的任务不和自己并排跑：再点一次等着，停用后等着的那次不再跑", async ({ page, request }) => {
    test.setTimeout(90_000);
    await task(request, { name: "巡检", prompt: "巡检服务 [FAKE:SLOW]", coalesce_key: "nightly" });
    await page.goto("/automations");
    await button(row(page, "巡检"), "现在跑一次").click();
    await expect(page.getByText("开始运行「巡检」")).toBeVisible();
    await button(row(page, "巡检"), "现在跑一次").click();
    await expect(page.getByText("上一轮还没跑完，等它做完再跑一次")).toBeVisible();
    await expect(row(page, "巡检")).toContainText("正在执行");
    await expect(row(page, "巡检")).not.toContainText("跳过");
    await capture(page, "in-line");
    await button(page, "编辑 巡检").click();
    await drawer(page).getByLabel("任务名称").fill("勤巡检");
    await button(drawer(page), "保存").click();
    await expect(row(page, "勤巡检")).toContainText("已运行 1 次");
    expect((await saved(request, "勤巡检")).coalesce_key).toBe("nightly"); // the page does not show it and must not drop it
    await expect(row(page, "勤巡检")).toContainText("已运行 2 次", { timeout: 35_000 });

    await button(row(page, "勤巡检"), "现在跑一次").click();
    await expect(page.getByText("上一轮还没跑完，等它做完再跑一次")).toBeVisible();
    await on(page, "勤巡检").click();
    await expect(on(page, "勤巡检")).not.toBeChecked();
    await expect(row(page, "勤巡检")).toContainText("做完了", { timeout: 20_000 }); // the one at work was not cut off
    await page.waitForTimeout(12_000); // the Hub looks every ten seconds
    await expect(row(page, "勤巡检")).toContainText("已运行 2 次");
  });

  test("到点时设备不在，写明在等什么，不停用", async ({ page, request }) => {
    await post(request, "nodes/pair", { name: "mini" }).catch(() => {});
    await task(request, { name: "交周报", kind: "once", schedule_expr: "+1s", prompt: "提醒我交周报", target_node: "mini" });
    await page.goto("/automations");
    await expect(row(page, "交周报")).toContainText(/该在 \d\d:\d\d 跑，先等着：.*24 小时内会补上/, { timeout: 25_000 });
    await expect(on(page, "交周报")).toBeChecked();
    await expect(row(page, "交周报")).toContainText("已运行 0 次");
    await capture(page, "waiting");
  });

  test("单次提醒碰到限流自己等着再试，不来问本人；本人接着说了就不再跑", async ({ page, request }) => {
    test.setTimeout(180_000);
    await task(request, { name: "交周报", kind: "once", schedule_expr: "+1s", prompt: "提醒我交周报 [FAKE:429]" });
    await page.goto("/automations");
    await expect(row(page, "交周报")).toContainText("限流", { timeout: 30_000 });
    await expect(on(page, "交周报")).toBeChecked();
    await capture(page, "limit");
    await page.goto("/progress?show=waiting");
    const card = inGroup(page, "wait").filter({ hasText: "交周报" });
    await expect(card).toContainText("恢复后自动再试");
    await expect(page.locator("main")).not.toContainText("等待恢复或切换执行器");
    await capture(page, "limit-progress");

    const { last_run, run_count } = await saved(request, "交周报");
    await page.goto("/c/" + last_run.thread_id);
    await page.locator(".composer-editor [role=textbox]:visible").fill("算了，不用再提醒了 [FAKE:429]");
    await button(page, "发送消息").click();
    await expect(page.locator("[data-user-message]").filter({ hasText: "算了，不用再提醒了 [FAKE:429]" })).toBeVisible();
    await page.goto("/automations");
    await expect(row(page, "交周报")).toContainText("已跑完");
    await page.waitForTimeout(75_000); // it would be tried again within a minute or so
    await expect(row(page, "交周报")).toContainText(`已运行 ${run_count} 次`);
    expect((await saved(request, "交周报")).enabled).toBe(false);
  });
});

test("页面选不出来的时间照原样显示，改别的不动它；几种选择各写成对的时间", async ({ page, request }) => {
  await task(request, { name: "巡检", schedule_expr: "*/7 * * * *" });
  await task(request, { name: "周会", schedule_expr: "30 8 * * 1,3" });
  await page.goto("/automations");
  await expect(row(page, "周会")).toContainText("每周一、三 08:30");
  await button(page, "编辑 巡检").click();
  await expect(drawer(page).getByRole("combobox", { name: "什么时候跑" })).toHaveText("自己写表达式");
  await expect(drawer(page).getByLabel("调度表达式")).toHaveValue("*/7 * * * *");
  await drawer(page).getByLabel("任务名称").fill("勤巡检");
  await button(drawer(page), "保存").click();
  await expect(row(page, "勤巡检")).toContainText("*/7 * * * *");

  await button(page, "编辑 周会").click();
  for (const [every, set, kind, expr] of [
    ["每周几", async () => { await button(drawer(page), "周五").click(); await button(drawer(page), "周一").click(); }, "cron", "30 8 * * 3,5"],
    ["每天", async () => {}, "cron", "30 8 * * *"],
    ["每隔多久", async () => { await drawer(page).getByLabel("隔多久").fill("2"); await pick(page, "时间单位", "天"); }, "interval", "48h"],
    ["只跑一次", async () => { await drawer(page).getByLabel("哪一天").fill("2037-01-02"); }, "once", "2037-01-02 09:00"],
  ]) {
    await pick(page, "什么时候跑", every);
    await set();
    await expect(drawer(page).locator("[data-next-run]")).toContainText("下次");
    if (every === "每周几") await capture(page, "week");
    await button(drawer(page), "保存").click();
    await expect(drawer(page)).toHaveCount(0);
    expect(await saved(request, "周会")).toMatchObject({ kind, schedule_expr: expr });
    await button(page, "编辑 周会").click();
    await expect(drawer(page).getByRole("combobox", { name: "什么时候跑" })).toHaveText(every);
  }
});

test.describe("暂停期间新建", () => {
  test.use({ entry: "domain" });
  test("英文页面刷新后仍全部暂停，新任务也不能触发，恢复后能运行", async ({ page, request }) => {
    await useEnglish(request);
    await task(request, { name: "First" });
    await page.goto("/automations");
    await button(page, "Automations: more actions").click();
    await page.getByRole("menuitem", { name: "Pause all" }).click();
    const paused = page.locator("[data-triggers-paused]");
    await expect(paused).toContainText("All scheduled tasks are paused");
    await task(request, { name: "Second" });
    await page.reload();
    await expect(paused).toContainText("All scheduled tasks are paused");
    const extra = await saved(request, "Second");
    const fire = () => request.post("/api/v1/triggers/" + extra.id + "/fire");
    expect((await fire()).status()).toBe(400);
    await expect(row(page, "Second")).toBeVisible();
    await capture(page, "all-paused-en");
    await button(paused, "Resume all").click();
    await expect(paused).toHaveCount(0);
    expect((await fire()).ok()).toBeTruthy();
  });
});
