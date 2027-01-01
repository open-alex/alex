import { test, expect, capture } from "./fixture.js";
import { asks } from "./tools.js";

for (const width of [1440, 390]) {
  test.describe("域名入口 " + width, () => {
    test.use({ entry: "domain", viewport: { width, height: 900 } });

    test("取消等待后再问一句别的，原来的事仍等你决定，接着做了才算完成", async ({ page, request }) => {
      const first = await request.post("/api/v1/chat/send", { data: { prompt: "升级依赖 [FAKE:APPROVAL]", harness: "fake" } });
      expect(first.ok(), await first.text()).toBeTruthy();
      const { thread_id } = await first.json();
      const send = async (text) => {
        await page.locator(".composer-editor [role=textbox]:visible").fill(text);
        await page.getByRole("button", { name: "发送消息", exact: true }).click();
      };
      const row = (lane) => page.locator(`[data-progress-lane=${lane}] article`).filter({ hasText: "核对文档" });
      await page.goto("/c");
      await send(asks("等依赖升级做完再核对文档", "wait", { until: "conversation", thread_id, then: "核对文档" }));
      await expect(page.locator("[data-wait-context=waiting]:visible").first()).toBeVisible();
      await page.goto("/progress");
      await row("waiting").getByRole("button", { name: "取消等待", exact: true }).click();
      await page.getByRole("button", { name: "确认取消等待", exact: true }).click();
      await expect(row("owner")).toContainText("等待已取消");
      await row("owner").getByRole("link", { name: "打开对话" }).click();
      await send("日志在哪");
      await expect(page.getByText("ack: 日志在哪").first()).toBeVisible();
      await page.goto("/progress");
      await expect(row("owner")).toContainText("没做完");
      await expect(row("done")).toHaveCount(0);
      await capture(page, "unfinished");
      await row("owner").getByRole("link", { name: "打开对话" }).click();
      await send("继续");
      await expect(page.getByText("ack: 继续").first()).toBeVisible();
      await page.goto("/progress");
      await expect(row("done")).toContainText("已回复，结果在原对话里");
      await expect(row("owner")).toHaveCount(0);
    });
  });
}
