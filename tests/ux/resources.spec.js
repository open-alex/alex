import { nativePairPlatform, pairPlatform } from "./device.js";
import { test, expect, capture, settledPanel, visit } from "./fixture.js";
import { enter, tiers as openTiers } from "./home.js";
import { deviceMenu, inspectDevice } from "./node-list.js";

const button = (p, name) => p.getByRole("button", { name, exact: true });
const nodes = async (request) => (await (await request.get("/api/v1/nodes")).json()).nodes ?? [];

test("接入摘要、在线筛选、刷新目录、进入执行器与技术细节", async ({ page }) => {
  const listResponse = page.waitForResponse(
    (response) => response.request().method() === "GET" && new URL(response.url()).pathname === "/api/v1/nodes",
  );
  await page.goto("/nodes");
  const response = await listResponse;
  expect(response.status()).toBe(200);
  const { nodes: listed } = await response.json();
  expect(listed.some((node) => node.Name === "local")).toBe(true);
  for (const node of listed) {
    expect(Object.keys(node).filter((key) => /^auth_?token_?hash$/i.test(key))).toEqual([]);
  }
  const main = page.locator("main"), access = main.getByRole("button", { name: /^Alex Hub/ }), ways = page.getByRole("dialog", { name: "接入方式和 Hub" });
  await expect(access).toContainText("飞书");
  await access.click();
  await expect(ways.locator("[data-alex-started]")).toBeVisible();
  for (const [name, to] of [["飞书", /section=feishu/], ["Alex Hub", /section=health|\/health/]]) {
    await button(ways, name).click();
    await expect(page).toHaveURL(to);
    await page.goBack();
    await button(page, "设备，更多操作").click();
    await page.getByRole("menuitem", { name: "接入方式和 Hub" }).click();
  }
  await button(ways, "关闭").last().click();
  await expect(ways).toHaveCount(0);
  await page.getByRole("radio", { name: /离线/ }).click();
  await expect(page.getByText("没有离线的设备")).toBeVisible();
  await expect(main.locator("[data-inspecting]")).toHaveCount(0);
  await page.getByRole("radio", { name: /在线/ }).click();
  const panel = await inspectDevice(page, "local");
  const refresh = page.waitForResponse(/refresh-catalog/);
  await button(panel, "刷新目录").click();
  expect((await refresh).ok()).toBeTruthy();
  await panel.locator('[data-node-runner="fake"]').getByRole("button").click();
  await button(page, "打开完整搜索目录").click();
  await page.getByLabel("搜索完整模型目录").fill("fake-default");
  await expect(page.getByRole("dialog").getByText("共 1 个模型")).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(page.getByLabel("搜索完整模型目录")).toBeHidden();
  await button(page.getByRole("dialog"), "关闭").last().click();
  await deviceMenu(page, "local", "诊断快照");
  await expect(page.getByRole("dialog", { name: "诊断快照" })).toContainText('"alex_version"');
  await capture(page, "node-details");
  await button(page.getByRole("dialog"), "关闭").last().click();
  await deviceMenu(page, "local", "移除设备");
  await expect(button(page.getByRole("alertdialog"), "断开并移除")).toBeVisible();
  await button(page.getByRole("alertdialog"), "取消").click();
  await expect(page.getByRole("alertdialog")).toBeHidden();
  await main.getByRole("tab", { name: /^设备/ }).click();
  await expect(panel).toBeVisible();
});

for (const width of [1440, 390]) {
  const phone = width === 390;
  test.describe("设备清单 · 域名入口 " + width, () => {
    test.use({ entry: "domain", volume: true, viewport: { width, height: 860 }, hasTouch: phone, isMobile: phone, colorScheme: "dark" });
    test("就地切换设备看状态、维护与正在做的对话", async ({ page, request }) => {
      const sent = await request.post("/api/v1/chat/send", { data: { node: "书房台式机", harness: "fake", prompt: "核对商品搜索耗时 [FAKE:CUT]" } });
      expect(sent.ok()).toBeTruthy();
      const { thread_id } = await sent.json();
      await page.goto("/");
      await visit(page, "设备");
      const list = page.getByRole("list", { name: "设备清单" });
      const rows = list.locator("[data-node-row]"), panel = page.locator("[data-inspecting]");
      const away = list.locator('[data-node-row="旧笔记本"]'), busy = list.locator('[data-node-row="书房台式机"]');
      await expect(rows).toHaveCount(4);
      await expect(away).toContainText("离线");
      await expect(busy).toContainText("运行中");
      await expect(page.getByText("入口和设备怎么连着")).toHaveCount(0);
      // Wait for the responsive layout before measuring either column.
      if (!phone) await expect(page.locator(".k-detail")).toBeVisible();
      await settledPanel(list);
      expect(await list.evaluate((el) => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(1);
      if (phone) {
        await expect(panel).toHaveCount(0);
        await capture(page, "device-list");
        await away.tap();
        await expect(list, "详情占满整屏").toHaveCount(0);
        expect((await page.locator(".k-detail").boundingBox()).width).toBeCloseTo(width, 0);
      } else {
        const [left, right] = await Promise.all([list.boundingBox(), page.locator(".k-detail").boundingBox()]);
        expect(left.x + left.width).toBeLessThanOrEqual(right.x + 1);
        await rows.first().click();
        for (const [key, index] of [["ArrowDown", 1], ["End", 3], ["ArrowUp", 2], ["Home", 0]]) {
          await page.keyboard.press(key);
          const hit = rows.nth(index).locator(".k-row-hit");
          await expect(hit).toBeFocused();
          await page.keyboard.press("Enter");
          await expect(hit).toHaveAttribute("aria-current", "true");
          await expect(hit, "打开以后还能接着按").toBeFocused();
          await expect(panel).toHaveAttribute("data-inspecting", await rows.nth(index).getAttribute("data-device"));
        }
        await away.click();
      }
      await expect(page).toHaveURL("/nodes/" + await panel.getAttribute("data-inspecting"));
      await expect(panel).toContainText("最后在线");
      expect(await page.locator(".k-detail").evaluate(el => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(1);
      await expect(button(panel, "刷新目录")).toBeDisabled();
      await expect(panel.locator("[data-node-job]")).toHaveCount(0);
      if (!phone) await settledPanel(list);
      await capture(page, "device-offline");
      if (phone) {
        await button(page.locator("main"), "设备").tap();
        await expect(panel).toHaveCount(0);
        await expect(away).toBeInViewport();
        await busy.tap();
      } else await busy.click();
      const work = panel.locator(`[data-node-job="${thread_id}"]`);
      await expect(work).toContainText("核对商品搜索耗时");
      if (!phone) await settledPanel(list);
      await capture(page, "device-active");
      await work.click();
      await expect(page).toHaveURL("/c/" + thread_id);
      await expect(panel).toHaveCount(0);
    });
  });
}

test.describe("设备清单 · 滚动和旋转", () => {
  test.use({ entry: "domain", colorScheme: "dark" });

  test("长清单按 End 后仍能看到最后一台的详情", async ({ page, request }) => {
    await page.setViewportSize({ width: 1440, height: 720 });
    const [local] = await nodes(request);
    const many = Array.from({ length: 24 }, (_, i) => ({ ...local, ID: "nod_" + i, Name: "runner-" + i }));
    await page.route("**/api/v1/nodes", route => route.fulfill({ json: { nodes: many } }));
    await page.goto("/nodes");
    const rows = page.locator("[data-node-row]");
    await rows.first().click();
    await page.keyboard.press("End");
    await expect(rows.last().locator(".k-row-hit")).toBeFocused();
    await page.keyboard.press("Enter");
    await expect(rows.last()).toBeInViewport();
    const detail = page.locator("[data-inspecting]");
    await expect(detail.getByRole("heading", { name: "runner-23" })).toBeInViewport({ ratio: 1, timeout: 4000 });
    await capture(page, "device-last");
  });

  test.describe("触屏", () => {
    test.use({ viewport: { width: 390, height: 700 }, hasTouch: true, isMobile: true });
    test("横屏后详情仍占满一屏，可以滚到维护操作再回清单", async ({ page }) => {
      await page.goto("/nodes");
      await page.locator('[data-node-row="local"]').tap();
      const sheet = page.locator(".k-detail");
      await expect(sheet).toBeVisible();
      await page.setViewportSize({ width: 700, height: 390 });
      const bounds = await sheet.boundingBox();
      expect(bounds.y + bounds.height).toBeLessThanOrEqual(391);
      expect(bounds.width).toBeCloseTo(700, 0);
      const refresh = button(sheet, "刷新目录");
      await refresh.scrollIntoViewIfNeeded();
      await expect(refresh).toBeInViewport();
      await capture(page, "device-landscape");
      await button(page.locator("main"), "设备").tap();
      await expect(sheet).toHaveCount(0);
    });
  });
});

test("修改设备名后，在详情页编辑标签，写错的存不进去", async ({ page, request }) => {
  await page.goto("/nodes/" + (await nodes(request))[0].ID);
  await deviceMenu(page, "local", "名称和别名");
  await page.getByLabel("名称", { exact: true }).fill("ci-runner");
  await page.getByRole("textbox", { name: "别名" }).fill("小黑");
  await button(page, "保存").click();
  await expect(page.getByRole("heading", { name: "ci-runner" })).toBeVisible();
  const before = (await nodes(request))[0].Labels;
  await button(page, "编辑标签").click();
  const dialog = page.getByRole("dialog", { name: "编辑「ci-runner」的标签" });
  await expect(dialog.locator('[data-label-row="alias"]').getByLabel("标签的值")).toHaveValue("小黑");
  await expect(dialog.locator('[data-label-row="arch"]')).toHaveCount(0);
  await button(dialog, "添加标签").click();
  const name = dialog.getByLabel("标签名称").last(), value = dialog.getByLabel("标签的值").last();
  await expect(name).toBeFocused();
  await name.fill("arch");
  await expect(dialog.getByText("这一项由设备上报，不能改")).toBeVisible();
  await name.fill("别名");
  await expect(dialog.getByText("这个名称已经有了")).toBeVisible();
  await name.fill("role");
  await button(dialog, "保存标签").click();
  await expect(dialog.getByText("写上值")).toBeVisible();
  expect((await nodes(request))[0].Labels).toEqual(before);
  await value.fill("build");
  await value.press("Enter");
  await expect(dialog).toBeHidden();
  await expect(page.locator("[data-node-labels]")).toContainText("role=build");
  expect((await nodes(request))[0].Labels).toEqual({ ...before, role: "build" });
});

for (const width of [1440, 390]) {
  const phone = width === 390;
  test.describe("设备标签 · 域名入口 " + width, () => {
    test.use({ entry: "domain", viewport: { width, height: 860 }, hasTouch: phone, isMobile: phone, colorScheme: "dark" });
    test("在设备清单里就地加、改、删标签，刷新和重启后都在", async ({ page, request, site }) => {
      await page.goto("/nodes");
      let panel = await inspectDevice(page, "local");
      const dialog = page.getByRole("dialog", { name: "编辑「local」的标签" });
      const open = async () => {
        await button(panel, "编辑标签").click();
        await settledPanel(dialog);
      };
      const fill = async (name, value) => {
        await button(dialog, "添加标签").click();
        await dialog.getByLabel("标签名称").last().fill(name);
        await dialog.getByLabel("标签的值").last().fill(value);
      };
      const save = async () => {
        await button(dialog, "保存标签").click();
        await expect(dialog).toBeHidden();
      };
      const reported = (await nodes(request))[0].Labels;
      await capture(page, "labels-panel-" + width);
      await open();
      await fill("net", "corp");
      await fill("role", "build");
      await capture(page, "labels-dialog-" + width);
      await save();
      await expect(panel.locator("[data-node-labels]")).toContainText("net=corp");
      await expect(panel).toBeVisible();

      await open();
      await dialog.locator('[data-label-row="net"]').getByLabel("标签的值").fill("home");
      await button(dialog, "删除标签 role").click();
      await button(dialog, "删除标签 display").click();
      await save();
      const { display: _, ...rest } = reported;
      await expect(panel.locator("[data-node-labels]")).toContainText("net=home");
      await expect(panel.locator("[data-node-labels]")).not.toContainText("role=build");
      expect((await nodes(request))[0].Labels).toEqual({ ...rest, net: "home" });

      await open();
      await button(dialog, "删除标签 net").click();
      await button(dialog, "取消").click();
      await expect(dialog).toBeHidden();

      await site.restart();
      await expect.poll(async () => (await nodes(request))[0]?.Status).toBe("online");
      await page.reload();
      panel = await inspectDevice(page, "local");
      await expect(panel.locator("[data-node-labels]")).toContainText("net=home");
      expect((await nodes(request))[0].Labels).toEqual({ ...rest, net: "home" });
    });
  });
}

test("临时设备确认删除后从列表消失，旧链接给出返回入口", async ({ page, request }) => {
  const pair = await request.post("/api/v1/nodes/pair", { data: { name: "retired" } });
  expect(pair.ok()).toBeTruthy();
  const id = (await nodes(request)).find((n) => n.Name === "retired").ID;
  await page.goto("/nodes");
  await inspectDevice(page, "retired");
  await deviceMenu(page, "retired", "移除设备");
  await button(page.getByRole("alertdialog"), "移除").click();
  await expect(page.locator('[data-node-row="retired"]')).toHaveCount(0);
  await page.goto("/nodes/" + id);
  await button(page, "返回设备列表").click();
  await expect(page).toHaveURL("/nodes");
  expect((await nodes(request)).map((n) => n.Name)).toEqual(["local"]);
});

test("配对命令、自定义 Hub、备选安装、刷新和重新打开", async ({ page }) => {
  await page.goto("/nodes");
  await button(page, "配对设备").click();
  await page.getByLabel("设备名称").fill("QA Runner");
  await button(page, "生成配对命令").click();
  const dialog = page.getByRole("dialog");
  await expect(dialog.locator('[data-pair-state="waiting"]')).toBeVisible();
  await dialog.getByRole("combobox", { name: "连接地址" }).click();
  await page.getByRole("option", { name: "自己填一个" }).click();
  await dialog.getByLabel("自定义地址").fill("https://qa.invalid");
  await button(dialog, "用这个地址").click();
  await expect(dialog.locator("[data-pair-run]")).toContainText("https://qa.invalid");
  await dialog.getByRole("radio", { name: "先安装再配对" }).click();
  const other = nativePairPlatform === "linux/amd64" ? "darwin/arm64" : "linux/amd64";
  await pairPlatform(page, other);
  await expect(dialog.getByText(/这里没有 .+ 的安装包/)).toBeVisible();
  await expect(dialog.getByRole("radio", { name: "从已有主机拷贝" })).toBeVisible();
  await pairPlatform(page, nativePairPlatform);
  await expect(dialog.locator("[data-pair-audit-details]")).toHaveCount(1);
  await page.clock.setFixedTime(new Date(Date.now() + 9 * 60000));
  const token = page.waitForResponse(/pair\/tokens/);
  await button(dialog, "刷新令牌").click();
  expect((await token).ok()).toBeTruthy();
  await button(dialog, "关闭").last().click();
  await button(page, "查看命令").click();
  await expect(dialog.locator('[data-pair-state="waiting"]')).toBeVisible();
});

test("执行器对照按权限和推理切换、刷新、目录筛选与无结果", async ({ page }) => {
  await page.goto("/settings?section=executors");
  const refresh = page.waitForResponse(/refresh-catalog/);
  await button(page, "全部设备刷新").click();
  expect((await refresh).ok()).toBeTruthy();
  for (const name of ["权限", "推理", "全部"]) {
    const radio = page.locator("main").getByRole("radio", { name, exact: true });
    await radio.click();
    await expect(radio).toBeChecked();
  }
  await button(page, "完整模型目录").click();
  const search = page.getByLabel("搜索完整模型目录");
  await search.fill("not-a-model");
  await expect(page.getByText("没有匹配的模型。")).toBeVisible();
  await search.fill("fake-default");
  await expect(page.getByTitle("复制模型 ID")).toHaveCount(1);
  await page.keyboard.press("Escape");
  await expect(search).toBeHidden();
  await capture(page, "models");
});

test("缺少执行器时不会展示其他执行器的默认模型", async ({ page }) => {
  await page.goto("/settings?section=tiers");
  const unavailable = page.locator("[data-tier-row=frontier]");
  await expect(unavailable).toContainText("暂无可用");
  await expect(unavailable).not.toContainText("fake-default");
  await button(unavailable, "编辑最强推理").click();
  await expect(page.locator("[data-tier-candidate]").first()).not.toContainText("fake-default");
});

test("档位自定义模型、备用增删排序、限定设备、持久化", async ({ page, request }) => {
  await page.goto("/settings?section=tiers");
  await button(page, "编辑日常主力").click();
  await page.getByPlaceholder("例如：日常主力").fill("回归专用");
  await page.getByPlaceholder("说明适合哪类任务").fill("测试优先级");
  await button(page, "展开候选 1").click();
  await page.getByLabel("搜索模型").fill("qa-fake");
  await page.getByRole("option", { name: "使用自定义: qa-fake" }).click();
  await page.getByText("自动选择设备", { exact: true }).click();
  await button(page, "添加备用").click();
  await page.locator('[data-tier-candidate="1"]').getByRole("button", { name: "上移" }).click();
  await page.locator('[data-tier-candidate="0"]').getByRole("button", { name: /更多操作/ }).click();
  await page.getByRole("menuitem", { name: "删除候选" }).click();
  await button(page, "保存档位").click();
  await expect(button(page, "保存档位")).toHaveCount(0);
  await page.reload();
  await expect(page.locator("[data-tier-row=workhorse]")).toContainText("回归专用");
  await expect(page.locator("[data-tier-row=workhorse]")).toContainText("qa-fake");
  const tiers = (await (await request.get("/api/v1/tiers")).json()).tiers;
  const tier = tiers.find((t) => t.id === "workhorse");
  expect(tier.candidates).toHaveLength(1);
  expect(tier.candidates[0].allowed_node_ids).toEqual([(await nodes(request))[0].ID]);
  await button(page, "编辑回归专用").click();
  await button(page, "取消").click();
  await expect(button(page, "保存档位")).toHaveCount(0);
});

test("改变默认档位、切换执行器后总台跟随新选择", async ({ page, request }) => {
  await page.goto("/settings?section=tiers");
  await button(page, "编辑便宜快速").click();
  await page.getByText("设为默认档位", { exact: true }).click();
  await button(page, "展开候选 1").click();
  await page.getByRole("combobox", { name: "候选 #1 执行器" }).click();
  await page.getByRole("option", { name: /Fake/ }).click();
  await button(page, "保存档位").click();
  await expect(button(page, "保存档位")).toHaveCount(0);
  const { tiers } = await (await request.get("/api/v1/tiers")).json();
  expect(tiers.filter((t) => t.is_default).map((t) => t.id)).toEqual(["fast"]);
  await page.goto("/");
  await expect(page.locator("[data-tier-trigger]")).toContainText("便宜快速");
  await expect((await openTiers(page)).getByRole("menuitemradio", { checked: true })).toContainText("便宜快速");
  await page.keyboard.press("Escape");
  await page.locator("main .composer-editor [role=textbox]").fill("回归出站检查");
  await page.locator("main .composer-editor [role=textbox]").press("Control+Enter");
  await enter(page, "回归出站检查");
  await expect(page.getByText(/ack: 回归出站检查/)).toBeVisible();
});

test.describe("域名设备清单", () => {
  test.use({ entry: "domain" });
  test("在线数与设备上报的一致，详情显示自动探测的标签", async ({ page, request }) => {
    await page.goto("/nodes");
    const list = await nodes(request);
    const online = list.filter((n) => n.Status === "online");
    const main = page.locator("main");
    await main.getByRole("radio", { name: "在线", exact: true }).click();
    await expect(main.locator("[data-node-row]")).toHaveCount(online.length);
    await main.getByRole("button", { name: /^Alex Hub/ }).click();
    await expect(page.getByRole("dialog").getByText(online.length + " / " + list.length + " 在线", { exact: true })).toBeVisible();
    const local = online.find((n) => n.Name === "local");
    expect(["gui", "headless"]).toContain(local.Labels.display);
    await button(page.getByRole("dialog"), "关闭").last().click();
    const panel = await inspectDevice(page, local.Name);
    await expect(page).toHaveURL("/nodes/" + local.ID);
    await expect(panel.locator("[data-node-labels]")).toContainText(local.Labels.display === "gui" ? "有桌面" : "无桌面");
    await capture(page, "auto-labels");
  });
});
