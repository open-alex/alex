import { test, expect, capture } from "./fixture.js";
for (const width of [390, 1440]) {
  test(
    width + "px 插件须实际运行后才能启用，支持停用和回滚",
    async ({ page }) => {
      await page.setViewportSize({ width, height: 850 });
      await page.goto("/settings?section=hooks");
      const button = (name) => page.getByRole("button", { name, exact: true });
      const click = (name) => button(name).click();
      await click("导入扩展");
      await page.getByLabel("扩展名", { exact: true }).fill("uppercase");
      await page
        .getByRole("combobox", { name: "安装位置" })
        .selectOption({ label: "local" });
      await click("保存扩展草稿");
      await page
        .locator("[data-installed] summary")
        .filter({
          hasText: "uppercase · v1",
          has: page.getByText("待验证", { exact: true }),
        })
        .click();
      await expect(button("启用扩展")).toBeDisabled();
      await click("安装并试运行");
      await expect(page.getByText("进程返回 · ALEX_PING")).toBeVisible();
      await click("启用扩展");
      await expect(
        page
          .locator("[data-installed] summary")
          .filter({
            hasText: "uppercase · v1",
            has: page.getByText("已启用", { exact: true }),
          }),
      ).toBeVisible();
      await click("停用扩展");
      await click("更新扩展");
      await page.getByLabel("Starlark 表达式").fill("text.lower()");
      await click("保存扩展草稿");
      await expect(
        page
          .locator("[data-installed] summary")
          .filter({
            hasText: "uppercase · v2",
            has: page.getByText("待验证", { exact: true }),
          }),
      ).toBeVisible();
      await click("回滚至 v1 草稿");
      await expect(
        page
          .locator("[data-installed] summary")
          .filter({
            hasText: "uppercase · v3",
            has: page.getByText("待验证", { exact: true }),
          }),
      ).toBeVisible();
      await expect(button("启用扩展")).toBeDisabled();
      await capture(page, "plugin-roll-back");
    },
  );
}
test("会话启动 Hook 能阻止实际派发，停用后恢复", async ({ page }) => {
  await page.goto("/settings?section=hooks");
  const click = (name) =>
    page.getByRole("button", { name, exact: true }).click();
  await click("导入扩展");
  await page.getByLabel("扩展名", { exact: true }).fill("gate");
  await page.getByLabel("事件映射").selectOption("SessionStart");
  await page.getByLabel("Starlark 表达式").fill('"deny"');
  await click("保存扩展草稿");
  await page
    .locator("[data-installed] summary")
    .filter({
      hasText: "gate · v1",
      has: page.getByText("待验证", { exact: true }),
    })
    .click();
  await click("试运行 Hook");
  await expect(page.getByText("进程返回 · deny")).toBeVisible();
  await click("启用扩展");
  await expect(
    page
      .locator("[data-installed] summary")
      .filter({
        hasText: "gate · v1",
        has: page.getByText("已启用", { exact: true }),
      }),
  ).toBeVisible();
  await page.goto("/c");
  await page.locator("main textarea").fill("验收阻止会话");
  await click("发送消息");
  await expect(page.getByText(/Hook gate 拒绝/).first()).toBeVisible();
  await page.goto("/settings?section=hooks");
  await page
    .locator("[data-installed] summary")
    .filter({
      hasText: "gate · v1",
      has: page.getByText("已启用", { exact: true }),
    })
    .click();
  await click("停用扩展");
  await expect(
    page
      .locator("[data-installed] summary")
      .filter({
        hasText: "gate · v1",
        has: page.getByText("未启用", { exact: true }),
      }),
  ).toBeVisible();
  await page.goto("/c");
  await page.locator("main textarea").fill("验收解除阻止");
  await click("发送消息");
  await expect(page.getByText(/ack: 验收解除阻止/)).toBeVisible();
});
