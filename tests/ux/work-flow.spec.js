import { mkdir, readFile, writeFile } from "node:fs/promises";
import { join } from "node:path";
import { test, expect, capture, settledPanel } from "./fixture.js";

const question = "分别核对交付时间和费用，再给我一个建议。";
const plan = { action: "parallel", parts: [
  { title: "时间核查", question: "核对仓库确认的到货时间" },
  { title: "费用核查", question: "比较含税报价与预算上限" },
] };
const answers = ["周三送达，仓库已经确认。", "含税合计 123 元。"];
const final = "建议周三收货，123 元在预算内。";

// The local Claude stand-in only requests the work. Alex creates all threads,
// delivers the independent prompts and routes their replies back to the parent.
// Both branches must reach the CLI before the test releases either of them.
const claude = `#!${process.execPath}
const args = process.argv;
if (!args.includes("-p")) { console.log("qa"); process.exit(0); }
const fs = require("node:fs");
const arg = name => args.includes(name) ? args[args.indexOf(name) + 1] : "";
const prompt = arg("--"), mode = arg("--permission-mode");
const log = (what) => fs.appendFileSync(__dirname + "/flow-calls", JSON.stringify({what,mode}) + "\\n");
const emit = body => console.log(JSON.stringify(body));
const result = text => emit({type:"result", result:text, usage:{input_tokens:3,output_tokens:2}});
const plan = ${JSON.stringify(plan)}, answers = ${JSON.stringify(answers)};
emit({type:"system",subtype:"init",session_id:arg("--resume") || "private-flow-" + process.pid,permissionMode:mode});
if (prompt.includes("核查结果（JSON）")) {
  if (!answers.every(a => prompt.includes(a)) || !prompt.includes(${JSON.stringify(question)})) throw Error("incomplete synthesis input");
  log("summary");
  result(${JSON.stringify(final)});
} else if (prompt.includes("只读核查员")) {
  const tasks = plan.parts.map(p => prompt.includes(p.question));
  if (tasks.filter(Boolean).length !== 1) throw Error("branch received unrelated work");
  const i = tasks.indexOf(true);
  log("branch-" + i);
  (function finish() {
    if (!fs.existsSync(__filename)) return;
    if (!fs.existsSync(__dirname + "/release-" + i)) return setTimeout(finish, 40);
    result(answers[i]);
  })();
} else if (prompt.includes(${JSON.stringify(question)})) {
  const alex = JSON.parse(fs.readFileSync(arg("--mcp-config"), "utf8")).mcpServers.alex;
  const input = [["initialize",{}],["tools/call",{name:"alex_owner_request",arguments:plan}]]
    .map(([method,params],i) => JSON.stringify({jsonrpc:"2.0",id:i+1,method,params})+"\\n").join("");
  const raw = require("node:child_process").execFileSync(alex.command,alex.args,{input,encoding:"utf8",env:{...process.env,...alex.env}});
  const reply = raw.trim().split("\\n").map(JSON.parse).find(m => m.id === 2);
  if (!reply?.result || reply.result.isError) throw Error("plan was not accepted");
  log("parent");
  result("我会分别核对时间和费用。");
} else {
  result("交付核查");
}`;

test.use({ entry: "domain", sealed: true });
const button = (where, name) => where.getByRole("button", { name, exact: true });
const diagram = (page) => page.getByRole("dialog", { name: "流程图", exact: true });
const part = (dialog, number) => dialog.locator(`[data-flow-part="${number}"]`);
const detail = async (request, id) => {
  const res = await request.get("/api/v1/threads/" + id);
  expect(res.ok()).toBeTruthy();
  return res.json();
};
const calls = async (home) => {
  try { return (await readFile(join(home, "flow-calls"), "utf8")).trim().split("\n").map(JSON.parse); }
  catch (error) { if (error.code === "ENOENT") return []; throw error; }
};

async function openFlow(page) {
  if (page.viewportSize().width < 768) {
    await button(page.locator("header.hm-mtop"), "更多").click();
    await page.getByRole("menuitem", { name: "流程图", exact: true }).click();
  } else {
    await button(page, "查看流程图").click();
  }
  const dialog = diagram(page);
  await settledPanel(dialog);
  await expect(dialog.locator("[data-work-flow]")).toHaveCount(1);
  expect(await dialog.locator(".ui-dlgc__body").evaluate(el => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(1);
  return dialog;
}

async function jump(page, from, path) {
  await expect(from).toHaveAttribute("href", path);
  await from.click();
  await expect(diagram(page)).toHaveCount(0);
  await expect(page).toHaveURL(path);
}

async function begin(page, request, hubHome) {
  expect((await request.patch("/api/v1/nodes/local", { data: { turns: 4 } })).ok()).toBeTruthy();
  expect((await request.put("/api/v1/tiers/workhorse", { data: { candidates: [{ harness: "cc" }], is_default: true } })).ok()).toBeTruthy();
  await page.goto("/c");
  await expect(button(page, "查看流程图")).toHaveCount(0);
  await page.locator("main textarea:visible").fill(question);
  await button(page, "发送消息").click();
  await expect(page).toHaveURL(/\/c\/thr_/);
  const root = new URL(page.url()).pathname.split("/").at(-1);
  await expect.poll(async () => (await calls(hubHome)).map(c => c.what).sort(), { timeout: 25_000 }).toEqual(["branch-0", "branch-1", "parent"]);
  const started = await calls(hubHome);
  expect(started[0].what).toBe("parent");
  expect(started.slice(1).map(c => c.mode)).toEqual(["plan", "plan"]);
  const dialog = await openFlow(page);
  const graph = dialog.locator("[data-work-flow]");
  await expect(graph).toHaveAttribute("data-state", "running");
  const flow = (await detail(request, root)).flows[0];
  expect(flow).toMatchObject({ kind: "parallel", root, state: "running", title: question });
  expect(flow.parts.map(p => p.title)).toEqual(plan.parts.map(p => p.title));
  const ids = flow.parts.map(p => p.thread_id);
  expect(new Set([root, ...ids]).size).toBe(3);
  await expect(graph).toHaveAttribute("data-work-flow", flow.id);
  await expect(dialog.locator("[data-flow-root]")).toContainText(question);
  await expect(dialog.locator("[data-flow-root]")).toHaveAttribute("aria-current", "page");
  await expect(dialog.locator("[data-flow-part]")).toHaveCount(2);
  await expect(dialog.locator("[data-flow-summary]")).toHaveCount(1);
  await expect(dialog.locator("[data-flow-summary]")).toHaveAttribute("data-state", "waiting");
  for (const [i, id] of ids.entries()) {
    expect(id).toMatch(/^thr_/);
    await expect(part(dialog, i + 1)).toContainText(plan.parts[i].title);
    await expect(part(dialog, i + 1)).toHaveAttribute("href", "/c/" + id);
    await expect(part(dialog, i + 1)).toHaveAttribute("data-state", "running");
  }
  await expect(button(dialog, "停止分工")).toBeEnabled();
  return { root, ids, dialog, id: flow.id };
}

for (const width of [390, 1440]) test.describe(width + "px", () => {
  test.use({ claude, viewport: { width, height: 900 }, hasTouch: width < 768, isMobile: width < 768 });
  test("主问题分开核查，回看两个分支与同一条汇总，重启后链接不丢", async ({ page, request, hubHome, site }) => {
    test.setTimeout(90_000);
    const { root, ids, dialog, id } = await begin(page, request, hubHome);
    await capture(page, "active");
    await jump(page, part(dialog, 1), "/c/" + ids[0]);
    await openFlow(page);
    await expect(part(dialog, 1)).toHaveAttribute("aria-current", "page");
    await expect(button(dialog, "停止分工")).toHaveCount(0);
    await jump(page, dialog.locator("[data-flow-root]"), "/c/" + root);
    await openFlow(page);
    await writeFile(join(hubHome, "release-0"), "");
    await expect(part(dialog, 1)).toHaveAttribute("data-state", "done", { timeout: 20_000 });
    await expect(part(dialog, 2)).toHaveAttribute("data-state", "running");
    expect(await calls(hubHome)).toHaveLength(3);
    await writeFile(join(hubHome, "release-1"), "");
    await expect(dialog.locator("[data-work-flow]")).toHaveAttribute("data-state", "done", { timeout: 25_000 });
    await expect(dialog.locator("[data-flow-summary]")).toHaveAttribute("data-state", "done");
    await expect(dialog.locator("[data-flow-summary]")).toContainText(final);
    await expect(dialog.locator(".wf-rail .wf-wire")).toHaveCount(4);
    const dots = await dialog.locator(".wf-rail .wf-ring").evaluateAll(rows => rows.map(el => el.getBoundingClientRect().y));
    expect(dots).toHaveLength(4);
    expect(dots.every((y, i) => !i || y > dots[i-1])).toBeTruthy();
    await expect(button(dialog, "停止分工")).toHaveCount(0);
    const finished = (await detail(request, root)).flows[0];
    expect(finished).toMatchObject({ id, root, state: "done" });
    expect(finished.reply_id).toMatch(/^msg_/);
    const result = "/c/" + root + "?reply=" + finished.reply_id;
    await expect(dialog.locator("[data-flow-summary]")).toHaveAttribute("href", result);
    for (const [i, p] of finished.parts.entries()) {
      expect(p).toMatchObject({ state: "done", thread_id: ids[i] });
      expect(p.reply_id).toMatch(/^msg_/);
      await expect(part(dialog, i + 1)).toContainText(answers[i]);
      await expect(part(dialog, i + 1)).toHaveAttribute("href", "/c/" + ids[i] + "?reply=" + p.reply_id);
    }
    await settledPanel(dialog);
    await capture(page, "finished");
    await button(dialog, "关闭").click();
    await expect(diagram(page)).toHaveCount(0);
    await site.restart();
    await page.reload();
    await openFlow(page);
    await expect(dialog.locator("[data-work-flow]")).toHaveAttribute("data-work-flow", id);
    await jump(page, part(dialog, 2), "/c/" + ids[1] + "?reply=" + finished.parts[1].reply_id);
    await expect(page.getByRole("main")).toContainText(answers[1]);
    await openFlow(page);
    await expect(part(dialog, 2)).toHaveAttribute("aria-current", "page");
    await jump(page, dialog.locator("[data-flow-summary]"), result);
    await expect(page.getByRole("main")).toContainText(final);
    const jobs = await calls(hubHome);
    expect(jobs).toHaveLength(4);
    expect(jobs.at(-1)).toEqual({ what: "summary", mode: "plan" });
  });
});

test.describe("定向停止", () => {
  test.use({ claude, viewport: { width: 1440, height: 900 } });
  test("从主对话停止当前分工，回读终态后不再汇总", async ({ page, request, hubHome }) => {
    test.setTimeout(60_000);
    const { root, id, dialog } = await begin(page, request, hubHome);
    const sent = page.waitForResponse(r => r.request().method() === "POST" && new URL(r.url()).pathname === "/api/v1/threads/" + root + "/interrupt");
    await button(dialog, "停止分工").click();
    const response = await sent;
    expect(new URL(response.url()).searchParams.get("flow")).toBe(id);
    expect(response.ok()).toBeTruthy();
    await expect(dialog.locator("[data-work-flow]")).toHaveAttribute("data-state", "stopped", { timeout: 20_000 });
    await expect(button(dialog, "停止分工")).toHaveCount(0);
    await page.reload();
    await openFlow(page);
    await expect(dialog.locator("[data-work-flow]")).toHaveAttribute("data-state", "stopped");
    expect((await detail(request, root)).flows[0].reply_id).toBeFalsy();
    expect(await calls(hubHome)).toHaveLength(3);
  });
});

test("重新认识只在同意后读取历史，流程图能返回访谈主对话", async ({ page, request, hubHome }) => {
  test.setTimeout(70_000);
  const home = join(hubHome, ".claude", "projects", "sample");
  await mkdir(home, { recursive: true });
  const past = { type: "user", uuid: "sample-1", sessionId: "sample", cwd: join(hubHome, "sample"),
    timestamp: new Date(Date.now() - 86400000).toISOString(), entrypoint: "cli", promptSource: "typed",
    origin: { kind: "human" }, message: { role: "user", content: "改数据库之前先问我" } };
  await writeFile(join(home, "sample.jsonl"), JSON.stringify(past) + "\n");
  await page.goto("/c");
  await page.locator("main textarea:visible").fill("整理资料");
  await button(page, "发送消息").click();
  await expect(page.getByText("ack: 整理资料")).toBeVisible();
  await page.goto("/settings");
  await page.getByLabel("我的称呼").fill("小林");
  await button(page, "保存设置").click();
  await expect(page.getByRole("status")).toContainText("已保存");
  await button(page.getByRole("region", { name: "重新认识一下" }), "开始").click();
  await expect(page.getByText(/^我们重新认识一下/)).toBeVisible();
  const root = new URL(page.url()).pathname.split("/").at(-1);
  await button(page, "看看以前的对话").click();
  await expect(button(page, "可以看")).toBeVisible();
  expect((await detail(request, root)).flows ?? []).toEqual([]);
  await button(page, "可以看").click();
  await expect(page.getByRole("region", { name: "互相认识", exact: true })).toHaveAttribute("data-meet", "draft", { timeout: 40_000 });
  const { flows } = await detail(request, root);
  const flow = flows.find(item => item.kind === "meet");
  expect(flow).toMatchObject({ root, state: "draft" });
  expect(flow.parts).toHaveLength(1);
  expect(flow.parts[0]).toMatchObject({ state: "done", title: "local" });
  await openFlow(page);
  const dialog = diagram(page);
  await expect(dialog.getByRole("list", { name: "参与设备" })).toBeVisible();
  await expect(button(dialog, "停止分工")).toHaveCount(0);
  await capture(page, "meeting");
  await jump(page, part(dialog, 1), "/c/" + flow.parts[0].thread_id);
  await openFlow(page);
  await jump(page, dialog.locator("[data-flow-root]"), "/c/" + root);
  await button(page, "不保存").click();
  await expect(page.getByRole("region", { name: "画像回顾" })).toContainText("未采用");
  await page.reload();
  await openFlow(page);
  await expect(dialog.locator("[data-work-flow]")).toHaveAttribute("data-state", "skipped");
  await expect(dialog.locator("[data-flow-summary]")).toContainText("未采用");
  await expect(dialog).not.toContainText("改数据库之前先问我");
  await expect(part(dialog, 1)).toHaveAttribute("href", "/c/" + flow.parts[0].thread_id);
  await capture(page, "meeting-history");
});
