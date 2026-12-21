import {settingsSection} from "./fixture.js";
import { test, expect, capture } from "./fixture.js";
for (const width of [390, 1440]) {
  test(width + "px 本人从设置导入 MCP，未授权时不执行", async ({ page }) => {
    await page.setViewportSize({ width, height: 870 });
    await page.goto("/");
    if (width === 390)
      await page.getByRole("button", { name: "更多页面" }).click();
    await page.getByRole("link", { name: "设置", exact: true }).click();
    await settingsSection(page,"mcp","MCP 服务");
    const click = (name) =>
      page.getByRole("button", { name, exact: true }).click();
    await click("导入 MCP");
    await page
      .getByLabel("MCP 配置")
      .fill(
        width === 390
          ? '[mcp_servers.example]\nurl="https://example.invalid/mcp"'
          : '{"mcpServers":{"example":{"url":"https://example.invalid/mcp"}}}',
      );
    await click("保存连接草稿");
    const row = page.locator("[data-installed] summary").filter({hasText:"example"});
    await expect(row).toContainText("http · 0 项授权");
    await expect(row).toBeVisible();
    await page.reload();
    await row.click();
    await click("连接并检查工具");
    await expect(page.getByText(/尚未配置 connectors.json/)).toBeVisible();
    await capture(page, "connection-refused");
    page.once("dialog", (d) => d.accept());
    await click("移除连接");
    await expect(row).toHaveCount(0);
  });
}
