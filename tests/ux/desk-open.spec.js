import { connect, pair } from "./device.js";
import { test, expect, capture, settledPanel } from "./fixture.js";
import { count, fits, here, inPanel, nothing, openBar, panel, tally, unfoldHere, openMade } from "./home.js";
import { batch, group, inGroup, itemRow, more, openItem } from "./items.js";
import { act, showAll } from "./sidebar.js";

test.use({ entry: "domain", sealed: true });

const button = (root, name) => root.getByRole("button", { name, exact: true });
const status = async (request, id) => (await (await request.get("/api/v1/missions/" + id)).json()).mission.Status;

async function setup(request) {
  expect((await request.put("/api/v1/classifier", { data: { on: false, candidates: [] } })).ok()).toBeTruthy();
  // 总台开着，答完的才等他看过。
  expect((await request.put("/api/v1/desk", { data: { on: true } })).ok()).toBeTruthy();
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
  // 归档了就离开它，回到那条对话再说一句。
  await expect(page).not.toHaveURL(new RegExp(b));
  await page.goto("/c/" + b);
  await page.locator("main .composer-editor [role=textbox]:visible").fill("再核对一次");
  await button(page, "发送消息").click();
  await expect.poll(() => status(request, id)).toBe("active");
});

for (const width of [1440, 390]) {
  test("首页能继续、完成，事项页批量放下，重新说话再次列出 " + width, async ({ page, request }) => {
    await page.setViewportSize({ width, height: 900 });
    const { send, goal } = await setup(request);
    const a = await send("核对日期"), b = await send("核对币种"), c = await send("核对地址");
    const id = await goal("检查付款日期", a);
    const other = await goal("检查结算币种", b);
    const draft = await goal("整理交付安排");
    await page.goto("/");
    await expect(count(page, "needs")).toHaveCount(0);
    await openBar(page);
    await openMade(page);
    await expect(inPanel(page, "review").locator("[data-item]")).toHaveText([/检查结算币种/, /检查付款日期/, /核对地址/]);
    await expect(panel(page).getByRole("link", { name: "还有 1 件在等条件或没开始" })).toHaveAttribute("href", "/missions?view=going");
    await settledPanel(panel(page), { parentDialog: width === 390 });
    await fits(page);
    await capture(page, "desk-open-" + width);

    const row = await unfoldHere(page, "检查付款日期");
    const next = page.waitForRequest(r => r.url().endsWith("/chat/send") && r.method() === "POST");
    await button(row, "其他处理").click();
    await page.getByRole("menuitem", { name: "继续" }).click();
    expect((await next).postDataJSON()).toMatchObject({ thread_id: a, prompt: "继续" });
    // 还在跑的时候不能完成，等这一轮答完、新的回复也显示出来。
    await expect.poll(async () => (await (await request.get("/api/v1/threads/" + a)).json()).thread.Status).toBe("completed");
    await expect(row).toContainText("turn=2");
    await button(row, "完成").click();
    await expect(row).toHaveCount(0);
    expect(await status(request, id)).toBe("completed");
    await button(await unfoldHere(page, "核对地址"), "完成").click();
    await expect(here(page)).toHaveCount(1);

    await page.goto("/missions?view=all");
    await button(await batch(page, "检查结算币种", "整理交付安排"), "放下").click();
    for (const one of [other, draft]) await expect.poll(() => status(request, one)).toBe("archived");
    await page.goto("/");
    await nothing(page);
    for (const thread of [a, b, c]) await send("再核对一次", thread);
    await expect(count(page, "needs")).toHaveCount(0);
    expect(await status(request, id)).toBe("active");
    expect(await status(request, other)).toBe("active");
  });
}

test.describe("没有执行器", () => {
  test.use({ here: false });
  test("待开始的没有时限，总台只说有几件，清单可折叠、批量完成", async ({ page, request }) => {
    const { goal } = await setup(request);
    for (let i = 0; i < 7; i++) await goal("资料复核 " + i);
    expect((await (await request.get("/api/v1/status")).json()).nodes_online).toBe(0);
    await page.goto("/");
    await openBar(page);
    await expect(panel(page).locator("[data-nothing]")).toBeVisible();
    await panel(page).getByRole("link", { name: "还有 7 件在等条件或没开始" }).click();
    await expect(page).toHaveURL("/missions?view=going");
    const todo = inGroup(page, "todo"), head = group(page, "todo").getByRole("button", { name: /^待开始/ });
    await expect(todo).toHaveCount(7);
    await expect(todo.first()).toContainText("资料复核 6");
    await head.click();
    await expect(todo).toHaveCount(0);
    await head.click();
    await button(await batch(page, "资料复核 0", "资料复核 6"), "完成").click();
    await expect(todo).toHaveCount(5);
    for (const name of ["资料复核 0", "资料复核 6"]) await expect(group(page, "todo")).not.toContainText(name);
  });
});

test.describe("按记录列出五类事", () => {
  test.use({ here: false });
  for (const width of [1440, 390]) test("审批、执行、叫醒、没派出去和待查看互不冒充 " + width, async ({ page, request, site }) => {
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
      await expect(count(page, "needs")).toHaveText(tally("要你处理", 1));
      await expect(count(page, "doing")).toHaveText(tally("在做", 1));
      await openBar(page);
      await openMade(page);
      for (const [state, title] of [["you", "导出合同清单"], ["review", "报价包含运费吗"], ["doing", "比对两版合同的付款条款"]]) {
        await expect(inPanel(page, state).locator("[data-item]")).toHaveCount(1);
        await expect(inPanel(page, state)).toContainText(title);
      }
      await settledPanel(panel(page), { parentDialog: width === 390 });
      await capture(page, "five-groups-" + width);
      await panel(page).getByRole("link", { name: "还有 2 件在等条件或没开始" }).click();
      await expect(inGroup(page, "wait")).toHaveText([/通知收货人/]);
      await expect(inGroup(page, "todo")).toHaveText([/确认交货日期/]);
      await openItem(page, "通知收货人", { view: "going", state: "wait" });
      await more(page, "放下");
      await expect.poll(() => status(request, next)).toBe("archived");
      await page.goto("/missions?view=going");
      await expect(itemRow(page, "确认交货日期")).toBeVisible();
      await expect(group(page, "wait")).toHaveCount(0);
      expect(await status(request, first)).toBe("active");
    } finally { device.leave(); }
  });
});
