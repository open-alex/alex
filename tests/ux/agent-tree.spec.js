import { test, expect, capture, settledPanel } from "./fixture.js";
import { connect, pair } from "./device.js";
import { answers } from "./home.js";

test.use({ entry: "domain", here: false });

const group = (page, id) => page.locator(`[data-agent-group="${id}"]`);
const header = (page, id) => group(page, id).locator(":scope > button");
const roots = (page) => page.locator("[data-steps] > [data-agent-group]");

test("三个助手并行，重连、从首页进过程和刷新后仍能看清方向与层级", async ({ page, request, site }) => {
  const token = await pair(request, "desk"), active_session_ids = [];
  let device = await connect(site.hub, "desk", token, { active_session_ids });
  try {
    await page.goto("/");
    await page.locator("main .composer-editor [role=textbox]:visible").fill("三人核对手册");
    await page.getByRole("button", { name: "发送", exact: true }).click();
    const turn = await device.turn();
    active_session_ids.push(turn.session_id);
    const tell = (event, data) => device.report(turn, event, data);
    tell("session.started", {});
    const start = (agent, name, task, parent) => {
      const scope = { agent, name, task, parent };
      tell("tool.started", { id: agent, scope, kind: "agent", tool: "Agent", status: "running" });
      return scope;
    };
    const end = (id, status = "ok") => tell("tool.completed", { id, kind: "agent", tool: "Agent", status, duration_ms: 2400 });
    const first = start("red", "/root/red", "核对标题");
    start("blue", "蓝", "核对引文");
    start("gold", "金", "核对格式");
    tell("tool.completed", { id: "own", tool: "shell", kind: "command", target: "printf main", status: "ok" });
    tell("tool.started", { id: "slow", scope: { ...first, background: true }, kind: "command", tool: "shell", target: "check titles", status: "running" });
    await page.goto("/c/" + turn.thread_id);
    await expect(roots(page)).toHaveCount(3);
    await expect(header(page, "red")).toContainText("进行中");
    await expect(page.locator("[data-background-command]")).toContainText("check titles");
    await expect(page.locator("[data-background-command] [data-now]")).toHaveText(/s/);
    device.leave();
    device = await connect(site.hub, "desk", token, { seq: device.seq(), active_session_ids });
    tell("tool.completed", { id: "slow", kind: "command", tool: "shell", status: "ok" });
    start("nested", "校对", "检查编号", "red");
    end("nested");
    tell("tool.completed", { id: "add", scope: first, kind: "agent", tool: "helper_input", target: "/root/red", output_preview: "再看副标题", status: "ok" });
    tell("tool.completed", { id: "back", scope: first, kind: "agent", tool: "helper_report", target: "/root", output_preview: "副标题已核对", status: "ok" });
    end("blue", "error");
    end("gold", "interrupted");
    end("red");
    active_session_ids.length = 0;
    tell("assistant.message", { text: "手册核对结束" });
    tell("session.completed", {});
    await expect(page.locator("[data-turn-answer]")).toHaveText("手册核对结束");
    await page.goto("/");
    await answers(page, "手册核对结束").locator("[data-f=proc]").click();
    await expect(roots(page)).toHaveCount(3);
    await page.reload();
    const open = page.locator("[data-trace-disclosure] [data-f=proc]");
    await expect(open).toBeVisible();
    if (await open.getAttribute("aria-expanded") === "false") await open.click();
    await expect(roots(page)).toHaveCount(3);
    await expect(header(page, "red")).toContainText(/red.*核对标题.*完成.*4 步.*2.40s/);
    await expect(header(page, "blue")).toContainText("失败");
    await expect(header(page, "gold")).toContainText("中断");
    await expect(page.locator("[data-steps] > .m > [data-trace-cmd]")).toContainText("printf main");
    await header(page, "red").click();
    const red = group(page, "red");
    await expect(red.locator("[data-agent-group]")).toContainText("检查编号");
    await expect(red.locator("[data-trace-cmd]")).toContainText("check titles");
    await expect(red).not.toContainText("派助手去做");
    await red.getByRole("button", { name: /补话/ }).click();
    await red.getByRole("button", { name: /回报/ }).click();
    await expect(red).toContainText("副标题已核对");
    await expect(red).toContainText("再看副标题");
    await expect(page.locator("[data-turn-answer]")).toHaveText("手册核对结束");
    await settledPanel(red);
    await capture(page, "three-agents");
    await page.setViewportSize({ width: 390, height: 844 });
    await expect(roots(page)).toHaveCount(3);
    expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(0);
    await capture(page, "three-agents-mobile");
  } finally { device.leave(); }
});

test("停止整轮后刷新，未完成的助手与命令留在原组", async ({ page, request, site }) => {
  let turn;
  const active_session_ids = [];
  const device = await connect(site.hub, "desk", await pair(request, "desk"), { active_session_ids, answers: {
    "hub.interrupt_turn": () => {
      active_session_ids.length = 0;
      device.report(turn, "session.error", { error_class: "protocol_error", message: "interrupted" });
      return {};
    },
  } });
  try {
    await page.goto("/c");
    await page.locator("main .composer-editor [role=textbox]:visible").fill("校对附录");
    await page.getByRole("button", { name: "发送消息", exact: true }).click();
    turn = await device.turn();
    active_session_ids.push(turn.session_id);
    device.report(turn, "session.started", {});
    const scope = { agent: "appendix", name: "校对", task: "查看附录" };
    device.report(turn, "tool.started", { id: scope.agent, kind: "agent", tool: "Agent", status: "running", scope });
    device.report(turn, "tool.started", { id: "look", kind: "command", tool: "shell", target: "check appendix", status: "running", scope });
    await expect(header(page, scope.agent)).toContainText("进行中");
    await page.getByRole("button", { name: "停止执行" }).click();
    await expect(page.locator("[data-system-notice]")).toBeVisible();
    await page.reload();
    const open = page.locator("[data-trace-disclosure] [data-f=proc]");
    await expect(open).toBeVisible();
    if (await open.getAttribute("aria-expanded") === "false") await open.click();
    await expect(header(page, scope.agent)).toContainText("中断");
    await header(page, scope.agent).click();
    await expect(group(page, scope.agent).locator("[data-trace-cmd]")).toContainText(/check appendix.*中断/);
  } finally { device.leave(); }
});

// A Claude stream with a cumulative workflow snapshot, followed by the
// foreground result. No real executor is launched by this test.
const claude = `#!${process.execPath}
if (process.argv[2] !== "-p") { console.log("2.1.358"); process.exit(0); }
const line = (v) => console.log(JSON.stringify({ ...v, session_id: "native-qa" }));
const task = { type: "system", tool_use_id: "flow", task_id: "colors" };
line({ type: "system", subtype: "init" });
line({ type: "assistant", message: { content: [{ type: "tool_use", name: "Workflow", id: "flow", input: {} }] } });
line({ ...task, subtype: "task_started", task_type: "local_workflow", workflow_name: "配色", description: "核对配色" });
line({ type: "user", message: { content: [{ type: "tool_result", tool_use_id: "flow" }] }, tool_use_result: { status: "async_launched", taskId: "colors" } });
for (const state of ["start", "done"]) line({ ...task, subtype: "task_progress", workflow_progress: [
  { type: "workflow_phase", index: 1, title: "检查" },
  { type: "workflow_agent", index: 1, label: "红色", phaseIndex: 1, state, promptPreview: "核对色号", toolCalls: 2, resultPreview: state === "done" ? "色号相符" : "" }
] });
line({ ...task, subtype: "task_notification", status: "completed", summary: "工作流结束" });
line({ type: "result", subtype: "success", result: "配色检查结束", is_error: false });
`;

test.describe(() => {
  test.use({ entry: "domain", here: true, sealed: true, claude });
  test("工作流、阶段、助手逐层展开，助手结论留在过程里", async ({ page, request }) => {
    const res = await request.put("/api/v1/tiers/workhorse", { headers: { "X-Alex-Web": "1" }, data: { candidates: [{ harness: "cc" }], is_default: true } });
    expect(res.ok()).toBeTruthy();
    await page.goto("/c");
    await page.locator("main .composer-editor [role=textbox]:visible").fill("检查配色");
    await page.getByRole("button", { name: "发送消息", exact: true }).click();
    await expect(page.locator("[data-turn-answer]")).toHaveText("配色检查结束");
    await page.reload();
    await page.locator("[data-trace-disclosure] [data-f=proc]").click();
    await expect(roots(page)).toHaveCount(1);
    for (const [id, text] of [["flow", /配色.*完成/], ["flow/phase/1", /检查.*完成/], ["flow/agent/1", /红色.*核对色号.*完成.*2 步/]]) {
      await expect(header(page, id)).toContainText(text);
      await header(page, id).click();
    }
    const worker = group(page, "flow/agent/1");
    await worker.getByRole("button", { name: /回报/ }).click();
    await expect(worker).toContainText("色号相符");
    await expect(page.locator("[data-turn-answer]")).toHaveText("配色检查结束");
    await settledPanel(worker);
    await capture(page, "workflow");
  });
});
