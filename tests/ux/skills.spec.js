import { test, expect, capture, visit, settingsSection, kept, openKept, closeKept } from "./fixture.js";
for (const width of [390, 1440]) {
  test(width + "px 通过设置管理技能草稿、启用和撤销", async ({ page }) => {
    await page.setViewportSize({ width, height: 850 });
    await page.goto("/");
    const click = async (name) =>
      page.getByRole("button", { name, exact: true }).click();
    await visit(page, "设置");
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
    const row = kept(page, "sample-review"), on = row.getByRole("switch", { name: "sample-review 启用状态" });
    await expect(row).toContainText("未启用");
    // 列表上直接拨开关，要先看过说明才算数。
    await on.click();
    await expect(page.getByRole("dialog")).toContainText("逐一核对测试记录");
    await click("取消");
    await expect(on).not.toBeChecked();
    await on.click();
    await click("确认启用");
    await expect(on).toBeChecked();
    await page.reload();
    await expect(row).toContainText("已启用");
    await expect(page.getByText(/能用带资源文件的技能$/)).toBeVisible();
    await expect(page.getByText("只能用纯文字的技能")).toBeVisible();
    await capture(page, "skill-list");
    await expect(await openKept(page, "sample-review")).toContainText("v1");
    await capture(page, "skill-summary");
    await click("撤销授权");
    await click("确认撤销");
    await closeKept(page);
    await expect(row).toContainText("未启用");
  });
}

test("替换技能版本后可回滚并重新启用", async ({ page }) => {
  await page.goto("/settings?section=skills");
  const btn = (name) => page.getByRole("button", { name, exact: true });
  const load = async (suffix) => {
    await page
      .getByRole("textbox", { name: "技能原文" })
      .fill(
        "---\nname: kb-read\ndescription: 读取资料\n---\n核对版本" + suffix,
      );
    await btn("保存技能草稿").click();
    await expect(page.getByRole("dialog", { name: /技能$/ })).toHaveCount(0);
  };
  await btn("导入技能").click();
  await load("甲");
  const pane = await openKept(page, "kb-read");
  await btn("替换版本").click();
  await load("乙");
  await btn("历史版本").click();
  await expect(page.getByRole("dialog", { name: "回滚 kb-read" })).toContainText("核对版本甲");
  await btn("回滚为草稿").click();
  await expect(pane).toContainText("v3");
  await expect(pane).toContainText("未启用");
  await btn("启用技能").click();
  await expect(page.getByLabel("授权来源")).toHaveCount(0);
  await btn("确认启用").click();
  await expect(pane.getByRole("button", { name: "撤销授权" })).toBeVisible();
  await closeKept(page);
  await expect(kept(page, "kb-read")).toContainText("已启用");
});
