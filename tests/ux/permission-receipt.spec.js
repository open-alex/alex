import { readFile } from "node:fs/promises";
import { join } from "node:path";
import { openFixtureDatabase } from "./fixture-db.js";
import { connect, pair } from "./device.js";
import { test, expect, capture } from "./fixture.js";
import { openBar } from "./home.js";

test.use({ entry: "domain", here: false, sealed: true });

async function permissionIcon(trigger, icon) {
  const face = trigger.locator("svg[data-ic]").first();
  await expect(face).toHaveAttribute("data-ic", icon);
  await expect(face).toBeVisible();
}

test("同一对话两轮都下发完全放开，Antigravity 未回报实际权限时显示未确认，回报后恢复", async ({ page, request, site }) => {
  test.setTimeout(45_000);
  const active = [];
  const studio = await connect(site.hub, "studio", await pair(request, "studio"), {
    harnesses: [{ Harness: "agy", Status: "ready" }], active_session_ids: active, turn_rights: true,
  });
  const trigger = page.locator("[data-perm-trigger]:visible");
  const send = async (words) => {
    await page.locator("main .composer-editor [role=textbox]:visible").fill(words);
    const posted = page.waitForRequest((r) => r.method() === "POST" && r.url().endsWith("/api/v1/chat/send"));
    await page.getByRole("button", { name: "发送消息", exact: true }).click();
    expect((await posted).postDataJSON().permission_mode).toBeUndefined();
    const turn = await studio.turn();
    active.push(turn.session_id);
    expect(turn).toMatchObject({ harness: "agy", permission_mode: "bypass" });
    expect(turn.user_prompt).toContain(words);
    return turn;
  };
  const finish = async (turn, text) => {
    studio.report(turn, "assistant.message", { text });
    studio.report(turn, "session.completed", {});
    active.length = 0;
    await expect(page.locator("[data-turn-answer]").last()).toContainText(text);
  };
  try {
    const tier = await request.put("/api/v1/tiers/workhorse", { data: { candidates: [{ harness: "agy" }], is_default: true } });
    expect(tier.ok(), await tier.text()).toBeTruthy();
    await page.setViewportSize({ width: 1440, height: 880 });
    await page.goto("/c");
    await expect(trigger).toHaveText("完全放开");
    await permissionIcon(trigger, "bolt");
    const first = await send("整理值班手册");
    const detail = () => page.evaluate(async (id) => {
      const response = await fetch("/api/v1/threads/" + id, { headers: { "X-Alex-Web": "1" } });
      if (!response.ok) throw new Error("读取对话失败 " + response.status);
      const { permission_mode, permission_actual, session } = await response.json();
      return { permission_mode, permission_actual, status: session.Status };
    }, first.thread_id);

    studio.report(first, "session.started", { cli_session_ref: "native", permission_mode: "", permission_why: "unreported" });
    const unknown = {
      permission_mode: "bypass",
      permission_actual: { mode: "", unconfirmed: true, note: expect.stringContaining("没有回报实际权限") },
    };
    await expect.poll(detail).toMatchObject(unknown);
    await expect(trigger).toHaveText("未确认");
    await permissionIcon(trigger, "shield");
    await expect(page.locator("[data-perm-note]")).toContainText("没有回报实际权限");
    await capture(page, "unconfirmed-desktop");
    await finish(first, "已整理值班手册。");
    await expect.poll(detail).toMatchObject({ ...unknown, status: "completed" });

    await page.setViewportSize({ width: 390, height: 844 });
    await page.reload();
    await expect(trigger).toHaveText("未确认");
    await permissionIcon(trigger, "shield");
    await capture(page, "unconfirmed-phone");
    const next = await send("再加一节交接流程");
    expect(next.thread_id).toBe(first.thread_id);
    expect(next.session_id).toBe(first.session_id);
    expect(next.command_id).not.toBe(first.command_id);
    studio.report(next, "session.started", { cli_session_ref: "native", permission_mode: "bypass" });
    await expect.poll(detail).toMatchObject({ permission_mode: "bypass", permission_actual: null, status: "running" });
    await expect(trigger).toHaveText("完全放开");
    await permissionIcon(trigger, "bolt");
    await expect(page.locator("[data-perm-note]")).toHaveCount(0);
    await finish(next, "交接流程已补齐。");
    await expect.poll(detail).toMatchObject({ permission_mode: "bypass", permission_actual: null, status: "completed" });
    await page.reload();
    await expect(trigger).toHaveText("完全放开");
    await permissionIcon(trigger, "bolt");
    await capture(page, "confirmed-phone");
  } finally {
    studio.leave();
  }
});

// Keep only the permission arguments and whether the requested resume
// matches this fixture. Never log the prompt or Claude's native session ID.
const claude = String.raw`#!${process.execPath}
const args = process.argv.slice(2);
if (args[0] !== "-p") { console.log("2.1.0"); process.exit(0); }
if (args.includes("--no-session-persistence")) {
  console.log(JSON.stringify({type:"result", result:""}));
  process.exit(0);
}
const fs = require("node:fs");
const file = __filename + ".modes";
const turn = fs.existsSync(file) ? fs.readFileSync(file, "utf8").trim().split("\n").length : 0;
const session_id = require("node:crypto").createHash("sha256").update(__dirname).digest("hex").slice(0, 32);
const resume = args.indexOf("--resume");
const modes = args.flatMap((a, i) => a === "--permission-mode" ? [args[i + 1]] : []);
fs.appendFileSync(file, JSON.stringify({
  modes, asks: args.includes("--permission-prompt-tool"),
  resume: resume < 0 ? "new" : args[resume + 1] === session_id ? "same" : "other",
}) + "\n");
const line = data => console.log(JSON.stringify({ ...data, session_id }));
line({ type:"system", subtype:"init", permissionMode:[undefined, "default", "bypassPermissions"][turn] });
const text = "已核对第 " + (turn + 1) + " 项";
line({ type:"assistant", message:{content:[{type:"text",text}]} });
line({ type:"result", subtype:"success", is_error:false, result:text, usage:{input_tokens:1,output_tokens:1} });
`;

test.describe("Claude 权限回执", () => {
  test.use({ here: true, claude });
  test("Claude 同一对话三轮选择完全放开，未回报、明确询问和确认放开分别显示", async ({ page, request, hubHome }) => {
    test.setTimeout(45_000);
    const tier = await request.put("/api/v1/tiers/workhorse", {
      headers: { "X-Alex-Web": "1" },
      data: { candidates: [{ harness: "cc" }], is_default: true },
    });
    expect(tier.ok()).toBe(true);
    await page.goto("/c");
    const trigger = page.locator("[data-perm-trigger]:visible");
    const note = page.locator("[data-perm-note]");
    await expect(trigger).toHaveText("完全放开");
    const calls = [];
    let thread;
    for (const [width, prompt, label, icon, mode, reason] of [
      [1440, "核对值班时间", "未确认", "shield", "", "没有回报实际权限"],
      [390, "再核对交接日期", "询问", "lock", "default", "现在按「询问」执行"],
      [390, "最后核对交接地点", "完全放开", "bolt", "bypass", ""],
    ]) {
      await page.setViewportSize({ width, height: 880 });
      await page.locator("main .composer-editor [role=textbox]:visible").fill(prompt);
      const sent = page.waitForResponse(r => r.request().method() === "POST" && r.url().endsWith("/api/v1/chat/send"));
      await page.getByRole("button", { name: "发送消息", exact: true }).click();
      const response = await sent;
      expect(response.ok()).toBe(true);
      expect(response.request().postDataJSON().permission_mode).toBeUndefined();
      const { thread_id } = await response.json();
      thread ??= thread_id;
      expect(thread_id).toBe(thread);
      calls.push({ modes: ["bypassPermissions"], asks: false, resume: calls.length ? "same" : "new" });
      const answer = "已核对第 " + calls.length + " 项";
      await expect(page.locator("[data-turn-answer]").last()).toContainText(answer);
      const actual = reason ? { mode, note: expect.stringContaining(reason), ...(mode ? {} : { unconfirmed: true }) } : null;
      await expect.poll(() => page.evaluate(async id => {
        const res = await fetch("/api/v1/threads/" + id, { headers: { "X-Alex-Web": "1" } });
        if (!res.ok) throw new Error("读取对话失败 " + res.status);
        const { permission_mode, permission_actual, session } = await res.json();
        return { selected: permission_mode, actual: permission_actual, status: session.Status, harness: session.Harness };
      }, thread)).toEqual({ selected: "bypass", actual, status: "completed", harness: "cc" });
      expect((await readFile(join(hubHome, "claude.modes"), "utf8")).trim().split("\n").map(JSON.parse)).toEqual(calls);
      const check = async () => {
        await expect(trigger).toHaveText(label);
        await permissionIcon(trigger, icon);
        if (reason) await expect(note).toContainText(reason);
        else await expect(note).toHaveCount(0);
        await expect(page.locator("[data-approval-card]")).toHaveCount(0);
      };
      await check();
      await page.reload();
      await expect(page.locator("[data-turn-answer]").last()).toContainText(answer);
      await check();
      await capture(page, "claude-" + icon);
      await trigger.click();
      await expect(page.locator('[data-perm-option][aria-checked="true"]')).toHaveAttribute("data-perm-option", "bypass");
      await page.keyboard.press("Escape");
      await expect(page.locator("[data-perm-popover]")).toBeHidden();
    }
  });
});

test("旧的带话被目录限制拦下，本人按自动发只改这一轮", async ({ page, request, site, hubHome }) => {
  const desk = await connect(site.hub, "desk", await pair(request, "desk"), {
    managed_codex: true, managed_version: 2, turn_rights: true,
    harnesses: [{ Harness: "fake", Status: "ready", Capabilities: { full_access: true } }],
  });
  try {
    const sent = await request.post("/api/v1/chat/send", { data: { node: "desk", harness: "fake", permission_mode: "bypass", prompt: "整理手册" } });
    expect(sent.ok(), await sent.text()).toBeTruthy();
    const first = await desk.turn();
    expect(first.permission_mode).toBe("bypass");
    desk.report(first, "session.started", { cli_session_ref: "native" });
    desk.report(first, "assistant.message", { text: "已整理" });
    desk.report(first, "session.completed", {});
    const thread_id = first.thread_id;
    await page.goto("/c/" + thread_id);
    await expect(page.locator("[data-turn-answer]").last()).toContainText("已整理");

    // Older Hubs saved only the original request and the generic device refusal.
    const notice = "《核对接口》带来的话，不是本人说的：";
    const model_prompt = "补上接口名";
    const prompt = notice + "\n\n" + model_prompt;
    const at = new Date().toISOString();
    const item = { id: "flw_old", thread_id, message: "msg_old", status: "unsent", enqueued_at: at, instruction: prompt,
      error: "desk 限定了目录，不能用「完全放开」。换一台设备，或者改用「询问」或「自动」。" };
    const kept = { request: { thread_id, channel: "session_send", permission_mode: "bypass", prompt },
      model_prompt, notice, placed: true, by: { name: "model", hops: 2 } };
    const db = openFixtureDatabase(join(hubHome, "alex.db"));
    try {
      db.prepare("INSERT INTO instructions(id,source,item,queue_json,updated_at) VALUES(?,'followup',?,?,?)")
        .run(item.id, JSON.stringify(item), JSON.stringify(kept), at);
    } finally { db.close(); }
    await page.reload();
    const row = page.locator('[data-waiting="unsent"]');
    await expect(row.getByRole("status")).toContainText("别的对话");
    await expect(row.getByRole("button", { name: "重发", exact: true })).toHaveCount(0);
    await capture(page, "carried-unsent");
    await expect(row.getByRole("button", { name: "按自动发", exact: true })).toBeVisible();
    await page.goto("/");
    await openBar(page);
    const decision = page.locator("[data-owner-card] [data-unsent]");
    await expect(decision).toContainText(model_prompt);
    await expect(decision).toContainText("别的对话");
    await expect(decision.getByRole("button", { name: "重发", exact: true })).toHaveCount(0);
    await decision.getByRole("button", { name: "按自动发", exact: true }).click();
    const next = await desk.turn();
    expect(next).toMatchObject({ thread_id, permission_mode: "auto", user_prompt: model_prompt });
    expect(next.by).toBeFalsy();
    desk.report(next, "session.started", { permission_mode: "auto" });
    desk.report(next, "assistant.message", { text: "已补上" });
    desk.report(next, "session.completed", {});
    await expect(decision).toHaveCount(0);
    await page.goto("/c/" + thread_id);
    await expect(page.locator("[data-turn-answer]").last()).toContainText("已补上");
    await page.reload();
    await expect(row).toHaveCount(0);
    await expect(page.getByText("这一轮按「自动」执行，这条对话仍是「完全放开」。", { exact: true })).toBeVisible();
    await expect(page.locator("[data-perm-trigger]:visible")).toHaveText("完全放开");
    await capture(page, "carried-auto");
  } finally { desk.leave(); }
});
