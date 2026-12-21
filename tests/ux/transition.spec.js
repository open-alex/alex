import {settingsSection} from "./fixture.js";
import { test, expect, capture } from "./fixture.js";
for (const width of [390, 1440]) {
  test(
    width + "px 核对迁移范围和附加机器人，未授权能力保持关闭",
    async ({ page }) => {
      await page.setViewportSize({ width, height: 860 });
      await page.goto("/");
      if (width === 390)
        await page.getByRole("button", { name: "更多页面" }).click();
      await page.getByRole("link", { name: "设置", exact: true }).click();
    await settingsSection(page,"migration","迁移与机器人");
      await page.getByText("查看配置差异", { exact: true }).click();
      await expect(page.getByText("本人网页技能 · 无")).toBeVisible();
      await expect(page.getByText("已绑定私聊技能 · 无")).toBeVisible();
      await expect(page.getByText(/已授权 0 个 MCP 工具/)).toBeVisible();
      await page.getByText("附加飞书机器人", { exact: true }).click();
      await expect(page.getByText("未配置附加机器人。")).toBeVisible();
      await capture(page, "transition");
    },
  );
}
