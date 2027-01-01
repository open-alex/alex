import { test, expect, capture, inMenu, visit, settingsSection, chooseSetting, searchBox } from "./fixture.js";

const settingsURL = "/api/v1/settings";
const button = (p, name) => p.getByRole("button", { name, exact: true });
const share = (p) => p.getByRole("switch", { name: "对我生效" });

test("侧栏进入设置，编辑称呼、协作与节奏、助理风格，打开「对我生效」，刷新回读后可关闭", async ({ page }) => {
  await page.goto("/");
  await expect(await inMenu(page, "设置")).toBeVisible({ timeout: 2000 });
  await visit(page, "设置");
  await expect(page).toHaveURL("/settings");
  await expect(page.getByRole("heading", { name: "设置", exact: true })).toBeVisible();
  const name = page.getByLabel("我的称呼");
  const preferences = page.getByLabel("协作与节奏",{exact:true});
  const style = page.getByLabel("助理风格",{exact:true});
  await settingsSection(page,"scope","使用范围");
  await expect(share(page)).not.toBeChecked();
  await settingsSection(page,"profile","个人档案");
  await name.fill("林舟");
  await preferences.fill("先说结论，再说明证据。");
  await style.fill("像工程搭档一样，指出风险。");
  await settingsSection(page,"scope","使用范围");
  await page.getByText("对我生效", { exact: true }).click();
  await button(page, "保存设置").click();
  await expect(page.getByRole("status")).toContainText("已保存");
  await page.reload();
  await expect(share(page)).toBeChecked();
  await settingsSection(page,"profile","个人档案");
  await expect(name).toHaveValue("林舟");
  await expect(preferences).toHaveValue("先说结论，再说明证据。");
  await expect(style).toHaveValue("像工程搭档一样，指出风险。");
  for (const field of [name, preferences, style]) {
    await expect(field).toBeVisible();
    await expect.poll(() => field.evaluate(el => el.scrollHeight - el.clientHeight)).toBeLessThanOrEqual(1);
  }
  await capture(page, "owner-settings");
  await name.fill("不应保存");
  await button(page, "撤销更改").click();
  await expect(name).toHaveValue("林舟");
  await settingsSection(page,"scope","使用范围");
  await page.getByText("对我生效", { exact: true }).click();
  await button(page, "保存设置").click();
  await expect(page.getByRole("status")).toContainText("已保存");
  await page.reload();
  await expect(share(page)).not.toBeChecked();
  await settingsSection(page,"profile","个人档案");
  await expect(name).toHaveValue("林舟");
});

test.describe("域名入口", () => {
  test.use({ entry: "domain" });
  test("没打开「对我生效」就存档案，会说 Alex 还看不到，顺着就能打开", async ({ page }) => {
    await page.goto("/settings?section=profile");
    await page.getByLabel("我的称呼").fill("林舟");
    await button(page, "保存设置").click();
    await expect(page.getByRole("status")).toHaveText("已保存，还没有用起来。打开后，网页和飞书私聊都会用你的称呼、偏好和相关记忆。");
    await button(page, "打开「对我生效」").click();
    await expect(page.getByRole("status")).toHaveText("已保存，下轮生效");
    await page.getByLabel("我的称呼").fill("小舟");
    await button(page, "保存设置").click();
    await expect(page.getByRole("status")).toHaveText("已保存，下轮生效");
  });
});

test("手机更多、命令面板和深链接均可打开设置", async ({ page }) => {
  await page.goto("/");
  await page.keyboard.press("Control+k");
  await searchBox(page).fill("设置");
  await page.keyboard.press("Enter");
  await expect(page).toHaveURL("/settings");
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto("/c");
  await visit(page, "设置");
  // On the phone the groups come first, then what is in one of them.
  await page.locator("main").getByRole("button", { name: "你", exact: true }).click();
  await expect(page.getByLabel("我的称呼")).toBeVisible();
  await page.reload();
  await expect(page.getByLabel("助理风格",{exact:true})).toBeVisible();
  expect(await page.locator("main").evaluate((el) => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(1);
  await capture(page, "settings-mobile");
});

test("在设置添加长期记忆，刷新可查，取消忘记不会移除", async ({ page }) => {
  await page.goto("/settings?section=scope");
  await page.getByRole("link",{name:"去知识库"}).click()
  await expect(page).toHaveURL("/knowledge")
  await button(page,"新建页面").click()
  await page.getByRole("textbox",{name:"标题"}).fill("周报偏好")
  await page.getByLabel("知识内容").fill("每周五整理版本更新。")
  await button(page,"保存记忆").click()
  await expect(page.getByRole("heading",{name:"周报偏好"})).toBeVisible()
  await page.reload()
  await expect(page.getByText("每周五整理版本更新。")).toBeVisible()
  await button(page,"忘记").click()
  await button(page,"取消").click()
  await expect(page.getByRole("heading",{name:"周报偏好"})).toBeVisible()
  await button(page,"忘记").click()
  await button(page,"确认忘记").click()
  await expect(button(page,"撤销忘记")).toBeVisible()
  await page.reload()
  await expect(page.getByText("目录中暂无页面")).toBeVisible()
});

test("远程访问受限时不出现可编辑档案或伪成功", async ({ page }) => {
  await page.route("**" + settingsURL, (r) => r.fulfill({ status: 403, body: "请使用本人账号登录 Alex 正式站后访问设置和知识库" }));
  await page.goto("/settings?section=profile");
  await expect(page.getByText(/请使用本人账号登录 Alex 正式站后访问设置和知识库/)).toBeVisible();
  await expect(button(page, "保存设置")).toHaveCount(0);
  await expect(page.getByLabel("我的称呼")).toHaveCount(0);
});

test("另一标签页已保存时提示冲突，保留未提交内容，刷新后同步最新值", async ({ page, context }) => {
  const other = await context.newPage();
  try {
    await Promise.all([page.goto("/settings?section=profile"), other.goto("/settings?section=profile")]);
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

test("模型和飞书从设置进得去，左栏收着也能回到设置", async ({ page }) => {
  await page.goto("/settings?section=profile");
  await expect(page.getByLabel("我的称呼")).toBeVisible();
  await page.keyboard.press("Control+b");
  for (const [name, path] of [["模型", "/models"], ["飞书", "/channels"]]) {
    await chooseSetting(page, name);
    await expect(page).toHaveURL(path);
    await button(page, "打开左侧栏").click();
    await visit(page, "设置");
    await page.keyboard.press("Control+b");
    await expect(page).toHaveURL("/settings");
    await expect(page.getByLabel("我的称呼")).toBeVisible();
  }
});

for (const width of [390, 1440]) {
  test(
    width + "px 全局指令文件导入、审核、发布、刷新及回滚",
    async ({ page }) => {
      await page.setViewportSize({ width, height: 860 });
      await page.goto(width === 390 ? "/c" : "/");
      await visit(page, "设置");
      await settingsSection(page,"instructions","全局指令");
      await button(page, "导入").click();
      await page.getByLabel("选择 Markdown 文件").setInputFiles({
        name: "AGENTS.md",
        mimeType: "text/markdown",
        buffer: Buffer.from("仅保留这一行\n不应发布"),
      });
      const input = page.getByRole("textbox", { name: "保留的段落" });
      await expect(input).toHaveValue(/不应发布/);
      await input.fill("仅保留这一行");
      await button(page, "加入编辑区").click();
      const prompt = page.getByRole("textbox", { name: "Markdown 指令" });
      await expect(prompt).toHaveValue("仅保留这一行");
      async function publish(version) {
        await button(page, "发布新版本").click();
        await expect(
          page.getByText("当前版本 " + version + " · 对我生效"),
        ).toBeVisible();
      }
      await button(page, "预览变更").click();
      await expect(page.getByRole("dialog")).not.toContainText("不应发布");
      await publish(1);
      await page.reload();
      await expect(prompt).toHaveValue("仅保留这一行");
      await prompt.fill("改成另一条");
      await button(page, "预览变更").click();
      await publish(2);
      await page.getByRole("button", { name: /^版本历史/ }).click();
      await button(page, "回滚到版本 1").click();
      await publish(3);
      await expect(prompt).toHaveValue("仅保留这一行");
      await expect(page.locator("main")).not.toContainText("不应发布");
      expect(
        await page.evaluate(
          () => document.documentElement.scrollWidth - innerWidth,
        ),
      ).toBeLessThanOrEqual(1);
      await expect(page.getByRole("dialog")).toHaveCount(0);
      await capture(page, "global-instructions");
    },
  );
}

test("从聊天询问身份，助手知道为什么没有档案，打开「对我生效」后知道称呼", async ({
  page,
}) => {
  async function ask() {
    await page.goto("/c");
    await page.locator("main textarea").fill("我是谁？[FAKE:NOTE]");
    await button(page, "发送消息").click();
  }
  await ask();
  await expect(page.getByText(/^带来的记录：[^]*尚未设置个人档案/)).toBeVisible();
  await page.goto("/settings?section=profile");
  await page.getByLabel("我的称呼").fill("小舟");
  await settingsSection(page,"scope","使用范围");
  await page.getByText("对我生效", { exact: true }).click();
  await button(page, "保存设置").click();
  await expect(page.getByRole("status")).toContainText("已保存");
  await ask();
  await expect(
    page.getByText(/^带来的记录：[^]*称呼：小舟/),
  ).toBeVisible();
  const result = await page.request.get(
    "/api/v1/threads/" + new URL(page.url()).pathname.split("/").at(-1),
  );
  // What is on record is the question, not what the profile says.
  const { session, messages } = await result.json();
  expect(session.PrefixHash).toBeTruthy();
  expect(messages[0].Content).toBe("我是谁？[FAKE:NOTE]");
});

test.describe("从域名进来", () => {
  test.use({ entry: "domain" });
  const heard = async (page, words) => {
    await page.goto("/c");
    await page.locator("main textarea").fill("我是谁？[FAKE:NOTE]");
    await button(page, "发送消息").click();
    await expect(page.getByText(words)).toBeVisible();
  };

  test("没打开时保存档案，说明还没有用起来，点一下就用上，刷新后仍开着", async ({ page }) => {
    await page.goto("/settings?section=profile");
    await page.getByLabel("我的称呼").fill("小舟");
    await button(page, "保存设置").click();
    const status = page.getByRole("status");
    await expect(status).toContainText("还没有用起来");
    await expect(status).not.toContainText("下轮生效");
    await capture(page, "saved-not-in-use");
    await heard(page, /^带来的记录：[^]*没有让个人档案生效，可以在「设置 → 使用范围」打开/);
    await page.goto("/settings?section=profile");
    await page.getByLabel("协作与节奏", { exact: true }).fill("先说结论");
    await button(page, "保存设置").click();
    await button(page, "打开「对我生效」").click();
    await expect(status).toContainText("已保存，下轮生效");
    await expect(button(page, "打开「对我生效」")).toHaveCount(0);
    await heard(page, /^带来的记录：[^]*称呼：小舟/);
    await page.goto("/settings?section=scope");
    await expect(share(page)).toBeChecked();
    await page.reload();
    await expect(share(page)).toBeChecked();
  });

  test("关掉以后不劝着再开，在保存的位置连点两下也开不了", async ({ page, request }) => {
    const twice = async (name) => {
      const box = await button(page, name).boundingBox();
      const at = [box.x + box.width / 2, box.y + box.height / 2];
      await page.mouse.click(...at);
      await expect(page.getByRole("status")).toContainText("已保存");
      for (const dx of [0, -box.width / 3, box.width / 3]) await page.mouse.click(at[0] + dx, at[1]);
      await page.waitForTimeout(300);
    };
    const shared = async () => (await (await request.get("/api/v1/settings")).json()).on;
    for (const width of [390, 1440]) {
      await page.setViewportSize({ width, height: 860 });
      // 一直没打开的，只存称呼。
      await page.goto("/settings?section=profile");
      await page.getByLabel("我的称呼").fill("小舟" + width);
      await twice("保存设置");
      expect(await shared(), "只存了称呼").toBe(false);
      await expect(button(page, "打开「对我生效」")).toBeVisible();
      await button(page, "打开「对我生效」").click();
      await expect(page.getByRole("status")).toContainText("已保存，下轮生效");
      expect(await shared()).toBe(true);
      // 特意关掉的，不再劝。
      await page.goto("/settings?section=scope");
      await page.getByText("对我生效", { exact: true }).click();
      await twice("保存设置");
      expect(await shared(), "关掉以后").toBe(false);
      await expect(page.getByRole("status")).toContainText("下轮起不再带上你的资料");
      await expect(button(page, "打开「对我生效」")).toHaveCount(0);
      await capture(page, "closed-" + width);
    }
  });

  test("第一次填称呼，保存条上可以直接保存并启用", async ({ page }) => {
    await page.setViewportSize({ width: 390, height: 844 });
    await page.goto("/settings?section=profile");
    await page.getByLabel("我的称呼").fill("小舟");
    await expect(page.getByRole("status")).toContainText("相关记忆");
    await capture(page, "first-save");
    await button(page, "保存并启用").click();
    await expect(page.getByRole("status")).toContainText("已保存，下轮生效");
    await heard(page, /^带来的记录：[^]*称呼：小舟/);
    await page.goto("/settings?section=scope");
    await page.getByText("对我生效", { exact: true }).click();
    await button(page, "保存设置").click();
    await expect(page.getByRole("status")).toContainText("下轮起不再带上你的资料");
    // 开关已经动过，之后只问一次就够了。
    await page.goto("/settings?section=profile");
    await page.getByLabel("我的称呼").fill("大舟");
    await expect(button(page, "保存并启用")).toHaveCount(0);
  });
});

test.describe("设置分类入口", () => {
  test.use({ entry: "domain" });
  const groups = { 你: ["个人档案", "使用范围"], 界面: ["外观", "语言 / Language", "菜单"], 助理: ["名字和身份", "全局指令", "总台", "权限"],
    技能与工具: ["技能", "插件市场", "MCP 服务", "Hooks 与插件"], 系统: ["登录与访问", "备份", "迁移核对"] };
  for (const width of [1440, 390]) test(width + "px 每一组每一项都到得了，换着看不丢草稿", async ({ page }) => {
    test.setTimeout(60_000);
    await page.setViewportSize({ width, height: 844 });
    await page.goto("/settings?section=profile");
    const main = page.locator("main"), name = page.getByLabel("我的称呼");
    await name.fill("林舟");
    await name.blur();
    for (const [group, parts] of Object.entries(groups)) {
      await chooseSetting(page, group);
      await expect(main.getByRole("heading", { name: group, exact: true })).toBeVisible();
      await expect(main.getByRole("tablist", { name: group + "的设置" }).getByRole("tab")).toHaveText(parts);
      for (const part of parts) {
        await main.getByRole("tab", { name: part, exact: true }).click();
        await expect(main.getByRole("tabpanel", { name: part, exact: true })).not.toBeEmpty();
        expect(await main.evaluate((el) => el.scrollWidth - el.clientWidth), part).toBeLessThanOrEqual(1);
      }
      if (group === "系统") {
        await main.getByRole("tab", { name: "备份", exact: true }).click();
        await main.getByRole("button", { name: "高级：备份哪些文件" }).or(main.getByText("高级：备份哪些文件")).first().click();
        await expect(main.getByLabel("备份哪些文件", { exact: true })).toContainText(/包含：.*alex\.db/);
        await expect(main).toContainText("litestream");
      }
      await capture(page, "group-" + Object.keys(groups).indexOf(group) + "-" + width);
    }
    await settingsSection(page, "profile", "个人档案");
    await expect(name).toHaveValue("林舟");
    await expect(button(page, "保存设置")).toBeInViewport();
    await button(page, "添加身份").click();
    await expect(page.getByRole("textbox", { name: "身份", exact: true })).toBeFocused();
    await expect(button(page, "保存设置")).toBeInViewport();
  });

  test("按名字找到一项设置，打开就停在那里；旧地址照样落到位", async ({ page }) => {
    await page.goto("/settings");
    const find = page.getByRole("searchbox", { name: "搜设置" });
    await find.fill("对比");
    await page.locator("main .k-list").getByRole("button", { name: "对比度" }).click();
    await expect(page).toHaveURL("/settings?section=appearance");
    await expect(page.getByRole("slider", { name: "对比度" })).toBeVisible();
    await find.fill("没有这一项");
    await expect(page.locator("main .k-list")).toContainText("没有匹配的设置");
    await page.goto("/settings?section=more");
    await expect(page.getByLabel("我的称呼")).toBeVisible();
  });

  test("在设置里排菜单：挪一格、收进更多、恢复默认，左栏当场跟着变，刷新还在", async ({ page }) => {
    await page.goto("/settings?section=menu");
    const rail = page.locator('.hm-nav-list[data-l="top"] a'), order = () => rail.evaluateAll((all) => all.map((a) => a.textContent.trim().replace(/\d+$/, "")));
    const usual = await order();
    await button(page, usual[2] + " 上移").click();
    await expect.poll(order).toEqual([usual[0], usual[2], usual[1], ...usual.slice(3)]);
    await page.getByRole("switch", { name: usual[1] + " 留在菜单里" }).click();
    await expect.poll(order).not.toContain(usual[1]);
    await page.reload();
    await expect.poll(order).not.toContain(usual[1]);
    await expect(page.getByRole("region", { name: "收进更多" })).toContainText(usual[1]);
    await button(page, "恢复默认").click();
    await expect.poll(order).toEqual(usual);
  });

  test("系统里看得到自己是谁、备份怎样", async ({ page }) => {
    await page.goto("/settings?section=login");
    await expect(page.getByRole("region", { name: "登录与访问" })).toContainText("本人");
    await expect(button(page, "退出登录")).toBeVisible();
    await settingsSection(page, "backup", "备份");
    await expect(page.getByRole("region", { name: "持续备份" })).toContainText(/已配置|可用|未安装/);
  });
});
