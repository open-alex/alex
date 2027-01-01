import { execFileSync } from "node:child_process";
import { mkdir, rm, utimes, writeFile } from "node:fs/promises";
import { dirname, join } from "node:path";
import { openFixtureDatabase } from "./fixture-db.js";
import { showAll } from "./sidebar.js";
import { capture, expect, test } from "./fixture.js";

// 走域名入口，由真的设备程序去读一个临时用户目录里的记录。
test.use({ entry: "domain" });

const at = "2026-12-20T12:00:00Z";
const put = async (path, rows) => {
  await mkdir(dirname(path), { recursive: true });
  await writeFile(path, rows.map((row) => JSON.stringify(row)).join("\n") + "\n");
};
const codex = (home, id, text, cwd = "/work") => put(join(home, ".codex", "sessions", "2026", "12", "20", `rollout-${id}.jsonl`), [
  { type: "session_meta", timestamp: at, payload: { id, cwd, originator: "codex-tui", source: "cli" } },
  { type: "response_item", timestamp: at, payload: { type: "message", role: "user", id: "m" + id, content: [{ type: "input_text", text }] } },
  { type: "response_item", timestamp: at, payload: { type: "message", role: "assistant", id: "r" + id, content: [{ type: "output_text", text: "回答：" + text }] } },
]);
const cursor = (home, id, text) => put(join(home, ".cursor", "projects", "work", "agent-transcripts", id, id + ".jsonl"),
  [{ role: "user", message: { content: [{ type: "text", text: `<user_query>\n${text}\n</user_query>` }] } }]);

for (const width of [390, 1440]) {
  test(width + "px 在设备页扫描并登记其他工具里的会话，刷新和重启后还在，再扫不重复", async ({ page, request, site, hubHome }) => {
    for (let i = 0; i < 23; i++) await codex(hubHome, "codex-" + String(i).padStart(2, "0"), "排查慢查询 " + i);
    await cursor(hubHome, "cursor-1", "把结算页的按钮对齐");
    const [node] = (await (await request.get("/api/v1/nodes")).json()).nodes;
    await page.setViewportSize({ width, height: 900 });
    await page.goto("/nodes/" + node.ID);
    const card = page.getByRole("region", { name: "其他工具里的会话" });
    const rows = card.locator("[data-device-session]");
    await expect(card).toContainText("还没有扫描过");
    await card.getByRole("button", { name: "扫描并登记" }).click();
    await expect(rows).toHaveCount(6);
    await card.getByRole("button", { name: "还有 18 条，再看一些" }).click();
    await expect(rows).toHaveCount(24);

    await card.getByRole("radio", { name: "Cursor 1" }).click();
    await expect(rows).toHaveCount(1);
    await expect(rows).toContainText("把结算页的按钮对齐");
    await card.scrollIntoViewIfNeeded();
    expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(0);
    await capture(page, "device-sessions-" + width);

    await codex(hubHome, "codex-new", "刚聊的一段");
    await card.getByRole("button", { name: "重新扫描" }).click();
    await expect(card.getByRole("radio", { name: "全部 25" })).toBeVisible();
    await site.restart();
    await page.reload();
    await expect(card.getByRole("radio", { name: "全部 25" })).toBeVisible();
    await expect(card).toContainText("刚聊的一段");
    await expect(card, "全都导入完，进度就收走").not.toContainText("正文已导入");
  });
}

for (const width of [390, 1440]) {
  test(width + "px 按仓库给出归类建议，改掉一条再确认，项目页列出来，重扫后还在", async ({ page, request, hubHome }) => {
    const [node] = (await (await request.get("/api/v1/nodes")).json()).nodes;
    const shop = join(hubHome, "shop");
    execFileSync("git", ["init", "-q", shop]);
    execFileSync("git", ["-C", shop, "remote", "add", "origin", "https://example.org/me/shop.git"]);
    const headers = { "X-Alex-Web": "1" };
    await request.post("/api/v1/projects/map", { headers, data: { Action: "scan", Nodes: [node.ID] } });
    for (const project of [{ name: "小店", folders: [{ node_id: node.ID, path: shop }] }, { name: "值班", folders: [] }])
      expect((await request.post("/api/v1/projects", { headers, data: { description: "", mission_ids: [], ...project } })).ok()).toBe(true);
    await codex(hubHome, "in-shop", "修结算页", shop);
    await codex(hubHome, "alarm", "看一下报警", shop);
    await codex(hubHome, "elsewhere", "随便聊聊");

    await page.setViewportSize({ width, height: 900 });
    await page.goto("/nodes/" + node.ID);
    const card = page.getByRole("region", { name: "其他工具里的会话" });
    await card.getByRole("button", { name: "扫描并登记" }).click();
    await expect(card).toContainText("有 2 条归类建议");
    await expect(card.locator('[data-device-session="in-shop"]')).toContainText("me/shop");
    await expect(card.locator('[data-device-session="elsewhere"]')).toContainText("没归项目");
    await card.getByRole("button", { name: "核对建议" }).click();
    await expect(card.locator("[data-device-session]")).toHaveCount(2);
    await card.scrollIntoViewIfNeeded();
    expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(0);
    await capture(page, "review-" + width);
    await card.getByRole("button", { name: "「看一下报警」归到哪个项目" }).or(card.getByRole("combobox", { name: "「看一下报警」归到哪个项目" })).click();
    await page.getByRole("option", { name: "值班" }).click();
    await expect(card.locator("[data-device-session]")).toHaveCount(1);
    await card.getByRole("button", { name: "确认这 1 条" }).click();
    await expect(card.getByRole("button", { name: /^(确认这|核对建议)/ }), "确认完就收起来，也没有剩下的").toHaveCount(0);
    await expect(card.locator("[data-device-session]")).toHaveCount(3);
    const again = page.waitForResponse((r) => r.request().method() === "POST" && r.url().endsWith("/sessions"));
    await card.getByRole("button", { name: "重新扫描" }).click();
    expect((await again).ok()).toBe(true);
    await expect(card.getByRole("button", { name: "核对建议" })).toHaveCount(0);

    for (const [name, title] of [["小店", "修结算页"], ["值班", "看一下报警"]]) {
      const { id } = (await (await request.get("/api/v1/projects", { headers })).json()).find((p) => p.name === name);
      await page.goto("/projects/" + id);
      const listed = page.getByRole("region", { name: "其他工具里的会话" });
      await expect(listed.locator("[data-project-session]")).toHaveCount(1);
      await expect(listed).toContainText(title);
    }
    await capture(page, "project-" + width);

    // 左栏里和 Alex 的对话排在一起，点开是它自己的一页。
    const list = async () => {
      if (width < 700) await page.getByRole("navigation", { name: "页面" }).getByRole("button", { name: "对话" }).click();
      return page.getByRole("tree", { name: "对话" });
    };
    let tree = await list();
    const row = (title) => tree.getByRole("treeitem", { name: new RegExp("^" + title) });
    const only = (name) => page.getByRole("group", { name: "按状态筛选" }).getByRole("button", { name: new RegExp("^" + name) });
    await expect(page.locator("[data-thread-total]")).toHaveText("3");
    await only("全部").click();
    await expect(row("小店")).toBeVisible();
    await expect(row("没归项目")).toBeVisible();
    await only("进行中").click();
    await expect(tree.locator("[data-outside]")).toHaveCount(0);
    await only("最近").click();
    await expect(tree.locator("[data-outside]")).toHaveCount(0);
    await only("全部").click();
    await expect(row("修结算页")).toContainText("只读");
    await expect(tree.locator("[data-outside]")).toHaveCount(3);
    await expect(row("修结算页").locator("img")).toBeVisible();
    await expect(row("修结算页").locator("[data-ask], [data-pin]"), "不是 Alex 的对话，没有置顶和归到一件事").toHaveCount(0);
    await capture(page, "list-" + width);
    await page.getByRole("button", { name: "在对话里找" }).click();
    await page.keyboard.type("报警");
    await expect(tree.locator("[data-outside]")).toHaveCount(1);
    await row("看一下报警").click();
    await expect(page).toHaveURL(/\/nodes\/[^/]+\/sessions\/codex\/alarm$/);
    const one = page.locator("[data-outside-talk]").getByRole("region", { name: "看一下报警" });
    const talk = page.locator('[data-outside-talk="alarm"]');
    await expect(talk.locator("[data-user-message]")).toHaveText("看一下报警");
    await expect(talk).toContainText("回答：看一下报警");
    await expect(talk.locator("[data-read-only]")).toContainText("只能看");
    await expect(talk.locator("textarea")).toHaveCount(0);
    await expect(one).toContainText("alarm");
    await expect(one).toContainText("example.org/me/shop");
    expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(0);
    await capture(page, "one-" + width);
    await one.getByLabel("归到哪个项目").click();
    await page.getByRole("option", { name: "小店" }).click();
    await expect(one.getByLabel("归到哪个项目")).toContainText("小店");
    await page.reload();
    await expect(one.getByLabel("归到哪个项目")).toContainText("小店");
  });
}

for (const width of [390, 1440]) {
  test(width + "px 刚归好的老会话在左栏里先露着，自己收起来的项目不动", async ({ page, request, hubHome }) => {
    const day = 864e5, headers = { "X-Alex-Web": "1" };
    const [node] = (await (await request.get("/api/v1/nodes")).json()).nodes;
    for (let i = 0; i < 14; i++) {
      const id = "old-" + String(i).padStart(2, "0"), at = new Date(Date.now() - (30 + i) * day);
      await codex(hubHome, id, "老会话 " + id);
      await utimes(join(hubHome, ".codex", "sessions", "2026", "12", "20", `rollout-${id}.jsonl`), at, at);
    }
    expect((await request.post("/api/v1/projects", { headers, data: { name: "旧事", description: "", mission_ids: [], folders: [] } })).ok()).toBe(true);
    const [{ id: project }] = await (await request.get("/api/v1/projects", { headers })).json();
    expect((await request.post(`/api/v1/nodes/${node.ID}/sessions`, { headers })).ok()).toBe(true);
    const file = async (ids) => expect((await request.post(`/api/v1/nodes/${node.ID}/sessions/filing`, { headers, data: { sessions: ids.map((id) => ({ source: "codex", id, project_id: project })) } })).ok()).toBe(true);
    await file(Array.from({ length: 13 }, (_, i) => "old-" + String(i).padStart(2, "0")));

    // 归了一天以上的照旧收着。
    let later = false;
    await page.route(/\/api\/v1\/device-sessions$/, async (r) => {
      const json = await (await r.fetch()).json();
      if (later) for (const s of json.sessions) if (s.filed_at && s.id !== "old-12") s.filed_at = new Date(Date.now() - 2 * day).toISOString();
      await r.fulfill({ json });
    });
    await page.setViewportSize({ width, height: 900 });
    const open = async () => {
      await page.goto("/nodes");
      if (width < 700) await page.getByRole("navigation", { name: "页面" }).getByRole("button", { name: "对话" }).click();
      await showAll(page);
      return page.getByRole("tree", { name: "对话" });
    };
    let tree = await open();
    const head = () => tree.getByRole("treeitem", { name: /^旧事/ });
    const inside = () => tree.locator(`[data-outside]:not([inert] *)`).filter({ hasNotText: "old-13" });
    await expect(head(), "都是一个月前聊的，刚归好就展开").toHaveAttribute("aria-expanded", "true");
    await expect(inside()).toHaveCount(13);
    await capture(page, "filed-" + width);

    later = true;
    tree = await open();
    await expect(head(), "还有一条是刚归的").toHaveAttribute("aria-expanded", "true");
    await expect(tree.getByText("老会话 old-12"), "最早的那条也露着").toBeVisible();
    if (width > 700) await expect(inside(), "其余的先列 8 条").toHaveCount(9);

    await head().click();
    await expect(head()).toHaveAttribute("aria-expanded", "false");
    await expect.poll(async () => JSON.stringify(await (await request.get("/api/v1/settings/layout", { headers })).json())).toContain(project);
    await file(["old-13"]);
    tree = await open();
    await expect(head(), "他自己收起来的不动").toHaveAttribute("aria-expanded", "false");
  });
}

for (const width of [390, 1440]) {
  test(width + "px 导入的长会话从最后看起，往上翻接着取，原记录删了也还在", async ({ page, request, hubHome }) => {
    const headers = { "X-Alex-Web": "1" };
    const [node] = (await (await request.get("/api/v1/nodes")).json()).nodes;
    const path = join(hubHome, ".codex", "sessions", "2026", "12", "20", "rollout-long.jsonl");
    const said = (role, i) => ({ type: "response_item", timestamp: new Date(Date.parse(at) + i * 60e3).toISOString(), payload: { type: "message", role, id: role + i, content: [{ type: "text", text: role === "user" ? `第 ${i} 问` : `**第 ${i} 答**\n\n| 项 | 值 |\n|---|---|\n| a | ${i} |` }] } });
    await put(path, [{ type: "session_meta", timestamp: at, payload: { id: "long", cwd: "/work", originator: "codex-tui", source: "cli" } },
      ...Array.from({ length: 150 }, (_, i) => [said("user", i + 1), said("assistant", i + 1)]).flat()]);
    expect((await request.post(`/api/v1/nodes/${node.ID}/sessions`, { headers })).ok()).toBe(true);
    await expect.poll(async () => (await (await request.get(`/api/v1/nodes/${node.ID}/sessions`, { headers })).json()).imported).toBe(1);
    await rm(path);
    expect((await request.post(`/api/v1/nodes/${node.ID}/sessions`, { headers })).ok()).toBe(true);

    // 窄窗先折起设备名，放宽后面包屑要能重新量到可用的宽度。
    const computer = "文档工作室的 MacBook Pro";
    await page.route("**/api/v1/nodes", async route => {
      const response = await route.fetch();
      await route.fulfill({ response, json: { nodes: [{ ...node, Name: computer }] } });
    });
    await page.setViewportSize({ width: width === 1440 ? 280 : width, height: 844 });
    await page.goto(`/nodes/${node.ID}/sessions/codex/long`);
    const talk = page.locator('[data-outside-talk="long"]');
    await expect(talk.getByText("第 150 答"), "停在最后一句").toBeInViewport();
    await expect(talk.locator("table").last()).toBeVisible();
    await expect(talk.locator("[data-user-message]")).toHaveCount(100);
    const head = page.locator("main .k-head-bar");
    if (width === 1440) {
      await page.setViewportSize({ width, height: 900 });
      const device = head.getByRole("link", { name: computer, exact: true });
      await expect(device).toBeInViewport();
      expect(await device.evaluate(el => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(1);
    }
    await expect(head.getByText("第 1 问", { exact: true }), "翻到末尾仍能认出是哪段会话").toBeInViewport();
    await expect(talk.getByText("第 150 答")).toBeInViewport();
    expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(0);
    await capture(page, "transcript-" + width);
    await talk.getByRole("region", { name: "对话记录" }).evaluate((el) => (el.scrollTop = 0));
    await expect(talk.locator("[data-user-message]")).toHaveCount(150);
    await talk.getByRole("region", { name: "对话记录" }).evaluate((el) => (el.scrollTop = 0));
    await expect(talk.getByRole("region", { name: "第 1 问" })).toBeInViewport();
    await capture(page, "transcript-top-" + width);
  });
}

for (const width of [390, 1440]) {
  test(width + "px 登记后原记录找不到，说明只剩登记信息并能回设备重新扫描", async ({ page, request, hubHome }) => {
    const [node] = (await (await request.get("/api/v1/nodes")).json()).nodes;
    // 旧设备已经把失败原因报给 Hub，没有正文。
    const db = openFixtureDatabase(join(hubHome, "alex.db"));
    try {
      db.prepare("INSERT INTO device_sessions(node_id,source,session_id,title,words_of,words_note) VALUES (?,'codex','gone','排查超时','','设备上找不到这段记录了')").run(node.ID);
      db.prepare("INSERT INTO device_session_scans(node_id,source,at) VALUES (?,'codex',?)").run(node.ID, at);
    } finally { db.close(); }
    await page.setViewportSize({ width, height: 900 });
    await page.goto("/nodes/" + node.ID);
    const card = page.getByRole("region", { name: "其他工具里的会话" });
    await card.getByRole("button", { name: "排查超时", exact: true }).click();
    const talk = page.locator('[data-outside-talk="gone"]');
    await expect(talk).toContainText("设备上找不到这段记录了");
    await expect(talk).toContainText("只剩登记信息");
    await expect(talk).toContainText("重新扫描");
    await capture(page, "missing-" + width);
    await talk.getByRole("link", { name: "回到设备页" }).click();
    await codex(hubHome, "gone", "排查超时");
    await card.getByRole("button", { name: "重新扫描" }).click();
    await expect(card.getByRole("button", { name: "重新扫描" })).toBeEnabled();
    await card.getByRole("button", { name: "排查超时", exact: true }).click();
    await expect(talk).toContainText("回答：排查超时");
    await expect(talk).not.toContainText("只剩登记信息");
  });
}
