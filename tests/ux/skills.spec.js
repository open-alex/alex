import { test, expect, capture } from "./fixture.js";
for (const width of [390, 1440]) {
  test(width + "px 通过设置管理技能草稿、启用和撤销", async ({ page }) => {
    await page.setViewportSize({ width, height: 850 });
    await page.goto("/");
    const click = async (name) =>
      page.getByRole("button", { name, exact: true }).click();
    if (width === 390) await click("更多页面");
    await page.getByRole("link", { name: "设置", exact: true }).click();
    await click("导入技能");
    await page
      .getByLabel("选择技能文件")
      .setInputFiles({
        name: "SKILL.md",
        mimeType: "text/markdown",
        buffer: Buffer.from(
          "---\nname: sample-review\ndescription: 交付复盘\n---\n逐一核对测试记录",
        ),
      });
    await click("保存技能草稿");
    await page.getByText("sample-review · v1 · 未启用").click();
    await click("启用技能");
    await click("确认启用");
    await expect(page.getByText("sample-review · v1 · 已启用")).toBeVisible();
    await page.reload();
    await page.getByText("sample-review · v1 · 已启用").click();
    await page.getByText(/节点环境 ·/).click();
    await expect(page.getByText("需要升级或授权工作区")).toBeVisible();
    await capture(page, "skill-summary");
    await click("撤销授权");
    await click("确认撤销");
    await expect(page.getByText("sample-review · v1 · 未启用")).toBeVisible();
  });
}
