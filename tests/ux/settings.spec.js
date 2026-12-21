import { test, expect, capture } from "./fixture.js";

const settingsURL = "/api/v1/settings";
const button = (p, name) => p.getByRole("button", { name, exact: true });
const entry = (p) => p.getByRole("link", { name: "设置", exact: true });
const share = (p) => p.getByRole("switch", { name: "在本机 Web 共用档案" });

test("侧栏进入设置，编辑称呼、沟通偏好、助理风格和本机共用，刷新回读后可关闭", async ({ page }) => {
  await page.goto("/");
  await expect(entry(page)).toBeVisible({ timeout: 2000 });
  await entry(page).click();
  await expect(page).toHaveURL("/settings");
  await expect(page.getByRole("heading", { name: "设置", exact: true })).toBeVisible();
  const name = page.getByLabel("我的称呼");
  const preferences = page.getByLabel("沟通偏好");
  const style = page.getByLabel("助理风格");
  await expect(share(page)).not.toBeChecked();
  await name.fill("林舟");
  await preferences.fill("先说结论，再说明证据。");
  await style.fill("像工程搭档一样，指出风险。");
  await page.getByText("在本机 Web 共用档案", { exact: true }).click();
  await button(page, "保存设置").click();
  await expect(page.getByRole("status")).toContainText("已保存");
  await page.reload();
  await expect(name).toHaveValue("林舟");
  await expect(preferences).toHaveValue("先说结论，再说明证据。");
  await expect(style).toHaveValue("像工程搭档一样，指出风险。");
  await expect(share(page)).toBeChecked();
  await capture(page, "owner-settings");
  await name.fill("不应保存");
  await button(page, "撤销更改").click();
  await expect(name).toHaveValue("林舟");
  await page.getByText("在本机 Web 共用档案", { exact: true }).click();
  await button(page, "保存设置").click();
  await expect(page.getByRole("status")).toContainText("已保存");
  await page.reload();
  await expect(share(page)).not.toBeChecked();
  await expect(name).toHaveValue("林舟");
});

test("手机更多、命令面板和深链接均可打开设置", async ({ page }) => {
  await page.goto("/");
  await page.keyboard.press("Control+k");
  await page.getByPlaceholder(/搜索历史消息/).fill("设置");
  await page.keyboard.press("Enter");
  await expect(page).toHaveURL("/settings");
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto("/c");
  await button(page, "更多页面").click();
  await entry(page).click();
  await expect(page.getByLabel("我的称呼")).toBeVisible();
  await page.reload();
  await expect(page.getByLabel("助理风格")).toBeVisible();
  expect(await page.locator("main").evaluate((el) => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(1);
  await capture(page, "settings-mobile");
});

test("在设置添加长期记忆，刷新可查，取消忘记不会移除", async ({ page }) => {
  await page.goto("/settings");
  await button(page, "添加记忆").click();
  await page.getByLabel("记忆标题").fill("周报偏好");
  await page.getByLabel("记忆内容").fill("每周五整理版本更新。");
  await button(page, "保存记忆").click();
  await expect(page.getByText("周报偏好", { exact: true })).toBeVisible();
  await page.reload();
  await page.getByText("周报偏好", { exact: true }).click();
  await expect(page.getByText("每周五整理版本更新。")).toBeVisible();
  await button(page, "忘记").click();
  await button(page, "取消").click();
  await expect(page.getByText("周报偏好", { exact: true })).toBeVisible();
  await button(page, "忘记").click();
  await button(page, "确认忘记").click();
  await expect(page.getByText("周报偏好", { exact: true })).toHaveCount(0);
  await page.reload();
  await expect(page.getByText("还没有长期记忆")).toBeVisible();
});

test("远程访问受限时不出现可编辑档案或伪成功", async ({ page }) => {
  await page.route("**" + settingsURL, (r) => r.fulfill({ status: 403, body: "请在 Hub 本机打开设置" }));
  await page.goto("/settings");
  await expect(page.getByText(/请在 Hub 本机打开设置/)).toBeVisible();
  await expect(button(page, "保存设置")).toHaveCount(0);
  await expect(page.getByLabel("我的称呼")).toHaveCount(0);
});

test("另一标签页已保存时提示冲突，保留未提交内容，刷新后同步最新值", async ({ page, context }) => {
  const other = await context.newPage();
  try {
    await Promise.all([page.goto("/settings"), other.goto("/settings")]);
    await page.getByLabel("我的称呼").fill("待确认");
    await other.getByLabel("我的称呼").fill("已确认");
    await button(other, "保存设置").click();
    await expect(other.getByRole("status")).toContainText("已保存");
    await button(page, "保存设置").click();
    await expect(page.getByRole("alert")).toContainText("其他位置更新");
    await expect(page.getByLabel("我的称呼")).toHaveValue("待确认");
    await page.reload();
    await expect(page.getByLabel("我的称呼")).toHaveValue("已确认");
  } finally {
    await other.close();
  }
});

test("设置页各管理入口跳到对应页面，侧栏折叠后仍能回到设置", async ({ page }) => {
  await page.goto("/settings");
  await page.keyboard.press("Control+b");
  for (const [name, path] of [
    ["模型与执行器", "/models"],
    ["飞书与消息渠道", "/channels"],
    ["节点与设备配对", "/nodes"],
    ["自动化与路由", "/automations"],
    ["用量与预算", "/telemetry"],
  ]) {
    await page.locator("main").getByRole("link", { name, exact: true }).click();
    await expect(page).toHaveURL(path);
    await entry(page).click();
    await expect(page).toHaveURL("/settings");
    await expect(page.getByLabel("我的称呼")).toBeVisible();
  }
});
