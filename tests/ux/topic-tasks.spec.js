import { test as base, expect, capture, settledPanel } from "./fixture.js";
import { connect, pair } from "./device.js";
import { mine, openBar } from "./home.js";

// A scripted device speaks the real Hub protocol. It sends the same content
// that is later read back on the timeline, without invoking an external model.
const test = base.extend({
  send: async ({ request, site }, use) => {
    const name = "laptop";
    const active = [];
    const device = await connect(site.hub, name, await pair(request, name), {
      harnesses: [{ Harness: "cc", Status: "ready", Capabilities: { asks: true } }],
      active_session_ids: active,
    });
    try {
      const tier = await request.put("/api/v1/tiers/workhorse", { data: { candidates: [{ harness: "cc" }], is_default: true } });
      expect(tier.ok(), await tier.text()).toBe(true);
      await use(async (prompt, reply) => {
        const response = await request.post("/api/v1/chat/send", { data: { prompt, harness: "cc" } });
        expect(response.ok(), await response.text()).toBe(true);
        const { thread_id } = await response.json();
        const turn = await device.turn();
        expect(turn.thread_id).toBe(thread_id);
        active.push(turn.session_id);
        device.report(turn, "session.started", {});
        if (reply.command) {
          device.report(turn, "approval.requested", {
            approval_id: "apr_contract", kind: "tool_permission",
            payload: JSON.stringify({ tool: "Bash", args: { command: reply.command } }),
          });
        } else {
          device.report(turn, "assistant.message", { text: reply });
          device.report(turn, "session.completed", {});
          active.pop();
          await expect.poll(async () => (await (await request.get("/api/v1/threads/" + thread_id)).json()).thread.Status).toBe("completed");
        }
        return thread_id;
      });
    } finally {
      device.leave();
    }
  },
});
test.use({ entry: "domain", here: false });

const button = (root, name) => root.getByRole("button", { name, exact: true });
const pane = (page) => page.locator("[data-work-panel]");
// Check the rendered conversation, including the sidebar and the task pane.
async function captureTopic(page, name) {
  await settledPanel(page.locator("[data-timeline]").last());
  const visible = await page.locator("body").innerText();
  expect(visible).toContain("首付款为合同金额的 30%");
  expect(visible).toContain("报价单没有注明是否含税");
  expect(visible).not.toMatch(/\[FAKE|\bfake\b|\bcwd=|\back:|\/private\/|alex-ux-|\b(?:thr|ses|msg|mis|cmd|apr|nod)_[a-z0-9]+/i);
  await capture(page, name);
}

const subject = "整理合同里的付款和交付安排。";
async function topic(request, send) {
  const a = await send(subject, "首付款为合同金额的 30%，余款在验收后 10 个工作日内结清。双方约定 5 月 20 日交货。");
  const b = await send("核对报价，和合同总额对得上吗？", "两份文件的总额都是 **12 万元**。报价单没有注明是否含税，签字前还要请供应商确认。");
  const response = await request.put("/api/v1/threads/" + b + "/topic", { data: { with: a } });
  expect(response.ok(), await response.text()).toBe(true);
  return { a, b };
}

async function goal(request, thread_id, project) {
  const created = await request.post("/api/v1/projects", { data: { name: project } });
  const project_id = (await created.json()).id;
  expect(project_id).toBeTruthy();
  const data = { title: "复核合同", goal: project + "的报价是否含税", thread_id, project_id };
  const saved = await request.post("/api/v1/missions", { data });
  expect(saved.ok(), await saved.text()).toBe(true);
  return (await saved.json()).mission.ID;
}

for (const width of [390, 1440]) {
  const phone = width === 390;
  async function list(page) {
    if (!phone) await openBar(page);
    await button(phone ? page.locator(".hm-mtop") : pane(page), "任务清单").click();
    await expect(pane(page).locator('[data-task-view="list"]')).toBeVisible();
  }
  const close = async page => {
    if (phone) await button(page.getByRole("dialog", { name: "现在" }), "关闭").click();
  };

  test(width + "px 话题任务按编号关联，跨项目同名不混，切换范围不丢草稿和其他审批", async ({ page, request, send }) => {
    test.setTimeout(45000);
    await page.setViewportSize({ width, height: 900 });
    const { a, b } = await topic(request, send);
    const id = await goal(request, b, "外贸项目");
    const other = await send("查一下内销合同的交货日期。", "内销合同约定 5 月 15 日交货。");
    await goal(request, other, "内销项目");
    const approval = await send("把修订后的合同模板推送到共享仓库。", { command: "git push origin contract-template" });
    const progress = async () => (await (await request.get("/api/v1/progress")).json());
    await expect.poll(async () => (await progress()).owner.some(row => row.thread_id === approval && row.approval_id === "apr_contract")).toBe(true);
    await page.goto("/");
    const draft = page.locator("main textarea:visible").first();
    await draft.fill("下一轮还要核对单价");
    await draft.blur();
    // The desktop list can stay open when selecting or leaving a topic.
    if (!phone) await list(page);
    await mine(page, "核对报价").locator("[data-topic-name]").click();
    await expect(page.locator("[data-only]")).toContainText("2 条对话");
    if (phone) await list(page);
    const panel = pane(page);
    const tasks = button(panel, "查看任务：复核合同");
    await expect(tasks).toHaveCount(1, { timeout: 3500 });
    await expect(button(panel, "当前话题")).toHaveAttribute("aria-pressed", "true");
    await expect(panel.locator('[data-task-group="owner"]')).toHaveCount(0);
    await expect(panel.getByRole("button", { name: /全部任务中有 .* 件等你/ })).toBeVisible();
    await settledPanel(panel, { parentDialog: phone });
    await captureTopic(page, "topic-list");
    await tasks.click();
    await expect(panel.locator('[data-task-id="' + id + '"]')).toContainText("外贸项目的报价是否含税");
    await button(panel, "返回清单").click();
    await expect(tasks).toHaveCount(1);
    // A change made in a second window must reach the open pane, including
    // when there is only one thread left in the topic.
    const moved = await request.delete("/api/v1/threads/" + b + "/topic");
    expect(moved.ok(), await moved.text()).toBe(true);
    await expect(tasks).toHaveCount(0);
    const restored = await request.put("/api/v1/threads/" + b + "/topic", { data: { with: a } });
    expect(restored.ok(), await restored.text()).toBe(true);
    await expect(tasks).toHaveCount(1);
    await button(panel, "全部任务").click();
    await expect(tasks).toHaveCount(2);
    await tasks.first().click();
    await expect(panel.locator("[data-task-id]")).toBeVisible();
    await button(panel, "返回清单").click();
    await expect(button(panel, "全部任务")).toHaveAttribute("aria-pressed", "true");
    await expect(tasks).toHaveCount(2);
    await expect(panel.locator('[data-task-group="owner"]')).toBeVisible();
    await button(panel, "当前话题").click();
    await panel.getByRole("button", { name: /全部任务中有 .* 件等你/ }).click();
    await expect(panel.locator("[data-approval-row]")).toBeVisible();
    await expect(panel.locator("[data-approval-row]")).toContainText("git push origin contract-template");
    await close(page);
    await expect(draft).toHaveValue("下一轮还要核对单价");
    await page.reload();
    await expect(page.locator("[data-only]")).toContainText("2 条对话");
    await list(page);
    await expect(tasks).toHaveCount(1);
    await close(page);
    await button(page.locator("[data-only]"), "看全部").click();
    await expect(page).toHaveURL(/\/$/);
    await expect(page.locator("[data-only]")).toHaveCount(0);
    if (phone) await list(page);
    await expect(tasks).toHaveCount(2);
    await expect(button(panel, "当前话题")).toHaveCount(0);
    await close(page);
    await expect(draft).toHaveValue("下一轮还要核对单价");
    expect((await progress()).owner.some(row => row.thread_id === approval)).toBe(true);
  });

  test(width + "px 话题没有相关任务，仍能看到全部任务且不混入同名会话", async ({ page, request, send }) => {
    await page.setViewportSize({ width, height: 900 });
    const { b } = await topic(request, send);
    const mid = await goal(request, b, "采购项目");
    // Without a conversation, use the mission. With one, its own ID wins.
    const elsewhere = { title: subject, thread_id: "thr_elsewhere", mission_id: mid, phase: "idle", detail: "其他项目" };
    const idle = [elsewhere, { title: subject, phase: "idle", detail: "没有归属" }];
    await page.route("**/api/v1/progress", route => route.fulfill({ json: {
      owner: [], doing: [], waiting: [], done: [], can_answer: true,
      idle,
    } }));
    await page.goto("/");
    await mine(page, "核对报价").locator("[data-topic-name]").click();
    await expect(page.locator("[data-only]")).toContainText("2 条对话");
    await list(page);
    const panel = pane(page);
    await expect(panel).toContainText("当前话题暂无任务", { timeout: 3500 });
    await expect(panel).not.toContainText("其他项目");
    await expect(panel).not.toContainText("没有归属");
    await settledPanel(panel, { parentDialog: phone });
    await captureTopic(page, "topic-empty");
    await button(panel, "全部任务").click();
    await expect(panel).toContainText("其他项目");
    expect(await panel.evaluate(el => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(1);
    idle.push({ mission_id: mid, phase: "idle", title: "复核合同", detail: "还没指定对话" });
    await page.reload();
    await expect(page.locator("[data-only]")).toContainText("2 条对话");
    await list(page);
    await expect(panel).toContainText("还没指定对话");
    await expect(panel).not.toContainText("其他项目");
  });
}
