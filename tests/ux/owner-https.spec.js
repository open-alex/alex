import { test, expect, corner, settingsSection, searchBox, openSearch, signOut } from "./fixture.js";
import { body, list, note, open, source } from "./knowledge.js";

// Start signed out. The access token is typed into the page, so keep it out of
// recordings.
test.use({ entry: "domain", hubZone: "Asia/Shanghai", timezoneId: "America/New_York", storageState: { cookies: [], origins: [] }, trace: "off", video: "off" });
for (const width of [390, 1440]) {
  test(width + "px HTTPS 本人从知识库直达登录，恢复原页并管理本人资料", async ({ page, site: { url: origin, token } }, info) => {
    test.setTimeout(60_000); // some sixty steps
    await page.setViewportSize({ width, height: 844 });
    const click = (name) =>
      page.getByRole("button", { name, exact: true }).click();
    const endpoint = origin + "/api/v1/settings/knowledge";
    await page.goto(origin + "/knowledge");
    expect((await page.request.get(endpoint)).status()).toBe(401);
    await page.getByLabel("访问令牌").fill(token);
    await click("登录");
    await expect(page).toHaveURL(origin + "/knowledge");
    await note(page, "示例知识", "周一验证公网访问");
    await list(page);
    await expect(
      page.getByRole("button", { name: /示例知识/ }),
    ).toBeVisible();
    await page.reload();
    await open(page, /示例知识/);
    await expect(
      body(page).getByText("周一验证公网访问", { exact: true }),
    ).toBeVisible();
    await source(page, "日常检查");
    await expect(page.getByRole("button", { name: "立即检查" })).toBeVisible();
    await expect(corner(page), "登录正常，顶上没有登录那一条").toHaveCount(0);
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
    await page.goto(origin + "/settings?section=profile");
    await page.getByLabel("我的称呼").fill("测试本人");
    await settingsSection(page,"scope","使用范围");
    await page.getByText("对我生效", { exact: true }).click();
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
    await page.locator("main .composer-editor [role=textbox]").fill("我是谁？[FAKE:NOTE]");
    await click("发送消息");
    await expect(
      page.getByText(/^带来的记录：[^]*称呼：测试本人/),
    ).toBeVisible();
    // The card in Feishu links to one conversation, not to a list page.
    const chat = page.url();
    expect(chat).toMatch(/\/c\/thr_\w+$/);
    await page.locator("main .composer-editor [role=textbox]").fill("写到一半的话");
    await page.context().clearCookies();
    await page.goto(chat);
    await page.getByLabel("访问令牌").fill("mistyped");
    await click("登录");
    await expect(page.getByText("令牌无效或已经过期，请核对后重试。")).toBeVisible();
    await page.getByLabel("访问令牌").fill(token);
    await click("登录");
    await expect(page).toHaveURL(chat);
    await expect(
      page.getByText(/^带来的记录：[^]*称呼：测试本人/),
    ).toBeVisible();
    await expect(page.locator("main .composer-editor [role=textbox]")).toHaveValue("写到一半的话");
    await signOut(page);
    await expect(page.getByLabel("访问令牌")).toBeVisible();
    await page.goto(chat);
    await page.getByLabel("访问令牌").fill(token);
    await click("登录");
    await expect(page).toHaveURL(chat);
    await expect(page.locator("main .composer-editor [role=textbox]")).toBeEnabled();
    await expect(page.locator("main .composer-editor [role=textbox]")).toHaveValue("");
    await page.locator("main .composer-editor [role=textbox]").fill("请先回滚再部署");
    await click("发送消息");
    await expect(page.getByText(/ack: /)).toBeVisible();
    await page.goto(origin + "/settings");
    if (width === 390) await openSearch(page);
    else await page.locator(".hm-find").click();
    await searchBox(page).fill("回滚");
    const hit = page.getByRole("option").filter({ hasText: "请先回滚再部署", hasNotText: "助手" });
    await expect(hit).toContainText(/月.*日 \d\d:\d\d/);
    await expect(page.locator("[data-search-chat]")).toContainText(/^我是谁？/);
    await page.screenshot({ path: info.outputPath("private-search.png") });
    await hit.click();
    await expect(page).toHaveURL(/[?]reply=msg_/);
    expect(page.url().startsWith(chat + "?reply=")).toBeTruthy();
    const found = page.locator("#reply-" + new URL(page.url()).searchParams.get("reply"));
    await expect(found.getByText("请先回滚再部署", { exact: true })).toBeInViewport();
    await page.screenshot({ path: info.outputPath("private-found.png") });
    // The Hub runs in Shanghai and the browser in New York. Nine o'clock means the Hub's.
    await page.goto(origin + "/automations");
    await page.getByRole("button", { name: "新建定时任务", exact: true }).first().click(); // 空着的时候页面中间也有一个
    await page.getByLabel("任务名称").fill("晨报");
    await page.getByPlaceholder(/到点后交给 Alex/).fill("写今天的晨报");
    await click("创建");
    const day = new Date(Date.now() + 8 * 3600e3).getUTCHours() < 9 ? "今天" : "明天";
    await expect(page.locator('[data-trigger-row="晨报"]')).toContainText("下次 " + day + " 09:00（北京时间）");
    await page.screenshot({ path: info.outputPath("private-schedule.png") });
    await page.context().clearCookies();
    expect((await page.request.get(endpoint)).status()).toBe(401);
    await page.goto(origin + "/repositories");
    expect((await page.request.get(origin + "/api/v1/projects/map")).status()).toBe(401);
    await page.getByLabel("访问令牌").fill(token);
    await click("登录");
    await expect(page).toHaveURL(origin + "/nodes?view=repo");
    await expect(page.getByLabel("搜索仓库")).toBeVisible();
    await expect(page.getByRole("button", {name:"扫描仓库",exact:true})).toBeEnabled();
  });
}
