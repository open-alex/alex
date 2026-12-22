import { test, expect, settingsSection } from "./fixture.js";

// Start signed out. The access token is typed into the page, so keep it out of
// recordings.
test.use({ entry: "domain", storageState: { cookies: [], origins: [] }, trace: "off", video: "off" });
for (const width of [390, 1440]) {
  test(width + "px HTTPS 本人从知识库直达登录，恢复原页并管理本人资料", async ({ page, site: { url: origin, token } }, info) => {
    await page.setViewportSize({ width, height: 844 });
    const click = (name) =>
      page.getByRole("button", { name, exact: true }).click();
    const endpoint = origin + "/api/v1/settings/knowledge";
    await page.goto(origin + "/knowledge");
    expect((await page.request.get(endpoint)).status()).toBe(401);
    await page.getByLabel("访问令牌").fill(token);
    await click("登录");
    await expect(page).toHaveURL(origin + "/knowledge");
    await expect(
      page.getByText("已登录 · 本人", { exact: true }),
    ).toBeVisible();
    await click("新建页面");
    await page.getByRole("textbox", { name: "标题" }).fill("示例知识");
    await page
      .getByRole("textbox", { name: "知识内容" })
      .fill("周一验证公网访问");
    await click("保存记忆");
    if(width===390)await click("目录");
    await expect(
      page.getByRole("button", { name: /示例知识/ }),
    ).toBeVisible();
    await page.reload();
    if(width===390)await click("目录");
    await page.getByRole("button", { name: /示例知识/ }).click();
    await expect(
      page.getByText("周一验证公网访问", { exact: true }),
    ).toBeVisible();
    await expect(page.getByText("维护记录", { exact: true })).toBeVisible();
    await page.screenshot({
      path: info.outputPath("private-knowledge.png"),
    });
    expect(
      (
        await page.request.post(endpoint, {
          data: { action: "forget", id: "unknown" },
        })
      ).status(),
    ).toBe(403);
    await page.goto(origin + "/settings");
    await page.getByLabel("我的称呼").fill("测试本人");
    await settingsSection(page,"scope","使用范围");
    await page.getByText("在本人网页共用档案", { exact: true }).click();
    await click("保存设置");
    await expect(page.getByRole("status")).toContainText("已保存");
    await settingsSection(page,"instructions","全局指令");
    await expect(
      page.getByRole("textbox", { name: "Markdown 指令" }),
    ).toBeVisible();
    await settingsSection(page,"skills","技能");
    await expect(
      page.getByRole("button", { name: "导入技能", exact: true }),
    ).toBeEnabled();
    await page.goto(origin + "/c");
    await page.locator("main textarea").fill("我是谁？");
    await click("发送消息");
    await expect(
      page.getByText(/根据你确认的个人档案，你希望我称呼你为「测试本人」/),
    ).toBeVisible();
    await page.context().clearCookies();
    expect((await page.request.get(endpoint)).status()).toBe(401);
    await page.goto(origin + "/repositories");
    expect((await page.request.get(origin + "/api/v1/projects/map")).status()).toBe(401);
    await page.getByLabel("访问令牌").fill(token);
    await click("登录");
    await expect(page).toHaveURL(origin + "/repositories");
    await expect(page.getByLabel("搜索仓库")).toBeVisible();
    await expect(page.getByRole("button", {name:"扫描设备",exact:true})).toBeEnabled();
  });
}
