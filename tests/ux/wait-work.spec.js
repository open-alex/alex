import { test, expect, capture } from "./fixture.js";
import { asks } from "./tools.js";

// “等那条做完再开始”：等的是一条普通对话。在等的写明等哪条、点得过去；它做完就开始，没做完来问他。
const headers = { "X-Alex-Web": "1" };
const post = async (request, path, data) => {
  const res = await request.post("/api/v1/" + path, { headers, data });
  expect(res.ok(), await res.text()).toBeTruthy();
  return res.json();
};
const progress = async (request) => (await request.get("/api/v1/progress", { headers })).json();
const narrow = (page) => page.evaluate(() => document.documentElement.scrollWidth - innerWidth);

/** 前一条停在等批准上，后一条由他在页面上说。 */
async function begin(page, request) {
  const first = (await post(request, "chat/send", { prompt: "依赖升级 [FAKE:APPROVAL]", harness: "fake" })).thread_id;
  const named = await request.patch("/api/v1/threads/" + first, { headers, data: { title: "依赖升级" } });
  expect(named.ok(), await named.text()).toBeTruthy();
  await expect.poll(async () => (await progress(request)).owner.some((i) => i.thread_id === first && i.approval_id)).toBe(true);
  await page.goto("/c");
  await page.locator(".composer-editor [role=textbox]:visible").fill(asks("等依赖升级那条做完，再发新版", "wait", { until: "conversation", thread_id: first, then: "发新版" }));
  await page.getByRole("button", { name: "发送消息", exact: true }).click();
  await expect(page.getByText("那条做完，做完就开始这一件。它要是没做成，我会来问你。").first()).toBeVisible();
  await expect(page).toHaveURL(/\/c\/thr_/);
  return { first, next: page.url().split("/").at(-1).split("?")[0] };
}

for (const [width, theme] of [[1440, "light"], [390, "dark"]])
  test.describe(`域名入口 ${width} ${theme}`, () => {
    test.use({ entry: "domain", viewport: { width, height: 900 }, colorScheme: theme, hasTouch: width < 768, isMobile: width < 768 });

    test("在等的对话写明等哪条，点得过去，那条做完就开始", async ({ page, request }) => {
      const { first, next } = await begin(page, request);
      const context = page.locator("[data-wait-context=waiting]:visible").first();
      await expect(context).toContainText("在等《依赖升级》那条做完");
      await expect(context).toContainText("《依赖升级》在等你批准");
      await expect(context.getByRole("link", { name: "《依赖升级》那条做完" })).toHaveAttribute("href", "/c/" + first);
      expect(await narrow(page)).toBe(0);
      await capture(page, "waits");

      await page.goto("/progress");
      const row = page.locator("[data-progress-lane=waiting] article").filter({ hasText: "再发新版" });
      await expect(row).toContainText("在等《依赖升级》那条做完");
      await expect(row).toContainText("做完就自动开始");
      await expect(row).not.toContainText(/下次检查|仍无进展就问你/);
      await row.getByRole("button", { name: "详情", exact: true }).click();
      await row.getByRole("link", { name: "《依赖升级》那条做完" }).click();
      await expect(page).toHaveURL(new RegExp("/c/" + first));

      const { id } = (await progress(request)).owner.map((i) => ({ id: i.approval_id })).find((i) => i.id);
      await post(request, `approvals/${id}/resolve`, { approved: true });
      await page.goto("/c/" + next);
      await expect(page.getByText("《依赖升级》那条做完了，现在开始这一件。").first()).toBeVisible({ timeout: 30_000 });
      await expect(page.locator("[data-wait-context=waiting]:visible")).toHaveCount(0);
      await capture(page, "begun");
    });

    test("那条被停下就来问他，让它接着做完，后一件自己开始", async ({ page, request }) => {
      const { first, next } = await begin(page, request);
      await post(request, `threads/${first}/interrupt`, {});
      await expect.poll(async () => (await progress(request)).owner.some((i) => i.thread_id === next), { timeout: 30_000 }).toBe(true);
      await page.goto("/progress");
      const row = page.locator("[data-progress-lane=owner] article").filter({ hasText: "再发新版" });
      await expect(row).toContainText("前一件没做完，这一件还没开始");
      await expect(row).toContainText("《依赖升级》被停下了，没做完");
      await expect(row).toContainText("让它接着做，它做完这一件就开始。");
      await expect(row).not.toContainText("没有新进展");
      expect(await narrow(page)).toBe(0);
      await capture(page, "asks");

      await post(request, "chat/send", { prompt: "接着做", thread_id: first });
      await page.goto("/c/" + next);
      await expect(page.getByText("《依赖升级》那条做完了，现在开始这一件。").first()).toBeVisible({ timeout: 30_000 });
      expect((await progress(request)).owner.some((i) => i.thread_id === next)).toBe(false);
    });
  });
