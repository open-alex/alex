import { createServer } from "node:http";
import { once } from "node:events";
import { test, expect, capture, settingsSection } from "./fixture.js";

const button = (page, name) => page.getByRole("button", { name, exact: true });
const trigger = (page) => page.locator("[data-perm-trigger]:visible");
const tier = (page, name) => page.getByRole("radio", { name: new RegExp("^" + name) });
const heard = (page, mode) => page.getByText("收到的档位：" + mode, { exact: true });

const still = (page) => page.evaluate(() => Promise.all(document.getAnimations().map((a) => a.finished.catch(() => {}))));

async function pick(page, mode) {
  await trigger(page).click();
  const menu = page.locator("[data-perm-popover]");
  await expect(menu).toBeVisible();
  await menu.locator(`[data-perm-option="${mode}"]`).click();
}

async function say(page, text) {
  await page.locator("main textarea:visible").fill(text);
  await page.getByRole("button", { name: /^(发送消息|发送)$/ }).click();
}

async function settle(page, mode) {
  await page.goto("/settings?section=permission");
  await page.locator(`[data-tier="${mode}"]`).click();
  if (mode === "bypass") await page.getByRole("alertdialog").getByRole("button", { name: "换到「完全放开」" }).click();
  await expect(page.locator(`[data-permission="${mode}"]`)).toBeVisible();
}

for (const width of [390, 1440]) {
  test(width + "px 设置里换一档马上生效，刷新和另一台设备都一样，新对话按它做，原来的不变", async ({ page, browser, storageState, ignoreHTTPSErrors, baseURL }) => {
    await page.setViewportSize({ width, height: 880 });
    await page.goto("/c");
    await expect(trigger(page)).toHaveText("自动");
    await say(page, "整理值班手册 [FAKE:TIER]");
    await expect(heard(page, "auto")).toBeVisible();
    const before = page.url();

    await page.goto("/settings");
    await settingsSection(page, "permission", "权限");
    await expect(tier(page, "自动")).toBeChecked();
    for (const program of ["cc", "codex", "agy", "pi"]) {
      await expect(page.locator(`[data-tier-notes="${program}"] dd`)).toHaveText([/\S/, /\S/, /\S/]);
    }
    await expect(page.locator('[data-tier-notes="agy"]')).toContainText("它没法中途问你");
    await expect(page.getByText("「自动」可能不问你就推送到当前仓库。")).toBeVisible();
    await capture(page, "auto");
    await page.locator('[data-tier="default"]').click();
    await expect(page.locator('[data-permission="default"]')).toBeVisible();
    await page.reload();
    await expect(tier(page, "询问")).toBeChecked();

    const other = await browser.newContext({ baseURL, storageState, ignoreHTTPSErrors });
    const phone = await other.newPage();
    await phone.goto("/settings?section=permission");
    await expect(tier(phone, "询问")).toBeChecked();
    await other.close();

    await page.goto("/");
    await expect(trigger(page)).toHaveText("询问");
    await say(page, "起草发布说明 [FAKE:TIER]");
    await expect(page).toHaveURL(/\/c\/./);
    await expect(heard(page, "default")).toBeVisible();

    await page.goto(before);
    await expect(trigger(page)).toHaveText("自动");
    await say(page, "再加一节交接 [FAKE:TIER]");
    await expect(heard(page, "auto")).toHaveCount(2);
  });

  test(width + "px 完全放开要先看过风险再确认，取消就不变，群聊还是只读", async ({ page, request, site }) => {
    await page.setViewportSize({ width, height: 880 });
    await page.goto("/settings?section=permission");
    const body = (more) => JSON.stringify({ default_permission: "bypass", ...more });
    const unread = await page.evaluate(async (body) => {
      const r = await fetch("/api/v1/config", { method: "PATCH", headers: { "Content-Type": "application/json", "X-Alex-Web": "1" }, body });
      return [r.status, await r.text()];
    }, body());
    expect(unread).toEqual([409, expect.stringContaining("先确认")]);
    // A program on the same machine, as the command line is one.
    const program = await fetch(site.hub + "/api/v1/config", { method: "PATCH", headers: { "Content-Type": "application/json" }, body: body({ confirmed: true }) });
    expect([program.status, await program.text()]).toEqual([403, expect.stringContaining("请在网页的设置里改")]);

    const dialog = page.getByRole("alertdialog");
    await page.locator('[data-tier="bypass"]').click();
    await expect(dialog).toContainText("推送代码，都不再问你");
    await expect(button(dialog, "取消")).toBeFocused();
    await still(page);
    await capture(page, "confirm");
    await button(dialog, "取消").click();
    await expect(dialog).toHaveCount(0);
    await page.reload();
    await expect(tier(page, "自动")).toBeChecked();

    await settle(page, "bypass");
    await expect(dialog).toHaveCount(0);
    await still(page);
    await capture(page, "full");
    await page.reload();
    await expect(tier(page, "完全放开")).toBeChecked();
    await page.goto("/c");
    await expect(trigger(page)).toHaveText("完全放开");
    await say(page, "整理值班手册 [FAKE:TIER]");
    await expect(heard(page, "bypass")).toBeVisible();
    await expect(page.locator("[data-bypass-banner]")).toHaveCount(0);

    const mock = createServer((_, res) => res.setHeader("content-type", "application/json").end('{"messages":[]}'));
    await once(mock.listen(0, "127.0.0.1"), "listening");
    try {
      const feishu = "/api/v1/channels/feishu/";
      await request.put(feishu + "config", { data: { mode: "http", base_url: "http://127.0.0.1:" + mock.address().port, default_tier: "workhorse", allowed_chat_ids: ["oc_ops"] } });
      const inbound = async (chat) => {
        const res = await request.post(feishu + "webhook", { data: { sender_id: "ou_test", msg_type: "text", message_id: "om_" + chat.chat_id, text: "看看这个 [FAKE:TIER]", ...chat } });
        expect(res.ok(), await res.text()).toBeTruthy();
        await page.goto("/c/" + (await res.json()).thread_id);
      };
      await inbound({ chat_id: "oc_dm", chat_type: "p2p" });
      await expect(heard(page, "bypass")).toBeVisible();
      await inbound({ chat_id: "oc_ops", chat_type: "group", is_mention: true });
      await expect(heard(page, "plan")).toBeVisible();
      await expect(trigger(page)).toHaveText("只读");
    } finally {
      mock.close();
    }
  });
}

test("在对话里换一档只影响这一条，刷新后还在，放开一条有提醒也能换回来", async ({ page }) => {
  await page.goto("/c");
  await pick(page, "bypass");
  await expect(page.locator("[data-bypass-banner]")).toContainText("都不再问你");
  await still(page);
  await capture(page, "banner");
  await button(page, "换回来").click();
  await expect(page.locator("[data-bypass-banner]")).toHaveCount(0);
  await expect(trigger(page)).toHaveText("自动");
  await trigger(page).click();
  await expect(page.locator("[data-perm-option]")).toHaveCount(3);
  await expect(page.locator('[data-perm-option="auto"]')).toHaveAttribute("aria-pressed", "true");
  await page.keyboard.press("Escape");
  await pick(page, "default");
  await say(page, "整理值班手册 [FAKE:TIER]");
  await expect(heard(page, "default")).toBeVisible();
  await expect(trigger(page)).toHaveText("询问");
  await page.reload();
  await expect(trigger(page)).toHaveText("询问");
  await say(page, "再加一节交接 [FAKE:TIER]");
  await expect(heard(page, "default")).toHaveCount(2);

  await button(page, "新建对话").click();
  await expect(trigger(page)).toHaveText("自动");
  await page.goto("/settings?section=permission");
  await expect(tier(page, "自动")).toBeChecked();

  // On the home page it is for one sentence.
  await page.goto("/");
  await pick(page, "default");
  await say(page, "起草发布说明 [FAKE:TIER]");
  await expect(page).toHaveURL(/\/c\/./);
  await expect(heard(page, "default")).toBeVisible();
  await page.goto("/");
  await expect(trigger(page)).toHaveText("自动");
});

test("以前设成只读的对话还是只读，选一档之后才动手", async ({ page, request }) => {
  const sent = await request.post("/api/v1/chat/send", { headers: { "X-Alex-Web": "1" }, data: { prompt: "整理值班手册 [FAKE:TIER]", harness: "fake", permission_mode: "plan" } });
  await page.goto("/c/" + (await sent.json()).thread_id);
  await expect(heard(page, "plan")).toBeVisible();
  await expect(trigger(page)).toHaveText("只读");
  await trigger(page).click();
  await expect(page.locator("[data-perm-plan]")).toContainText("现在只读");
  await expect(page.locator('[data-perm-option][aria-pressed="true"]')).toHaveCount(0);
  await capture(page, "read-only");
  await page.keyboard.press("Escape");
  await say(page, "再加一节交接 [FAKE:TIER]");
  await expect(heard(page, "plan")).toHaveCount(2);
  await pick(page, "auto");
  await say(page, "动手吧 [FAKE:TIER]");
  await expect(heard(page, "auto")).toBeVisible();
  await expect(trigger(page)).toHaveText("自动");
});

// Shaped like the real one: it tells which mode it is in, has no auto mode with
// some models, and reports what that mode stopped next to the result of the step.
const claude = `#!${process.execPath}
const { randomUUID } = require("node:crypto");
const args = process.argv.slice(2);
if (args[0] !== "-p") process.exit(0);
const line = (v) => console.log(JSON.stringify(v));
const asked = args[args.indexOf("--permission-mode") + 1];
const words = args.at(-1);
line({ type: "system", subtype: "init", session_id: randomUUID(), permissionMode: asked === "auto" && words.includes("小模型") ? "default" : asked });
if (words.includes("清掉旧数据")) {
  const id = "toolu_" + randomUUID();
  const lead = "Permission for this action was denied by the Claude Code auto mode classifier. Reason: ";
  const advice = " If you have other tasks that don't depend on this action, continue working on those.";
  line({ type: "assistant", message: { content: [{ type: "tool_use", id, name: "Bash", input: { command: "rm -rf ../old-data" } }] } });
  line({ type: "user", message: { content: [{ type: "tool_result", tool_use_id: id, is_error: true, content: lead + "[Irreversible Local Destruction] 没有点名这个目录" + advice }] },
    tool_result_meta: [{ id, non_execution_kind: "automode-blocked", refused_by: "auto_mode", denial_words: { lead, advice } }] });
}
const text = "启动时的档位：" + asked;
line({ type: "assistant", message: { content: [{ type: "text", text }] } });
line({ type: "result", is_error: false, result: text, usage: { input_tokens: 1, output_tokens: 1 } });
`;

test.describe("Claude", () => {
  test.use({ claude });
  test.beforeEach(async ({ request }) => {
    const set = await request.put("/api/v1/tiers/workhorse", { data: { candidates: [{ harness: "cc" }], is_default: true } });
    expect(set.ok()).toBeTruthy();
  });

  test("三档分别用什么参数启动它", async ({ page }) => {
    for (const [mode, native] of [["default", "default"], ["bypass", "bypassPermissions"], ["auto", "auto"]]) {
      await settle(page, mode);
      await page.goto("/c");
      await say(page, "整理值班手册");
      await expect(page.getByText("启动时的档位：" + native, { exact: true })).toBeVisible();
      await expect(page.locator("[data-perm-note]")).toHaveCount(0);
    }
  });

  for (const width of [390, 1440]) {
    test(width + "px 进不了自动时写明现在按询问执行和原因", async ({ page }) => {
      await page.setViewportSize({ width, height: 880 });
      await page.goto("/c");
      await say(page, "用小模型整理值班手册");
      const note = page.locator("[data-perm-note]");
      await expect(note).toContainText("Claude 这次没能进入「自动」，现在按「询问」执行");
      await expect(trigger(page)).toHaveText("询问");
      await page.reload();
      await expect(note).toBeVisible();
      await trigger(page).click();
      await expect(page.locator('[data-perm-option="auto"]')).toHaveAttribute("aria-pressed", "true");
      await still(page);
      await capture(page, "fell-back");
      await page.keyboard.press("Escape");
      await say(page, "再加一节交接");
      await expect(page.getByText("启动时的档位：auto", { exact: true })).toHaveCount(2);
      await expect(note).toHaveCount(0);
      await expect(trigger(page)).toHaveText("自动");
    });

    test(width + "px 自动模式拦下一步，对话里直接看到拦了什么、为什么", async ({ page }) => {
      await page.setViewportSize({ width, height: 880 });
      await page.goto("/c");
      await say(page, "清掉旧数据");
      const stopped = page.locator("[data-blocked-step]");
      await expect(stopped).toHaveText("自动模式拦下了 rm -rf ../old-data：[Irreversible Local Destruction] 没有点名这个目录");
      await expect(page.getByText("启动时的档位：auto", { exact: true })).toBeVisible();
      await page.reload();
      await expect(stopped).toBeInViewport();
      await capture(page, "stopped");
      await page.getByRole("button", { name: /被拦下/ }).click();
      await expect(page.locator('[data-trace-status="blocked"]')).toContainText("没有执行 rm -rf ../old-data");
      await capture(page, "stopped-open");
    });
  }
});
