import { execFileSync } from "node:child_process";
import { existsSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { connect, pair } from "./device.js";
import { test, expect, capture, settledPanel } from "./fixture.js";
import { mode, openBar } from "./home.js";

// Looks around, and then its account is at the limit, if need be after a while.
const claude = `#!${process.execPath}
if (process.argv[2] !== "-p") process.exit(0);
const line = (v) => console.log(JSON.stringify(v));
line({ type: "system", subtype: "init", session_id: require("node:crypto").randomUUID() });
line({ type: "assistant", message: { content: [{ type: "tool_use", id: "toolu_1", name: "Bash", input: { command: "ls", description: "看看有什么" } }] } });
line({ type: "user", message: { content: [{ type: "tool_result", tool_use_id: "toolu_1", is_error: false, content: "" }] } });
while (require("node:fs").existsSync(__dirname + "/wait")) Atomics.wait(new Int32Array(new SharedArrayBuffer(4)), 0, 0, 50);
line({ type: "assistant", error: "rate_limit", message: { content: [{ type: "text", text: "You have reached your limit" }] } });
line({ type: "result", subtype: "success", is_error: true, api_error_status: 429, result: "You have reached your limit" });
`;

// Shaped like the real one: where its sandbox lets it write it just writes, and
// where it may only read it asks first.
const codex = `#!${process.execPath}
const { appendFileSync } = require("node:fs");
if (process.argv[2] === "--version") process.exit(0);
const line = (v) => console.log(JSON.stringify(v));
const say = (method, params) => line({ method, params });
const path = __dirname + "/note.md";
let change;
function end(status) {
  if (status === "completed") appendFileSync(path, "日期：周三\\n");
  say("item/completed", { item: { ...change, status } });
  say("item/completed", { item: { type: "agentMessage", id: "a1", text: status === "completed" ? "日期加好了" : "没有改，你没有同意" } });
  say("turn/completed", { turn: { id: "tu", status: "completed" } });
}
// Its own answer is written while the helper it sent out is still at work.
function withHelper() {
  const threadId = "helper";
  const step = { id: "h1", type: "commandExecution", command: "cat appendix.md" };
  say("item/completed", { item: { id: "s1", type: "collabAgentToolCall", tool: "spawnAgent", prompt: "查附录", status: "completed", receiverThreadIds: [threadId], agentsStates: { helper: { status: "pendingInit" } } } });
  say("turn/started", { threadId, turn: { id: "sub" } });
  say("item/completed", { item: { type: "agentMessage", id: "a3", text: "手册改好了：第一章重写，第二章补了表。附录让助手去查了。" } });
  say("turn/completed", { turn: { id: "tu", status: "completed" } });
  say("item/started", { threadId, item: { ...step, status: "inProgress" } });
  const look = setInterval(() => {
    if (!require("node:fs").existsSync(__dirname + "/limit")) return;
    clearInterval(look);
    say("item/completed", { threadId, item: { ...step, status: "completed", exitCode: 0, aggregatedOutput: "附录\\n" } });
    say("turn/completed", { threadId, turn: { id: "sub", status: "failed", error: { message: "You have hit your usage limit.", codexErrorInfo: "usageLimitExceeded" } } });
  }, 50);
}
require("node:readline").createInterface({ input: process.stdin }).on("line", (l) => {
  const { id, method, params, result } = JSON.parse(l);
  if (method === "thread/start" || method === "thread/resume") {
    line({ id, result: { thread: { id: "native" }, approvalsReviewer: params.approvalsReviewer } });
  } else if (method === "turn/start") {
    change = { id: "c" + id, type: "fileChange", changes: [{ path, kind: { type: "update", move_path: null }, diff: "@@ -1 +1,2 @@\\n+日期：周三" }] };
    line({ id, result: { turn: { id: "tu" } } });
    say("turn/started", { turn: { id: "tu" } });
    if (params.input[0].text.includes("装依赖")) {
      const entries = [{ path: { type: "path", path: __dirname + "/node_modules" }, access: "write" }, { path: { type: "glob_pattern", pattern: "**/.env" }, access: "deny" }];
      return line({ id: 91, method: "item/permissions/requestApproval", params: { itemId: "p1", cwd: __dirname, reason: "装依赖要下载", permissions: { network: { enabled: true }, fileSystem: { read: null, write: null, entries } } } });
    }
    if (params.input[0].text.includes("派助手")) return withHelper();
    say("item/started", { item: { ...change, status: "inProgress" } });
    if (params.sandboxPolicy?.type !== "readOnly") end("completed");
    else line({ id: 90, method: "item/fileChange/requestApproval", params: { itemId: change.id, reason: null } });
  } else if (method === "model/list") { // without models it counts as out of order and gets no work
    line({ id, result: { data: [{ model: "gpt-test", displayName: "GPT Test", isDefault: true, supportedReasoningEfforts: [{ reasoningEffort: "medium" }] }] } });
  } else if (id === 90) end(result.decision === "accept" ? "completed" : "declined");
  else if (id === 91) {
    say("item/completed", { item: { type: "agentMessage", id: "a2", text: "得到的权限：" + Object.keys(result.permissions).sort().join() } });
    say("turn/completed", { turn: { id: "tu", status: "completed" } });
  }
  else if (id !== undefined && method) line({ id, result: {} });
});
`;

test.use({ claude, codex, initialPermission: "auto", trace: "off" });

function asksFirst(entry, width) {
  test(`Claude 用完额度由 Codex 接着做，改文件前先来问，同意才写 ${entry} ${width}`, async ({ page, request, hubHome }) => {
    await page.setViewportSize({ width, height: 880 });
    const tier = await request.put("/api/v1/tiers/workhorse", { data: { candidates: [{ harness: "cc" }, { harness: "codex" }], is_default: true } });
    expect(tier.ok()).toBeTruthy();
    await page.goto("/c");
    await (await mode(page)).click();
    await page.locator('[data-perm-option="default"]').click();
    const say = async (text) => {
      await page.locator("main .composer-editor [role=textbox]:visible").fill(text);
      await page.getByRole("button", { name: "发送消息", exact: true }).click();
    };
    await say("在 note.md 里加上日期");
    await expect(page).toHaveURL(/\/c\/[^/]+$/);
    const thread = page.url().split("/").at(-1);

    const card = page.locator("[data-approval-card]");
    await expect(card).toContainText("请求编辑文件：note.md");
    await expect(card).toContainText("日期：周三");
    await expect(page.getByText(/Claude.*被限流或额度用完了，改由 Codex.*接着做/).first()).toBeVisible();
    await expect(page.getByText("额度用完", { exact: true })).toHaveCount(0);
    const note = join(hubHome, "note.md");
    expect(existsSync(note)).toBe(false);
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
    await capture(page, "takeover-asks");
    await card.getByRole("button", { name: "批准" }).click();
    await expect(page.getByText("日期加好了")).toBeVisible();
    await expect(card).toHaveCount(0);
    expect(readFileSync(note, "utf8")).toBe("日期：周三\n");
    await capture(page, "takeover-done");

    // The permission is still the one where the owner is asked first.
    await say("再加一行");
    await expect(card).toContainText("日期：周三");
    await page.goto("/");
    await openBar(page);
    const row = page.locator("[data-approval-row]", { hasText: "日期：周三" }); // Alex's own proposals after the limit may stand there too
    await expect(row).toBeVisible();
    await capture(page, "takeover-home");
    await row.getByRole("button", { name: "拒绝" }).click();
    await expect(row).toHaveCount(0);
    await page.goto("/c/" + thread);
    await expect(page.getByText("没有改，你没有同意")).toBeVisible();
    expect(readFileSync(note, "utf8")).toBe("日期：周三\n");
    await capture(page, "takeover-declined");
  });
}

// An explicit Auto preference survives a handoff.
function goesOnInAuto(entry, width) {
  test(`设置选了自动时，Codex 按「自动」接着做，不来问 ${entry} ${width}`, async ({ page, request, hubHome }) => {
    await page.setViewportSize({ width, height: 880 });
    const tier = await request.put("/api/v1/tiers/workhorse", { data: { candidates: [{ harness: "cc" }, { harness: "codex" }], is_default: true } });
    expect(tier.ok()).toBeTruthy();
    await page.goto("/c");
    await page.locator("main .composer-editor [role=textbox]:visible").fill("在 note.md 里加上日期");
    await page.getByRole("button", { name: "发送消息", exact: true }).click();
    await expect(page.getByText("日期加好了")).toBeVisible();
    await expect(page.getByText(/Claude.*被限流或额度用完了，改由 Codex.*接着做/).first()).toBeVisible();
    expect(readFileSync(join(hubHome, "note.md"), "utf8")).toBe("日期：周三\n");
    await expect(page.locator("[data-approval-card]")).toHaveCount(0);
    await expect(await mode(page)).toHaveText("自动");
    await expect(page.locator("[data-perm-note]")).toHaveCount(0);
    await capture(page, "takeover-auto");
  });
}

// Finding the next executor can take a while, here because another device with the
// same repository is slow to tell whether the directory is still there. Until then
// the turn is not over, and what to do once it is must not show up on the page for
// a moment.
function noAdvice(entry, width) {
  test(`换家的一两秒里，页面不叫本人等额度或重说 ${entry} ${width}`, async ({ page, request, hubHome, site }) => {
    await page.setViewportSize({ width, height: 880 });
    const tier = await request.put("/api/v1/tiers/workhorse", { data: { candidates: [{ harness: "cc" }, { harness: "codex" }], is_default: true } });
    expect(tier.ok()).toBeTruthy();
    // Only a device known to have the same repository is asked. The same path alone proves nothing.
    execFileSync("git", ["init", "-q", "-b", "main", hubHome]);
    execFileSync("git", ["-C", hubHome, "remote", "add", "origin", "https://example.invalid/team/notes.git"]);
    let probes = 0;
    const answers = {
      "hub.project_dir": ({ path }) => ({ path, vcs: "git", git_root: path, roots: [path], identity: { Path: path, Main: path, Remote: "example.invalid/team/notes" } }),
      "hub.workdir_info": ({ dir }) => new Promise((tell) => { probes++; setTimeout(tell, 1500, { dir, exists: false }); }),
    };
    const laptop = await connect(site.hub, "laptop", await pair(request, "laptop"), { workdir_probe: true, project_dirs: true, answers });
    const { nodes } = await (await request.get("/api/v1/nodes")).json();
    const project = await request.post("/api/v1/projects", { data: { name: "笔记", folders: nodes.map(({ ID }) => ({ node_id: ID, path: hubHome })) } });
    expect(project.ok(), await project.text()).toBeTruthy();
    const { repositories } = (await (await request.get("/api/v1/projects")).json()).find(({ name }) => name === "笔记");
    expect(repositories, "both devices have the same repository").toHaveLength(1);
    const wait = join(hubHome, "wait");
    writeFileSync(wait, "");
    const sent = await request.post("/api/v1/chat/send", { data: { prompt: "在 note.md 里加上日期", cwd: hubHome, node: "local", tier: "workhorse", permission_mode: "default" } });
    expect(sent.ok(), await sent.text()).toBeTruthy();
    await page.addInitScript(() => {
      window.__frames = [];
      const look = () => {
        const text = document.body?.innerText ?? "";
        if (text !== window.__frames.at(-1)?.text) window.__frames.push({ at: performance.now(), text });
        requestAnimationFrame(look);
      };
      requestAnimationFrame(look);
    });
    await page.goto("/c/" + (await sent.json()).thread_id);
    await expect(page.locator("[data-live-activity] [data-trace-cmd]")).toHaveText("已运行 ls");
    const before = probes;
    rmSync(wait);

    const notice = page.locator("[data-stopped]");
    await expect(notice).toContainText("额度用完了");
    await capture(page, "takeover-meanwhile");
    await expect(page.locator("[data-approval-card]")).toContainText("请求编辑文件：note.md");
    const frames = await page.evaluate(() => window.__frames);
    const first = (part) => frames.find(({ text }) => text.includes(part))?.at;
    expect(first("改由 Codex") - first("额度用完了"), "the switch took long enough to be seen").toBeGreaterThan(300);
    for (const part of ["放回输入框", "说「继续」", "换个模型"]) {
      expect(frames.filter(({ text }) => text.includes(part)).map(({ at }) => at), part).toEqual([]);
    }
    await expect(notice).toHaveCount(1);
    expect(probes, "the other device was asked while the switch was on").toBeGreaterThan(before);
    laptop.leave();
  });
}

// Agreeing gives Codex all it names, for the rest of the turn. So all of that has
// to be on the card, not just the directory it works in.
function saysWhatItWants(entry, width) {
  test(`Codex 要更多权限时，卡上写明联网和要写的目录 ${entry} ${width}`, async ({ page, request, hubHome }) => {
    await page.setViewportSize({ width, height: 880 });
    const sent = await request.post("/api/v1/chat/send", { data: { prompt: "装依赖", harness: "codex", permission_mode: "default" } });
    expect(sent.ok(), await sent.text()).toBeTruthy();
    await page.goto("/c/" + (await sent.json()).thread_id);
    const card = page.locator("[data-approval-card]");
    await expect(card).toContainText("请求在这一轮里放开权限：联网；写入 " + hubHome + "/node_modules");
    const content = card.locator("[data-approval-content]");
    for (const part of ["联网", "任意地址", "写入", hubHome + "/node_modules", "不许碰", "**/.env", "装依赖要下载"]) await expect(content).toContainText(part);
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
    await capture(page, "wants-more");
    await page.goto("/");
    await openBar(page);
    await expect(page.locator("[data-approval-row]", { hasText: "请求在这一轮里放开权限：联网" })).toBeVisible();
    await capture(page, "wants-more-home");
    await page.goBack();
    await card.getByRole("button", { name: "批准" }).click();
    await expect(page.getByText("得到的权限：fileSystem,network")).toBeVisible();
  });
}

// The answer is there while a helper is still at work, and stays the only one. If
// the helper does not get through, the page says so below it.
function answersFirst(entry, width) {
  test(`Codex 答完时助手还在做，答案先出来，助手没做完也说一声 ${entry} ${width}`, async ({ page, request, hubHome }) => {
    await page.setViewportSize({ width, height: 880 });
    const sent = await request.post("/api/v1/chat/send", { data: { prompt: "整理手册，派助手查附录", harness: "codex", permission_mode: "default" } });
    expect(sent.ok(), await sent.text()).toBeTruthy();
    await page.goto("/c/" + (await sent.json()).thread_id);
    const answer = page.getByText("附录让助手去查了。");
    const stop = page.getByRole("button", { name: "停止执行", exact: true });
    const checkHelper = async () => {
      const helper = page.locator("[data-live-activity] [data-agent-group]");
      const header = helper.locator(":scope > button");
      await expect(header).toContainText("查附录");
      if (await header.getAttribute("aria-expanded") === "false") await header.click();
      const command = helper.locator("[data-trace-cmd]");
      await settledPanel(helper);
      await expect(command).toHaveText(/^正在运行 cat appendix\.md/);
      await expect(command).toBeInViewport();
      expect((await command.boundingBox()).y).toBeGreaterThan((await answer.boundingBox()).y);
    };
    await expect(answer).toBeVisible();
    await checkHelper();
    await expect(stop).toBeVisible();
    await expect(answer).toHaveCount(1);
    await capture(page, "helper-at-work");
    await page.reload(); // it is kept, not just on this page
    await expect(answer).toHaveCount(1);
    await expect(stop).toBeVisible();
    await checkHelper();

    writeFileSync(join(hubHome, "limit"), "");
    const told = page.locator("[data-system-notice]", { hasText: "助手没做完：额度用完了。" });
    await expect(told).toBeVisible();
    await expect(stop).toHaveCount(0);
    await expect(page.getByText("执行中 · local")).toHaveCount(0); // nor in the list, a moment later
    await expect(answer).toHaveCount(1);
    expect((await told.boundingBox()).y).toBeGreaterThan((await answer.boundingBox()).y);
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
    await capture(page, "helper-failed");
  });
}

asksFirst("本机", 390);
asksFirst("本机", 1440);
goesOnInAuto("本机", 390);
noAdvice("本机", 390);
noAdvice("本机", 1440);
saysWhatItWants("本机", 390);
saysWhatItWants("本机", 1440);
answersFirst("本机", 390);
answersFirst("本机", 1440);
test.describe(() => {
  test.use({ entry: "domain" });
  asksFirst("域名", 1066);
  goesOnInAuto("域名", 1066);
  noAdvice("域名", 1066);
  saysWhatItWants("域名", 1066);
  answersFirst("域名", 1066);
});
