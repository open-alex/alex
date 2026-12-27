import { test, expect, capture } from "./fixture.js";
import { laptop } from "./device.js";

test.use({ entry: "domain", here: false });

// A slow link should still show the first result while other jobs keep producing updates.
// Observe real SSEs from a second turn and hold the page's read, not the Hub's writes.
test("另一件活不断更新时，慢连接仍能读完当前任务的结果，首页和对话一致", async ({ page, request, site }) => {
  const device = await laptop(request, site);
  const release = Promise.withResolvers();
  try {
    await page.goto("/c");
    await page.locator("main textarea:visible").fill("把这次检查的结果发给我");
    await page.getByRole("button", { name: "发送消息", exact: true }).click();
    const job = await device.turn();
    await expect(page).toHaveURL(/\/c\/thr_/);
    const id = page.url().split("/").at(-1);
    const home = await page.context().newPage();
    await home.goto("/");
    const running = home.locator('[data-doing-thread="' + id + '"]');
    await expect(running).toBeVisible();
    job.writes("检查了两项");
    await expect(page.locator("main")).toContainText("检查了两项");
    let inFlight = 0, maxReads = 0;
    const reading = Promise.withResolvers();
    await page.route("**/api/v1/threads/" + id, async route => {
      if (route.request().method() !== "GET") return route.continue();
      maxReads = Math.max(maxReads, ++inFlight);
      reading.resolve();
      await release.promise;
      inFlight--;
      await route.continue().catch(() => {});
    });

    const other = await request.post("/api/v1/chat/send", {data:{prompt:"单独整理上周的报告", harness:"fake"}});
    expect(other.ok()).toBeTruthy();
    const background = await device.turn();
    await reading.promise;
    const changed = page.waitForResponse("**/api/v1/progress");
    background.ends("周报已整理");
    await changed;
    await expect(home.locator("[data-doing]")).toHaveCount(1);
    await expect(running).toBeVisible();
    // The first read should be allowed to finish, then followed by a fresh read.
    release.resolve();
    expect(maxReads, "其他对话的事件不能反复取消当前读取").toBe(1);
    job.ends("检查了两项，都已通过");
    await expect(page.locator("[data-turn-answer]")).toHaveText(["检查了两项，都已通过"]);
    await expect(running).toHaveCount(0);
    await expect(home.locator("main")).toContainText("检查了两项，都已通过");
    await expect(page.locator("main")).not.toContainText("周报已整理");
    await page.reload();
    await expect(page.locator("[data-turn-answer]")).toHaveText(["检查了两项，都已通过"]);
    await expect(page.locator("[data-live-activity]")).toHaveCount(0);
    await capture(page, "task-finished");
  } finally {
    release.resolve();
    device.leave();
  }
});
