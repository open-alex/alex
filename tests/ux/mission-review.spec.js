import { test, expect, capture } from "./fixture.js";
import { connect, pair } from "./device.js";

test.use({ entry: "domain", here: false });

const button = (page, name) => page.getByRole("button", { name, exact: true });
const checklist = ["列出发布日期", "手机上能打开", "保留旧链接", "加入联系方式"];
const failed = (page, i) => button(page, "未通过：" + checklist[i]);
const passed = (page, i) => page.getByRole("checkbox", { name: checklist[i], exact: true });

async function review({ page, request, site }, run) {
  const device = await connect(site.hub, "review", await pair(request, "review"));
  const finish = (turn, text) => {
    device.report(turn, "session.started", {});
    device.report(turn, "assistant.message", { text, mission_item_id: turn.command_id });
    device.report(turn, "session.completed", { mission_item_id: turn.command_id });
  };
  try {
    await page.goto("/progress");
    await button(page, "新建事项").click();
    await page.getByLabel("事项标题").fill("核对发布公告");
    await page.getByLabel("初始目标描述").fill("整理适合在手机上阅读的公告");
    await page.getByLabel("验收条件（每行一条，可选）").fill(checklist.join("\n"));
    await button(page, "创建事项").click();
    await expect(page).toHaveURL(/\/missions\/mis_/);
    const path = "/api/v1/missions/" + page.url().split("/").at(-1);
    const read = async () => (await request.get(path)).json();
    await page.getByLabel("下一步指令").fill("给我看第一版");
    await button(page, "开始执行").click();
    const first = await device.turn();
    finish(first, "第一版公告已写好");
    await expect(page.getByText("最近执行 · 有结果")).toBeVisible();
    await passed(page, 0).check();
    await expect.poll(async () => (await read()).workspace.checked).toEqual([0]);
    await page.reload();
    await expect(passed(page, 0)).toBeChecked();
    await expect(failed(page, 1)).toBeEnabled();
    await run({ device, first, finish, read, path });
  } finally {
    device.leave();
  }
}

for (const width of [1440, 390]) {
  test("逐条验收，只把未通过的项目退回原对话，复验后完成 " + width, async ({ page, request, site }) => {
    await page.setViewportSize({ width, height: 900 });
    await review({ page, request, site }, async ({ device, first, finish, read }) => {
      await failed(page, 1).click();
      await failed(page, 3).click();
      await expect(failed(page, 1)).toHaveAttribute("aria-pressed", "true");
      await expect(button(page, "验收并完成")).toBeDisabled();
      await page.getByLabel("补充说明", { exact: true }).fill("请用窄屏查看底部");
      expect(await page.locator("main").evaluate((el) => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(1);
      await capture(page, "selected");
      await button(page, "退回修改").click();
      const next = await device.turn();
      expect(next.thread_id).toBe(first.thread_id);
      expect(next.user_prompt).toContain("只返修以下未通过的验收条件");
      expect(next.user_prompt).toContain("2. " + checklist[1]);
      expect(next.user_prompt).toContain("4. " + checklist[3]);
      expect(next.user_prompt).toContain("请用窄屏查看底部");
      expect(next.user_prompt).not.toContain(checklist[0]);
      expect(next.user_prompt).not.toContain(checklist[2]);
      finish(next, "手机端已核对，补上了联系方式");
      await expect.poll(async () => (await read()).mailbox.at(-1).status).toBe("done");
      await page.reload();
      await expect(passed(page, 0)).toBeChecked();
      await expect(passed(page, 1)).not.toBeChecked();
      for (const index of [1, 2, 3]) await passed(page, index).check();
      await button(page, "验收并完成").click();
      await expect(button(page, "重新打开事项")).toBeVisible();
      expect((await read()).mailbox).toHaveLength(2);
      await capture(page, "accepted");
    });
  });
}

test("单项退回失败保留选择和说明，重试丢回执仍只执行一次", async ({ page, request, site }) => {
  await review({ page, request, site }, async ({ device, finish, read, path }) => {
    const ids = [];
    const note = "窄屏下检查图片宽度";
    await page.route("**" + path + "/instruct", async (route) => {
      const body = route.request().postDataJSON();
      ids.push(body.request_id);
      expect(body.failed).toEqual([1]);
      if (ids.length === 1) return route.fulfill({ status: 409, body: "设备暂时不可用" });
      const result = await route.fetch();
      expect(result.ok(), await result.text()).toBeTruthy();
      await route.abort("failed"); // the Hub accepted it, but the receipt never arrived
    });
    await failed(page, 1).click();
    const feedback = page.getByLabel("补充说明", { exact: true });
    await feedback.fill(note);
    const send = button(page, "退回修改");
    await send.click();
    await expect(page.getByRole("alert")).toContainText("设备暂时不可用");
    await expect(feedback).toHaveValue(note);
    await expect(failed(page, 1)).toHaveAttribute("aria-pressed", "true");
    await send.click();
    const next = await device.turn();
    expect(next.user_prompt).toContain(note);
    await expect(page.locator("[data-mission-review]")).toContainText("已退回原对话");
    finish(next, "已更新，等待复验");
    await expect.poll(async () => (await read()).mailbox.at(-1).status).toBe("done");
    expect(ids).toHaveLength(2);
    expect(ids[0]).toBeTruthy();
    expect(ids[1]).toBe(ids[0]);
    await page.reload();
    await expect(passed(page, 0)).toBeChecked();
    expect((await read()).mailbox).toHaveLength(2);
  });
});

test("点退回时另一端改了目标，旧意见不派发到新版本", async ({ page, request, site }) => {
  await review({ page, request, site }, async ({ read, path }) => {
    await failed(page, 2).click();
    await page.route("**" + path + "/instruct", async (route) => {
      const revised = await request.post(path + "/revise", { data: {
        goal: "只保留摘要", milestones: ["摘要符合要求"], reason: "换成简讯",
      } });
      expect(revised.ok(), await revised.text()).toBeTruthy();
      await route.continue();
    });
    const receipt = page.waitForResponse("**" + path + "/instruct");
    await button(page, "退回修改").click();
    expect((await receipt).status()).toBe(409);
    await expect(page.locator("[data-mission-review] [role=alert]")).toContainText("事项已有新进展");
    const changed = page.getByRole("checkbox", { name: "摘要符合要求" });
    await expect(changed).toBeVisible();
    await expect(changed).not.toBeChecked();
    await expect(button(page, "退回修改")).toHaveCount(0);
    const current = await read();
    expect(current.mission.CurrentRevisionNo).toBe(2);
    expect(current.mailbox).toHaveLength(1);
  });
});
