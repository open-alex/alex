import { test, expect, capture } from "./fixture.js";
import { measure } from "./geometry.js";
import { publish } from "./publishing.js";
import { execFileSync } from "node:child_process";
import { mkdir, writeFile } from "node:fs/promises";
import { join } from "node:path";

// Every page made from components/kit, with what its addresses open. A page joins the list with the change that moves it to the kit.
const PAGES = ["/automations", "/automations?view=waits", "/automations?view=waits&state=ended",
  "/nodes", "/nodes/:local", "/nodes/:local/sessions/codex/one", "/nodes?view=repo", "/nodes?view=repo&by=device", "/nodes?view=repo&by=project",
  "/health", "/health?view=use", "/health?view=day",
  ...["profile", "scope", "appearance", "language", "menu", "identity", "instructions", "desk", "permission", "skills", "market", "mcp", "hooks", "login", "backup", "migration", "tiers", "executors", "judge", "feishu", "bots", "groups", "notice", "mine"].map((part) => "/settings?section=" + part), "/profiles/new",
  "/knowledge?view=ask", "/knowledge?view=all", "/knowledge?view=bin", ...["talk", "done", "feishu", "daily"].map((s) => "/knowledge?view=from&sec=" + s), "/projects",
  "/missions", ...["going", "done", "all", "all&as=out"].map((view) => "/missions?view=" + view)];

test.use({ entry: "domain", volume: true });
test("每一页正文居中，标题、行、按钮落在左右两条线上，窄到手机宽到 2560 都一样", async ({ page, request, hubHome }) => {
  test.setTimeout(600_000);
  for (const data of [
    { name: "晨报", kind: "cron", schedule_expr: "0 9 * * 1-5", prompt: "看一遍昨晚的告警，写成三句话", tier: "workhorse", enabled: true },
    { name: "交周报", kind: "once", schedule_expr: "2037-01-02 20:00", prompt: "提醒我交周报", enabled: false },
  ]) expect((await request.post("/api/v1/triggers", { data })).ok()).toBeTruthy();
  // One of each kind of thing to decide, one in use and one forgotten, and what each of them opens.
  const web = { "X-Alex-Web": "1" }, all = async () => (await request.get("/api/v1/settings/knowledge", { headers: web })).json();
  const keep = async (title, content) => {
    expect((await request.post("/api/v1/settings/memories", { data: { title, content } })).ok()).toBeTruthy();
    return (await all()).find((d) => d.content === content).id;
  };
  const entry = await keep("发布前要核对的几件事", "## 发布前\n\n- 核对版本号\n- 看一眼线上\n\n两处都对得上才算发布完。"), gone = await keep("旧的发布步骤", "先打包再复制");
  await keep("默认分支", "main"); const newer = await keep("默认分支", "release");
  expect((await request.post("/api/v1/settings/knowledge", { headers: web, data: { action: "forget", id: gone, revision: (await all()).find((d) => d.id === gone).revision, content: "" } })).ok()).toBeTruthy();
  const opened = [`/knowledge/${entry}`, `/knowledge/${gone}?view=bin`, `/knowledge?view=ask&ask=same:${newer}`];
  // A project with a repository, a plain folder, a matter, a conversation and two releases.
  const [node] = (await (await request.get("/api/v1/nodes")).json()).nodes, shop = join(hubHome, "shop"), notes = join(hubHome, "notes");
  execFileSync("git", ["init", "-q", shop]);
  execFileSync("git", ["-C", shop, "remote", "add", "origin", "https://example.org/me/shop.git"]);
  await mkdir(notes, { recursive: true });
  // One more repository that no project uses, and a session from another tool.
  execFileSync("git", ["init", "-q", "-b", "main", join(hubHome, "ledger")]);
  const told = join(hubHome, ".codex", "sessions", "2026", "12", "20");
  await mkdir(told, { recursive: true });
  await writeFile(join(told, "rollout-one.jsonl"), [
    { type: "session_meta", timestamp: "2026-12-20T12:00:00Z", payload: { id: "one", cwd: "/work", originator: "codex-tui", source: "cli" } },
    { type: "response_item", timestamp: "2026-12-20T12:00:00Z", payload: { type: "message", role: "user", id: "u", content: [{ type: "input_text", text: "核对上个月的账" }] } },
    { type: "response_item", timestamp: "2026-12-20T12:01:00Z", payload: { type: "message", role: "assistant", id: "a", content: [{ type: "output_text", text: "对过了，差一笔。" }] } },
  ].map((line) => JSON.stringify(line)).join("\n") + "\n");
  const post = async (path, data) => { const r = await request.post("/api/v1" + path, { headers: web, data }); expect(r.ok(), await r.text()).toBeTruthy(); return r.json(); };
  await post("/projects/map", { Action: "scan", Nodes: [node.ID] });
  await post(`/nodes/${node.ID}/sessions`, {});
  const { id } = await post("/projects", { name: "小店", description: "结算页和首页", folders: [{ node_id: node.ID, path: shop }, { node_id: node.ID, path: notes }] });
  await post("/missions", { title: "修好结算页", goal: "修好结算页", project_id: id });
  await post("/chat/send", { prompt: "看一眼首页图", harness: "fake", filed_in: id });
  await publish(hubHome, [
    { commit: "a".repeat(40), title: "修结算页", state: "queued", at: new Date().toISOString() },
    { commit: "b".repeat(40), title: "换首页图", state: "failed", reason: "用例红了", at: new Date().toISOString() },
  ], "shop-tool", "example.org/me/shop");
  opened.push(...["work", "place", "know", "ship", "set"].map((tab) => `/projects/${id}?tab=${tab}`));
  // One that made something and has standards, one that asks, one that broke, one that waits.
  const say = (data) => post("/chat/send", { harness: "fake", ...data }), ended = (id, status) => expect.poll(async () => (await (await request.get("/api/v1/threads/" + id)).json()).thread.Status).toBe(status);
  const check = (await post("/missions", { title: "核对到货清单", goal: "核对到货清单", milestones: ["核对品名", "核实签收数量"] })).mission.ID;
  const made = { result: { title: "核对到货清单", summary: "两种水果，账面合计 10 件" }, products: [{ kind: "finding", title: "库存汇总", note: "青柠 4 件，苹果 6 件", checked: "两遍都对得上", unchecked: "没有签收单" }], milestones: [{ number: 1, evidence: "清单里有青柠和苹果" }, { number: 2, reason: "没有签收单" }] };
  await ended((await say({ mission_id: check, prompt: "核对库存 [FAKE:TOOL:alex_product:" + JSON.stringify(made) + "]" })).thread_id, "completed");
  const asks = (await say({ prompt: "推送发布分支 [FAKE:APPROVAL]" })).thread_id, broke = (await say({ prompt: "查慢查询 [FAKE:503]" })).thread_id;
  await ended(broke, "failed");
  const later = (await post("/missions", { title: "上线后的检查", goal: "上线后的检查" })).mission.ID;
  await post(`/missions/${later}/wait`, { kind: "mission", mission_id: check, instruction: "看一眼线上" });
  opened.push(...["out", "check", "run", "talk"].map((tab) => `/missions/${check}?tab=${tab}`), ...[asks, broke, later].map((id) => "/missions/" + id));
  const off = [];
  for (const path of [...PAGES.map((path) => path.replace(":local", node.ID)), ...opened]) {
    await page.goto(path);
    await expect(page.locator(".k-page"), path).toBeVisible();
    await expect(page.getByText(/加载中|Loading/), path).toHaveCount(0);
    for (const width of [1280, 1440, 1920, 2560, 390]) {
      await page.setViewportSize({ width, height: 900 });
      await page.evaluate(() => Promise.all(document.getAnimations().filter((a) => a.timeline === document.timeline && a.effect?.getComputedTiming().endTime !== Infinity).map((a) => a.finished.catch(() => {}))));
      for (const what of await page.evaluate(measure)) off.push(`${path} ${width}px ${what}`);
    }
    await capture(page, path.replace(/\W+/g, "-"));
  }
  expect(off).toEqual([]);
  // And it does see one: pushed 6px aside, the page is off.
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto("/automations");
  await expect(page.locator(".k-column").first()).toBeVisible();
  await page.addStyleTag({ content: ".k-column { translate: 6px 0 }" });
  expect(await page.evaluate(measure)).not.toEqual([]);
});
