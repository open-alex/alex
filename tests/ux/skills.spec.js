import {settingsSection} from "./fixture.js";
import { test, expect, capture } from "./fixture.js";
for (const width of [390, 1440]) {
  test(width + "px 通过设置管理技能草稿、启用和撤销", async ({ page }) => {
    await page.setViewportSize({ width, height: 850 });
    await page.goto("/");
    const click = async (name) =>
      page.getByRole("button", { name, exact: true }).click();
    if (width === 390) await click("更多页面");
    await page.getByRole("link", { name: "设置", exact: true }).click();
    await settingsSection(page,"skills","技能");
    await click("导入技能");
    await page.getByLabel("选择技能文件").setInputFiles({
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
    await page.getByText(/能用带资源文件的技能$/).click();
    await expect(page.getByText("只能用纯文字的技能")).toBeVisible();
    await capture(page, "skill-summary");
    await click("撤销授权");
    await click("确认撤销");
    await expect(page.getByText("sample-review · v1 · 未启用")).toBeVisible();
  });
}

test("替换技能版本后可回滚并重新限定来源", async ({ page }) => {
  await page.goto("/settings?section=skills");
  const btn = (name) => page.getByRole("button", { name, exact: true });
  const load = async (suffix) => {
    await page
      .getByRole("textbox", { name: "技能原文" })
      .fill(
        "---\nname: kb-read\ndescription: 读取资料\n---\n核对版本" + suffix,
      );
    await btn("保存技能草稿").click();
    await expect(page.getByRole("dialog")).toHaveCount(0);
  };
  await btn("导入技能").click();
  await load("甲");
  await page.getByText(/kb-read · v1/).click();
  await btn("替换版本").click();
  await load("乙");
  await btn("历史版本").click();
  await expect(page.getByRole("dialog")).toContainText("核对版本甲");
  await btn("回滚为草稿").click();
  await expect(page.getByText(/kb-read · v3 · 未启用/)).toBeVisible();
  await btn("启用技能").click();
  await page.getByLabel("授权来源").selectOption("web");
  await btn("确认启用").click();
  await expect(page.getByRole("dialog")).toHaveCount(0);
  await expect(page.getByText(/仅本人网页 · 0 个资源文件/)).toBeVisible();
});
