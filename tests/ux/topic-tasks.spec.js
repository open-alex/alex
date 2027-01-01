import { expect, settledPanel } from "./fixture.js";
import { test, captureTopicPage } from "./topic-device.js";
import { fits, here, mine, openBar, panel, shutBar, unfoldHere } from "./home.js";

test.use({ entry: "domain", here: false });

const button = (root, name) => root.getByRole("button", { name, exact: true });
// Check the rendered conversation, including the sidebar and the task pane.
async function captureTopic(page, name) {
  await settledPanel(page.locator("[data-timeline]").last());
  const visible = await page.locator("body").innerText();
  expect(visible).toContain("首付款为合同金额的 30%");
  expect(visible).toContain("报价单没有注明是否含税");
  await captureTopicPage(page, name);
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

const scope = (page, name) => panel(page).getByRole("radiogroup", { name: "事项范围" }).getByRole("radio", { name, exact: true });
const later = (page, n) => panel(page).getByRole("link", { name: `还有 ${n} 件在等条件或没开始` });

for (const width of [390, 1440]) {
  const phone = width === 390;

  test(width + "px 话题里的事项按编号关联，跨项目同名不混，切换范围不丢草稿和其他审批", async ({ page, request, desk }) => {
    const { send } = desk;
    test.setTimeout(45000);
    await page.setViewportSize({ width, height: 900 });
    const { a, b } = await topic(request, send);
    const id = await goal(request, b, "外贸项目");
    await send("把核对好的报价发回去。", { id: "apr_quote", command: "git push origin quote-reviewed" }, b);
    const other = await send("查一下内销合同的交货日期。", "内销合同约定 5 月 15 日交货。");
    await goal(request, other, "内销项目");
    const approval = await send("把修订后的合同模板推送到共享仓库。", { id: "apr_contract", command: "git push origin contract-template" });
    const asked = async (thread) => (await (await request.get("/api/v1/progress")).json()).owner.some((row) => row.thread_id === thread && row.approval_id);
    for (const thread of [b, approval]) await expect.poll(() => asked(thread)).toBe(true);
    await page.goto("/");
    const draft = page.locator("main .composer-editor [role=textbox]:visible").first();
    await draft.fill("下一轮还要核对单价");
    await draft.blur();
    await openBar(page);
    await expect(here(page)).toHaveCount(2);
    await expect(later(page, 1), "内销的那件还没开始").toBeVisible();
    await expect(scope(page, "当前话题"), "没在看一个话题，就没有范围可选").toHaveCount(0);
    await shutBar(page);

    // 进一个话题，先还是全部的，由他自己缩小。
    await mine(page, "核对报价").locator("[data-topic-name]").click();
    await expect(page.locator("[data-only]")).toContainText("2 条对话");
    await openBar(page);
    await expect(scope(page, "全部")).toBeChecked();
    await expect(here(page)).toHaveCount(2);
    await scope(page, "当前话题").click();
    await expect(here(page), "同名的另一件不算进来").toHaveCount(1);
    await expect(panel(page)).toContainText("别的话题里还有 1 件要你处理");
    await expect(panel(page).getByRole("link", { name: /件在等条件或没开始/ })).toHaveCount(0);
    const quote = await unfoldHere(page, "复核合同");
    await expect(quote.locator("[data-item]")).toHaveAttribute("data-item", id);
    await expect(quote).toContainText("git push origin quote-reviewed");
    await expect(panel(page)).not.toContainText("contract-template");
    await settledPanel(panel(page), { parentDialog: phone });
    await captureTopic(page, "topic-list");

    // 另一个窗口里改了归属，这里跟着变。
    const moved = await request.delete("/api/v1/threads/" + b + "/topic");
    expect(moved.ok(), await moved.text()).toBe(true);
    await expect(here(page)).toHaveCount(0);
    const restored = await request.put("/api/v1/threads/" + b + "/topic", { data: { with: a } });
    expect(restored.ok(), await restored.text()).toBe(true);
    await expect(here(page)).toHaveCount(1);

    await scope(page, "全部").click();
    await expect(here(page)).toHaveCount(2);
    await expect(await unfoldHere(page, "合同模板")).toContainText("git push origin contract-template");
    await shutBar(page);
    await expect(draft).toHaveValue("下一轮还要核对单价");
    await page.reload();
    await expect(page.locator("[data-only]")).toContainText("2 条对话");
    await openBar(page);
    await scope(page, "当前话题").click();
    await expect(here(page)).toHaveCount(1);
    await shutBar(page);
    await button(page.locator("[data-only]"), "看全部").click();
    await expect(page).toHaveURL(/\/$/);
    await expect(page.locator("[data-only]")).toHaveCount(0);
    await openBar(page);
    await expect(here(page)).toHaveCount(2);
    await expect(scope(page, "当前话题")).toHaveCount(0);
    await shutBar(page);
    await expect(draft).toHaveValue("下一轮还要核对单价");
    for (const thread of [b, approval]) expect(await asked(thread)).toBe(true);
  });

  test(width + "px 话题没有相关的事，写明没有，仍能看到全部，也不混入同名会话", async ({ page, request, desk }) => {
    const { send } = desk;
    await page.setViewportSize({ width, height: 900 });
    const { b } = await topic(request, send);
    const mid = await goal(request, b, "采购项目");
    // 没写对话的按事项认，只写了对话的按对话认。
    const since = "2026-12-01T08:00:00Z", elsewhere = { title: subject, thread_id: "thr_elsewhere", phase: "running", step: "其他项目", since };
    const doing = [elsewhere, { title: subject, phase: "running", step: "没有归属", since }];
    await page.route("**/api/v1/progress", route => route.fulfill({ json: {
      owner: [], waiting: [], done: [], can_answer: true, doing,
      workspaces: [b, b, elsewhere.thread_id].map((thread_id, i) => ({
        thread_id, title: subject, since, detail: "file-" + i, phase: "copy", copy: "session-" + i,
      })),
    } }));
    await page.goto("/");
    await mine(page, "核对报价").locator("[data-topic-name]").click();
    await expect(page.locator("[data-only]")).toContainText("2 条对话");
    await openBar(page);
    await expect(here(page)).toHaveCount(2);
    await expect(later(page, 1)).toBeVisible();
    await scope(page, "当前话题").click();
    await expect(panel(page).locator("[data-nothing]")).toHaveText("这个话题没有要你处理的，也没有在做的");
    await expect(here(page)).toHaveCount(0);
    await expect(later(page, 1), "话题里的那件还没开始").toBeVisible();
    const workspaces = panel(page).locator("[data-workspaces]");
    await workspaces.getByRole("button", { name: /^工作区改动/ }).click();
    await expect(workspaces.locator(`a[href="/c/${b}"]`)).toHaveCount(2);
    await expect(workspaces).not.toContainText("file-2");
    await settledPanel(panel(page), { parentDialog: phone });
    await captureTopic(page, "topic-empty");
    await scope(page, "全部").click();
    await expect(panel(page)).toContainText("其他项目");
    await expect(workspaces.locator("a")).toHaveCount(3);
    await fits(page);
    doing.push({ mission_id: mid, phase: "running", title: "复核合同", step: "还没指定对话", since });
    await page.reload();
    await openBar(page);
    await scope(page, "当前话题").click();
    await expect(here(page)).toHaveCount(1);
    await expect(panel(page)).toContainText("还没指定对话");
    await expect(panel(page)).not.toContainText("其他项目");
  });
}
