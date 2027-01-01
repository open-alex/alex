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
      const row = (name) => page.getByRole("region", { name: "会带上什么" }).getByRole("listitem").filter({ hasText: name });
      for (const name of ["技能", "已授权的 MCP 工具", "已启用的扩展"]) await expect(row(name)).toContainText("0");
      await expect(page.getByRole("region", { name: "各设备" }).getByRole("listitem")).not.toHaveCount(0);
      await capture(page, "transition");
    },
  );
}
