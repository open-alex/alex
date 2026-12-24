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

// 浏览器自带的选文件控件和弹窗跟着浏览器的语言走，中文界面里会冒出英文。
test("选文件的地方都是界面自己的按钮，选了哪个、为什么没用上都写在旁边", async ({ page }) => {
  const popups = [];
  page.on("dialog", (d) => (popups.push(d.message()), d.dismiss()));
  const button = (name) => page.getByRole("button", { name, exact: true });
  const pick = async (file, name = "选择文件") => {
    const chooser = page.waitForEvent("filechooser");
    await button(name).click();
    await (await chooser).setFiles(file);
  };
  const native = () => page.locator("input[type=file]").evaluateAll((all) => all.filter((el) => el.checkVisibility()).length);
  const text = (name, body) => ({ name, mimeType: "text/plain", buffer: Buffer.from(body) });

  await page.goto("/settings?section=hooks");
  await button("导入扩展").click();
  await pick(text("太大.json", "x".repeat(512 * 1024 + 1)));
  await expect(page.getByRole("alert")).toHaveText("文件超过 512 KB，没有用上");
  await pick(text("review.star", "text.lower()"));
  await expect(page.getByText("review.star", { exact: true })).toBeVisible();
  await expect(page.getByLabel("Starlark 表达式")).toHaveValue("text.lower()");
  await expect(page.getByRole("alert")).toHaveCount(0);
  expect(await native()).toBe(0);
  await capture(page, "extension-file");

  await page.goto("/settings?section=skills");
  await button("导入技能").click();
  await page.getByText("从目录或在线设备选择", { exact: true }).click();
  await expect(button("选择技能目录")).toBeVisible();
  await pick(text("review.md", "---\nname: review\ndescription: 复核\n---\n先看测试"));
  await expect(page.getByText("review.md", { exact: true })).toBeVisible();
  expect(await native()).toBe(0);

  await page.goto("/settings?section=instructions");
  await button("导入").click();
  await pick(text("rules.md", "先说结论"));
  await expect(page.getByLabel("保留的段落")).toHaveValue("先说结论");
  expect(await native()).toBe(0);
  expect(popups).toEqual([]);
});
