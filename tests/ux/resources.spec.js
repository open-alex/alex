import { nativePairPlatform } from "./device.js";
import { test, expect, capture } from "./fixture.js";
import { enter, option } from "./home.js";

const button = (p, name) => p.getByRole("button", { name, exact: true });
const nodes = async (request) => (await (await request.get("/api/v1/nodes")).json()).nodes ?? [];

test("拓扑折叠、在线筛选、刷新目录、进入执行器与技术细节", async ({ page }) => {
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
  await page.getByRole("button", { name: /入口和设备怎么连着.*收起/ }).click();
  await page.getByRole("button", { name: /入口和设备怎么连着.*展开/ }).click();
  await page.getByRole("radio", { name: /离线/ }).click();
  await expect(page.getByText("当前筛选下没有设备")).toBeVisible();
  await page.getByRole("radio", { name: /在线/ }).click();
  const refresh = page.waitForResponse(/refresh-catalog/);
  await button(page, "刷新目录").click();
  expect((await refresh).ok()).toBeTruthy();
  await page.getByRole("button", { name: /^local / }).click();
  await expect(page).toHaveURL(/\/nodes\/nod_/);
  await page.getByRole("button", { name: /^fake 0/ }).click();
  await button(page, "打开完整搜索目录").click();
  await page.getByLabel("搜索完整模型目录").fill("fake-default");
  await expect(page.getByRole("dialog").getByText("共 1 个模型")).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(page.getByLabel("搜索完整模型目录")).toBeHidden();
  await button(page, "关闭抽屉").click();
  await page.getByRole("tab", { name: "技术细节" }).click();
  await expect(page.getByText(/脱敏诊断快照/)).toBeVisible();
  await capture(page, "node-details");
  await button(page, "断开并删除").click();
  await button(page.getByRole("dialog"), "取消").click();
  await expect(page.getByRole("dialog")).toBeHidden();
  await button(page, "设备").click();
  await expect(page).toHaveURL("/nodes");
});

test("修改设备名和能力标签后刷新可见，不接受损坏的标签", async ({ page, request }) => {
  await page.goto("/nodes/" + (await nodes(request))[0].ID);
  await button(page, "名称和别名").click();
  await page.getByLabel("新设备名称").fill("ci-runner");
  await button(page, "保存").click();
  await expect(page.getByRole("heading", { name: "ci-runner" })).toBeVisible();
  await button(page, "编辑标签").click();
  const field = page.getByRole("textbox", { name: "设备能力标签" });
  await field.fill("arch=arm64,role=build");
  await button(page, "保存标签").click();
  await expect(page.getByText("role=build")).toBeVisible();
  await page.reload();
  await button(page, "编辑标签").click();
  await expect(field).toHaveValue(/role=build/);
  await field.fill("role=build,broken");
  await expect(button(page, "保存标签")).toBeDisabled();
  await button(page, "取消").click();
  expect((await nodes(request))[0].Labels.arch).toBe("arm64");
});

test("临时设备确认删除后从列表消失，旧链接给出返回入口", async ({ page, request }) => {
  const pair = await request.post("/api/v1/nodes/pair", { data: { name: "retired" } });
  expect(pair.ok()).toBeTruthy();
  const id = (await nodes(request)).find((n) => n.Name === "retired").ID;
  await page.goto("/nodes");
  await button(page, "删除设备 retired").click();
  await button(page, "确认删除").click();
  await expect(button(page, "删除设备 retired")).toHaveCount(0);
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
  await button(dialog, "自定义地址").click();
  await page.getByLabel("自定义 Hub 地址").fill("https://qa.invalid");
  await button(dialog, "应用").click();
  await expect(dialog.locator("pre").first()).toContainText("https://qa.invalid");
  await dialog.getByRole("radio", { name: "先安装再配对" }).click();
  const other = nativePairPlatform === "linux/amd64" ? "darwin/arm64" : "linux/amd64";
  const alternate = dialog.locator(`[data-pair-platform="${other}"]`);
  await alternate.click();
  await expect(alternate).toBeChecked();
  await expect(dialog.getByText(/已切换为备选安装方式/)).toBeVisible();
  await dialog.locator(`[data-pair-platform="${nativePairPlatform}"]`).click();
  await expect(dialog.locator("[data-pair-audit-details]")).toHaveCount(1);
  await page.clock.setFixedTime(new Date(Date.now() + 9 * 60000));
  const token = page.waitForResponse(/pair\/tokens/);
  await button(dialog, "刷新令牌").click();
  expect((await token).ok()).toBeTruthy();
  await button(dialog, "关闭").click();
  await button(page, "查看命令").click();
  await expect(dialog.locator('[data-pair-state="waiting"]')).toBeVisible();
});

test("模型矩阵按权限和推理切换、刷新、目录筛选与无结果", async ({ page }) => {
  await page.goto("/models");
  const refresh = page.waitForResponse(/refresh-catalog/);
  await button(page, "全部设备刷新").click();
  expect((await refresh).ok()).toBeTruthy();
  for (const name of ["权限", "推理", "全部"]) {
    const radio = page.getByRole("radio", { name, exact: true });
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
  await page.goto("/models");
  const unavailable = page.getByRole("button", { name: /最强推理 frontier/ });
  await expect(unavailable).toContainText("暂无可用");
  await expect(unavailable).not.toContainText("fake-default");
  await unavailable.click();
  await expect(page.locator("[data-tier-candidate]").first()).not.toContainText("fake-default");
});

test("档位自定义模型、备用增删排序、限定设备、持久化", async ({ page, request }) => {
  await page.goto("/models");
  await button(page, "调整默认档位").click();
  await page.getByPlaceholder("例如：日常主力").fill("回归专用");
  await page.getByPlaceholder("说明适合哪类任务").fill("测试优先级");
  await page.getByLabel("搜索候选 #1 的模型").fill("qa-fake");
  await page.getByRole("button", { name: /使用自定义 ID/ }).click();
  await page.getByText("自动选择设备", { exact: true }).click();
  await button(page, "添加备用").click();
  await page.locator('[data-tier-candidate="1"]').getByRole("button", { name: "上移" }).click();
  await page.locator('[data-tier-candidate="0"]').getByRole("button", { name: "删除候选" }).click();
  await button(page, "保存档位").click();
  await expect(page.getByRole("button", { name: /回归专用 workhorse/ })).toBeVisible();
  await page.reload();
  await expect(page.getByRole("button", { name: /回归专用 workhorse/ })).toContainText("qa-fake");
  const tiers = (await (await request.get("/api/v1/tiers")).json()).tiers;
  const tier = tiers.find((t) => t.id === "workhorse");
  expect(tier.candidates).toHaveLength(1);
  expect(tier.candidates[0].allowed_node_ids).toEqual([(await nodes(request))[0].ID]);
  await button(page, "调整默认档位").click();
  await button(page, "取消").click();
  await expect(button(page, "保存档位")).toHaveCount(0);
});

test("改变默认档位、切换执行器后总台跟随新选择", async ({ page, request }) => {
  await page.goto("/models");
  await page.locator('[data-tier-row="fast"]').click();
  await page.getByText("设为默认档位", { exact: true }).click();
  await page.getByRole("combobox", { name: "候选 #1 执行器" }).click();
  await page.getByRole("option", { name: /Fake/ }).click();
  await button(page, "保存档位").click();
  await expect(button(page, "保存档位")).toHaveCount(0);
  const { tiers } = await (await request.get("/api/v1/tiers")).json();
  expect(tiers.filter((t) => t.is_default).map((t) => t.id)).toEqual(["fast"]);
  await page.goto("/");
  await expect(page.locator("[data-tier-trigger]")).toContainText("便宜快速");
  await option(page, "档位");
  await expect(page.getByRole("group", { name: "档位" }).getByRole("menuitemradio", { checked: true })).toContainText("便宜快速");
  await page.keyboard.press("Escape");
  await page.locator("main textarea").fill("回归出站检查");
  await page.locator("main textarea").press("Control+Enter");
  await enter(page, "回归出站检查");
  await expect(page.getByText(/ack: 回归出站检查/)).toBeVisible();
});
