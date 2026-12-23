import { existsSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { connect, pair } from "./device.js";
import { test, expect, capture } from "./fixture.js";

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

test.use({ claude, codex, trace: "off" });

function asksFirst(entry, width) {
  test(`Claude 用完额度由 Codex 接着做，改文件前先来问，同意才写 ${entry} ${width}`, async ({ page, request, hubHome }) => {
    await page.setViewportSize({ width, height: 880 });
    const tier = await request.put("/api/v1/tiers/workhorse", { data: { candidates: [{ harness: "cc" }, { harness: "codex" }], is_default: true } });
    expect(tier.ok()).toBeTruthy();
    await page.goto("/c");
    await page.locator("[data-perm-trigger]:visible").click();
    await page.locator('[data-perm-option="default"]').click();
    const say = async (text) => {
      await page.locator("main textarea:visible").fill(text);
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

// Nobody has chosen a permission here. That is auto, before and after the change.
function goesOnInAuto(entry, width) {
  test(`没选过权限时，Codex 按「自动」接着做，不来问 ${entry} ${width}`, async ({ page, request, hubHome }) => {
    await page.setViewportSize({ width, height: 880 });
    const tier = await request.put("/api/v1/tiers/workhorse", { data: { candidates: [{ harness: "cc" }, { harness: "codex" }], is_default: true } });
    expect(tier.ok()).toBeTruthy();
    await page.goto("/c");
    await page.locator("main textarea:visible").fill("在 note.md 里加上日期");
    await page.getByRole("button", { name: "发送消息", exact: true }).click();
    await expect(page.getByText("日期加好了")).toBeVisible();
    await expect(page.getByText(/Claude.*被限流或额度用完了，改由 Codex.*接着做/).first()).toBeVisible();
    expect(readFileSync(join(hubHome, "note.md"), "utf8")).toBe("日期：周三\n");
    await expect(page.locator("[data-approval-card]")).toHaveCount(0);
    await expect(page.locator("[data-perm-trigger]:visible")).toHaveText("自动");
    await expect(page.locator("[data-perm-note]")).toHaveCount(0);
    await capture(page, "takeover-auto");
  });
}

// Finding the next executor can take a while, here because another device is slow
// to tell whether it has the directory. Until then the turn is not over, and what
// to do once it is must not show up on the page for a moment.
function noAdvice(entry, width) {
  test(`换家的一两秒里，页面不叫本人等额度或重说 ${entry} ${width}`, async ({ page, request, hubHome, site }) => {
    await page.setViewportSize({ width, height: 880 });
    const tier = await request.put("/api/v1/tiers/workhorse", { data: { candidates: [{ harness: "cc" }, { harness: "codex" }], is_default: true } });
    expect(tier.ok()).toBeTruthy();
    const slow = { "hub.workdir_info": ({ dir }) => new Promise((tell) => setTimeout(tell, 1500, { dir, exists: false })) };
    const laptop = await connect(site.hub, "laptop", await pair(request, "laptop"), { workdir_probe: true, answers: slow });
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
    await expect(page.getByRole("button", { name: "执行了 1 条命令" })).toBeVisible();
    rmSync(wait);

    const notice = page.locator("[data-stopped]");
    await expect(notice).toContainText("额度用完了");
    await capture(page, "takeover-meanwhile");
    await expect(page.locator("[data-approval-card]")).toContainText("请求编辑文件：note.md");
    const frames = await page.evaluate(() => window.__frames);
    const first = (part) => frames.find(({ text }) => text.includes(part))?.at;
    expect(first("改由 Codex") - first("额度用完了"), "the switch took long enough to be seen").toBeGreaterThan(1000);
    for (const part of ["放回输入框", "说「继续」", "换个模型"]) {
      expect(frames.filter(({ text }) => text.includes(part)).map(({ at }) => at), part).toEqual([]);
    }
    await expect(notice).toHaveCount(1);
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
    await expect(page.locator("[data-approval-row]", { hasText: "请求在这一轮里放开权限：联网" })).toBeVisible();
    await capture(page, "wants-more-home");
    await page.goBack();
    await card.getByRole("button", { name: "批准" }).click();
    await expect(page.getByText("得到的权限：fileSystem,network")).toBeVisible();
  });
}

asksFirst("本机", 390);
asksFirst("本机", 1440);
goesOnInAuto("本机", 390);
noAdvice("本机", 390);
noAdvice("本机", 1440);
saysWhatItWants("本机", 390);
saysWhatItWants("本机", 1440);
test.describe(() => {
  test.use({ entry: "domain" });
  asksFirst("域名", 1066);
  goesOnInAuto("域名", 1066);
  noAdvice("域名", 1066);
  saysWhatItWants("域名", 1066);
});
