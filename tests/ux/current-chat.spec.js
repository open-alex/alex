import { test, expect, capture } from "./fixture.js";
import { openTree, seek } from "./sidebar.js";
for (const width of [390, 1440]) {
  test(
    width + "px 只搜索当前工作区，会话刷新后可继续对话",
    async ({ page, request }) => {
      await page.setViewportSize({ width, height: 850 });
      await page.goto("/c");
      await openTree(page);
      await seek(page, "");
      await expect(page.getByLabel("搜索对话")).toBeVisible();
      await capture(page, "current-list");
      if (width === 390) await page.keyboard.press("Escape").then(() => page.keyboard.press("Escape"));
      const send = async (text) => {
        await page.locator("main .composer-editor [role=textbox]").fill(text);
        await page
          .getByRole("button", { name: "发送消息", exact: true })
          .click();
        await expect(page.getByText("ack: " + text)).toBeVisible();
      };
      await send("CurrentMemo");
      const url = page.url();
      await page.reload();
      await send("CurrentFollowup");
      expect(page.url()).toBe(url);
      await send("把示例日志整理成表格");
      for (const words of ["CurrentMemo", "日志"]) {
        const search = await (
          await request.get("/api/v1/search?q=" + encodeURIComponent(words))
        ).json();
        expect(search.hits.length).toBeGreaterThan(0);
        expect(search.hits.every((h) => url.endsWith(h.ThreadID))).toBeTruthy();
      }
    },
  );
}
