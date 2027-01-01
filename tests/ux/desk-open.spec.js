import { connect, pair } from "./device.js";
import { test, expect, capture, settledPanel } from "./fixture.js";
import { openBar } from "./home.js";
import { act, showAll } from "./sidebar.js";

test.use({ entry: "domain", sealed: true });

const button = (root, name) => root.getByRole("button", { name, exact: true });
const status = async (request, id) => (await (await request.get("/api/v1/missions/" + id)).json()).mission.Status;

async function setup(request) {
  expect((await request.put("/api/v1/classifier", { data: { on: false, candidates: [] } })).ok()).toBeTruthy();
  const project = await request.post("/api/v1/projects", { data: { name: "合同核对" } });
  const project_id = (await project.json()).id;
  expect(project_id).toBeTruthy();
  const send = async (prompt, thread_id) => {
    const r = await request.post("/api/v1/chat/send", { data: { harness: "fake", prompt, thread_id } });
    expect(r.ok(), await r.text()).toBeTruthy();
    const id = (await r.json()).thread_id;
    await expect.poll(async () => (await (await request.get("/api/v1/threads/" + id)).json()).thread.Status).toBe("completed");
    return id;
  };
  const goal = async (title, thread_id) => {
    const r = await request.post("/api/v1/missions", { data: { title, goal: title, project_id, thread_id } });
    expect(r.ok(), await r.text()).toBeTruthy();
    return (await r.json()).mission.ID;
  };
  return { send, goal };
}

test("最后一条对话归档才收起事项，原对话发话后重开", async ({ page, request }) => {
  const { send, goal } = await setup(request);
  const a = await send("核对付款日期"), b = await send("检查收款人");
  const id = await goal("核对付款信息", a);
  expect((await request.post("/api/v1/missions/" + id + "/threads", { data: { thread_id: b } })).ok()).toBeTruthy();
  await page.goto("/c/" + b);
  await showAll(page);
  const archive = async (tid) => {
    const row = page.locator('#hm-threads [data-thread="' + tid + '"]');
    await act(page, row, "归档");
    await expect(row).toHaveCount(0);
  };
  await archive(a);
  expect(await status(request, id)).toBe("active");
  await archive(b);
  await expect.poll(() => status(request, id), { timeout: 2000 }).toBe("archived");
  expect((await (await request.get("/api/v1/missions")).json()).total).toBe(0);
  await page.locator("main .composer-editor [role=textbox]:visible").fill("再核对一次");
  await button(page, "发送消息").click();
  await expect.poll(() => status(request, id)).toBe("active");
});

for (const width of [1440, 390]) {
  test("首页能继续、完成和批量放下，重新说话再次列出 " + width, async ({ page, request }) => {
    await page.setViewportSize({ width, height: 900 });
    const { send, goal } = await setup(request);
    const a = await send("核对日期"), b = await send("核对币种"), c = await send("核对地址");
    const id = await goal("检查付款日期", a);
    const other = await goal("检查结算币种", b);
    const draft = await goal("整理交付安排");
    const open = async () => {
      await page.goto("/");
      if (width === 390) await button(page.locator(".hm-mtop"), "任务清单").click();
      else await openBar(page);
      await expect(page.locator("[data-work-panel] [data-task-view=list]")).toBeVisible();
    };
    await open();
    const panel = page.locator("[data-work-panel]");
    const row = id => panel.locator('[data-desk-matter="' + id + '"]');
    await expect(panel.locator("[data-task-group=replied]")).toContainText("待你看");
    await expect(panel.locator("[data-task-group=failed]")).toContainText("整理交付安排");
    await expect(panel.locator("[data-desk-matter]")).toHaveCount(4);
    await settledPanel(panel, { parentDialog: width === 390 });
    expect(await panel.evaluate(el => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(1);
    await capture(page, "desk-open-" + width);
    const next = page.waitForRequest(r => r.url().endsWith("/chat/send") && r.method() === "POST");
    await button(row(id), "继续").click();
    expect((await next).postDataJSON()).toMatchObject({ thread_id: a, prompt: "继续" });
    // 还在跑的时候不能完成，等这一轮答完。
    await expect.poll(async () => (await (await request.get("/api/v1/threads/" + a)).json()).thread.Status).toBe("completed");
    // 页面还停在上一轮时点完成会被拦下，等新回复显示出来。
    await expect(row(id)).toContainText("turn=2");
    await expect(button(row(id), "完成")).toBeVisible();
    await button(row(id), "完成").click();
    await expect(row(id)).toHaveCount(0);
    expect(await status(request, id)).toBe("completed");
    await button(panel, "批量处理").click();
    await row(other).getByRole("checkbox").check();
    await row(draft).getByRole("checkbox").check();
    await button(panel.locator("[data-desk-batch]"), "放下").click();
    await expect(row(other)).toHaveCount(0);
    await expect(row(draft)).toHaveCount(0);
    expect(await status(request, other)).toBe("archived");
    expect(await status(request, draft)).toBe("archived");
    await button(row(c), "完成").click();
    await expect(row(c)).toHaveCount(0);
    await open();
    await expect(panel.locator("[data-desk-matter]")).toHaveCount(0);
    for (const thread of [a, b, c]) await send("再核对一次", thread);
    await expect(panel.locator("[data-desk-matter]")).toHaveCount(3);
    expect(await status(request, id)).toBe("active");
    expect(await status(request, other)).toBe("active");
  });
}

test.describe("没有执行器", () => {
  test.use({ here: false });
  test("待开始事项无时限，清单可折叠、展开和批量完成", async ({ page, request }) => {
    const { goal } = await setup(request);
    for (let i = 0; i < 7; i++) await goal("资料复核 " + i);
    expect((await (await request.get("/api/v1/status")).json()).nodes_online).toBe(0);
    await page.goto("/");
    await openBar(page);
    const group = page.locator("[data-task-group=failed]");
    await expect(group.locator("[data-desk-matter]").first()).toContainText("资料复核 6");
    await group.locator("summary").click();
    await expect(group.locator("[data-desk-matter]").first()).toBeHidden();
    await group.locator("summary").click();
    await button(group, "另外 4 件").click();
    await expect(group.locator("[data-desk-matter]")).toHaveCount(7);
    await button(page, "批量处理").click();
    for (const name of ["资料复核 0", "资料复核 6"]) await group.getByRole("checkbox", { name }).check();
    await button(page.locator("[data-desk-batch]"), "完成").click();
    await expect(group.locator("[data-desk-matter]")).toHaveCount(5);
    await expect(group).not.toContainText("资料复核 0");
    await expect(group).not.toContainText("资料复核 6");
  });
});

test.describe("总台按记录列出五类事", () => {
  test.use({ here: false });
  for (const width of [1440, 390]) test("审批、执行、叫醒、未答复和待查看互不冒充 " + width, async ({ page, request, site }) => {
    const { goal } = await setup(request);
    const active_session_ids = [];
    const device = await connect(site.hub, "laptop", await pair(request, "laptop"), { active_session_ids });
    const start = async (prompt) => {
      const sent = await request.post("/api/v1/chat/send", { data: { prompt, harness: "fake" } });
      expect(sent.ok(), await sent.text()).toBeTruthy();
      const cmd = await device.turn();
      active_session_ids.push(cmd.session_id);
      device.report(cmd, "session.started", {});
      return cmd;
    };
    try {
      const done = await start("报价包含运费吗？");
      device.report(done, "assistant.message", { text: "报价单注明运费另计，金额由承运方确认。" });
      device.report(done, "session.completed", {});
      const first = await goal("确认交货日期");
      const next = await goal("通知收货人");
      const wake = await request.post("/api/v1/missions/" + next + "/wait", { data: { kind: "mission", mission_id: first, instruction: "通知收货人" } });
      expect(wake.ok(), await wake.text()).toBeTruthy();
      const ask = await start("导出合同清单");
      device.report(ask, "approval.requested", { approval_id: "apr_list", kind: "tool_permission",
        payload: JSON.stringify({ tool: "Bash", args: { command: "export-list" } }) });
      const run = await start("比对两版合同的付款条款");
      device.report(run, "assistant.delta", { text: "正在核对尾款比例" });
      await page.setViewportSize({ width, height: 900 });
      await page.goto("/");
      if (width === 390) await button(page.locator(".hm-mtop"), "任务清单").click();
      else await openBar(page, { cards: false });
      const panel = page.locator("[data-work-panel]");
      await expect(panel.locator("[data-desk-matter]")).toHaveCount(5);
      for (const [state, label] of Object.entries({ owner: "等你", doing: "在做", waiting: "有叫醒", failed: "没做完", replied: "待你看" })) {
        const group = panel.locator(state === "owner" ? "[data-owner-card]" : "[data-task-group=" + state + "]");
        await expect(group).toContainText(label);
        await expect(group.locator("[data-desk-matter]")).toHaveCount(1);
      }
      await settledPanel(panel, { parentDialog: width === 390 });
      await capture(page, "five-groups-" + width);
      await button(panel.locator("[data-task-group=waiting]"), "放下").click();
      await expect.poll(() => status(request, next)).toBe("archived");
      await expect(panel.locator("[data-task-group=waiting]")).toHaveCount(0);
      expect(await status(request, first)).toBe("active");
    } finally { device.leave(); }
  });
});
