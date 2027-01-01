import { test, expect, capture } from "./fixture.js";
import { showAll } from "./sidebar.js";

test.use({ entry: "domain" });

for (const home of [false, true]) {
  test(home ? "首页实际看到普通回复后清除未读，不增加提醒数字" : "在域名会话页发出后离开，本机侧栏有未读，打开查看后两端同步", async ({ page, request, browser, site }) => {
    test.setTimeout(55_000);
    const desk = await browser.newPage();
    const text = "核对明日值班表 [FAKE:SLOW]";
    try {
      await desk.goto(site.hub + "/c");
      await showAll(desk);
      await page.goto("/c");
      await page.locator("main .composer-editor [role=textbox]:visible").fill(text);
      await page.getByRole("button", { name: "发送消息", exact: true }).click();
      await expect(page).toHaveURL(/\/c\/thr_/);
      const path = new URL(page.url()).pathname, id = path.split("/").pop();
      await page.goto("/projects");
      // 留在最近，回复前后和另一端的全部都能看到同一行。
      await expect(page.locator(".sb-seg [data-v=recent]")).toHaveAttribute("aria-pressed", "true");
      const row = (surface) => surface.locator('[data-thread="' + id + '"]');
      // 有新结果用文字表示，不另加高亮圆点；「未读」筛选仍然可用。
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
      await showAll(page);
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
      await showAll(page);
      await expect(row(page)).toBeVisible();
      await expect(fresh(page)).toHaveCount(0);
      await desk.reload();
      await showAll(desk);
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
  await page.locator("main .composer-editor [role=textbox]:visible").fill("说明费用");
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
  await showAll(page);
  await expect(page.locator('[data-thread="' + id + '"]')).toBeVisible();
  await expect(page.locator('[data-thread="' + id + '"][aria-label*="有新结果"]')).toHaveCount(0);
  expect(seen).toHaveLength(1);
});

test("未绑定飞书，定时任务完成后从域名首页看到结果才清除未读", async ({ page, request }) => {
  const name = "核对设备清单";
  const created = await request.post("/api/v1/triggers", {
    data: { name, prompt: "检查设备更新", kind: "interval", schedule_expr: "1h", tier: "workhorse", enabled: true, report: "web" },
  });
  expect(created.ok(), await created.text()).toBeTruthy();
  await page.goto("/automations");
  const task = page.locator(`[data-trigger-row="${name}"]`);
  await task.getByRole("button", { name: "现在跑一次" }).click();
  await expect(task).toContainText("已运行 1 次");
  const result = async () => (await (await request.get("/api/v1/timeline")).json()).rows.filter((row) => row.text.includes("检查设备更新"));
  await expect.poll(result).toMatchObject([{ kind: "news", text: expect.stringContaining("ack: 检查设备更新"), unread_reply: true }]);
  const [{ id, thread }] = await result();
  const mark = async () => (await (await request.get("/api/v1/threads/" + thread.id)).json()).unread_reply ?? "";
  expect(await mark()).toBe(id);
  await showAll(page);
  await expect(page.locator(`[data-thread="${thread.id}"][aria-label*="有新结果"]`)).toBeVisible();
  await capture(page, "scheduled-unread");
  await page.goto("/");
  const row = page.locator(`[data-line="${id}"][data-alex-news]`);
  await expect(row).toContainText("定时");
  await expect(row).toContainText("ack: 检查设备更新");
  await expect.poll(mark).toBe("");
  await expect(page.getByRole("button", { name: /^未读/ })).toHaveCount(0);
  await expect(page.getByRole("link", { name: /定时任务「核对设备清单」/ })).toBeVisible();
  await capture(page, "scheduled-result");
  await page.reload();
  await expect(row).toHaveCount(1);
  expect((await result())[0].unread_reply).toBeFalsy();
  await row.getByRole("button", { name: thread.title }).click();
  await expect(page).toHaveURL(new RegExp("/c/" + thread.id));
  await expect(page.locator("main").getByText("ack: 检查设备更新")).toBeVisible();
});
