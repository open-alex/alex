import { test, expect, capture } from "./fixture.js";
import { asks } from "./tools.js";

test.use({ entry: "domain" });

async function says(page, text) {
  await page.locator("textarea:visible").fill(text);
  await page.getByRole("button", { name: "发送消息" }).click();
  await expect(page).toHaveURL(/\/c\/thr_/);
}

const wide = (page) => page.locator("main").evaluate((el) => el.scrollWidth - el.clientWidth);

for (const width of [1440, 390]) {
  test(width + "px 说一句都做掉：看到名单，一件件做下去，中途叫停，留下一份回执，重启后还是这些", async ({ page, request, site }) => {
    test.setTimeout(120_000);
    await page.setViewportSize({ width, height: 900 });
    const goal = async (title) => {
      const r = await request.post("/api/v1/missions", { data: { title, goal: title } });
      expect(r.ok(), await r.text()).toBeTruthy();
      return (await r.json()).mission.ID;
    };
    // One that broke off, one that can be done, one that asks, two that take a while, and two that do not get their turn.
    await page.goto("/c");
    await says(page, "整理值班手册 [FAKE:503]");
    const broken = page.url().split("/").at(-1);
    await expect.poll(async () => (await (await request.get("/api/v1/threads/" + broken)).json()).thread.Status).toBe("failed");
    const goals = [];
    for (const title of ["核对附件", "发布新版本 [FAKE:APPROVAL]", "汇总本周反馈 [FAKE:SLOW]", "写一页说明 [FAKE:SLOW]", "清理旧分支", "补齐目录"])
      goals.push(await goal(title));

    await page.goto("/c");
    await says(page, asks("没完成的都做掉", "take_over"));
    const receipt = page.locator("[data-owner-receipt]");
    await expect(receipt).toContainText("没完成的有 7 件");
    await expect(receipt).toContainText("每件只做一轮");
    const list = page.locator("[data-handover]");
    const group = (state) => list.locator(`[data-handover-group=${state}]`);
    await expect(list).toContainText("正在接着做没完成的");
    await expect(group("queued")).toContainText("清理旧分支");
    await capture(page, "list");

    // One is taken out before its turn.
    await list.getByRole("button", { name: "不做「补齐目录」" }).click();
    await expect(group("left")).toContainText("你说了不做这件");

    await expect(group("answered")).toContainText("核对附件", { timeout: 20_000 });
    await expect(group("failed")).toContainText("整理值班手册");
    await expect(group("owner")).toContainText("发布新版本", { timeout: 20_000 });
    await expect(group("doing").getByRole("listitem")).toHaveCount(2, { timeout: 20_000 });
    await expect(group("queued")).toContainText("清理旧分支");
    expect(await wide(page)).toBeLessThanOrEqual(1);
    await list.scrollIntoViewIfNeeded();
    await capture(page, "under-way");

    await list.getByRole("button", { name: "停止", exact: true }).click();
    await expect(list).toContainText("已经收尾", { timeout: 20_000 });
    const last = receipt.last();
    for (const part of ["你叫停了", "做了一轮，等你看 · 1", "没做成 · 1", "停下了 · 3", "没轮到 · 1", "没动 · 1"]) await expect(last).toContainText(part);
    await last.scrollIntoViewIfNeeded();
    await capture(page, "receipt");
    const steps = async () => Promise.all(goals.map(async (id) => ((await (await request.get("/api/v1/missions/" + id)).json()).mailbox ?? []).length));
    const before = await steps();
    expect(before).toEqual([1, 1, 1, 1, 0, 0]);
    const said = await last.innerText();

    await site.restart();
    await page.reload();
    await expect(receipt).toHaveCount(2);
    expect(await receipt.last().innerText()).toBe(said);
    await expect(list).toContainText("已经收尾");
    await expect(page.getByRole("button", { name: "停止执行" })).toHaveCount(0);
    await page.waitForTimeout(11_000); // two more looks at what could begin
    expect(await steps()).toEqual(before);

    await list.locator("summary").click();
    await group("answered").getByRole("link", { name: "核对附件" }).click();
    await expect(page.locator("main")).toContainText("只做一轮，做完等你看");
    await expect(page.locator("[data-came-from]")).toContainText("没完成的都做掉");
    expect(await wide(page)).toBeLessThanOrEqual(1);
    await capture(page, "one-piece");
    await page.locator("[data-came-from]").click();
    await expect(list).toBeVisible();
  });
}

test("说完就离开，回来时已经做完，要批准的那件还等着，批准后名单跟着变", async ({ page, request }) => {
  for (const title of ["核对附件", "发布新版本 [FAKE:APPROVAL]"])
    expect((await request.post("/api/v1/missions", { data: { title, goal: title } })).ok()).toBeTruthy();
  await page.goto("/c");
  await says(page, asks("没完成的都做掉，我去睡了", "take_over"));
  await expect(page.locator("[data-owner-receipt]")).toContainText("没完成的有 2 件");
  const at = page.url();
  // Wherever he goes meanwhile, it counts as going on.
  if (page.viewportSize().width > 1000) await expect(page.locator("[data-thread-state=doing]")).toContainText("正在接着做没完成的");
  await page.goto("/progress");
  await expect(page.locator("[data-progress-lane=doing]")).toContainText("正在接着做没完成的");
  await expect(page.getByText("没完成的都做掉，我去睡了")).toHaveCount(1); // and not as just done as well
  await capture(page, "progress");
  const thread = async () => (await request.get("/api/v1/threads/" + at.split("/").at(-1))).json();
  await expect.poll(async () => (await thread()).handover.state, { timeout: 30_000 }).toBe("ended");
  await page.goto(at);
  const last = page.locator("[data-owner-receipt]").last();
  await expect(last).toContainText("做了一轮，等你看 · 1");
  await expect(last).toContainText("等你 · 1");
  await last.getByRole("link", { name: /发布新版本/ }).click();
  await page.locator("[data-approval-card]").getByRole("button", { name: "批准", exact: true }).click();
  await expect(page.locator("[data-approval-card]")).toHaveCount(0);
  await page.goto(at);
  const list = page.locator("[data-handover]");
  await list.locator("summary").click();
  await expect(list.locator("[data-handover-group=answered]").getByRole("listitem")).toHaveCount(2, { timeout: 30_000 });
  await capture(page, "after-approval");
});
