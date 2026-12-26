import {settingsSection} from "./fixture.js";
import { test, expect, capture, visit } from "./fixture.js";
for (const width of [390, 1440]) {
  test(
    width + "px 核对迁移范围，未授权能力保持关闭",
    async ({ page }) => {
      await page.setViewportSize({ width, height: 860 });
      await page.goto("/");
      await visit(page, "设置");
    await settingsSection(page,"migration","迁移核对");
      await page.getByText("查看配置差异", { exact: true }).click();
      await expect(page.getByText("本人网页技能 · 无")).toBeVisible();
      await expect(page.getByText("已绑定私聊技能 · 无")).toBeVisible();
      await expect(page.getByText(/已授权 0 个 MCP 工具/)).toBeVisible();
      await capture(page, "transition");
    },
  );
}
