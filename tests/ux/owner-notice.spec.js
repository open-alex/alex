import { DatabaseSync } from "node:sqlite";
import { join } from "node:path";
import { test, expect, capture } from "./fixture.js";
import { openBar } from "./home.js";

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
  const db = new DatabaseSync(join(home, "alex.db"));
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
    const card = page.locator("[data-progress-lane=owner] article");
    const row = page.locator("[data-approval-row]");
    const notice = page.locator("[data-owner-notice]");

    await page.goto("/progress");
    await expect(card).toContainText("推送发布分支");
    letItWait(hubHome);
    await page.reload();
    await expect(card).toContainText("推送发布分支");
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
    await page.goto("/progress");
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
    await expect(page).toHaveURL(/\/channels$/);
    await expect(page.getByRole("button", { name: "启动监听" })).toBeVisible();

    // What the Hub records once the card has arrived. The sending itself is covered with the Feishu simulator.
    change(hubHome, "UPDATE outbox SET status='sent', updated_at=? WHERE idempotency_key LIKE 'notice-%'", new Date().toISOString());
    await page.goto("/progress");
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
    await page.goto("/channels");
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
    await page.getByLabel("群里 @ 它时带上最近几条消息").fill("12");
    await page.getByRole("button", { name: "保存设置" }).click();
    await expect.poll(async () => (await saved()).context_window).toBe(12);
    expect((await saved()).private_notices).toBe(false);

    await askForApproval(request);
    letItWait(hubHome);
    await page.goto("/progress");
    const card = page.locator("[data-progress-lane=owner] article");
    await expect(card).toContainText("推送发布分支");
    await expect(card.locator("[data-owner-notice]")).toHaveCount(0);

    await page.goto("/channels");
    await notify.click();
    await expect.poll(async () => (await saved()).private_notices).toBe(true);
    await heldBack(request);
    await page.goto("/progress");
    await expect(card.locator("[data-owner-notice]")).toHaveText(offline);
  });
}
