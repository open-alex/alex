import { test, expect, capture } from "./fixture.js";
import { connect, pair } from "./device.js";
import { instruct, openedItem, part } from "./items.js";

test.use({ entry: "domain", here: false });

const button = (page, name) => page.getByRole("button", { name, exact: true });
const checklist = ["列出发布日期", "手机上能打开", "保留旧链接", "加入联系方式"];
const failed = (page, i) => page.getByRole("button", { name: new RegExp("^(标为需修改|取消标记)：" + checklist[i] + "$") });
/** 验收清单下面那一个。上面「下一步」里也有一个同名的，那是直接说哪里要改。 */
const returned = (page) => button(page.locator("[data-mission-review]"), "退回修改");
const passed = (page, i) => page.getByRole("checkbox", { name: checklist[i], exact: true });

/** 做完以后还能重新打开。 */
const reopenable = async (page) => {
  await button(openedItem(page), "这件事，更多操作").click();
  await expect(page.getByRole("menuitem", { name: "重新打开" })).toBeVisible();
  await page.keyboard.press("Escape");
};
async function review({ page, request, site }, run) {
  const token = await pair(request, "review");
  let device = await connect(site.hub, "review", token);
  const reconnect = async () => (device = await connect(site.hub, "review", token, { seq: device.seq() }));
  const finish = (turn, text) => {
    device.report(turn, "session.started", {});
    device.report(turn, "assistant.message", { text, mission_item_id: turn.command_id });
    device.report(turn, "session.completed", { mission_item_id: turn.command_id });
  };
  try {
    await page.goto("/missions");
    await button(page, "新建事项").click();
    await page.getByLabel("事项标题").fill("核对发布公告");
    await page.getByLabel("初始目标描述").fill("整理适合在手机上阅读的公告");
    await page.getByLabel("验收条件（每行一条，可选）").fill(checklist.join("\n"));
    await button(page, "创建事项").click();
    await expect(page).toHaveURL(/\/missions\/mis_/);
    const path = "/api/v1/missions/" + page.url().split("/").at(-1);
    const read = async () => (await request.get(path)).json();
    await instruct(page, "给我看第一版");
    const first = await device.turn();
    finish(first, "第一版公告已写好");
    await expect(page.locator("[data-mail]").first()).toContainText("有结果");
    await part(page, "验收");
    await passed(page, 0).check();
    await expect.poll(async () => (await read()).workspace.checked).toEqual([0]);
    await page.reload();
    await expect(passed(page, 0)).toBeChecked();
    await expect(failed(page, 1)).toBeEnabled();
    await run({ device, reconnect, first, finish, read, path });
  } finally {
    device.leave();
  }
}

for (const width of [1440, 390]) {
  test("逐条验收，只把未通过的项目退回原对话，复验后完成 " + width, async ({ page, request, site }) => {
    await page.setViewportSize({ width, height: 900 });
    await review({ page, request, site }, async ({ device, first, finish, read }) => {
      await expect(failed(page, 1)).toHaveText("标为需修改");
      await failed(page, 1).click();
      await expect(failed(page, 1)).toHaveText("取消标记");
      await failed(page, 1).click();
      await expect(failed(page, 1)).toHaveAttribute("aria-pressed", "false");
      await expect(returned(page)).toHaveCount(0);
      expect((await read()).mailbox).toHaveLength(1);
      await failed(page, 1).click();
      await failed(page, 3).click();
      await expect(failed(page, 1)).toHaveAttribute("aria-pressed", "true");
      await expect(button(page, "验收并完成")).toBeDisabled();
      await page.getByLabel("补充说明", { exact: true }).fill("请用窄屏查看底部");
      expect(await page.locator("main").evaluate((el) => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(1);
      await capture(page, "selected");
      await returned(page).click();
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
      await expect(openedItem(page)).toHaveAttribute("data-state", "done");
      await reopenable(page);
      expect((await read()).mailbox).toHaveLength(2);
      await capture(page, "accepted");
    });
  });
}

test("单项退回失败保留选择和说明，重试丢回执仍只执行一次", async ({ page, request, site }) => {
  await review({ page, request, site }, async ({ device, finish, read, path }) => {
    const ids = [];
    const note = "窄屏下检查图片宽度";
    // A local Hub can accept the write even when Chromium reports the
    // machine is offline (e.g. a laptop on loopback without Wi-Fi).
    await page.evaluate(() => Object.defineProperty(navigator, "onLine", { value: false, configurable: true }));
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
    const send = returned(page);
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
    await returned(page).click();
    expect((await receipt).status()).toBe(409);
    await expect(page.locator("[data-mission-review] [role=alert]")).toContainText("事项已有新进展");
    const changed = page.getByRole("checkbox", { name: "摘要符合要求" });
    await expect(changed).toBeVisible();
    await expect(changed).not.toBeChecked();
    await expect(returned(page)).toHaveCount(0);
    const current = await read();
    expect(current.mission.CurrentRevisionNo).toBe(2);
    expect(current.mailbox).toHaveLength(1);
  });
});

// Both pages start with the same checklist. Deliver one write between the
// other page's click and its request reaching the Hub.
for (const complete of [false, true]) {
  test(complete ? "另一端撤销勾选后，旧页不能代为勾回并完成" : "同时从零开始验收，旧页不能覆盖另一端的勾选", async ({ page, request, site }) => {
    await review({ page, request, site }, async ({ read, path }) => {
      const before = complete ? [0, 1, 2, 3] : [];
      if (complete) {
        for (const index of [1, 2, 3]) await passed(page, index).check();
      } else {
        await passed(page, 0).uncheck();
      }
      await expect.poll(async () => (await read()).workspace.checked).toEqual(before);
      const other = await page.context().newPage();
      await other.goto(page.url());
      await expect(passed(other, 1)).toBeEnabled();
      await expect(passed(other, 1)).toBeChecked({ checked: complete });
      const url = "**" + path + "/workspace";
      await page.route(url, async (route) => {
        const changed = other.waitForResponse(url);
        await passed(other, 1).click();
        expect((await changed).ok()).toBe(true);
        await route.continue();
      }, { times: 1 });
      const reply = page.waitForResponse(url);
      if (complete) await button(page, "验收并完成").click();
      else await passed(page, 0).click();
      const conflict = await reply;
      expect(conflict.status()).toBe(409);
      expect(conflict.request().postDataJSON().expected_checked).toEqual(before);
      await expect(page.locator("[data-mission-review] [role=alert]")).toContainText("事项已有新进展");
      await expect(passed(page, 1)).toBeChecked({ checked: !complete });
      await expect(passed(page, 0)).toBeChecked({ checked: complete });
      await expect(button(page, "验收并完成")).toBeDisabled();
      const current = await read();
      expect(current.workspace.checked).toEqual(complete ? [0, 2, 3] : [1]);
      expect(current.mission.Status).toBe("active");
      await other.close();
    });
  });
}

test("设备离线未下发，刷新仍保留返修说明，主动重试只派一次", async ({ page, request, site }) => {
  test.setTimeout(60_000);
  await review({ page, request, site }, async ({ device, first, finish, reconnect, read, path }) => {
    const note = "请把旧链接指向归档页";
    const card = page.locator("[data-mission-review]");
    await failed(page, 2).click();
    await card.getByLabel("补充说明").fill(note);
    device.leave();
    await expect.poll(async () => (await (await request.get("/api/v1/status")).json()).nodes_online).toBe(0);
    const result = page.waitForResponse("**" + path + "/instruct");
    await button(card, "退回修改").click();
    const res = await result;
    expect(res.ok(), await res.text()).toBeTruthy();
    const { item } = await res.json();
    expect(item.status).toBe("failed");
    expect(item.session_id).toBeFalsy();
    expect(item.command_id).toBeFalsy();
    expect(item.error).toBeTruthy();
    await expect(card.getByRole("alert")).toContainText(item.error);
    await page.reload();
    await expect(card.getByLabel("补充说明")).toHaveValue(note);
    await expect(failed(page, 2)).toHaveAttribute("aria-pressed", "true");
    await expect(card.getByRole("alert")).toContainText(item.error);
    await capture(page, "retry");
    const online = await reconnect();
    const retried = page.waitForRequest("**" + path + "/instruct");
    await button(card, "重试").click();
    const body = (await retried).postDataJSON();
    expect(body.retry_of).toBe(item.request_id);
    expect(body.request_id).not.toBe(item.request_id);
    const turn = await online.turn();
    expect(turn.thread_id).toBe(first.thread_id);
    expect(turn.user_prompt).toContain("3. " + checklist[2]);
    expect(turn.user_prompt).toContain(note);
    finish(turn, "已补归档链接");
    await expect.poll(async () => (await read()).mailbox.map((it) => it.status)).toEqual(["done", "failed", "done"]);
    await expect(button(card, "重试")).toHaveCount(0);
  });
});
