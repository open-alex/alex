import { existsSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { DatabaseSync } from "node:sqlite";
import { test, expect, capture, settledPanel } from "./fixture.js";
import { feishuTown, ownerInFeishu } from "./feishu-town.js";

const question = "看下今天我能做什么";
const answer = [
  "今天先把灰度发布清单发给小林，给下午的评审留出修改时间。",
  "10:00–10:30 参加项目晨会，14:00–15:00 参加发布评审。",
  "17:30 和小周交接值班，记得核对告警联系人。",
].join("\n\n");

// The empty test home contains the only copy of lark-cli the executor can call.
// The first table clips long titles, so it reads today's events as JSON next.
const schedule = [
  { start: "10:00", end: "10:30", summary: "项目晨会" },
  { start: "14:00", end: "15:00", summary: "发布评审" },
];
const result = (data) => JSON.stringify({ ok: true, identity: "user", data });
const tools = [
  ["calendar +agenda --as user --format table", "开始    结束    日程\n10:00   10:30   项目晨会\n14:00   15:00   发布…"],
  ["calendar +agenda --as user --format json", result(schedule)],
  ["im +messages-search --as user --is-at-me --format json", result({ messages: [{ sender: "小林", content: "请发我灰度发布清单，下午评审要用。" }] })],
  ["sheets +csv-get --as user --spreadsheet-token shtDuty --sheet-name 值班 --range A1:C2", result({ csv: "[row=1] 时间,交接人,交接事项\n[row=2] 17:30,小周,核对告警联系人" })],
];
const lark = `#!${process.execPath}
const calls = new Map(${JSON.stringify(tools)});
const cmd = process.argv.slice(2).join(" ");
if (!calls.has(cmd)) process.exit(2);
console.log(calls.get(cmd));
`;

// Keep both halves of the actual app-server exchange. Codex uses a dashed
// sandbox name on thread/start, and a typed sandbox on replies and turn/start.
const codex = String.raw`#!${process.execPath}
const { appendFileSync } = require("node:fs");
const { execFileSync } = require("node:child_process");
const { join } = require("node:path");
if (process.argv[2] === "--version") { console.log("codex-cli 0.125.0"); process.exit(0); }
const send = value => console.log(JSON.stringify({ jsonrpc: "2.0", ...value }));
const say = (method, params) => send({ method, params });
const record = value => appendFileSync(join(__dirname, "day.jsonl"), JSON.stringify(value) + "\n");
let thread;
function query(id, args) {
  const item = { type: "commandExecution", id, command: "lark-cli " + args };
  say("item/started", { item: { ...item, status: "inProgress" } });
  const output = execFileSync(join(__dirname, "lark-cli"), args.split(" "), { encoding: "utf8" }).trimEnd();
  record({ command: item.command, output });
  say("item/completed", { item: { ...item, status: "completed", exitCode: 0, aggregatedOutput: output } });
  return output;
}
require("node:readline").createInterface({ input: process.stdin }).on("line", line => {
  const { id, method, params } = JSON.parse(line);
  if (method === "model/list") return send({ id, result: { data: [{ model: "gpt-5", displayName: "GPT-5", isDefault: true }] } });
  if (method === "thread/start" || method === "thread/resume") {
    const { sandbox, approvalPolicy, approvalsReviewer } = params;
    const type = { "read-only": "readOnly", "workspace-write": "workspaceWrite", "danger-full-access": "dangerFullAccess" }[sandbox];
    thread = { thread: { id: "today" }, sandbox: { type }, approvalPolicy, approvalsReviewer };
    record({ method, sandbox, approvalPolicy, approvalsReviewer, result: thread });
    return send({ id, result: thread });
  }
  if (method !== "turn/start") {
    if (id !== undefined && method) send({ id, result: {} });
    return;
  }
  const { approvalPolicy, sandboxPolicy, input, threadId } = params;
  record({ method, approvalPolicy, sandboxPolicy, input, threadId });
  send({ id, result: { turn: { id: "day" } } });
  say("turn/started", { turn: { id: "day" } });
  if (thread.approvalPolicy !== "never" || thread.sandbox.type !== "dangerFullAccess" ||
      approvalPolicy !== "never" || sandboxPolicy?.type !== "dangerFullAccess") {
    return send({ id: 90, method: "item/commandExecution/requestApproval",
      params: { itemId: "table", command: "lark-cli calendar +agenda --as user --format table", reason: "读取今天的日程需要联网" } });
  }
  const table = query("table", "calendar +agenda --as user --format table");
  if (!table.includes("…")) throw Error("expected a shortened title");
  const events = JSON.parse(query("list", "calendar +agenda --as user --format json")).data;
  const [note] = JSON.parse(query("mentions", "im +messages-search --as user --is-at-me --format json")).data.messages;
  const roster = JSON.parse(query("duty", "sheets +csv-get --as user --spreadsheet-token shtDuty --sheet-name 值班 --range A1:C2")).data.csv;
  const [time, person, task] = roster.split("\n")[1].replace(/^\[row=2\] /, "").split(",");
  const text = [
    "今天先把" + note.content.split("，")[0].replace(/^请发我/, "") + "发给" + note.sender + "，给下午的评审留出修改时间。",
    events.map(e => e.start + "–" + e.end + " 参加" + e.summary).join("，") + "。",
    time + " 和" + person + "交接值班，记得" + task + "。",
  ].join("\n\n");
  say("item/completed", { item: { id: "plan", type: "agentMessage", text } });
  say("turn/completed", { turn: { id: "day", status: "completed" } });
});
`;

test.use({ entry: "domain", sealed: true, toolPath: "/usr/bin:/bin", codex });

test("飞书本人私聊查今天的安排，Codex 读取日程、提及和值班表，全程无需审批", async ({ page, request, hubHome }, info) => {
  test.setTimeout(55_000);
  writeFileSync(join(hubHome, "lark-cli"), lark, { mode: 0o700 });
  const tier = await request.put("/api/v1/tiers/workhorse", { data: { candidates: [{ harness: "codex" }], is_default: true } });
  expect(tier.ok(), await tier.text()).toBeTruthy();
  const town = await feishuTown();
  const db = new DatabaseSync(join(hubHome, "alex.db"), { readOnly: true });
  const journal = new DatabaseSync(join(hubHome, "nodes/local/journal.db"), { readOnly: true });
  const log = join(hubHome, "day.jsonl");
  const heard = () => existsSync(log) ? readFileSync(log, "utf8").split("\n").slice(0, -1).map(line => JSON.parse(line)) : [];
  const events = () => journal.prepare("SELECT event_type FROM outbound_events ORDER BY node_event_seq").all().map(row => row.event_type);
  const approvals = () => db.prepare("SELECT id, status FROM approvals").all();
  const completed = () => db.prepare("SELECT target command, output_preview output FROM tool_runs WHERE kind='command' AND status='ok' ORDER BY rowid").all();
  // The final Markdown may be in a new message or in an update to a live card.
  const containsAnswer = (v) => {
    if (typeof v === "string") {
      if (v === answer) return true;
      if (v.startsWith("{") || v.startsWith("[")) {
        try { return containsAnswer(JSON.parse(v)); } catch { return false; }
      }
    }
    return v !== null && typeof v === "object" && Object.values(v).some(containsAnswer);
  };
  try {
    const owner = await ownerInFeishu(request, hubHome, town);
    owner.says(question);
    await expect.poll(() => heard().some(row => row.method === "turn/start"), { timeout: 15_000 }).toBeTruthy();
    const [thread, turn] = heard();
    // On the earlier build keep the actual approval event and card as evidence.
    if (turn.approvalPolicy !== "never") {
      await expect.poll(() => town.told, { timeout: 12_000 }).toContain("approval_id");
    }
    expect(thread).toMatchObject({ method: "thread/start", sandbox: "danger-full-access", approvalPolicy: "never",
      result: { sandbox: { type: "dangerFullAccess" }, approvalPolicy: "never" } });
    expect(turn).toMatchObject({ method: "turn/start", threadId: thread.result.thread.id, sandboxPolicy: { type: "dangerFullAccess" }, approvalPolicy: "never" });
    expect(turn.input[0].text.split("\n")[0]).toBe(question);
    const reply = () => db.prepare("SELECT thread_id FROM outbox WHERE idempotency_key GLOB 'feishu-reply-*' AND status='sent'").get();
    await expect.poll(() => reply()?.thread_id, { timeout: 15_000 }).toBeTruthy();
    const id = reply().thread_id;
    await expect.poll(() => town.told.split("\n").some(containsAnswer), { timeout: 15_000 }).toBe(true);
    expect(db.prepare("SELECT content FROM messages WHERE thread_id=? AND sender_type='assistant'").all(id)).toEqual([{ content: answer }]);
    const expected = tools.map(([cmd, output]) => ({ command: "lark-cli " + cmd, output }));
    expect(heard().slice(2)).toEqual(expected);
    expect(completed()).toEqual(expected);
    expect(events().filter(e => e.startsWith("tool."))).toEqual(tools.flatMap(() => ["tool.started", "tool.completed"]));
    expect(events()).toContain("session.completed");
    expect(events().filter(e => e.startsWith("approval."))).toEqual([]);
    expect(approvals()).toEqual([]);
    expect(town.told).not.toMatch(/approval_id|approval_approve|approval_deny|等你批准|请求批准/);
    await page.goto("/c/" + id);
    const main = page.locator("main");
    await expect(main).toContainText(question);
    for (const paragraph of answer.split("\n\n")) await expect(main).toContainText(paragraph);
    await expect(page.locator("[data-approval-card]")).toHaveCount(0);
    await expect(main).not.toContainText(/fake|cwd=|alex-ux-/i);
    const trace = main.locator("[data-trace-disclosure]");
    const toggle = trace.locator("[data-f=proc]");
    await expect(toggle).toBeVisible();
    await expect(main.getByRole("button", { name: "权限：完全放开" })).toBeVisible();
    await capture(page, "feishu-today");
    await toggle.click();
    await trace.locator("[data-trace-group=command]").click();
    const commands = trace.locator("[data-trace-cmd]");
    await expect(commands).toHaveCount(tools.length);
    for (const [i, step] of expected.entries()) {
      await commands.nth(i).click();
      const out = trace.locator("[data-shell-card] pre");
      await expect(out).toBeVisible();
      await expect(out.getByRole("status"), "点开才取的输出已经到了").toHaveCount(0);
      const [line, ...body] = (await out.textContent()).split("\n");
      expect(line).toBe("$ " + step.command);
      const shown = body.join("\n");
      if (i === 0) expect(shown).toBe(step.output);
      else expect(JSON.parse(shown)).toEqual(JSON.parse(step.output)); // the page indents JSON
      if (i === 0) {
        await settledPanel(trace);
        await capture(page, "feishu-today-tools");
      }
      await commands.nth(i).click();
      await expect(out).toHaveCount(0);
    }
    await toggle.click();
    await expect(commands).toHaveCount(0);
    await page.setViewportSize({ width: 390, height: 844 });
    await settledPanel(trace);
    await expect(main).not.toContainText(/fake|cwd=|alex-ux-/i);
    await capture(page, "feishu-today-390");
  } finally {
    const path = info.outputPath("feishu-day.json");
    writeFileSync(path, JSON.stringify({ question, exchange: heard(), events: events(), tools: completed(), approvals: approvals(), replies: town.told }, null, 2));
    journal.close();
    db.close();
    town.close();
    await info.attach("飞书私聊、Codex 权限与工具记录", { path, contentType: "application/json" });
  }
});
