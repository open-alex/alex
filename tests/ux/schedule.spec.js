import { openFixtureDatabase } from "./fixture-db.js";
import { join } from "node:path";
import { test, expect, capture } from "./fixture.js";
import { asks } from "./tools.js";
import { answers, enter } from "./home.js";
import { showAll, openTree, talk } from "./sidebar.js";

// The owner says when he wants something, and hears of it when it is time.
const button = (p, name) => p.getByRole("button", { name, exact: true });
const box = (page) => page.locator("main .composer-editor [role=textbox]:visible");
const row = (page, name) => page.locator(`[data-trigger-row="${name}"]`);
const receipt = (page) => page.locator("[data-owner-receipt]").last();
const news = (page) => page.locator("[data-alex-news]");
// How many conversations hold something he has not seen. Nothing in the left column writes it any more:
// only what waits for him is marked there. The tab title and the filter above the list still tell.
const unread = async (request) => (await (await request.get("/api/v1/status")).json()).unread_threads ?? 0;
const saved = async (request, name) => (await (await request.get("/api/v1/triggers")).json()).triggers.find((t) => t.name === name);

async function say(page, text) {
  await page.goto("/");
  await box(page).fill(text);
  const sent = page.waitForResponse("**/api/v1/intake/send");
  await button(page, "发送").click();
  expect((await sent).ok()).toBeTruthy();
}

async function follow(page, text) {
  await box(page).fill(text);
  await button(page, "发送消息").click();
}

// It is time now. The Hub looks every ten seconds.
function due(home, name, late = 1000) {
  const db = openFixtureDatabase(join(home, "alex.db"));
  try {
    const at = new Date(Date.now() - late).toISOString().replace(/\.\d+/, ""); // the Hub writes no zeros at the end of a fraction
    expect(db.prepare("UPDATE triggers SET next_run_at=? WHERE name=?").run(at, name).changes).toBe(1);
  } finally {
    db.close();
  }
}

const fits = async (page) =>
  expect(await page.locator("main").evaluate((el) => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(1);

for (const [width, entry] of [[1440, "domain"], [390, "local"]])
  test.describe(entry === "domain" ? "域名入口" : "本机入口", () => {
    test.use({ entry });
    test.setTimeout(75_000);

    test(width + "px 说一句就定好提醒，到点写进那条对话并标未读，看过就没了", async ({ page, request, hubHome }) => {
      await page.setViewportSize({ width, height: 844 });
      await say(page, asks("提醒我 3 小时后喝水", "schedule", { what: "remind", seconds: 10800, then: "喝水", name: "喝水" }));
      await enter(page);
      await expect(receipt(page)).toContainText(/定好了：(今天|明天)（.+）\d\d:\d\d 提醒你「喝水」，只提醒这一次。/);
      await expect(receipt(page)).toContainText("提醒会写在这条对话里。飞书私聊通知没开，不打开网页就看不到。");
      await capture(page, "receipt");
      const chat = new URL(page.url()).pathname;

      await receipt(page).getByRole("link", { name: "自动化页" }).click();
      const it = row(page, "喝水");
      await expect(it).toContainText(/(今天|明天) \d\d:\d\d，一次/);
      await expect(it).toContainText("到点提醒你：喝水");
      await expect(it).toContainText("你说的：「提醒我 3 小时后喝水");
      await expect(it).toContainText(/下次 (今天|明天) \d\d:\d\d/);
      await expect(it).not.toContainText("档位");
      await expect(it.getByRole("switch", { name: "启用 喝水" })).toBeChecked();
      await fits(page);
      await capture(page, "row");
      await button(page, "编辑 喝水").click();
      const drawer = page.getByRole("dialog", { name: "编辑定时任务" });
      await expect(drawer.getByLabel("提醒你什么")).toHaveValue("喝水");
      await expect(drawer.getByRole("combobox", { name: "执行档位" })).toHaveCount(0);
      await button(drawer, "取消").click();

      await expect.poll(() => unread(request)).toBe(0);
      due(hubHome, "喝水");
      await expect.poll(() => unread(request), { timeout: 25_000 }).toBe(1);
      await expect(page).toHaveTitle("(1) Alex");
      await expect(it).toContainText("已提醒 1 次");
      // What is over makes room for what is still to come.
      expect((await request.post("/api/v1/triggers", { data: { name: "看账单", kind: "cron", schedule_expr: "0 8 * * *", prompt: "看账单", enabled: true } })).ok()).toBeTruthy();
      await page.reload();
      await expect.poll(() => page.locator("[data-trigger-row]").evaluateAll((all) => all.map((e) => e.dataset.triggerRow))).toEqual(["看账单", "喝水"]);
      await expect(it).toContainText(/上次 今天 \d\d:\d\d · 提醒过了/);
      await capture(page, "unread");
      await page.goto("/c");
      await openTree(page);
      await showAll(page);
      const fresh = talk(page, /有新结果$/);
      await expect(fresh).toHaveCount(1);
      await expect(fresh.locator(".hm-newdot"), "有新结果的不标，只在筛选里数").toHaveCount(0);
      await expect(page.getByRole("button", { name: /^未读/ })).toContainText("1");
      await capture(page, "list");
      await page.goto("/automations");
      await it.getByRole("link", { name: "看对话" }).click();
      expect(new URL(page.url()).pathname).toBe(chat);
      await expect(news(page)).toContainText("提醒你：喝水");
      await expect(news(page)).not.toContainText("没在运行");
      await expect.poll(() => unread(request)).toBe(0);
      await expect(page).toHaveTitle("Alex");
      await fits(page);
      await capture(page, "reminder");
      await page.reload();
      await expect(news(page)).toHaveCount(1);
      await expect.poll(() => unread(request)).toBe(0);
      expect((await saved(request, "喝水")).run_count).toBe(1);
    });

    test(width + "px 每天的事说一句就定好，结果回到那条对话；都停掉不动它，明说取消才停", async ({ page, request }) => {
      await page.setViewportSize({ width, height: 844 });
      // What he asks for in words goes to the cheap tier, like what he sets up on the page.
      expect((await request.put("/api/v1/tiers/fast", { data: { candidates: [{ harness: "fake" }] } })).ok()).toBeTruthy();
      await say(page, asks("以后每天早上8点看看仓库有没有新提交", "schedule", { what: "do", cron: "0 8 * * *", then: "看看仓库有没有新提交", name: "看新提交" }));
      await enter(page);
      await expect(receipt(page)).toContainText("定好了：每天 08:00 去做「看看仓库有没有新提交」。下一次是");
      const chat = page.url();

      await page.goto("/automations");
      const it = row(page, "看新提交");
      await expect(it).toContainText("每天 08:00");
      await expect(it).toContainText("到点去做：看看仓库有没有新提交");
      await expect(it).toContainText("做完告诉你");
      await button(it, "现在跑一次").click();
      await expect(it).toContainText("已运行 1 次");
      await expect.poll(() => unread(request), { timeout: 25_000 }).toBe(1);
      await it.locator("[data-said] a").click();
      expect(page.url()).toBe(chat);
      await expect(news(page)).toContainText("「看新提交」");
      // The run is told his words, and the stand-in takes the brackets in them for its
      // own orders. Nobody can set up a schedule in a run.
      await expect(news(page)).toContainText("只有本人当面说的话才能让 Alex 做这件事");
      expect((await (await request.get("/api/v1/triggers")).json()).triggers).toHaveLength(1);
      await fits(page);
      await capture(page, "result");
      await news(page).getByRole("link", { name: /那次$/ }).click();
      await expect(page).not.toHaveURL(chat);
      await expect(page).toHaveURL(/\/c\/thr_/);

      await page.goto("/automations");
      await button(page, "编辑 看新提交").click();
      const drawer = page.getByRole("dialog", { name: "编辑定时任务" });
      await expect(drawer.getByRole("combobox", { name: "做完后" })).toHaveText("告诉我");
      await drawer.getByLabel("几点").fill("08:30");
      await capture(page, "drawer");
      await button(drawer, "保存").click();
      await expect(it).toContainText("每天 08:30");
      await expect(it).toContainText("做完告诉你");

      await page.goto("/c");
      await follow(page, "整理值班手册 [FAKE:SLOW]");
      await expect(page).toHaveURL(/\/c\/thr_/);
      await say(page, "/stop");
      await expect(answers(page)).toContainText("已停止");
      await expect(answers(page)).not.toContainText("定时"); // which has nothing to do with this
      await capture(page, "stopped");
      expect((await saved(request, "看新提交")).enabled).toBe(true);

      const { id } = await saved(request, "看新提交");
      await page.goto(chat);
      await follow(page, asks("把每天早上那个取消", "cancel_schedule", { schedule_id: id }));
      await expect(receipt(page)).toContainText("已停用定时「看新提交」（每天 08:30），不会再自己开始。");
      await capture(page, "canceled");
      await page.goto("/automations");
      await expect(it.getByRole("switch", { name: "启用 看新提交" })).not.toBeChecked();
      await expect(page.getByRole("heading", { name: "先停着" })).toBeVisible();
    });
  });

test("到点时 Alex 没开着，打开后补一次并写明本该几点", async ({ page, request, hubHome }) => {
  test.setTimeout(45_000);
  await say(page, asks("提醒我开会", "schedule", { what: "remind", seconds: 10800, then: "开会", name: "开会" }));
  await enter(page);
  await expect(receipt(page)).toContainText("定好了");
  due(hubHome, "开会", 40 * 60_000);
  await expect(news(page)).toContainText(/提醒你：开会\s*本该 .*\d\d:\d\d 提醒，那时 Alex 没在运行。/, { timeout: 25_000 });
  await expect.poll(() => unread(request)).toBe(0); // it is before his eyes
  await capture(page, "late");
});
