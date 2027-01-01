import { createServer } from "node:http";
import { once } from "node:events";
import { existsSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { openFixtureDatabase } from "./fixture-db.js";
import { decider, useDecider } from "./decider.js";
import { connect, pair } from "./device.js";
import { test, expect, capture, settingsSection } from "./fixture.js";
import { asks } from "./tools.js";
import { anew, enter, letGo, lineShut, mode } from "./home.js";

test.use({ initialPermission: "auto" });

const button = (page, name) => page.getByRole("button", { name, exact: true });
const trigger = (page) => page.locator("[data-perm-trigger]:visible");
const tier = (page, name) => page.getByRole("radio", { name: new RegExp("^" + name) });
const heard = (page, mode) => page.getByText("收到的档位：" + mode, { exact: true });

const still = (page) => page.evaluate(() => Promise.all(document.getAnimations().filter((a) => a.timeline === document.timeline && a.effect.getTiming().iterations < Infinity).map((a) => a.finished.catch(() => {}))));

async function pick(page, to) {
  await (await mode(page)).click();
  const menu = page.locator("[data-perm-popover]");
  await expect(menu).toBeVisible();
  await menu.locator(`[data-perm-option="${to}"]`).click();
  // 在同一张菜单里先写清楚，再点一下才放开。
  if (to === "bypass") await letGo(page).click();
}

async function say(page, text) {
  await page.locator("main .composer-editor [role=textbox]:visible").fill(text);
  await page.getByRole("button", { name: /^(发送消息|发送)$/ }).click();
}

async function settle(page, mode) {
  await page.goto("/settings?section=permission");
  await tier(page, { default: "询问", auto: "自动", bypass: "完全放开" }[mode]).click();
  if (mode === "bypass") await page.getByRole("alertdialog").getByRole("button", { name: "换到「完全放开」" }).click();
  await expect(page.locator(`[data-permission="${mode}"]`)).toBeVisible();
}

for (const width of [390, 1440]) {
  test(width + "px 设置里换一档马上生效，刷新和另一台设备都一样，新对话按它做，原来的不变", async ({ page, browser, storageState, ignoreHTTPSErrors, baseURL }) => {
    await page.setViewportSize({ width, height: 880 });
    await page.goto("/c");
    await expect(await mode(page)).toHaveText("自动");
    await say(page, "整理值班手册 [FAKE:TIER]");
    await expect(heard(page, "auto")).toBeVisible();
    const before = page.url();

    await page.goto("/settings");
    await settingsSection(page, "permission", "权限");
    await expect(tier(page, "自动")).toBeChecked();
    for (const program of ["cc", "codex", "agy", "pi"]) {
      await expect(page.locator(`[data-tier-notes="${program}"] dd`)).toHaveText([/\S/, /\S/, /\S/]);
    }
    await expect(page.locator('[data-tier-notes="agy"]')).toContainText("它动手之前不会问你，所以选「询问」时不交给它");
    await expect(page.getByText(/「自动」可能不问你就推送到当前仓库。/)).toBeVisible();
    await capture(page, "auto");
    await tier(page, "询问").click();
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
    await enter(page);
    await expect(heard(page, "default")).toBeVisible();

    await page.goto(before);
    await expect(await mode(page)).toHaveText("自动");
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
    await tier(page, "完全放开").click();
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

    const judge = await decider();
    const mock = createServer((_, res) => res.setHeader("content-type", "application/json").end('{"messages":[]}'));
    await once(mock.listen(0, "127.0.0.1"), "listening");
    try {
      const feishu = "/api/v1/channels/feishu/";
      await request.put(feishu + "config", { data: { mode: "http", base_url: "http://127.0.0.1:" + mock.address().port, default_tier: "workhorse", allowed_chat_ids: ["oc_ops"] } });
      const inbound = async (chat) => {
        const res = await request.post(feishu + "webhook", { data: { sender_id: "ou_test", msg_type: "text", message_id: "om_" + chat.chat_id, text: "看看这个 [FAKE:TIER]", ...chat } });
        expect(res.ok(), await res.text()).toBeTruthy();
        return (await res.json()).thread_id;
      };
      await page.goto("/c/" + await inbound({ chat_id: "oc_dm", chat_type: "p2p" }));
      await expect(heard(page, "bypass")).toBeVisible();
      // 群里的那一轮只读，这条对话在网页上只能看。
      await useDecider(request, judge);
      const threads = async () => ((await (await request.get("/api/v1/threads?groups=only")).json()).threads ?? []).map((it) => it.ID);
      const before = await threads();
      await inbound({ chat_id: "oc_ops", chat_type: "group", is_mention: true });
      let there;
      await expect.poll(async () => (there = (await threads()).find((id) => !before.includes(id)))).toBeTruthy();
      await page.goto("/c/" + there);
      await expect(heard(page, "plan")).toBeVisible();
      await expect(page.locator("[data-read-only]")).toContainText("只在群里回答");
      await expect(trigger(page)).toHaveCount(0);
      await capture(page, "group-read-only");
    } finally {
      mock.close();
      judge.close();
    }
  });
}

test("在对话里换一档只影响这一条，刷新后还在，放开一条有提醒也能换回来", async ({ page }) => {
  await page.goto("/c");
  await trigger(page).click();
  await page.locator('[data-perm-option="bypass"]').click();
  await expect(page.locator("[data-bypass-banner]")).toContainText("都不再问你");
  await still(page);
  await capture(page, "banner");
  await letGo(page).click();
  await expect(trigger(page)).toHaveText("完全放开");
  await pick(page, "auto");
  await expect(page.locator("[data-bypass-banner]")).toHaveCount(0);
  await expect(await mode(page)).toHaveText("自动");
  await trigger(page).click();
  await expect(page.locator("[data-perm-option]")).toHaveCount(3);
  await expect(page.locator('[data-perm-option="auto"]')).toHaveAttribute("aria-checked", "true");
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
  await expect(await mode(page)).toHaveText("自动");
  await page.goto("/settings?section=permission");
  await expect(tier(page, "自动")).toBeChecked();

  // The home composer resets so a different conversation does not inherit the choice.
  await page.goto("/");
  await anew(page);
  await pick(page, "default");
  await say(page, "起草发布说明 [FAKE:TIER]");
  await enter(page);
  await expect(heard(page, "default")).toBeVisible();
  await page.goto("/");
  await expect(await mode(page)).toHaveText("自动");
});

for (const width of [390, 1440]) {
  test(width + "px 放开一条的提醒说清能动整台设备，字和按钮都排得下", async ({ page }) => {
    await page.setViewportSize({ width, height: 880 });
    for (const where of ["home", "new", "chat"]) {
      await page.goto(where === "home" ? "/" : "/c");
      if (where === "chat") {
        await say(page, "整理值班手册");
        await expect(page.getByText("ack: 整理值班手册")).toBeVisible();
        // 回复可能比手机输入框收起更快。等「自动」收起来，再点输入框展开。
        if (width === 390) await expect(trigger(page)).toHaveCount(0);
      }
      const banner = page.locator("[data-bypass-banner]");
      await (await mode(page)).click();
      await page.locator('[data-perm-option="bypass"]').click();
      await expect(banner).toContainText("它能动整台设备，不只是当前目录。");
      await expect(banner).toContainText(where === "home" ? "自动归到旧对话时只管这一句" : "直到你换回来");
      await expect(banner).not.toContainText("就检查并提交");
      const keep = page.getByRole("menuitem", { name: "还是用自动" }), sure = letGo(page);
      await expect(sure).toHaveText("这条对话完全放开");
      await expect(keep, "回车不会放开").toBeFocused();
      await still(page);
      for (const one of [banner.locator(".hm-note"), keep, sure]) await expect(one).toBeInViewport({ ratio: 1 });
      await capture(page, where);
      await keep.click();
      await expect(await mode(page)).toHaveText("自动");
      await pick(page, "bypass");
      await expect(trigger(page)).toHaveText("完全放开");
      await trigger(page).click();
      await expect(page.locator("[data-perm-popover]")).toContainText(where === "chat" ? "只改这条对话" : where === "new" ? "只改这条新对话" : "手动选中的对话会记住这一档");
      await page.locator('[data-perm-option="auto"]').click();
      await expect(await mode(page), "换得回来").toHaveText("自动");
    }
  });
}

// The line in a conversation about a turn that does not have its tier.
const own = (page, turn, thread) => page.getByText(`这一轮按「${turn}」执行，这条对话仍是「${thread}」。`, { exact: true });

test("首页选的一档只管那一句：放进另一档的旧对话，那条对话不变，也写明这一轮按哪一档", async ({ page }) => {
  await page.goto("/c");
  await pick(page, "default");
  await say(page, "整理值班手册 [FAKE:TIER]");
  await expect(heard(page, "default")).toBeVisible();
  const thread = page.url().split("/").at(-1);
  await page.goto("/");
  await say(page, thread + " 再加一节交接 [FAKE:TIER]");
  await enter(page);
  await expect(page).toHaveURL(new RegExp(thread));
  await expect(heard(page, "default")).toHaveCount(2);
  await expect(page.getByText(/这条对话仍是/)).toHaveCount(0);
  await page.goto("/");
  await expect(await mode(page)).toHaveText("自动");
  await pick(page, "auto");
  await say(page, thread + " 放手做 [FAKE:TIER]");
  await enter(page);
  await expect(page).toHaveURL(new RegExp(thread));
  await expect(heard(page, "auto")).toBeVisible();
  await expect(own(page, "自动", "询问")).toBeVisible();
  await expect(trigger(page)).toHaveText("询问");
  await page.reload();
  await expect(trigger(page)).toHaveText("询问");
  await say(page, "核对一遍 [FAKE:TIER]");
  await expect(heard(page, "default")).toHaveCount(3);
});

for (const width of [390, 1440]) {
  test(width + "px 首页写着询问，这句放进自动的旧对话，就按询问做", async ({ page, request }) => {
    await page.setViewportSize({ width, height: 880 });
    const service = await decider({ "把旧的都删了 [FAKE:TIER]": ["say", "整理值班手册"] });
    try {
      await useDecider(request, service);
      await page.goto("/c");
      await say(page, "整理值班手册");
      await expect(page.getByText("ack: 整理值班手册")).toBeVisible();
      const old = page.url();
      await settle(page, "default");
      await page.goto("/");
      await expect(trigger(page)).toHaveText("询问");
      await say(page, "把旧的都删了 [FAKE:TIER]");
      await enter(page);
      await expect(page).toHaveURL(old);
      await expect(heard(page, "default")).toBeVisible();
      await expect(own(page, "询问", "自动")).toBeVisible();
      await expect(await mode(page)).toHaveText("自动");
      await capture(page, "own-tier");
      await say(page, "再加一节交接 [FAKE:TIER]");
      await expect(heard(page, "auto")).toBeVisible();
    } finally {
      service.close();
    }
  });
}

for (const [chosen, name, then, thenName] of [["bypass", "完全放开", "auto", "自动"], ["default", "询问", "default", "询问"]]) {
  test(`首页选了${name}的一句被放错对话，那条对话一直是原来的档，改到别处后按${thenName}做`, async ({ page, request }) => {
    const service = await decider({ "把旧的都删了 [FAKE:TIER]": ["say", "整理值班手册"] });
    try {
      await useDecider(request, service);
      await page.goto("/c");
      await say(page, "整理值班手册");
      await expect(page.getByText("ack: 整理值班手册")).toBeVisible();
      const wrong = page.url();
      await page.goto("/");
      await pick(page, chosen);
      await say(page, "把旧的都删了 [FAKE:TIER]");
      await enter(page);
      await expect(page).toHaveURL(wrong);
      await expect(heard(page, chosen)).toBeVisible();
      await expect(own(page, name, "自动")).toBeVisible();
      await expect(await mode(page)).toHaveText("自动");
      await expect(page.locator("[data-bypass-banner]")).toHaveCount(0);
      await capture(page, "wrong-place");

      // The pick goes along, but opens nothing that the settings do not.
      await button(page, "改到别的对话").last().click();
      await page.getByRole("dialog", { name: "这句话该去哪儿" }).getByRole("button", { name: "新开一条" }).click();
      await expect(page).not.toHaveURL(wrong);
      await expect(heard(page, then)).toBeVisible();
      await expect(trigger(page)).toHaveText(thenName);

      await page.goto(wrong);
      await expect(page.getByText("「把旧的都删了 ［FAKE:TIER］」这句改到了「新对话」。")).toBeVisible();
      await expect(page.getByRole("link", { name: "已改到另一条对话" })).toBeVisible();
      await expect(await mode(page)).toHaveText("自动");
      await say(page, "再加一节交接 [FAKE:TIER]");
      await expect(heard(page, "auto")).toBeVisible();
    } finally {
      service.close();
    }
  });
}

test("Alex 有事等你决定，答复时选了询问，就按询问接着做，对话也停在询问", async ({ page, request, hubHome }) => {
  await page.goto("/c");
  await say(page, asks("等 2 小时后再确认交付物", "wait", { until: "time", seconds: 7200, then: "确认交付物" }));
  await expect(page.getByText(/接着做：确认交付物/)).toBeVisible();
  const { waiting } = await (await request.get("/api/v1/progress", { headers: { "X-Alex-Web": "1" } })).json();
  // Its time to ask has come.
  const db = openFixtureDatabase(join(hubHome, "alex.db"));
  try {
    expect(db.prepare("UPDATE mission_workspace SET control_json=json_set(control_json,'$.ask_at',?) WHERE mission_id=?")
      .run(new Date(Date.now() - 2000).toISOString(), waiting[0].mission_id).changes).toBe(1);
  } finally {
    db.close();
  }
  await page.goto("/c/" + waiting[0].thread_id);
  await expect(page.getByRole("region", { name: "这件事等你决定" })).toBeVisible();
  await expect(await mode(page)).toHaveText("自动");
  await pick(page, "default");
  await say(page, "把旧的都删了 [FAKE:TIER]");
  await expect(heard(page, "default")).toBeVisible();
  await expect(trigger(page)).toHaveText("询问");
  await page.reload();
  await expect(trigger(page)).toHaveText("询问");
});

test("新开的一句停下来等批准，那条对话第一次读得慢，要批准的卡片照样出现", async ({ page }) => {
  await page.goto("/c");
  // What the page reads first is from the moment before it asked, and comes after the news of it.
  const asked = page.waitForResponse(async (r) => r.url().endsWith("/api/v1/progress") && (await r.json()).owner?.some((i) => i.approval_id));
  let first = true;
  await page.route(/\/api\/v1\/threads\/thr_[^/?]+(\?|$)/, async (route) => {
    if (!first || route.request().method() !== "GET") return route.continue();
    first = false;
    const response = await route.fetch();
    const before = { ...(await response.json()), approvals: null };
    await asked;
    await route.fulfill({ response, json: before });
  });
  await say(page, "推送发布分支 [FAKE:APPROVAL]");
  await expect(page.locator("[data-approval-card]")).toBeVisible();
  expect(first).toBe(false);
});

const tierOf = async (page, ...kinds) => {
  const set = await page.request.put("/api/v1/tiers/workhorse", { headers: { "X-Alex-Web": "1", Origin: new URL(page.url()).origin }, data: { candidates: kinds.map((harness) => ({ harness })), is_default: true } });
  expect(set.ok(), await set.text()).toBeTruthy();
};
const ready = (Harness, Capabilities = {}) => ({ Harness, Capabilities, Status: "ready" });

// Antigravity never asks before it acts.
test("选了询问就不交给不会问的执行器，原来归它的对话换人接着做，一个都不剩时说明原因", async ({ page, request, site }) => {
  const studio = await connect(site.hub, "studio", await pair(request, "studio"), { harnesses: [ready("agy")] });
  try {
    await page.goto("/c");
    await tierOf(page, "agy", "fake");
    await page.reload();
    await say(page, "整理值班手册");
    const turn = await studio.turn();
    expect([turn.harness, turn.permission_mode]).toEqual(["agy", "auto"]);
    studio.report(turn, "session.started", { cli_session_ref: "native", permission_mode: "auto" });
    studio.report(turn, "assistant.message", { text: "目录写好了" });
    studio.report(turn, "session.completed", {});
    await expect(page.getByText("目录写好了")).toBeVisible();

    await pick(page, "default");
    await say(page, "再加一节交接 [FAKE:TIER]");
    await expect(heard(page, "default")).toBeVisible();
    await expect(page.getByText(/Antigravity 动手之前不会问你，换到 local 接着做/)).toBeVisible();
    await capture(page, "handed-over");

    await button(page, "新建对话").click();
    await pick(page, "default");
    await say(page, "起草发布说明 [FAKE:TIER]");
    await expect(heard(page, "default")).toBeVisible();

    const why = page.getByText("现在没有别的执行器能用。Antigravity 动手之前不会问你，所以选「询问」时不交给它。换一个执行器，或者在网页上换一档权限再发");
    await tierOf(page, "agy");
    for (const path of ["/c", "/"]) {
      await page.goto(path);
      if (path === "/") await anew(page);
      await pick(page, "default");
      await say(page, "把旧的都删了");
      await expect(why).toBeVisible();
      await expect(page.locator("main .composer-editor [role=textbox]:visible")).toHaveValue("把旧的都删了");
      await capture(page, path === "/" ? "nobody-home" : "nobody-chat");
    }
  } finally {
    studio.leave();
  }
});

for (const [kind, name] of [["codex", "Codex"], ["cc", "Claude"]]) {
  test("限定了目录的设备在询问档照样直接改文件，选的时候和对话里都写明 " + name, async ({ page, request, site }) => {
    const site2 = await connect(site.hub, "limited", await pair(request, "limited"), { harnesses: [ready(kind, { asks: kind === "codex", edits: "/work/site" })] });
    const truth = "这台设备限定了目录，目录里的文件会直接改，不会先问";
    try {
      await page.goto("/c");
      await tierOf(page, kind);
      await page.reload();
      await trigger(page).click();
      await expect(page.locator("[data-perm-popover]")).toContainText(truth);
      await still(page);
      await capture(page, "picker");
      await page.locator('[data-perm-option="default"]').click();
      await say(page, "整理值班手册");
      const turn = await site2.turn();
      expect(turn.permission_mode).toBe("default");
      // Its own limits are all there is, so it reports no tier.
      site2.report(turn, "session.started", { cli_session_ref: "native", permission_mode: "" });
      await expect(page.locator("[data-perm-note]")).toContainText(kind === "codex" ? truth : "Claude Code 在这里只能读");
      await page.reload();
      await expect(page.locator("[data-perm-note]")).toBeVisible();
      await capture(page, "chat");
    } finally {
      site2.leave();
    }
  });
}

test("以前设成只读的对话还是只读，选一档之后才动手", async ({ page, request }) => {
  const sent = await request.post("/api/v1/chat/send", { headers: { "X-Alex-Web": "1" }, data: { prompt: "整理值班手册 [FAKE:TIER]", harness: "fake", permission_mode: "plan" } });
  await page.goto("/c/" + (await sent.json()).thread_id);
  await expect(heard(page, "plan")).toBeVisible();
  await expect(trigger(page)).toHaveText("只读");
  await trigger(page).click();
  await expect(page.locator("[data-perm-plan]")).toContainText("现在只读");
  await expect(page.locator('[data-perm-option][aria-checked="true"]')).toHaveCount(0);
  await capture(page, "read-only");
  await page.keyboard.press("Escape");
  await say(page, "再加一节交接 [FAKE:TIER]");
  await expect(heard(page, "plan")).toHaveCount(2);
  await pick(page, "auto");
  await say(page, "动手吧 [FAKE:TIER]");
  await expect(heard(page, "auto")).toBeVisible();
  await expect(await mode(page)).toHaveText("自动");
});

// It works until it is let go, notes how each turn was started, and takes a
// moment to stop, as the real one does.
const slow = `#!${process.execPath}
if (process.argv.includes("--version")) process.exit(0);
const fs = require("node:fs");
const line = (v) => console.log(JSON.stringify(v));
const words = process.argv.at(-1).trim().split("\\n").at(-1);
const mode = process.argv[process.argv.indexOf("--permission-mode") + 1];
line({ type: "system", subtype: "init", session_id: "native-" + process.pid, permissionMode: mode });
fs.appendFileSync(process.env.HOME + "/turns", JSON.stringify([words, mode]) + "\\n");
for (const s of ["SIGINT", "SIGTERM"]) process.on(s, () => setTimeout(() => process.exit(130), 1500));
(function finish() {
  if (!fs.existsSync(__filename)) return process.exit(0);
  if (!fs.existsSync(process.env.HOME + "/go")) return setTimeout(finish, 30);
  const text = "办好了：" + words;
  line({ type: "assistant", message: { content: [{ type: "text", text }] } });
  line({ type: "result", is_error: false, result: text, usage: { input_tokens: 1, output_tokens: 1 } });
  process.exit(0);
})();
`;

test.describe("任务在跑时换一档，紧接着再说一句", () => {
  test.use({ claude: slow });
  for (const [was, now, label] of [["auto", "default", "询问"], ["default", "auto", "自动"]]) {
    test("两句都按" + label + "跑，对话也停在" + label, async ({ page, hubHome }) => {
      test.setTimeout(60_000);
      const turns = () => (existsSync(join(hubHome, "turns")) ? readFileSync(join(hubHome, "turns"), "utf8").split("\n").slice(0, -1).map((l) => JSON.parse(l)) : []);
      const box = page.locator("main .composer-editor [role=textbox]:visible");
      await settle(page, was);
      await tierOf(page, "cc");
      await page.goto("/c");
      await say(page, "整理值班手册");
      await expect.poll(() => turns().length).toBe(1);
      await pick(page, now);
      const accepted = page.waitForResponse(r => r.url().endsWith("/chat/send") && r.request().postDataJSON()?.prompt === "换一档接着做");
      await say(page, "换一档接着做");
      await expect(box).toHaveValue("");
      // An empty composer only tells us the browser started sending. Reload
      // after the receipt here. followup.spec.js also covers a lost receipt.
      const got = await accepted;
      expect(got.ok()).toBeTruthy();
      expect(got.request().postDataJSON().permission_mode).toBe(now);
      expect(await got.finished()).toBeNull();
      await expect(page.locator("[data-sending]")).toHaveCount(0);
      await page.reload();
      await expect(trigger(page)).toHaveText(label);
      const next = page.waitForRequest(r => r.url().endsWith("/chat/send") && r.postDataJSON()?.prompt === "把旧的都删了");
      await say(page, "把旧的都删了");
      expect((await next).postDataJSON().permission_mode).toBeUndefined();
      await expect(box).toHaveValue("");
      await expect(trigger(page)).toHaveText(label);
      if (now === "default") await expect.poll(() => turns().length, { timeout: 20_000 }).toBe(2); // the running one was stopped
      writeFileSync(join(hubHome, "go"), "");
      await expect(page.getByText("办好了：把旧的都删了")).toBeVisible({ timeout: 20_000 });
      expect(turns()).toEqual([["整理值班手册", was], ["换一档接着做", now], ["把旧的都删了", now]]);
      await page.reload();
      await expect(trigger(page)).toHaveText(label);
      await capture(page, "in-the-end");
    });
  }
});

test.describe("新开的对话选了完全放开", () => {
  test.use({ claude: slow });
  for (const [width, from] of [[390, "首页"], [1440, "新对话"]]) {
    test(width + "px 从" + from + "说的：后面的话也是完全放开，跑着的时候和刷新以后都写着", async ({ page, hubHome }) => {
      test.setTimeout(60_000);
      const turns = () => (existsSync(join(hubHome, "turns")) ? readFileSync(join(hubHome, "turns"), "utf8").split("\n").slice(0, -1).map((l) => JSON.parse(l)) : []);
      await page.setViewportSize({ width, height: 880 });
      await page.goto(from === "首页" ? "/" : "/c");
      await tierOf(page, "cc");
      await page.reload();
      await pick(page, "bypass");
      await say(page, "把旧的都删了");
      if (from === "首页") await enter(page);
      await expect(page).toHaveURL(/\/c\/./);
      await expect.poll(turns).toEqual([["把旧的都删了", "bypassPermissions"]]);
      await expect(await mode(page)).toHaveText("完全放开");
      await page.reload();
      await expect(await mode(page)).toHaveText("完全放开");
      await capture(page, "while-it-runs");

      await say(page, "再加一节交接");
      await expect(page.locator("main .composer-editor [role=textbox]:visible")).toHaveValue("");
      expect(turns()).toHaveLength(1); // it is not stopped for that
      writeFileSync(join(hubHome, "go"), "");
      await expect(page.getByText("办好了：再加一节交接")).toBeVisible({ timeout: 20_000 });
      expect(turns()).toEqual([["把旧的都删了", "bypassPermissions"], ["再加一节交接", "bypassPermissions"]]);
      await page.reload();
      await expect(await mode(page)).toHaveText("完全放开");
      await expect(page.locator("[data-turn-perm]")).toHaveCount(0);
      await expect(page.getByText(/这条对话仍是/)).toHaveCount(0);
      await capture(page, "in-the-end");
    });
  }
});

test.describe("没等到结果，换成询问再发同一句", () => {
  test.use({ claude: slow });
  for (const from of ["对话里", "首页"]) {
    test(from + "发的：正在跑的先停下，按询问接着做，话只有一句", async ({ page, hubHome }) => {
      test.setTimeout(60_000);
      const turns = () => (existsSync(join(hubHome, "turns")) ? readFileSync(join(hubHome, "turns"), "utf8").split("\n").slice(0, -1).map((l) => JSON.parse(l)) : []);
      await page.goto(from === "首页" ? "/" : "/c");
      await tierOf(page, "cc");
      await page.reload();
      // It arrives, but the answer to it does not, and the page cannot ask about it yet.
      await page.route(/chat\/said\//, (r) => r.abort("internetdisconnected"));
      const open = from === "首页" && (await lineShut(page));
      let sent;
      await page.route(/(chat|intake)\/send$/, async (r) => { sent = r.request(); await r.fetch(); await r.abort("internetdisconnected"); }, { times: 1 });
      await say(page, "把旧的都删了");
      await expect.poll(() => turns().length).toBe(1);
      // This page asks until it knows and never sends the sentence twice. One that was
      // open since before does, under the same number, and with what is picked by then.
      const unsure = page.locator("[data-sending]");
      await expect(unsure).toContainText(/把旧的都删了\s*没等到回音，不知道送到没有/);
      await expect(page.locator("main .composer-editor [role=textbox]:visible")).toHaveValue("");
      const again = await page.request.post(sent.url(), { headers: { "X-Alex-Web": "1", Origin: new URL(page.url()).origin }, data: { ...sent.postDataJSON(), permission_mode: "default" } });
      expect(again.ok(), await again.text()).toBeTruthy();
      await expect.poll(() => turns().length, { timeout: 20_000 }).toBe(2); // the running one was stopped
      writeFileSync(join(hubHome, "go"), "");
      await page.unroute(/chat\/said\//);
      if (from === "首页") {
        open();
        await enter(page);
      }
      await expect(page).toHaveURL(/\/c\/./);
      await expect(unsure).toHaveCount(0);
      await expect(page.getByText("办好了：把旧的都删了")).toBeVisible({ timeout: 20_000 });
      expect(turns()).toEqual([["把旧的都删了", "auto"], ["把旧的都删了", "default"]]);
      await expect(trigger(page)).toHaveText("询问");
      await page.reload();
      await expect(page.getByText("办好了：把旧的都删了")).toBeVisible();
      await expect(page.locator("[data-user-message]")).toHaveText(["把旧的都删了"]);
      await expect(trigger(page)).toHaveText("询问");
      await capture(page, "sent-again");
    });
  }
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
  const long = words.includes("长命令");
  const command = long ? "echo " + "待核对的文件 ".repeat(35) + "末尾标志" : "rm -rf ../old-data";
  const reason = "[Irreversible Local Destruction] 没有点名这个目录" + (long ? "，" + "未确认的文件。".repeat(30) + "最后的原因" : "");
  line({ type: "assistant", message: { content: [{ type: "tool_use", id, name: "Bash", input: { command } }] } });
  line({ type: "user", message: { content: [{ type: "tool_result", tool_use_id: id, is_error: true, content: lead + reason + advice }] },
    tool_result_meta: [{ id, non_execution_kind: "automode-blocked", refused_by: "auto_mode", denial_words: { lead, advice } }] });
}
// Nobody answers for the reviewer: it does none of the steps and gives up.
if (asked === "auto" && words.includes("跑一下测试")) {
  const id = "toolu_" + randomUUID();
  line({ type: "assistant", message: { content: [{ type: "tool_use", id, name: "Bash", input: { command: "make test" } }] } });
  line({ type: "user", message: { content: [{ type: "tool_result", tool_use_id: id, is_error: true, content: "auto-mode-classifier is temporarily unavailable" }] },
    tool_result_meta: [{ id, non_execution_kind: "automode-unavailable" }] });
  line({ type: "assistant", message: { content: [{ type: "text", text: "没能检查，测试没有跑。" }] } });
  line({ type: "result", subtype: "error_during_execution", is_error: true, errors: ["Auto mode could not check some actions Claude tried, so they did not run: Bash (1 call)."] });
  process.exit(1);
}
const text = "启动时的档位：" + asked + (words.startsWith("[Alex] ") ? "，接着 " + args[args.indexOf("--resume") + 1].length : "");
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
      await expect(trigger(page).locator('[data-ic="lock"]')).toBeVisible();
      await expect(trigger(page)).toHaveAttribute("data-perm", "ask");
      await page.reload();
      await expect(note).toBeVisible();
      await trigger(page).click();
      await expect(page.locator('[data-perm-option="auto"]')).toHaveAttribute("aria-checked", "true");
      await still(page);
      await capture(page, "fell-back");
      await page.keyboard.press("Escape");
      await say(page, "再加一节交接");
      await expect(page.getByText("启动时的档位：auto", { exact: true })).toHaveCount(2);
      await expect(note).toHaveCount(0);
      await expect(await mode(page)).toHaveText("自动");
    });

    test(width + "px 自动审查没有响应：这一轮不算失败，按询问接着做，写明那一步没有执行", async ({ page }) => {
      await page.setViewportSize({ width, height: 880 });
      await page.goto("/c");
      await say(page, "跑一下测试");
      await expect(page.getByText("启动时的档位：default，接着 36", { exact: true })).toBeVisible();
      await expect(page.locator("[data-blocked-step]")).toContainText("make test");
      await expect(page.locator("[data-perm-note]")).toHaveText("Claude 的自动审查没有响应，这一轮改成逐条问你。你在 Claude 里放行过的步骤照样不问");
      await expect(trigger(page)).toHaveText("询问");
      await expect(page.locator("main")).not.toContainText("Auto mode could not check");
      await expect(page.locator("main")).not.toContainText("[Alex]");
      await page.reload();
      await expect(page.getByText("启动时的档位：default，接着 36", { exact: true })).toBeVisible();
      await still(page);
      await capture(page, "nobody-checks");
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
      await expect(page.locator("[data-f=proc]")).toHaveAttribute("aria-expanded", "false");
      await page.getByRole("button", { name: /1 次被拦下/ }).click();
      await expect(page.locator('[data-trace-status="blocked"]')).toHaveText("命令 rm -rf ../old-data被拦下");
      await capture(page, "stopped-open");
      const step = page.locator('[data-trace-status="blocked"]');
      await step.click();
      await expect(step).toHaveAttribute("aria-expanded", "true");
      const detail = page.locator("[data-shell-card]");
      await expect(detail.locator("pre")).toHaveText("$ rm -rf ../old-data\n[Irreversible Local Destruction] 没有点名这个目录");
      await step.click();
      await expect(detail).toBeHidden();
      await expect(stopped).toContainText("没有点名这个目录");
      await page.goto("/c");
      await say(page, "清掉旧数据，长命令");
      await expect(stopped).toContainText("最后的原因");
      await expect(stopped).not.toContainText("末尾标志");
      await expect(page.locator("[data-f=proc]")).toHaveAttribute("aria-expanded", "false");
      await page.getByRole("button", { name: /1 次被拦下/ }).click();
      await step.click();
      await expect(detail.locator("pre")).toContainText("末尾标志");
      await expect(detail.locator("pre")).toContainText("最后的原因");
      await expect(detail).not.toContainText("continue working on those");
      await expect(detail.getByRole("button", { name: "复制命令与输出" })).toBeVisible();
      await still(page);
      expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBeTruthy();
      await capture(page, "stopped-full-command");
      const bottom = await detail.locator("pre").evaluate((el) => {
        el.scrollTop = el.scrollHeight;
        return Math.abs(el.scrollHeight - el.clientHeight - el.scrollTop);
      });
      expect(bottom).toBeLessThanOrEqual(1);
      await capture(page, "stopped-full-reason");
    });
  }
});

test("首页选中一条对话完全放开，重启后仍记住，不改变其他对话和默认档，能换回来", async ({ page, site, request }) => {
  test.setTimeout(45_000);
  await page.goto("/c");
  await say(page, "整理手册 [FAKE:TIER]");
  await expect(heard(page, "auto")).toBeVisible();
  const first = page.url();
  await page.goto("/c");
  await say(page, "核对日志 [FAKE:TIER]");
  await expect(heard(page, "auto")).toBeVisible();
  const other = page.url();
  await page.goto("/");
  await page.locator("[data-auto-route-toggle]").click();
  await page.getByRole("menuitemradio", { name: /接着《整理手册/ }).click();
  await pick(page, "bypass");
  await say(page, "加一章 [FAKE:TIER]");
  await enter(page);
  await expect(page).toHaveURL(first);
  await expect(heard(page, "bypass")).toBeVisible();
  await expect(page.locator("[data-live-activity]")).toHaveCount(0);
  await site.restart();
  await page.reload();
  await expect(await mode(page)).toHaveText("完全放开");
  await say(page, "加目录 [FAKE:TIER]");
  await expect(heard(page, "bypass")).toHaveCount(2);
  await page.goto(other);
  await expect(await mode(page)).toHaveText("自动");
  await page.goto("/c");
  await expect(await mode(page)).toHaveText("自动");
  expect((await (await request.get("/api/v1/config")).json()).default_permission ?? "auto").toBe("auto");
  await page.goto(first);
  await expect(await mode(page)).toHaveText("完全放开");
  await pick(page, "default");
  await say(page, "再看一遍 [FAKE:TIER]");
  await expect(heard(page, "default")).toBeVisible();
  await page.reload();
  await expect(await mode(page)).toHaveText("询问");
  await capture(page, "narrowed");
});

test("首页给选中对话完全放开，回执未到时新开的另一件仍用默认档", async ({ page }) => {
  await page.goto("/c");
  await say(page, "整理手册 [FAKE:TIER]");
  await expect(heard(page, "auto")).toBeVisible();
  const first = page.url();
  await page.goto("/");
  await page.locator("[data-auto-route-toggle]").click();
  await page.getByRole("menuitemradio", { name: /接着《整理手册/, checked: false }).click();
  await pick(page, "bypass");

  const pending = Promise.withResolvers(), release = Promise.withResolvers();
  await page.route("**/api/v1/chat/send", async (route) => {
    const response = await route.fetch();
    pending.resolve();
    await release.promise;
    await route.fulfill({ response });
  }, { times: 1 });
  try {
    await say(page, "加目录 [FAKE:TIER]");
    await pending.promise;
    await expect(await mode(page)).toHaveText("自动");
    await anew(page);
    await say(page, "另写一份计划 [FAKE:TIER]");
  } finally {
    release.resolve();
  }

  await enter(page, "另写一份计划");
  await expect(page).not.toHaveURL(first);
  await expect(heard(page, "auto")).toBeVisible();
  await page.reload();
  await expect(await mode(page)).toHaveText("自动");
  await page.goto(first);
  await expect(heard(page, "bypass")).toBeVisible();
  await say(page, "再加一节 [FAKE:TIER]");
  await expect(heard(page, "bypass")).toHaveCount(2);
});
