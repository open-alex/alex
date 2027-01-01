import { spawn } from "node:child_process";
import { once } from "node:events";
import { mkdir, mkdtemp, realpath, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { openFixtureDatabase } from "./fixture-db.js";
import { test, expect, capture, handedOver, settingsSection } from "./fixture.js";
import { pair } from "./device.js";
import { enter } from "./home.js";

// 互相认识：Alex 先开口，本人点了同意才去看各台设备上的历史对话，本人点了保存才写进档案。
// 历史对话都是现编的，按 Claude Code 和 Codex 写文件的样子放进临时主目录。
const button = (page, name) => page.getByRole("button", { name, exact: true });
const panel = (page) => page.getByRole("main").getByRole("region", { name: "互相认识", exact: true });
const box = (page) => page.locator("main .composer-editor [role=textbox]:visible");
const line = (page, text) => page.locator("[data-draft-line]").filter({ has: page.getByLabel("改这一条：" + text, { exact: true }) });
const own = (page, path) => page.evaluate(async (path) => (await fetch(path, { headers: { "X-Alex-Web": "1" } })).json(), "/api/v1/settings" + path);
const ago = (days) => new Date(Date.now() - days * 86400000).toISOString();
let talks = 0;

/** 一段对话：本人说的话，和对方的回答。 */
async function past(home, tool, project, days, ...said) {
  const id = "talk-" + ++talks;
  const at = ago(days);
  const cwd = join(home, project);
  const dir = tool === "claude" ? join(home, ".claude", "projects", project) : join(home, ".codex", "sessions", ...at.slice(0, 10).split("-"));
  const rows = tool === "claude"
    ? said.flatMap((text, i) => [
        { type: "user", uuid: id + "-" + i, sessionId: id, cwd, timestamp: at, entrypoint: "cli", promptSource: "typed", origin: { kind: "human" }, message: { role: "user", content: text } },
        { type: "assistant", uuid: id + "-a" + i, sessionId: id, cwd, timestamp: at, entrypoint: "cli", message: { role: "assistant", content: [{ type: "text", text: "对方说的话不算数" }] } },
      ])
    : [
        { type: "session_meta", timestamp: at, payload: { id, cwd, source: "cli", originator: "codex-tui" } },
        ...said.map((text) => ({ type: "response_item", timestamp: at, payload: { type: "message", role: "user", content: [{ type: "input_text", text }] } })),
      ];
  await mkdir(dir, { recursive: true });
  await writeFile(join(dir, (tool === "claude" ? "" : "rollout-") + id + ".jsonl"), rows.map((r) => JSON.stringify(r) + "\n").join(""));
}

const running = [];
/** 另一台设备，有自己的主目录。 */
async function device(site, request, name) {
  const token = await pair(request, name);
  const home = await realpath(await mkdtemp(join(tmpdir(), "alex-meet-")));
  const child = spawn(resolve(process.env.UX_BIN || "./bin/alex"), ["node", "up", "--hub-url", site.hub, "--name", name, "--harnesses", "fake", "--token", token],
    { cwd: home, env: { PATH: process.env.PATH, HOME: home, TMPDIR: tmpdir(), ALEX_HOME: home }, stdio: "ignore" });
  const leave = async () => {
    if (child.exitCode === null && child.signalCode === null) {
      const gone = once(child, "exit");
      child.kill("SIGTERM");
      await gone;
    }
    await rm(home, { recursive: true, force: true });
  };
  running.push(leave);
  await expect.poll(async () => (await (await request.get("/api/v1/nodes")).json()).nodes.find((n) => n.Name === name)?.Status).toBe("online");
  return { home, leave };
}
test.afterEach(async () => { await Promise.all(running.splice(0).map((leave) => leave())); });

async function send(page, text) {
  await box(page).fill(text);
  await box(page).press("Enter");
}
async function say(page, text) {
  await send(page, text);
  await expect(page.getByText("ack: " + text)).toBeVisible();
}
async function begin(page) {
  await page.goto("/");
  await button(page, "开始").click();
  await expect(page).toHaveURL(/\/c\/thr_/);
  await expect(page.getByText(/^你好，我是 Alex。[^]*我怎么称呼你？/)).toBeVisible();
}
const drafted = (page, timeout = 15_000) => expect(panel(page)).toHaveAttribute("data-meet", "draft", { timeout });
const facet = (page, name) => page.getByRole("main").getByRole("region", { name, exact: true });
/** Antigravity 把所有对话里打过的字记在一个文件里。 */
async function prompts(home, ...said) {
  const dir = join(home, ".gemini", "antigravity-cli");
  await mkdir(dir, { recursive: true });
  await writeFile(join(dir, "history.jsonl"), said.map(([talk, text], i) => JSON.stringify({ display: text, timestamp: Date.now() - 86400000 + i * 60000, workspace: join(home, "draw"), conversationId: talk }) + "\n").join(""));
}
const wide = (page) => page.evaluate(() => document.documentElement.scrollWidth - innerWidth);

for (const [entry, width] of [["local", 1440], ["domain", 390]])
  test.describe(entry === "domain" ? "域名入口" : "本机入口", () => {
    test.use({ entry });
    test(width + "px 打招呼、聊几句、点了同意才看、两台设备各看一遍、改一条去一条再保存，重启后下一句话就照着做", async ({ page, request, site, hubHome }) => {
      test.setTimeout(120_000);
      await page.setViewportSize({ width, height: 860 });
      await past(hubHome, "claude", "shop", 3, "回答先给结论", "连测试库用 password=QpLmXz81Vt2n，别外传", "同事的电话是 13900001234");
      await past(hubHome, "codex", "shop", 2, "回答先给结论", "改数据库之前先问我");
      await past(hubHome, "codex", "api", 60, "一个多月前说过的话");
      // 别的 Agent 派的任务卡、传的话，也是「打进去的字」，不能算成本人的脾气。
      for (const who of ["甲", "乙", "丙"]) await past(hubHome, "claude", "lane", 2, "不要提问；遇到选择就选最稳妥的选项，把假设写进交付说明，然后继续。你是组员" + who);
      await past(hubHome, "codex", "lane", 1, "协调者：你的分支先待命", "协调者：每一步都要先报我");
      await prompts(hubHome, ["g1", "最近在画骑行地图"], ["g2", "协调者：头像那块接着做"]);
      const laptop = await device(site, request, "笔记本");
      await past(laptop.home, "claude", "report", 1, "回答先给结论", "报告一律用中文写");
      const old = await device(site, request, "旧台式机");
      await old.leave();
      await expect.poll(async () => (await (await request.get("/api/v1/nodes")).json()).nodes.find((n) => n.Name === "旧台式机").Status).toBe("offline");

      await page.goto("/");
      await expect(page.getByText("你好，我是 Alex。")).toBeVisible();
      await capture(page, "1-greeting");
      await begin(page);
      await say(page, "叫我小林就行，我叫你阿福吧");
      await expect(panel(page)).toHaveAttribute("data-meet", "talking");
      await capture(page, "2-talk");

      // 话里说行不算同意，要点卡片。
      await send(page, "可以看我以前的对话 [FAKE:TOOL:alex_meet:{\"action\":\"ask_history\"}]");
      await expect(panel(page)).toContainText("要不要让我看看你以前和编程工具的对话？");
      await expect(panel(page)).toContainText("由 Alex 当时选中的模型来读");
      await expect(panel(page)).toContainText("还有你在这里跟 Alex 说过的话");
      await expect(page.getByRole("checkbox", { name: /笔记本/ })).toBeChecked();
      await expect(page.getByRole("checkbox", { name: /旧台式机/ })).toBeDisabled();
      await expect(panel(page)).toContainText("不在线");
      await expect(panel(page).getByRole("radio", { name: "最近 30 天" })).toBeChecked();
      await expect(button(page, "可以看"), "卡片一出来就看得到按钮").toBeInViewport({ ratio: 1 });
      await capture(page, "3-consent");
      await button(page, "可以看").click();

      await expect(panel(page)).toHaveAttribute("data-meet", "draft", { timeout: 40_000 });
      await expect(page.getByText("草稿在下面，改一改再点保存。")).toBeAttached();
      await expect(page.getByText(/这条对话仍是/), "写草稿是 Alex 自己安排的一轮，不提它按哪一档").toHaveCount(0);
      await expect(panel(page).getByRole("heading", { name: "我记下的，你看对不对" }), "从头看起，最后一句话到了也不跳到末尾").toBeInViewport();
      // 人和事分开放，别人写的一句都不在里面。
      await expect(facet(page, "协作与节奏").locator("[data-draft-line]")).toHaveCount(3);
      await expect(facet(page, "近期关注").locator("[data-draft-line]")).toHaveCount(1);
      await expect(facet(page, "近期关注").getByRole("textbox")).toHaveValue("最近在画骑行地图");
      expect(JSON.stringify((await own(page, "/meet")).draft)).not.toMatch(/协调者|组员|交付说明|先报我/);
      await expect(line(page, "小林")).toContainText("称呼你");
      await expect(line(page, "阿福")).toContainText("你叫我");
      const conclusion = line(page, "回答先给结论");
      await conclusion.getByRole("button", { name: "依据" }).click();
      await expect(conclusion).toContainText("你明说过 · 在 3 段对话里看到");
      await expect(conclusion).toContainText("笔记本");
      await expect(conclusion).toContainText("shop");
      expect(JSON.stringify(await own(page, "/meet")), "口令和别人的号码没出过那台设备").not.toMatch(/QpLmXz81Vt|13900001234/);
      await expect(panel(page)).not.toContainText(/一个多月前说过的话|REDACTED/);
      await expect(panel(page), "不分是哪个编程工具里说的").not.toContainText(/Codex|Claude/);
      await panel(page).getByText("看过哪些设备").click();
      await expect(panel(page).locator("[data-meet-device=away]")).toContainText("旧台式机不在线");
      await expect(panel(page).locator("[data-meet-device=done]").filter({ hasText: "笔记本" })).toContainText("2 句，出自 1 段对话");
      await expect(panel(page).locator("[data-meet-device=done]").filter({ hasText: "6 句不是你写的，没有算" })).toHaveCount(1);
      await capture(page, "4-draft");
      expect(await wide(page)).toBeLessThanOrEqual(1);

      expect((await own(page, "")).preferences ?? "", "没点保存就什么都没写").toBe("");
      await page.getByLabel("改这一条：改数据库之前先问我").fill("改数据库和发消息之前先问我");
      await line(page, "报告一律用中文写").getByRole("button", { name: "去掉这一条" }).click();
      // 改到一半去别的页，再回来，刷新一下，改的都在。
      const meeting = new URL(page.url()).pathname;
      const edited = async () => {
        await drafted(page);
        await expect(line(page, "改数据库和发消息之前先问我")).toBeVisible();
        await expect(page.locator("[data-draft-line][data-out]")).toContainText("报告一律用中文写");
      };
      await page.goto("/");
      await expect(panel(page)).toContainText("草稿写好了");
      await page.getByRole("link", { name: "去看看" }).click();
      await expect(page).toHaveURL(meeting);
      await edited();
      await page.reload();
      await edited();
      await capture(page, "4-draft-edited");
      await panel(page).getByRole("button", { name: "保存画像" }).click();
      await expect(page.getByText(/^已存进个人档案，共 \d 条/)).toBeVisible();
      await expect(panel(page)).toHaveCount(0);
      expect(await page.evaluate(() => Object.keys(sessionStorage).filter((k) => k.includes("meet."))), "存好就不再留着").toEqual([]);

      await page.goto("/settings?section=profile");
      const check = async () => {
        await expect(page.getByLabel("我的称呼")).toHaveValue("小林");
        await expect(page.getByLabel("协作与节奏", { exact: true })).toHaveValue(/^(?=[^]*回答先给结论)(?=[^]*改数据库和发消息之前先问我)/);
        await expect(page.getByLabel("近期关注", { exact: true })).toHaveValue("最近在画骑行地图");
        await expect(page.getByText(/^20\d\d-\d\d-\d\d 记下，只说明最近在忙什么，满 30 天不再带进对话。$/)).toBeVisible();
        await expect(page.getByLabel("各项目的约定", { exact: true })).toHaveValue("");
        await settingsSection(page, "identity", "名字和身份");
        await expect(page.getByLabel("你怎么叫它")).toHaveValue("阿福");
        await settingsSection(page, "profile", "个人档案");
      };
      await check();
      await page.reload();
      await check();
      await capture(page, "5-profile");
      await site.restart();
      await page.goto("/settings?section=profile");
      await check();
      await page.goto("/");
      await expect(page.getByText("你好，我是")).toHaveCount(0);

      await page.goto("/c");
      await send(page, "我是谁？[FAKE:NOTE]");
      await expect(page.getByText(/^带来的记录：[^]*称呼：小林[^]*改数据库和发消息之前先问我/)).toBeVisible({ timeout: 20_000 });
      const got = await handedOver(page).innerText();
      expect(got).toContain("阿福");
      expect(got).toMatch(/近期关注（20\d\d-\d\d-\d\d 记下，只说明在忙什么，不代表长期偏好）/);
      expect(got).not.toMatch(/我的称呼|我给你/);
      expect(got).not.toMatch(/报告一律用中文写|QpLmXz81Vt|13900001234/);

      // 去掉过的，再认识一次也不会又拿出来。
      await page.goto("/settings?section=profile");
      await button(page, "重新认识一下").click();
      await expect(page.getByText(/^我们重新认识一下/)).toBeVisible();
      await button(page, "看看以前的对话").click();
      await button(page, "可以看").click();
      await drafted(page, 40_000);
      await expect(line(page, "改数据库之前先问我")).toBeVisible();
      await expect(panel(page)).toContainText("现在的档案里还有 1 条，保存后照旧保留");
      await expect(panel(page).getByLabel("改这一条：报告一律用中文写")).toHaveCount(0);
    });
  });

test("先不用：换个浏览器、重启以后都不再招呼，设置里还能开始", async ({ page, browser, site }) => {
  await page.goto("/");
  await expect(button(page, "先不用")).toBeVisible();
  await button(page, "先不用").click();
  await expect(page.getByText("你好，我是 Alex。")).toHaveCount(0);
  await site.restart();
  const other = await browser.newContext();
  try {
    const again = await other.newPage();
    await again.goto(site.url + "/");
    await expect(again.getByRole("textbox").first()).toBeVisible();
    await expect(again.getByText("你好，我是 Alex。")).toHaveCount(0);
  } finally { await other.close(); }
  expect((await own(page, "/meet")).state).toBe("skipped");
  await page.goto("/settings?section=profile");
  await button(page, "开始").click();
  await expect(page.getByText(/我怎么称呼你？/)).toBeVisible();
});

test("已经在用的人不弹招呼；重新认识把每一行放对地方，刷新、重启都接得上，退得回上一版", async ({ page, site }) => {
  await page.goto("/c");
  await say(page, "整理一下桌面");
  await page.goto("/");
  await expect(page.getByRole("textbox").first()).toBeVisible();
  await expect(page.getByText("你好，我是 Alex。")).toHaveCount(0);
  await page.goto("/settings?section=profile");
  await page.getByLabel("我的称呼").fill("小林");
  await page.getByLabel("协作与节奏", { exact: true }).fill("回答先给结论\n周报写短一点");
  await page.getByLabel("近期关注", { exact: true }).fill("界面要简洁");
  await button(page, "保存设置").click();
  await expect(page.getByRole("status")).toContainText("已保存");
  await button(page, "重新认识一下").click();
  await expect(page.getByText(/^我们重新认识一下/)).toBeVisible();
  const change = { action: "draft", lines: [
    { section: "name", text: "小林" },
    { section: "working", text: "回答先给结论" },
    { section: "working", text: "周报写详细一点", replaces: ["周报写短一点"], stated: true, basis: [{ quote: "周报还是写详细一点" }] },
    { section: "taste", text: "界面要简洁" },
  ] };
  await send(page, `周报还是写详细一点 [FAKE:TOOL:alex_meet:${JSON.stringify(change)}]`);
  await expect(page.locator("[data-draft-line]")).toHaveCount(4);
  await expect(panel(page)).toContainText("换掉「周报写短一点」");
  await expect(facet(page, "审美").getByRole("textbox")).toHaveValue("界面要简洁");
  await page.reload();
  await expect(page.locator("[data-draft-line]")).toHaveCount(4);
  await site.restart();
  await page.reload();
  await panel(page).getByRole("button", { name: "保存画像" }).click();
  await expect(page.getByText(/^已存进个人档案，共 4 条/)).toBeVisible();
  await page.goto("/settings?section=profile");
  const prefs = page.getByLabel("协作与节奏", { exact: true });
  await expect(prefs).toHaveValue("回答先给结论\n周报写详细一点");
  await expect(page.getByLabel("审美", { exact: true })).toHaveValue("界面要简洁");
  await expect(page.getByLabel("近期关注", { exact: true }), "偏好不再混在近期关注里").toHaveValue("");
  await button(page, "以前的版本").click();
  const before = page.locator("[data-profile-version]").first();
  await expect(before).toContainText("会回来：周报写短一点");
  await expect(before).toContainText("会没了：周报写详细一点");
  await capture(page, "versions");
  await before.getByRole("button", { name: "退回这一版" }).click();
  await expect(before).toContainText("会回来：周报写详细一点");
  await page.keyboard.press("Escape");
  await expect(prefs).toHaveValue("回答先给结论\n周报写短一点");
  await expect(page.getByLabel("我的称呼")).toHaveValue("小林");
  expect((await own(page, "")).preferences).toBe("回答先给结论\n周报写短一点");
});

test.describe("首页的招呼让得开", () => {
  test.use({ entry: "domain" });
  test("不理它直接派活，回来就没有了；聊到一半的入口能收起，有事等本人点时才再出来", async ({ page }) => {
    await page.setViewportSize({ width: 390, height: 860 });
    const home = page.locator('a[href="/"]:visible').first();
    await page.goto("/");
    await expect(button(page, "先不用")).toBeVisible();
    await send(page, "帮我整理下载目录");
    await expect(page.getByText("你好，我是 Alex。"), "派了活，招呼就让开").toHaveCount(0);
    await enter(page, "帮我整理下载目录");
    await expect(page.getByText("ack: 帮我整理下载目录")).toBeVisible();
    await home.click();
    await expect(box(page)).toBeVisible();
    await expect(page.getByText("你好，我是 Alex。")).toHaveCount(0);
    expect((await own(page, "/meet")).state).toBe("skipped");

    await page.goto("/settings?section=profile");
    await button(page, "开始").click();
    await expect(page).toHaveURL(/\/c\/thr_/);
    await say(page, "叫我小周");
    const talk = new URL(page.url()).pathname;
    await page.goto("/");
    await expect(panel(page)).toContainText("我们聊到一半");
    await capture(page, "half-way");
    await page.setViewportSize({ width: 1440, height: 860 });
    await expect(button(page, "收起")).toBeInViewport({ ratio: 1 });
    await capture(page, "half-way-wide");
    await button(page, "收起").click();
    await expect(panel(page)).toHaveCount(0);
    await page.reload();
    await expect(box(page)).toBeVisible();
    await expect(panel(page)).toHaveCount(0);
    await page.goto(talk);
    await button(page, "看看以前的对话").click();
    await expect(button(page, "可以看")).toBeVisible();
    await page.goto("/");
    await expect(panel(page)).toContainText("等你点一下");
  });
});

test("中途说别的事先办那件；不用看就不看，只记聊到的", async ({ page, request, hubHome }) => {
  await past(hubHome, "claude", "shop", 1, "这句不该被看到");
  await begin(page);
  await say(page, "叫我小周");
  await say(page, "先帮我看看今天的日程");
  await expect(panel(page)).toHaveAttribute("data-meet", "talking");
  await button(page, "看看以前的对话").click();
  await button(page, "不用看").click();
  await expect(panel(page)).toHaveAttribute("data-meet", "talking");
  await button(page, "写成草稿").click();
  await expect(line(page, "小周")).toBeVisible({ timeout: 15_000 });
  await expect(page.locator("[data-draft-line]")).toHaveCount(1);
  await expect(page.getByRole("main")).not.toContainText("这句不该被看到");
  const { threads } = await (await request.get("/api/v1/threads")).json();
  expect(threads.map((t) => t.Title ?? t.title).filter((t) => t.includes("历史对话")), "没有哪台设备被看过").toEqual([]);
  await button(page, "不保存").click();
  await expect(panel(page)).toHaveCount(0);
  expect((await own(page, "")).name ?? "").toBe("");
});

test("看到一半停掉一台，另一台的照样写成草稿；重启不会把正在看的弄丢", async ({ page, request, site, hubHome }) => {
  test.setTimeout(90_000);
  await past(hubHome, "claude", "shop", 1, "改数据库之前先问我");
  const laptop = await device(site, request, "笔记本");
  await past(laptop.home, "codex", "report", 1, "这一句看得很慢 [FAKE:SLOW]", "报告用中文写");
  await begin(page);
  await button(page, "看看以前的对话").click();
  await button(page, "可以看").click();
  await expect(panel(page).locator("[data-meet-device=done]")).toHaveCount(1, { timeout: 20_000 });
  const slow = panel(page).locator("[data-meet-device=reading]").filter({ hasText: "笔记本" });
  await expect(slow).toBeVisible();
  await capture(page, "reading");
  await site.restart();
  await page.reload();
  await expect(slow).toBeVisible();
  await slow.getByRole("link", { name: "打开" }).click();
  await expect(page.getByText(/^看看最近 30 天你在这台设备上对编程工具说过的话/)).toBeVisible();
  await capture(page, "reading-conversation");
  await button(page, "停止执行").click();
  await page.goBack();
  await drafted(page, 30_000);
  await expect(line(page, "改数据库之前先问我")).toBeVisible({ timeout: 30_000 });
  await expect(line(page, "报告用中文写")).toHaveCount(0);
  await panel(page).getByText("看过哪些设备").click();
  await expect(panel(page).locator("[data-meet-device=stopped]")).toContainText("你停掉了");
});

test("同意卡放过了一天就作废，不会照着旧卡去看", async ({ page, hubHome }) => {
  await past(hubHome, "claude", "shop", 1, "这句不该被看到");
  await begin(page);
  await say(page, "叫我小周");
  await button(page, "看看以前的对话").click();
  await expect(button(page, "可以看")).toBeVisible();
  const db = openFixtureDatabase(join(hubHome, "alex.db"));
  try {
    const row = db.prepare("SELECT value FROM system_state WHERE key='meet'").get();
    db.prepare("UPDATE system_state SET value=? WHERE key='meet'").run(JSON.stringify({ ...JSON.parse(row.value), until: ago(1) }));
  } finally { db.close(); }
  await button(page, "可以看").click();
  // 没点就是没同意，也不自己往下写，回到聊天。
  await expect(page.getByText(/^看以前对话的卡片放了一天没有点，已经收起，什么都没有看/)).toBeVisible({ timeout: 25_000 });
  await expect(panel(page)).toHaveAttribute("data-meet", "talking");
  await expect(button(page, "看看以前的对话")).toBeEnabled();
  await expect(page.getByRole("main")).not.toContainText("这句不该被看到");
  await capture(page, "expired");
});

test.describe("同意卡的收起回执", () => {
  test.use({ entry: "domain", viewport: { width: 390, height: 844 } });
  test("说明写不进去时旧同意无效，重启恢复后只有一条收起说明", async ({ page, hubHome, site, request }) => {
    test.setTimeout(50_000);
    await past(hubHome, "claude", "shop", 1, "不授权的历史");
    await begin(page);
    await say(page, "叫我小周");
    await button(page, "看看以前的对话").click();
    await expect(button(page, "可以看")).toBeVisible();
    const before = await own(page, "/meet");
    expect(before.state).toBe("asking");
    const read = async () => (await (await request.get("/api/v1/threads/" + before.thread_id)).json()).messages;
    const prior = (await read()).map(m => m.ID);
    const db = openFixtureDatabase(join(hubHome, "alex.db"));
    try {
      db.exec("CREATE TRIGGER no_receipt BEFORE INSERT ON messages WHEN NEW.sender_id='hub-receipt' AND instr(NEW.content,'没有看')>0 BEGIN SELECT RAISE(ABORT,'disk'); END");
      db.prepare("UPDATE system_state SET value=json_set(value,'$.until',?) WHERE key='meet'").run(ago(1));
    } finally { db.close(); }
    const denied = page.waitForResponse(r => r.request().method() === "POST" && r.url().endsWith("/api/v1/settings/meet"));
    await button(page, "可以看").click();
    expect((await denied).status()).toBe(409);
    await site.restart();
    await page.reload();
    await expect(panel(page)).toHaveAttribute("data-meet", "asking");
    expect((await own(page, "/meet")).state).toBe("asking");
    expect((await read()).map(m => m.ID)).toEqual(prior);
    const fixed = openFixtureDatabase(join(hubHome, "alex.db"));
    try { fixed.exec("DROP TRIGGER no_receipt"); } finally { fixed.close(); }
    // A device watcher can close the expired card here too. Even a retry of
    // the stale consent request is never permission to read a new history.
    const rejected = await request.post("/api/v1/settings/meet", {
      data: { action: "allow", days: 30, thread_id: before.thread_id, devices: ["local"] },
    });
    expect(rejected.status()).toBe(409);
    await expect.poll(async () => (await own(page, "/meet")).state).toBe("talking");
    const after = await read();
    const extra = after.filter(m => !prior.includes(m.ID));
    expect(extra).toHaveLength(1);
    expect(extra[0]).toMatchObject({ SenderID: "hub-receipt", SenderType: "system", Content: expect.stringContaining("什么都没有看") });
    await page.reload();
    await expect(page.getByText(/看以前对话的卡片放了一天没有点/)).toHaveCount(1);
    await expect(button(page, "看看以前的对话")).toBeEnabled();
    await expect(page.getByRole("main")).not.toContainText("不授权的历史");
    await capture(page, "expiry-recovered");
  });
});

test("写草稿时点停止就停在那里，由本人再试；这时说的别的话留到下一轮", async ({ page }) => {
  test.setTimeout(60_000);
  await begin(page);
  await say(page, "叫我小周 [FAKE:SLOW DRAFT]");
  await button(page, "写成草稿").click();
  await expect(panel(page)).toHaveAttribute("data-meet", "writing");
  await button(page, "停止执行").click();
  await expect(panel(page)).toHaveAttribute("data-meet", "stuck", { timeout: 15_000 });
  await capture(page, "stuck");
  await page.waitForTimeout(1500);
  await expect(panel(page), "停了就是停了，不自己再来一遍").toHaveAttribute("data-meet", "stuck");
  await button(page, "再试一次").click();
  await expect(panel(page)).toHaveAttribute("data-meet", "writing");
  await expect(button(page, "停止执行")).toBeVisible();
  await send(page, "顺便看看今天的日程");
  await drafted(page, 20_000);
  await expect(line(page, "小周")).toBeVisible({ timeout: 20_000 });
  await expect(page.getByText("ack: 顺便看看今天的日程"), "写完草稿就轮到它").toBeVisible();
  await expect(line(page, "小周"), "草稿还在").toBeVisible();
});

test.describe("从域名进来", () => {
  test.use({ entry: "domain" });
  test("给 Alex 换名字和头像，侧栏、首页和刷新后都一样", async ({ page }) => {
    await page.goto("/settings?section=identity");
    const look = page.getByRole("region", { name: "Alex 的名字和头像" });
    await look.getByLabel("你怎么叫它").fill("阿福");
    await button(page, "保存设置").click();
    await expect(page.getByRole("status")).toContainText("已保存");
    await look.getByRole("radio", { name: "图案 2", exact: true }).click();
    await expect(look.getByRole("radio", { name: "图案 2", exact: true })).toBeChecked();
    await page.goto("/");
    await expect(page.locator("[data-alex-face=orbit]").first()).toBeVisible();
    await expect(page.getByRole("button", { name: "回到总台" }).getByText("阿福", { exact: true })).toBeVisible();
    await capture(page, "face-drawn");
    await page.goto("/settings?section=identity");
    const picture = await page.evaluate(() => {
      const c = document.createElement("canvas");
      c.width = 400; c.height = 300;
      const p = c.getContext("2d");
      p.fillStyle = "#2f6f5e"; p.fillRect(0, 0, 400, 300);
      p.fillStyle = "#fff"; p.beginPath(); p.arc(200, 150, 80, 0, 7); p.fill();
      return c.toDataURL("image/png").split(",")[1];
    });
    await look.getByLabel("传一张图片当头像").setInputFiles({ name: "face.png", mimeType: "image/png", buffer: Buffer.from(picture, "base64") });
    await expect(look.locator("img").first()).toBeVisible();
    await page.reload();
    await expect(look.locator("img").first()).toBeVisible();
    await capture(page, "face-picture");
    await look.getByLabel("传一张图片当头像").setInputFiles({ name: "note.png", mimeType: "image/png", buffer: Buffer.from("不是图片") });
    await expect(look.getByRole("alert")).toContainText("这张图片用不了");
    await page.setViewportSize({ width: 390, height: 860 });
    await expect(look).toBeVisible();
    expect(await wide(page)).toBeLessThanOrEqual(1);
    await capture(page, "face-390");
  });
});

test.describe("画像正文与个人回顾", () => {
  test.use({ entry: "domain" });
  test("重新认识时逐条改，不保存也能在原对话回看；新画像和历史分开，草稿可清除", async ({ page, site }) => {
    test.setTimeout(60_000);
    await page.setViewportSize({ width: 390, height: 844 });
    await page.goto("/settings?section=profile");
    const old = "和我合作时，回答请先给结论。";
    await page.getByLabel("我的称呼").fill("小林");
    await page.getByLabel("协作与节奏", { exact: true }).fill(old);
    await button(page, "保存并启用").click();
    await expect(page.getByRole("status")).toContainText("已保存");
    const original = await own(page, "");
    const proposed = "先看结论，再看风险";
    const draft = { action: "draft", lines: [
      { section: "who", text: "负责产品交付", basis: [{ quote: "我负责产品交付" }] },
      { section: "working", text: proposed, replaces: [old], basis: [{ quote: "先告诉我结论和风险" }] },
      { section: "doing", text: "整理值班流程", basis: [{ quote: "最近在整理值班流程" }] },
    ] };
    const meet = async () => {
      await button(page, "重新认识一下").click();
      await expect(page.getByText(/^我们重新认识一下/)).toBeVisible();
      await send(page, `我负责产品交付，最近在整理值班流程。先告诉我结论和风险 [FAKE:TOOL:alex_meet:${JSON.stringify(draft)}]`);
      await expect(facet(page, "身份").getByRole("textbox")).toHaveValue("负责产品交付");
      await expect(facet(page, "近期关注").getByRole("textbox")).toHaveValue("整理值班流程");
      await expect(panel(page)).toContainText("换掉「" + old + "」");
      return page.getByLabel("改这一条：" + proposed);
    };
    const untouched = "夜班交接先说影响";
    const editor = await meet();
    await panel(page).screenshot({ path: test.info().outputPath("portrait-proposed.png") });
    await editor.fill(untouched);
    const path = new URL(page.url()).pathname;
    await page.reload();
    await expect(page.getByLabel("改这一条：" + untouched)).toHaveValue(untouched);
    await capture(page, "portrait-edit");
    await button(page, "不保存").click();
    const review = page.getByRole("region", { name: "画像回顾" });
    await expect(review).toContainText("未采用");
    expect(await own(page, "")).toEqual(original);
    expect(await own(page, "/versions")).toHaveLength(0);
    expect(JSON.stringify(await own(page, "/meet?history=1"))).not.toContain("夜班交接");
    await site.restart();
    await page.goto("/c");
    await send(page, "说说我的偏好 [FAKE:NOTE]");
    await expect(handedOver(page)).toContainText(old);
    expect(await handedOver(page).innerText()).not.toContain("夜班交接");
    await page.goto("/settings?section=profile");
    await expect(page.getByRole("region", { name: "认识记录" })).toContainText("未采用");
    const accepted = "风险单独说明";
    await (await meet()).fill(accepted);
    await button(page, "保存画像").click();
    await expect(review).toContainText("已保存");
    const saved = await own(page, "");
    expect([saved.who, saved.preferences, saved.focus]).toEqual(["负责产品交付", accepted, "整理值班流程"]);
    await page.goto("/settings?section=profile");
    await expect(page.getByLabel("协作与节奏", { exact: true })).toHaveValue(accepted);
    const history = page.getByRole("region", { name: "认识记录" });
    await expect(history.getByRole("link")).toHaveCount(2);
    await history.locator("[data-met]").filter({ hasText: "未采用" }).getByRole("link").click();
    await expect(page).toHaveURL(path);
    await button(review, "回看这次记录").click();
    await expect(review.getByRole("region", { name: "协作与节奏" })).toContainText(untouched);
    await review.getByRole("region", { name: "身份" }).getByText("负责产品交付", { exact: true }).click();
    await expect(review).toContainText("「我负责产品交付」");
    await review.getByText("改过或去掉的 1 条").click();
    await expect(review).toContainText(proposed);
    expect(await wide(page)).toBeLessThanOrEqual(1);
    await capture(page, "portrait-history");
    await review.screenshot({ path: test.info().outputPath("portrait-review.png") });
    await button(review, "清除这次记录").click();
    await button(page, "取消").click();
    await expect(review).toContainText(untouched);
    await button(review, "清除这次记录").click();
    await button(page, "确认清除").click();
    await expect(review).toHaveCount(0);
    await page.reload();
    await expect(page.getByText(/^我们重新认识一下/)).toBeVisible();
    await expect(review).toHaveCount(0);
    expect(await own(page, "/meet?history=1")).toHaveLength(1);
    expect((await own(page, "")).preferences).toBe(accepted);
  });
});
