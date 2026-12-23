import { existsSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { test, expect, capture } from "./fixture.js";

// Looks around, and then its account is at the limit.
const claude = `#!${process.execPath}
if (process.argv[2] !== "-p") process.exit(0);
const line = (v) => console.log(JSON.stringify(v));
line({ type: "system", subtype: "init", session_id: require("node:crypto").randomUUID() });
line({ type: "assistant", message: { content: [{ type: "tool_use", id: "toolu_1", name: "Bash", input: { command: "ls", description: "看看有什么" } }] } });
line({ type: "user", message: { content: [{ type: "tool_result", tool_use_id: "toolu_1", is_error: false, content: "" }] } });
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
    line({ id, result: { thread: { id: "native" } } });
  } else if (method === "turn/start") {
    change = { id: "c" + id, type: "fileChange", changes: [{ path, kind: { type: "update", move_path: null }, diff: "@@ -1 +1,2 @@\\n+日期：周三" }] };
    line({ id, result: { turn: { id: "tu" } } });
    say("turn/started", { turn: { id: "tu" } });
    say("item/started", { item: { ...change, status: "inProgress" } });
    if (params.sandboxPolicy?.type !== "readOnly") end("completed");
    else line({ id: 90, method: "item/fileChange/requestApproval", params: { itemId: change.id, reason: null } });
  } else if (method === "model/list") { // without models it counts as out of order and gets no work
    line({ id, result: { data: [{ model: "gpt-test", displayName: "GPT Test", isDefault: true, supportedReasoningEfforts: [{ reasoningEffort: "medium" }] }] } });
  } else if (id === 90) end(result.decision === "accept" ? "completed" : "declined");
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

    // Nobody chose Codex for the next sentence either.
    await say("再加一行");
    await expect(card).toContainText("日期：周三");
    await page.goto("/");
    const row = page.locator("[data-approval-row]");
    await expect(row).toContainText("日期：周三");
    await capture(page, "takeover-home");
    await row.getByRole("button", { name: "拒绝" }).click();
    await expect(row).toHaveCount(0);
    await page.goto("/c/" + thread);
    await expect(page.getByText("没有改，你没有同意")).toBeVisible();
    expect(readFileSync(note, "utf8")).toBe("日期：周三\n");
    await capture(page, "takeover-declined");
  });
}

asksFirst("本机", 390);
asksFirst("本机", 1440);
test.describe(() => {
  test.use({ entry: "domain" });
  asksFirst("域名", 1066);
});
