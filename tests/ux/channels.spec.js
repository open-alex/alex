import { test, expect, capture } from "./fixture.js";

const config = "/api/v1/channels/feishu/config";

test("已接入机器人切换两种展示模式，保存后刷新并回读 Hub", async ({ page, request }) => {
  const saved = await request.put(config, {
    data: {
      mode: "http",
      base_url: "http://127.0.0.1:1",
      display_name: "回归机器人",
      show_process: false,
    },
  });
  expect(saved.ok()).toBeTruthy();
  await page.goto("/channels");
  for (const [name, show] of [
    ["流式过程卡片", true],
    ["简洁结果卡片", false],
  ]) {
    const mode = page.getByRole("radio", { name });
    await mode.click();
    await page.getByRole("button", { name: "保存设置" }).click();
    await expect(page.getByText(/已更新消息展示模式/)).toBeVisible();
    const cfg = await (await request.get(config)).json();
    expect(cfg.show_process).toBe(show);
    expect(cfg.display_name).toBe("回归机器人");
    await page.reload();
    await expect(mode).toBeChecked();
    await expect(page.getByRole("button", { name: "保存设置" })).toBeHidden();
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
  await page.goto("/channels");
  await page.getByRole("button", { name: "一键扫码接入" }).click();
  await page.getByRole("button", { name: "生成扫码与确认链接" }).click();
  await expect(page.getByText("正在自动轮询")).toBeVisible();
  const spinner = page.locator(".ui-spnc:visible");
  await expect(spinner).toBeVisible();
  const rotation = () => spinner.evaluate((el) => getComputedStyle(el).rotate);
  const start = await rotation();
  await expect.poll(rotation).not.toBe(start);
  await capture(page, "polling");
  await expect(page.getByText("已取消或拒绝创建")).toBeVisible();
  await expect(spinner).toHaveCount(0);
  await expect(page.getByText("正在自动轮询")).toBeHidden();
  expect(polls).toBe(1);
  await page.getByRole("button", { name: "重新生成二维码" }).click();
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
  await page.goto("/channels");
  await button("启动监听").click();
  await expect(button("停止监听")).toBeVisible();
  await expect.soft(page.getByText("接入方式：http", { exact: true })).toBeVisible({ timeout: 800 });
  await button("停止监听").click();
  await expect(button("启动监听")).toBeVisible();
  const count = page.getByLabel("上下文拉取窗口");
  await count.fill("1.5");
  await expect.soft(button("保存设置")).toBeDisabled({ timeout: 800 });
  await count.fill("12");
  await button("保存设置").click();
  await expect(page.getByText(/已更新消息展示模式/)).toBeVisible();
  const cfg = await (await request.get(config)).json();
  expect(cfg.context_window).toBe(12);
  expect.soft(cfg.allowed_chat_ids).toEqual(["oc_sandbox"]);
  await button("编辑配置").click();
  await page.getByLabel("机器人名称").fill("QA Bot");
  await page.getByRole("button", { name: /保存并启动/ }).click();
  await expect(button("停止监听")).toBeVisible();
  expect.soft((await (await request.get(config)).json()).allowed_chat_ids).toEqual(["oc_sandbox"]);
  await button("解绑").click();
  await button("取消").click();
  await expect(button("确认解绑")).toHaveCount(0);
  await button("解绑").click();
  await button("确认解绑").click();
  await expect(button("手动填写凭证")).toBeVisible();
  await page.reload();
  await expect(button("一键扫码接入")).toBeVisible();
});

test("手动配置未填写凭据时不启动，连接错误有可操作提示", async ({ page }) => {
  await page.goto("/channels");
  await page.getByRole("button", { name: "手动填写凭证" }).click();
  await expect.soft(page.getByRole("button", { name: "保存并启动长连接" })).toBeDisabled({ timeout: 800 });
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
    await page.goto("/channels");
    await button("接入飞书 / Lark").click();
    await page.getByRole("radio", { name: "Lark 国际版" }).click();
    await page.getByLabel("机器人显示名称").fill("QA Bot");
    await button("生成扫码与确认链接").click();
    await expect(page.getByRole("link", { name: /Lark.*打开确认/ })).toBeVisible();
    if (outcome === "completed") {
      await expect(page.getByText(/QA Bot.*已创建并接入/)).toBeVisible();
      await button("发送测试消息").click();
      await expect(page.getByText(/测试卡片已发送/)).toBeVisible();
      expect(sent).toBe(1);
    } else {
      await expect(page.getByText("确认链接已过期")).toBeVisible();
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
  await page.goto("/channels");
  await page.getByRole("button", { name: "一键扫码接入" }).click();
  await page.getByRole("button", { name: "生成扫码与确认链接" }).click();
  await expect(page.getByText("正在自动轮询")).toBeVisible();
  await expect(page.getByText("确认链接已过期")).toBeVisible({ timeout: 5000 });
  await expect(page.getByText("正在自动轮询")).toBeHidden();
});
