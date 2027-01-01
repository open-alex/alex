import { more as forget, note } from "./knowledge.js";
import { test, expect, capture, settingsSection } from "./fixture.js";

const config = "/api/v1/channels/feishu/config";
/** What is done seldom with the main bot is in the menu of its row. */
async function more(page, name) {
  await page.getByRole("region", { name: "主连接", exact: true }).getByRole("button", { name: /更多操作/ }).first().click();
  await page.getByRole("menuitem", { name: new RegExp("^" + name) }).click();
}

test("已接入机器人切换两种展示模式，当场保存，刷新并回读 Hub", async ({ page, request }) => {
  const saved = await request.put(config, {
    data: {
      mode: "http",
      base_url: "http://127.0.0.1:1",
      display_name: "回归机器人",
      show_process: false,
    },
  });
  expect(saved.ok()).toBeTruthy();
  await page.goto("/settings?section=feishu");
  for (const [name, show] of [
    ["过程卡片", true],
    ["结果卡片", false],
  ]) {
    const mode = page.getByRole("radio", { name });
    await mode.click();
    await expect(page.getByText("已保存", { exact: true }).first()).toBeVisible();
    await expect.poll(async () => (await (await request.get(config)).json()).show_process).toBe(show);
    const cfg = await (await request.get(config)).json();
    expect(cfg.show_process).toBe(show);
    expect(cfg.display_name).toBe("回归机器人");
    await page.reload();
    await expect(mode).toBeChecked();
  }
});

test("扫码等待时图标持续旋转，拒绝后停止并能重新申请", async ({ page, request }) => {
  let starts = 0,
    polls = 0;
  // Only the registration service is simulated. Never open an external confirmation URL.
  await page.route("**/api/v1/channels/feishu/register/*", async (route) => {
    if (route.request().url().endsWith("/start")) {
      starts++;
      await route.fulfill({
        json: {
          session_id: "offline-" + starts,
          brand: "feishu",
          user_code: "TEST-" + starts,
          expires_at: new Date(Date.now() + 60000).toISOString(),
          interval_sec: 2,
          create_url: "https://example.invalid/",
          qr_svg: "<svg></svg>",
        },
      });
    } else {
      polls++;
      await route.fulfill({ json: { status: "denied" } });
    }
  });
  await page.goto("/settings?section=feishu");
  await page.getByRole("button", { name: "扫码接入" }).click();
  await page.getByRole("button", { name: "生成二维码" }).click();
  await expect(page.getByText("确认以后这里自动往下走")).toBeVisible();
  const spinner = page.getByRole("dialog").locator(".animate-spin:visible");
  await expect(spinner).toBeVisible();
  const rotation = () => spinner.evaluate((el) => getComputedStyle(el).transform);
  const start = await rotation();
  await expect.poll(rotation).not.toBe(start);
  await capture(page, "polling");
  await expect(page.getByText("你在飞书里取消了。")).toBeVisible();
  await expect(spinner).toHaveCount(0);
  await expect(page.getByText("确认以后这里自动往下走")).toBeHidden();
  expect(polls).toBe(1);
  await page.getByRole("button", { name: "重新取二维码" }).click();
  await expect(page.getByText("TEST-2")).toBeVisible();
  expect(starts).toBe(2);
  expect((await (await request.get(config)).json()).app_id || "").toBe("");
});

test("HTTP 沙箱启动和停止，编辑后保留群范围，解绑可以取消或确认", async ({ page, request }) => {
  const button = (name) => page.getByRole("button", { name, exact: true });
  const saved = await request.put(config, {
    data: {
      enabled: true,
      mode: "http",
      base_url: "http://127.0.0.1:1",
      allowed_chat_ids: ["oc_sandbox"],
      context_window: 16,
    },
  });
  expect(saved.ok()).toBeTruthy();
  await page.goto("/settings?section=feishu");
  await button("启动监听").click();
  await expect(button("停止监听")).toBeVisible();
  await expect.soft(page.getByText(/WebSocket/)).toHaveCount(0, { timeout: 800 });
  await button("停止监听").click();
  await expect(button("启动监听")).toBeVisible();
  const count = page.getByLabel("群里带上最近几条");
  await count.fill("1.5");
  await count.press("Enter");
  await expect(page.getByText("请填正整数")).toBeVisible();
  expect((await (await request.get(config)).json()).context_window).toBe(16);
  await count.fill("12");
  await count.press("Enter");
  await expect(page.getByText("已保存", { exact: true })).toBeVisible();
  const cfg = await (await request.get(config)).json();
  expect(cfg.context_window).toBe(12);
  expect.soft(cfg.allowed_chat_ids).toEqual(["oc_sandbox"]);
  await more(page, "编辑配置");
  await page.getByLabel("机器人名字").fill("QA Bot");
  await page.getByRole("button", { name: "保存并启动" }).click();
  await expect(button("停止监听")).toBeVisible();
  expect.soft((await (await request.get(config)).json()).allowed_chat_ids).toEqual(["oc_sandbox"]);
  await more(page, "解绑");
  await button("取消").click();
  await expect(button("确认解绑")).toHaveCount(0);
  await more(page, "解绑");
  await button("确认解绑").click();
  await expect(button("手动接入")).toBeVisible();
  await page.reload();
  await expect(button("扫码接入")).toBeVisible();
});

test("手动配置未填写凭据时不启动，连接错误有可操作提示", async ({ page }) => {
  await page.goto("/settings?section=feishu");
  await page.getByRole("button", { name: "手动接入" }).click();
  await expect.soft(page.getByRole("button", { name: "保存并启动" })).toBeDisabled({ timeout: 800 });
  await page.getByRole("radio", { name: "Lark 国际版" }).click();
  await page.route("**/api/v1/channels/feishu/test", (r) =>
    r.fulfill({ json: { ok: false, error: "测试凭据无效", hint: "核对应用区域" } }),
  );
  await page.getByRole("button", { name: "测试连接" }).click();
  await expect(page.getByText(/测试凭据无效/)).toBeVisible();
  await expect(page.getByText("核对应用区域")).toBeVisible();
});

for (const outcome of ["completed", "expired"]) {
  test("模拟扫码" + outcome + "，验证后续管理入口", async ({ page }) => {
    const button = (name) => page.getByRole("button", { name, exact: true });
    let sent = 0;
    await page.route("**/api/v1/channels/feishu/register/*", async (r) => {
      if (r.request().url().endsWith("/start")) {
        expect(r.request().postDataJSON().brand).toBe("lark");
        await r.fulfill({
          json: {
            session_id: "sandbox",
            brand: "lark",
            expires_at: new Date(Date.now() + 60000).toISOString(),
            user_code: "TEST",
            interval_sec: 2,
            create_url: "https://example.invalid",
            qr_svg: "<svg></svg>",
          },
        });
      } else await r.fulfill({ json: { status: outcome, running: true, display_name: "QA Bot" } });
    });
    await page.route("**/api/v1/channels/feishu/test-message", (r) => {
      sent++;
      return r.fulfill({ json: { sent: true } });
    });
    await page.goto("/settings?section=feishu");
    await button("扫码接入").click();
    await page.getByRole("radio", { name: "Lark 国际版" }).click();
    await page.getByLabel("机器人名字").fill("QA Bot");
    await button("生成二维码").click();
    await expect(page.getByRole("link", { name: /在Lark里打开/ })).toBeVisible();
    if (outcome === "completed") {
      await expect(page.getByText(/QA Bot.*已创建并接入/)).toBeVisible();
      await page.getByRole("dialog").getByRole("button", { name: "发送测试消息" }).click();
      await expect(page.getByText(/测试卡片已发到你的飞书/)).toBeVisible();
      expect(sent).toBe(1);
    } else {
      await expect(page.getByText("二维码过期了。")).toBeVisible();
      await button("改用手动填写").click();
      await expect(page.getByLabel("App ID")).toBeVisible();
      expect(sent).toBe(0);
    }
  });
}

test("确认链接过期后即使轮询断网也停止等待", async ({ page }) => {
  await page.route("**/api/v1/channels/feishu/register/*", async (route) => {
    if (route.request().url().endsWith("/start")) {
      await route.fulfill({
        json: {
          session_id: "short",
          brand: "feishu",
          expires_at: new Date(Date.now() + 2400).toISOString(),
          interval_sec: 2,
          create_url: "https://example.invalid",
          qr_svg: "<svg></svg>",
        },
      });
    } else await route.abort();
  });
  await page.goto("/settings?section=feishu");
  await page.getByRole("button", { name: "扫码接入" }).click();
  await page.getByRole("button", { name: "生成二维码" }).click();
  await expect(page.getByText("确认以后这里自动往下走")).toBeVisible();
  await expect(page.getByText("二维码过期了。")).toBeVisible({ timeout: 5000 });
  await expect(page.getByText("确认以后这里自动往下走")).toBeHidden();
});

test.describe("域名入口", () => {
  test.use({ entry: "domain" });
  // 我们自己写在页面上的字，不该出现实现里的名词。收在「高级」里的原词不算。
  const inside = /Vault|AES|WebSocket|nonce|OpenLark|\bENV\b|\bHub\b|\bOwner\b|保险库|召回|检索|执行器上下文|未缓存|回执|Schema 2|CardKit/;
  const reads = async (page, where, within = page.locator("main")) => {
    await page.waitForTimeout(500);
    const words = await within.innerText();
    expect(words.trim(), where).not.toBe("");
    expect.soft(words.split("\n").filter((line) => inside.test(line)), where).toEqual([]);
  };
  test("扫码以后问得到结果，不会被当成别处来的请求", async ({ page }) => {
    // 只假装飞书给了二维码，问结果的请求真的发到 Alex。
    await page.route("**/api/v1/channels/feishu/register/start", (route) =>
      route.fulfill({
        json: {
          session_id: "nobody-began-this",
          brand: "feishu",
          user_code: "TEST-1",
          expires_at: new Date(Date.now() + 60000).toISOString(),
          interval_sec: 1,
          create_url: "https://example.invalid/",
          qr_svg: "<svg></svg>",
        },
      }),
    );
    await page.goto("/settings?section=feishu");
    await page.getByRole("button", { name: "扫码接入" }).click();
    const answer = page.waitForResponse((r) => r.url().endsWith("/register/nobody-began-this"));
    await page.getByRole("button", { name: "生成二维码" }).click();
    expect((await answer).status()).toBe(200);
  });
  test("建得早的机器人缺权限：说清少了什么，补一次；飞书没给就照实说，都有了就不再提", async ({ page }) => {
    const button = (name) => page.getByRole("button", { name, exact: true });
    // 长连接要连真的飞书，这里只借一份接好了的状态看页面。
    let lacks = ["im:message.group_msg", "im.chat.member.bot.added_v1"];
    for (const what of ["status", "config"])
      await page.route("**/api/v1/channels/feishu/" + what, async (route) =>
        route.fulfill({ json: { ...(await (await route.fetch()).json()), configured: true, running: true, mode: "ws", brand: "feishu", app_id: "cli_main00000001", display_name: "我的 Alex", lacks } }));
    let done = false;
    await page.route("**/api/v1/channels/feishu/register/*", async (route) => {
      if (!route.request().url().endsWith("/start")) return route.fulfill({ json: done ? { status: "completed", app_id: "cli_main00000001", lacks } : { status: "pending", interval_sec: 1 } });
      expect(route.request().postDataJSON()).toEqual({ again: true });
      return route.fulfill({ json: { session_id: "again", brand: "feishu", expires_at: new Date(Date.now() + 60000).toISOString(), interval_sec: 1, create_url: "https://example.invalid/", qr_svg: "<svg></svg>" } });
    });
    await page.goto("/settings?section=feishu");
    await settingsSection(page, "notice", "提醒");
    await expect(page.getByRole("switch", { name: "一批任务的处理结果", exact: true })).toBeChecked();
    await expect(page.getByRole("switch", { name: "长任务做完了，你还没看过", exact: true })).toBeChecked();
    await settingsSection(page, "feishu", "连接");
    const box = page.getByRole("listitem").filter({ hasText: "补权限" }), scan = page.getByRole("dialog", { name: "补权限", exact: true });
    await expect(box).toContainText("比现在新建的少 2 项权限");
    await button("补权限").click();
    await expect(scan).toContainText("机器人不换，群也不用重拉");
    await expect(scan.getByRole("img", { name: "补权限的二维码" })).toBeVisible();
    await reads(page, "补权限", scan);
    await button("取消").click();
    await expect(box).toContainText("比现在新建的少 2 项权限");
    done = true;
    await button("补权限").click();
    await expect(page.getByText("你确认了，但飞书还没给这些：im:message.group_msg im.chat.member.bot.added_v1")).toBeVisible({ timeout: 10000 });
    lacks = [];
    await button("补权限").click();
    await expect(page.getByText("补好了，机器人还是这一个。")).toBeVisible({ timeout: 10000 });
    await expect(box).toHaveCount(0);
    await expect(page.getByText("我的 Alex")).toBeVisible();
  });
  test("渠道、设置和知识库说的是人话，没有实现里的名词", async ({ page, request }) => {
    test.setTimeout(90000); // four more pages than it had
    await page.goto("/settings?section=feishu");
    await expect(page.getByText("密钥加密保存在 Alex 所在的设备上，不再显示")).toBeVisible();
    await reads(page, "还没接入");
    await page.getByRole("button", { name: "扫码接入", exact: true }).click();
    await expect(page.getByRole("button", { name: "生成二维码" })).toBeVisible();
    await reads(page, "扫码", page.getByRole("dialog"));
    await page.goto("/settings?section=feishu");
    await page.getByRole("button", { name: "手动接入" }).click();
    await expect(page.getByPlaceholder("输入后加密保存")).toBeVisible();
    await reads(page, "手动填写", page.getByRole("dialog"));
    await page.getByText("高级：接入模式").click();
    await expect(page.getByRole("combobox", { name: "运行模式" }).or(page.getByLabel("运行模式")).first()).toContainText("长连接");

    // 模式只在页面上假装，不去连真的飞书。
    await request.put(config, { data: { enabled: true, mode: "http", base_url: "http://127.0.0.1:1", display_name: "回归机器人" } });
    await page.route("**/api/v1/channels/feishu/status", async (route) => {
      const res = await route.fetch();
      await route.fulfill({ json: { ...(await res.json()), mode: "ws", running: true, last_error: "" } });
    });
    await page.goto("/settings?section=feishu");
    await expect(page.getByText("运行中", { exact: true }).first()).toBeVisible();
    await reads(page, "已接入");

    for (const section of ["profile", "scope", "instructions", "skills", "mcp", "hooks", "migration", "appearance", "language", "bots", "groups", "notice", "mine"]) {
      await page.goto("/settings?section=" + section);
      await reads(page, section);
    }
    for (const sec of ["talk", "done", "feishu", "daily"]) {
      await page.goto("/knowledge?view=from&sec=" + sec);
      await expect(page.getByText("加载中…")).toHaveCount(0);
      await reads(page, "来源与维护 " + sec);
    }
    await note(page, "临时地址", "仅在周五有效");
    await reads(page, "知识正文");
    await forget(page, "忘记");
    expect.soft((await page.getByRole("alertdialog").innerText()).split("\n").filter((line) => inside.test(line)), "忘记").toEqual([]);
  });
});
