import { showAll } from "./sidebar.js";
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
    await page.locator("main .composer-editor [role=textbox]:visible").fill("把这次检查的结果发给我");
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
    await page.route("**/api/v1/threads/" + id + "?*", async route => {
      if (route.request().method() !== "GET") return route.continue();
      maxReads = Math.max(maxReads, ++inFlight);
      reading.resolve();
      await release.promise;
      inFlight--;
      await route.continue().catch(() => {});
    });

    // 这条自己变了两次，第二次来的时候第一次还没读完。别的对话变了不读它，见 events.spec.js。
    const rename = async title => expect((await request.patch("/api/v1/threads/" + id, { data: { title } })).ok()).toBeTruthy();
    await rename("检查结果");
    await reading.promise;
    await rename("这次检查的结果");
    const other = await request.post("/api/v1/chat/send", {data:{prompt:"单独整理上周的报告", harness:"fake"}});
    expect(other.ok()).toBeTruthy();
    const background = await device.turn();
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

test("时间线只丢了一次回包，事件连接没断也会重读到已经完成的任务", async ({ page, request, site }) => {
  const device = await laptop(request, site);
  try {
    const res = await request.post("/api/v1/chat/send", { data: { prompt: "检查今日构建", harness: "fake" } });
    expect(res.ok()).toBeTruthy();
    const { thread_id } = await res.json();
    const task = await device.turn();
    task.ends("今天的构建已通过");
    await expect.poll(async () => {
      const detail = await (await request.get("/api/v1/threads/" + thread_id)).json();
      return detail.thread.Status;
    }).toBe("completed");
    // Keep the actual fetch and cancellation path. Only shorten the one-minute read deadline.
    await page.addInitScript(() => {
      const timeout = AbortSignal.timeout.bind(AbortSignal);
      AbortSignal.timeout = ms => timeout(ms === 60_000 ? 1200 : ms);
    });
    let requests = 0;
    await page.route("**/api/v1/timeline?*", route => ++requests === 1 ? undefined : route.continue());
    await page.goto("/");
    await expect(page.locator("[data-answer]")).toContainText("今天的构建已通过");
    expect(requests).toBeGreaterThan(1);
  } finally {
    device.leave();
  }
});

test("首页首次读完到实时连接就绪之间，另一入口完成的任务也能同步", async ({ page, request, site }) => {
  const device = await laptop(request, site);
  const ready = Promise.withResolvers();
  try {
    await page.route("**/api/v1/events", async route => {
      await ready.promise;
      await route.continue();
    });
    const timeline = page.waitForResponse("**/api/v1/timeline?*");
    const progress = page.waitForResponse("**/api/v1/progress");
    await page.goto("/");
    await showAll(page);
    await Promise.all([timeline, progress]);
    const send = await request.post("/api/v1/chat/send", { data: { prompt: "确认清单", harness: "fake" } });
    expect(send.ok()).toBeTruthy();
    const { thread_id } = await send.json();
    (await device.turn()).ends("清单已核对，无缺项");
    await expect.poll(async () => (await (await request.get("/api/v1/threads/" + thread_id)).json()).thread.Status).toBe("completed");
    ready.resolve();
    await expect(page.locator("[data-answer]")).toHaveCount(1);
    await expect(page.locator("[data-answer]")).toContainText("清单已核对，无缺项");
    await expect(page.locator("#hm-threads [data-thread]").filter({ hasText: "确认清单" })).toHaveCount(1);
    await expect(page.locator("[data-doing]")).toHaveCount(0);
  } finally {
    ready.resolve();
    device.leave();
  }
});
