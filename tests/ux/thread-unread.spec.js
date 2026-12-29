import { test, expect, capture } from "./fixture.js";
import { openTree } from "./sidebar.js";

test.use({ entry: "domain" });

for (const home of [false, true]) {
  test(home ? "首页实际看到普通回复后清除未读，不增加提醒数字" : "在域名会话页发出后离开，本机侧栏有未读，打开查看后两端同步", async ({ page, request, browser, site }) => {
    test.setTimeout(55_000);
    const desk = await browser.newPage();
    const text = "核对明日值班表 [FAKE:SLOW]";
    try {
      await desk.goto(site.hub + "/c");
      await page.goto("/c");
      await page.locator("main textarea:visible").fill(text);
      await page.getByRole("button", { name: "发送消息", exact: true }).click();
      await expect(page).toHaveURL(/\/c\/thr_/);
      const path = new URL(page.url()).pathname, id = path.split("/").pop();
      await page.goto("/projects");
      await openTree(page);
      const row = (surface) => surface.locator('[data-thread="' + id + '"]');
      // 左栏只标要本人处理的，有新结果的不画点，名字里仍然写着，上面的「未读」筛选数得到。
      const fresh = (surface) => surface.locator('[data-thread="' + id + '"][aria-label*="有新结果"]');
      await expect(row(page)).toBeVisible();
      await expect(fresh(page)).toHaveCount(0);
      await expect(fresh(page)).toBeVisible({ timeout: 18_000 });
      await expect(fresh(desk)).toBeVisible();
      await expect(row(page).locator(".hm-newdot, .hm-new")).toHaveCount(0);
      await expect(page.getByRole("button", { name: /^未读/ })).toContainText("1");
      await expect(page).toHaveTitle("Alex");
      expect((await (await request.get("/api/v1/status")).json()).unread_threads ?? 0).toBe(0);
      await capture(page, "unread");
      await page.reload();
      await expect(fresh(page)).toBeVisible();
      if (home) {
        await page.goto("/");
        await expect(page.locator("[data-answer]").filter({ hasText: "ack: " + text })).toBeVisible();
      } else {
        await page.getByRole("button", { name: /^未读/ }).click();
        await row(page).click();
        await expect(page).toHaveURL(new RegExp(path));
        await expect(page.getByText("ack: " + text)).toBeVisible();
      }
      await expect(fresh(desk)).toHaveCount(0);
      await expect(fresh(page)).toHaveCount(0);
      await desk.reload();
      await expect(row(desk)).toBeVisible();
      await expect(fresh(desk)).toHaveCount(0);
      await capture(page, "seen");
    } finally {
      await desk.close();
    }
  });
}

test("隐藏的会话页不算看过，回到前台才确认且只回写一次", async ({ page, request }) => {
  const seen = [];
  page.on("request", (req) => { if (req.url().includes("/seen?reply=")) seen.push(req.url()); });
  await page.goto("/c");
  await page.route("**/api/v1/chat/send", async (route) => {
    await page.evaluate(() => {
      Object.defineProperty(document, "visibilityState", { configurable: true, value: "hidden" });
      document.dispatchEvent(new Event("visibilitychange"));
    });
    await route.continue();
  });
  await page.locator("main textarea:visible").fill("说明费用");
  await page.getByRole("button", { name: "发送消息", exact: true }).click();
  await expect(page).toHaveURL(/\/c\/thr_/);
  await expect(page.getByText("ack: 说明费用")).toBeVisible();
  const id = new URL(page.url()).pathname.split("/").pop();
  const mark = async () => (await (await request.get("/api/v1/threads/" + id)).json()).unread_reply ?? "";
  await expect.poll(mark).toMatch(/^msg_/);
  expect(seen).toHaveLength(0);
  await page.evaluate(() => {
    delete document.visibilityState;
    document.dispatchEvent(new Event("visibilitychange"));
  });
  await expect.poll(mark).toBe("");
  await expect(page.locator('[data-thread="' + id + '"][aria-label*="有新结果"]')).toHaveCount(0);
  expect(seen).toHaveLength(1);
});
