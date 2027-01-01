import { openFixtureDatabase } from "./fixture-db.js";
import { join } from "node:path";
import { test, expect, capture, visit, settingsSection, pickFrom } from "./fixture.js";
import { openBar } from "./home.js";
import { openItem } from "./items.js";

const config = "/api/v1/channels/feishu/config";

// The bot is saved but never started, so nothing leaves this computer.
async function setUpFeishu(request) {
  const saved = await request.put(config, {
    data: { enabled: true, mode: "ws", app_id: "cli_offline", app_secret: "offline", owner_open_id: "ou_owner", display_name: "回归机器人" },
  });
  expect(saved.ok()).toBeTruthy();
}

async function askForApproval(request) {
  const sent = await request.post("/api/v1/chat/send", { data: { prompt: "推送发布分支 [FAKE:APPROVAL]", harness: "fake" } });
  expect(sent.ok()).toBeTruthy();
  await expect.poll(async () => (await (await request.get("/api/v1/status")).json()).pending_approvals).toBe(1);
  return (await sent.json()).thread_id;
}

function change(home, sql, ...values) {
  const db = openFixtureDatabase(join(home, "alex.db"));
  try {
    expect(db.prepare(sql).run(...values).changes).toBe(1);
  } finally {
    db.close();
  }
}

// Alex waits 45 seconds before it tells the owner in private.
const letItWait = (home) =>
  change(home, "UPDATE approvals SET created_at=? WHERE status='pending'", new Date(Date.now() - 120_000).toISOString());

// The Hub looks every ten seconds.
const offline = "没送到：飞书没连上";
const heldBack = (request) =>
  expect
    .poll(async () => (await (await request.get("/api/v1/progress")).json()).owner[0].notice?.text, { timeout: 15_000 })
    .toBe(offline);

const fits = async (page) =>
  expect(await page.locator("main").evaluate((el) => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(1);

for (const width of [390, 1440]) {
  test("等你写明有没有发到飞书，没接飞书不显示，审批两处都写有效期 " + width, async ({ page, request, hubHome }) => {
    test.setTimeout(45_000);
    await page.setViewportSize({ width, height: 844 });
    const thread = await askForApproval(request);
    const card = page.locator("[data-next] [data-approval-row]");
    const open = () => openItem(page, "推送发布分支", { view: "mine", state: "you" });
    const row = page.locator("[data-approval-row]");
    const notice = page.locator("[data-owner-notice]");

    await open();
    await expect(card).toContainText("git push");
    letItWait(hubHome);
    await page.reload();
    await expect(card).toContainText("git push");
    await expect(notice).toHaveCount(0);
    await page.goto("/");
    await openBar(page);
    await expect(row.locator("[data-approval-deadline]")).toHaveText(/^有效到(今天|明天) \d{2}:\d{2}$/);
    await expect(row.locator("[data-approval-deadline]")).toBeInViewport();
    await expect(notice).toHaveCount(0);
    await capture(page, "no-feishu-overview");
    await page.goto("/c/" + thread);
    await expect(page.locator("[data-approval-card] [data-approval-deadline]")).toHaveText(/^有效到(今天|明天) \d{2}:\d{2}$/);
    await expect(page.locator("[data-approval-card] [data-approval-deadline]")).toBeInViewport();
    await capture(page, "deadline-chat");

    await setUpFeishu(request);
    await heldBack(request);
    await open();
    await expect(card.locator("[data-owner-notice]")).toHaveText(offline);
    await capture(page, "not-sent-progress");
    await fits(page);
    await page.goto("/");
    await openBar(page);
    await expect(row.locator("[data-owner-notice]")).toHaveText(offline);
    await expect(row.locator("[data-approval-deadline]")).toHaveText(/^有效到/);
    await capture(page, "not-sent-overview");
    await fits(page);
    await row.getByRole("link", { name: offline }).click();
    await expect(page).toHaveURL(/\/settings\?section=feishu$/);
    await expect(page.getByRole("button", { name: "启动监听" })).toBeVisible();

    // What the Hub records once the card has arrived. The sending itself is covered with the Feishu simulator.
    change(hubHome, "UPDATE outbox SET status='sent', updated_at=? WHERE idempotency_key LIKE 'notice-%'", new Date().toISOString());
    await open();
    await expect(card.locator("[data-owner-notice]")).toHaveText(/^已发到飞书 \d{2}:\d{2}$/);
    await capture(page, "sent-progress");
    await page.goto("/");
    await openBar(page);
    await expect(row.locator("[data-owner-notice]")).toHaveText(/^已发到飞书 \d{2}:\d{2}$/);
    await capture(page, "sent-overview");
    await fits(page);
  });

  test("需要我时发私聊默认打开，关掉后不再新增，重新打开后接着提醒 " + width, async ({ page, request, hubHome }) => {
    test.setTimeout(45_000);
    await page.setViewportSize({ width, height: 844 });
    const saved = async () => (await request.get(config)).json();
    await page.goto("/settings?section=notice");
    await expect(page.getByRole("switch", { name: "需要我时发私聊" })).toHaveCount(0);
    await setUpFeishu(request);
    await page.reload();
    const notify = page.getByRole("switch", { name: "需要我时发私聊" });
    await expect(notify).toBeChecked();
    await notify.scrollIntoViewIfNeeded();
    await capture(page, "switch-on");

    await notify.click();
    await expect(notify).not.toBeChecked();
    await expect.poll(async () => (await saved()).private_notices).toBe(false);
    await page.reload();
    await expect(notify).not.toBeChecked();
    await notify.scrollIntoViewIfNeeded();
    await capture(page, "switch-off");
    await fits(page);
    await settingsSection(page, "feishu", "连接");
    await page.getByLabel("群里带上最近几条").fill("12");
    await page.getByLabel("群里带上最近几条").press("Enter");
    await expect.poll(async () => (await saved()).context_window).toBe(12);
    expect((await saved()).private_notices).toBe(false);

    await askForApproval(request);
    letItWait(hubHome);
    const open = () => openItem(page, "推送发布分支", { view: "mine", state: "you" });
    await open();
    const card = page.locator("[data-next] [data-approval-row]");
    await expect(card).toContainText("git push");
    await expect(card.locator("[data-owner-notice]")).toHaveCount(0);

    await page.goto("/settings?section=notice");
    await notify.click();
    await expect.poll(async () => (await saved()).private_notices).toBe(true);
    await heldBack(request);
    await open();
    await expect(card.locator("[data-owner-notice]")).toHaveText(offline);
  });
}

test.describe("域名里的私聊提醒", () => {
  test.use({ entry: "domain", sealed: true, hubZone: "Asia/Shanghai" });
  for (const width of [390, 1440]) {
    test(width + "px 从设置进入提醒，分类与跨夜免打扰重启后仍在，关闭不代表批准", async ({ page, request, site }) => {
      test.setTimeout(45_000);
      await page.setViewportSize({ width, height: 844 });
      await setUpFeishu(request);
      const saved = async () => (await (await request.get(config)).json()).notice_preferences;
      await page.goto("/");
      await visit(page, "渠道");
      await settingsSection(page, "notice", "提醒");
      const approval = page.getByRole("switch", { name: "操作等我批准", exact: true });
      await expect(approval).toBeChecked();
      await approval.click();
      await expect.poll(async () => (await saved())?.muted).toEqual(["approval"]);
      await expect(page.getByText(/到期仍未批准/)).toBeVisible();
      const again = page.getByRole("switch", { name: "到期再提醒一次", exact: true });
      await expect(again).not.toBeChecked();
      await again.click();
      await expect.poll(async () => (await saved())?.remind_again).toBe(true);
      const dnd = page.getByRole("switch", { name: "免打扰时段", exact: true });
      await expect(dnd).not.toBeChecked();
      await dnd.click();
      const begin = page.getByLabel("每天开始", { exact: true });
      const end = page.getByLabel("每天结束", { exact: true });
      await expect(begin).toHaveValue("23:00");
      await expect(end).toHaveValue("08:30");
      await expect(page.getByText(/第二天 08:30/)).toBeVisible();
      await begin.fill("07:30");
      await end.fill("07:30");
      const save = page.getByRole("button", { name: "保存时段" });
      await expect(save).toBeDisabled();
      await expect(page.getByText("开始和结束时间不能相同")).toBeVisible();
      await begin.fill("22:15");
      await page.getByRole("switch", { name: "周末另设" }).click();
      await page.getByLabel("周末结束", { exact: true }).fill("10:15");
      await pickFrom(page, "免打扰时区", "Asia/Tokyo");
      await save.click();
      await expect.poll(async () => (await saved())?.quiet?.weekend?.end).toBe("10:15");
      await settingsSection(page, "feishu", "连接");
      await page.getByLabel("群里带上最近几条").fill("12");
      await page.getByLabel("群里带上最近几条").press("Enter");
      await expect.poll(async () => (await (await request.get(config)).json()).context_window).toBe(12);
      await settingsSection(page, "notice", "提醒");
      await site.restart();
      await page.reload();
      await expect(approval).not.toBeChecked();
      await expect(dnd).toBeChecked();
      await expect(again).toBeChecked();
      await expect(page.getByLabel("平日开始", { exact: true })).toHaveValue("22:15");
      await expect(page.getByLabel("周末结束", { exact: true })).toHaveValue("10:15");
      await expect(page.getByRole("combobox", { name: "免打扰时区" })).toHaveText("Asia/Tokyo");
      await expect(save).toHaveCount(0);
      await dnd.scrollIntoViewIfNeeded();
      await fits(page);
      await capture(page, "quiet-hours");
      await dnd.click();
      await expect.poll(async () => (await saved()).quiet.enabled).toBe(false);
      await page.reload();
      await expect(dnd).not.toBeChecked();
      await expect(approval).not.toBeChecked();
    });
  }
});
