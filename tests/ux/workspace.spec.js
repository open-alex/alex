import { readFile } from "node:fs/promises";
import { test, expect, capture } from "./fixture.js";

const button = (p, name) => p.getByRole("button", { name, exact: true });
const tab = (p, name) => p.getByRole("tab", { name });
const input = (p) => p.locator("main textarea:visible");
async function select(page, name, option) {
  await page.getByRole("combobox", { name }).click();
  await page.getByRole("option", { name: option }).click();
}

test("总台查询进度只留一条问答，不开任务也不调用模型，直派任务后可在总台处理审批", async ({ page, request }) => {
  await page.goto("/");
  await input(page).fill("当前任务进度");
  await button(page, "发送").click();
  await expect(page.getByText(/最近分流/)).toBeVisible();
  await button(page, "关闭分流提示").click();
  const kept = (await (await request.get("/api/v1/threads")).json()).threads ?? [];
  expect(kept).toHaveLength(1);
  const record = await (await request.get("/api/v1/threads/" + kept[0].ID)).json();
  expect(record.messages.map((m) => m.SenderType)).toEqual(["user", "assistant"]);
  expect(record.session ?? null).toBeNull();
  expect((await (await request.get("/api/v1/missions")).json()).missions ?? []).toHaveLength(0);
  expect((await (await request.get("/api/v1/status")).json()).telemetry.event_count).toBe(0);
  await button(page, "自动分流").click();
  await input(page).fill("验证权限 [FAKE:APPROVAL]");
  await button(page, "发送").click();
  await expect(page.locator("[data-approval-card]")).toBeVisible();
  const url = page.url();
  await page.goto("/");
  await expect(page.getByText(/git push origin main/).first()).toBeVisible();
  await button(page, "拒绝").click();
  await expect(button(page, "拒绝")).toHaveCount(0);
  await page.goto(url);
  await expect(page.getByText(/Action denied by operator/)).toBeVisible();
});

test("主题持久化、收放侧栏、通过命令面板按名称回车跳转", async ({ page }) => {
  await page.goto("/");
  await button(page, "切换主题").click();
  await page.reload();
  await expect(page.locator("html")).toHaveAttribute("data-theme", "dark");
  await page.keyboard.press("Control+b");
  await expect(page.getByRole("button", { name: /展开侧栏/ })).toBeVisible();
  await page.keyboard.press("Control+b");
  await page.keyboard.press("Control+k");
  await page.getByPlaceholder(/搜索历史消息/).fill("自动化");
  await page.keyboard.press("Enter");
  await expect(page).toHaveURL(/\/automations$/);
});

test("全局搜索历史消息后回到原对话，查无结果时不误跳转", async ({ page }) => {
  await page.goto("/c");
  await input(page).fill("BluePlanetRegression");
  await button(page, "发送消息").click();
  await expect(page.getByText(/ack: BluePlanetRegression/)).toBeVisible();
  const url = page.url();
  await page.goto("/");
  await page.keyboard.press("Control+k");
  const search = page.getByPlaceholder(/搜索历史消息/);
  await search.fill("BluePlanetRegression");
  await page
    .getByRole("option", { name: /BluePlanetRegression/ })
    .first()
    .click();
  await expect(page).toHaveURL(url);
  await page.keyboard.press("Control+k");
  await search.fill("nohit987xyz");
  await expect(page.getByText("没有匹配项")).toBeVisible();
  await page.keyboard.press("Enter");
  await expect(page).toHaveURL(url);
  await page.keyboard.press("Escape");
  await expect(search).toBeHidden();
});

test("390px 底栏与更多菜单可达全部页面，主题切换生效", async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto("/");
  const routes = {
    对话: "/c",
    自动化: "/automations",
    节点: "/nodes",
    模型: "/models",
    总台: "/",
    渠道: "/channels",
    事项: "/progress",
    项目: "/projects",
    仓库: "/repositories",
    可观测: "/telemetry",
    知识库: "/knowledge",
    设置: "/settings",
  };
  for (const [label, path] of Object.entries(routes)) {
    if (["渠道", "事项", "项目", "仓库", "可观测", "设置", "知识库", "进度"].includes(label)) await button(page, "更多页面").click();
    await page.getByRole("link", { name: label, exact: true }).click();
    await expect(page).toHaveURL(path);
    await expect(page.locator("main h1")).toBeVisible();
    expect(await page.locator("main").evaluate((el) => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(1);
  }
  await button(page, "更多页面").click();
  await button(page, "深色模式").click();
  await expect(page.locator("html")).toHaveAttribute("data-theme", "dark");
  await capture(page, "mobile-dark");
});

async function createMission(page, title) {
  await button(page, "新建事项").click();
  await expect(button(page, "创建事项")).toBeDisabled();
  await page.getByLabel("事项标题").fill(title);
  await page.getByLabel("初始目标描述").fill(title + "目标");
  await button(page, "创建事项").click();
  await expect(page.getByRole("dialog")).toHaveCount(0);
  await expect(page.getByRole("heading", { name: title, exact: true })).toBeVisible();
}

test("事项创建、追加修订、查看状态与不可变历史", async ({ page }) => {
  await page.goto("/missions");
  await createMission(page, "发布检查");
  await button(page,"调整目标").click();
  await page.getByLabel("修订后的目标描述").fill("检查两个版本");
  await page.getByPlaceholder("修订原因").fill("覆盖旧客户端");
  await button(page, "保存新版本").click();
  await expect(page.getByText("覆盖旧客户端")).toBeVisible();
  await page.reload();
  await expect(page.getByText("修订历史 (2)")).toBeVisible();
  await expect(page.getByText("发布检查目标")).toBeVisible();
  await page.getByRole("button", { name: /查看原始状态/ }).click();
  await expect(page.locator("pre")).toContainText("检查两个版本");
  await button(page, "收起原始状态 JSON").click();
  await capture(page, "history");
});

test("切换事项不会把未提交的目标或原因带入另一事项", async ({ page }) => {
  await page.goto("/missions");
  await createMission(page, "第一项");
  await createMission(page, "第二项");
  await button(page,"调整目标").click();
  const field = page.getByLabel("修订后的目标描述");
  await field.fill("仅供第二项");
  await expect(field).toHaveValue("仅供第二项");
  await page.getByPlaceholder("修订原因").fill("第二项原因");
  await page.getByText("切换事项").click();
  await page.getByRole("link", { name: /第一项/ }).click();
  await expect(page.getByRole("heading", { name: "第一项" })).toBeVisible();
  await button(page,"调整目标").click();
  await expect(field).toHaveValue("");
  await expect(page.getByPlaceholder("修订原因")).toHaveValue("");
  await page.getByText("切换事项").click();
  await page.getByRole("link", { name: /第二项/ }).click();
  await expect(field).toHaveValue("仅供第二项");
  await expect(page.getByPlaceholder("修订原因")).toHaveValue("第二项原因");
});

test("失效的事项链接需要显示错误，仍能切回有效事项", async ({ page }) => {
  await page.goto("/missions");
  await createMission(page, "现有事项");
  await page.goto("/missions/unknown");
  await expect(page.getByText(/找不到事项|事项加载失败/)).toBeVisible();
  await page.getByRole("link", { name: /现有事项/ }).click();
  await expect(page.getByRole("heading", { name: "现有事项" })).toBeVisible();
});

test("触发器四种调度、选档、派发、启停、删除及刷新", async ({ page }) => {
  await page.goto("/automations");
  for (const kind of ["interval", "once", "event", "cron"]) {
    const name = "回归-" + kind;
    await button(page, "新建触发器").click();
    await page.getByLabel("触发器名称").fill(name);
    await select(page, "触发器类型", new RegExp(kind));
    if (kind === "event") await page.getByLabel("事件主题").fill("ci.complete");
    else
      await expect(page.getByLabel("调度表达式")).toHaveValue(
        { cron: "0 9 * * *", once: "+10m", interval: "15m" }[kind],
      );
    await select(page, "触发器档位", /日常主力/);
    await page.getByLabel("合并键").fill(kind);
    await page.getByPlaceholder(/触发后自动/).fill("自动检查");
    await button(page, "创建触发器").click();
    const row = page.locator('[data-trigger-row="' + name + '"]');
    await expect(row).toContainText("workhorse");
    await button(row, "停用").click();
    await button(row, "启用").click();
    await expect(button(row, "停用")).toBeVisible();
    if (kind === "cron") {
      await button(row, "触发").click();
      await expect(row).toContainText("已运行 1 次");
      await capture(page, "trigger");
    }
    await button(row, "删除 " + name).click();
    await expect(row).toHaveCount(0);
  }
  await page.reload();
  await expect(page.getByText("暂无触发器")).toBeVisible();
});

test("输入非法定时表达式时提示，修正后可创建", async ({ page }) => {
  await page.goto("/automations");
  await button(page, "新建触发器").click();
  await page.getByLabel("触发器名称").fill("定时复查");
  await page.getByLabel("调度表达式").fill("bad");
  await page.getByPlaceholder(/触发后自动/).fill("复查");
  await button(page, "创建触发器").click();
  await expect(page.getByText(/cron expression|invalid|调度表达式错误/)).toBeVisible();
  await page.getByLabel("调度表达式").fill("30 9 * * *");
  await button(page, "创建触发器").click();
  await expect(page.locator("[data-trigger-row]")).toContainText("30 9 * * *");
  await button(page, "新建触发器").click();
  await page.keyboard.press("Escape");
  await expect(page.getByLabel("触发器名称")).toBeHidden();
});

test("逐键输入路由小数与超时，保存后回读，再跳转渠道", async ({ page }) => {
  await page.goto("/automations");
  await tab(page, "飞书与路由").click();
  const threshold = page.getByLabel("置信度阈值");
  await expect(threshold).toHaveValue(/\d+/);
  await threshold.clear();
  await threshold.pressSequentially("0.75");
  await expect(threshold).toHaveValue("0.75");
  const timeout = page.getByLabel("路由超时毫秒");
  await timeout.clear();
  await timeout.pressSequentially("3500");
  await expect(timeout).toHaveValue("3500");
  await button(page, "保存路由配置").click();
  await expect(page.getByText("已保存")).toBeVisible();
  await page.reload();
  await tab(page, "飞书与路由").click();
  await expect(threshold).toHaveValue("0.75");
  await expect(timeout).toHaveValue("3500");
  await page.getByRole("link", { name: /前往渠道/ }).click();
  await expect(page).toHaveURL("/channels");
});

test("可观测切换全部时段、维度、下载有数据的 CSV、巡检", async ({ page }) => {
  await page.goto("/c");
  await input(page).fill("检查用量");
  await button(page, "发送消息").click();
  await expect(page.getByText(/ack: 检查用量/)).toBeVisible();
  await page.goto("/telemetry");
  for (const period of ["24h", "30 天", "90 天", "7 天"]) {
    const radio = page.getByRole("radio", { name: period });
    await radio.click();
    await expect(radio).toBeChecked();
    await expect(button(page, "导出 CSV")).toBeEnabled();
    if (period === "90 天") {
      const points = page.locator("button[aria-label*='tokens, ']:not([role=img] button)");
      await expect.soft(points).toHaveCount(90, { timeout: 800 });
      await points.last().hover();
      await expect(page.getByText("悬停柱条查看详情")).toBeHidden();
    }
  }
  for (const name of ["按模型", "按节点", "按执行器"]) {
    await tab(page, name).click();
    await expect(tab(page, name)).toHaveAttribute("aria-selected", "true");
  }
  const download = page.waitForEvent("download");
  await button(page, "导出 CSV").click();
  const file = await download;
  expect(file.suggestedFilename()).toBe("alex-usage-7d.csv");
  const csv = await readFile(await file.path(), "utf8");
  expect(csv).toMatch(/by_harness,fake,/);
  expect(csv).toContain("by_model,");
  expect(csv).toContain("by_node,");
  await button(page, "立即巡检").click();
  await expect(page.getByText(/巡检完成|新生成/)).toBeVisible();
  await capture(page, "telemetry");
});

test("预算保存、取消及清空防误操作", async ({ page }) => {
  await page.goto("/telemetry");
  await button(page, "调整上限").click();
  const limit = page.getByLabel("每日费用上限");
  await limit.fill("4.25");
  await page.getByLabel("连续缺失账单阈值").fill("6");
  await button(page, "保存上限").click();
  await expect(page.getByText(/\$4\.25/)).toBeVisible();
  await page.reload();
  await button(page, "调整上限").click();
  await expect(limit).toHaveValue("4.25");
  await expect(page.getByLabel("连续缺失账单阈值")).toHaveValue("6");
  await limit.clear();
  await expect(button(page, "保存上限")).toBeDisabled();
  await limit.fill("-1");
  await expect(button(page, "保存上限")).toBeDisabled();
  await button(page, "取消").click();
  await expect(page.getByText(/\$4\.25/)).toBeVisible();
});

test("报表加载失败时可重试，成功恢复后可以导出", async ({ page }) => {
  await page.route("**/telemetry/usage?range=7d", (r) => r.fulfill({ status: 503, body: "报表不可用" }));
  await page.goto("/telemetry");
  await expect(button(page, "导出 CSV")).toBeDisabled();
  await expect(page.getByText(/报表加载失败/)).toBeVisible();
  await page.unroute("**/telemetry/usage?range=7d");
  await button(page, "重试").click();
  await expect(button(page, "导出 CSV")).toBeEnabled();
});

for (const decision of ["批准", "拒绝"]) {
  test("预算暂停后从巡检提案" + decision + "并恢复自动派发", async ({ page, request }) => {
    const budget = await request.patch("/api/v1/budget", {
      data: { daily_cost_limit_usd: 0.001, max_consecutive_usage_unknown: 3 },
    });
    expect(budget.ok()).toBeTruthy();
    await page.goto("/c");
    await input(page).fill("预算测试");
    await input(page).press("Control+Enter");
    await expect(page.getByText(/ack: 预算测试/)).toBeVisible();
    await page.getByRole("button", { name: /今日用量/ }).click();
    await button(page, "查看可观测").click();
    await expect(page.getByText("已自动暂停")).toBeVisible();
    await button(page, "立即巡检").click();
    await expect(page.getByText(/Budget or usage accounting/)).toBeVisible();
    await expect.soft(page.getByText(/Review CLI usage emission/)).toBeVisible({ timeout: 1000 });
    const row = page
      .locator("div")
      .filter({ has: page.getByText(/Budget or usage accounting/) })
      .filter({ has: button(page, decision) })
      .last();
    await button(row, decision).click();
    await expect(page.getByText("已" + decision, { exact: true })).toBeVisible();
    await button(page, "恢复自动派发").click();
    await expect(page.getByText("护栏正常")).toBeVisible();
    const status = await (await request.get("/api/v1/budget")).json();
    expect(status.paused).toBe(false);
    const grid = page.getByLabel("近 72 天用量热力矩阵");
    await expect(grid.locator("button")).toHaveCount(72);
    const cell = grid.locator("button").last();
    await cell.hover();
    const date = (await cell.getAttribute("aria-label")).split(":")[0];
    await expect(page.getByText(date, { exact: false }).filter({ hasText: /Token（缓存/ })).toBeVisible();
    await expect(page.getByText(/包含：.*alex.db/)).toBeVisible();
    await capture(page, "patrol");
  });
}

test("调度时间格式随类型切换，重复创建时不串用 cron 默认值", async ({ page }) => {
  await page.goto("/automations");
  await button(page, "新建触发器").click();
  await select(page, "触发器类型", /interval/);
  await select(page, "派发模式", /enqueue/);
  await page.getByPlaceholder(/触发后自动/).fill("间隔检查");
  await button(page, "创建触发器").click();
  await expect(page.locator("[data-trigger-row]")).toContainText("15m");
  await button(page, "新建触发器").click();
  const kind = await page.getByRole("combobox", { name: "触发器类型" }).innerText();
  await expect(page.getByLabel("调度表达式")).toHaveValue(kind.includes("interval") ? "15m" : "0 9 * * *");
});

test("过期巡检提案显示已过期且不能再批准", async ({ page }) => {
  await page.route("**/api/v1/rsi/proposals", route => route.fulfill({
    json: { proposals: [{ id: "expired", title: "过期巡检样例", status: "expired" }] },
  }));
  await page.goto("/telemetry");
  await expect(page.getByText("过期巡检样例")).toBeVisible();
  await expect(page.getByText("已过期", { exact: true })).toBeVisible();
  await expect(button(page, "批准")).toHaveCount(0);
  await expect(button(page, "拒绝")).toHaveCount(0);
});

test("区分输入缓存命中率和有读取的记录占比，首条与后续分别展示", async ({page,request})=>{
  await page.goto("/c");
  for (const prompt of ["短问题", "第二轮输入比第一轮长一些，用来验证分母".repeat(5)]) {
    await input(page).fill(prompt);
    await button(page,"发送消息").click();
    await expect(page.getByText("ack: "+prompt)).toBeVisible();
  }
  const {totals}=await (await request.get("/api/v1/telemetry/usage?range=7d")).json();
  expect(totals.first.records).toBe(1);
  expect(totals.subsequent.records).toBe(1);
  expect(totals.prefix_reuse_rate).toBe(0.5);
  const pct=100*totals.cached_input_tokens/totals.input_tokens;
  expect(Math.round(pct)).not.toBe(50);
  await page.goto("/telemetry");
  await expect(page.getByText("输入缓存命中率",{exact:true})).toBeVisible();
  await expect(page.getByText(pct.toFixed(1)+"%",{exact:true})).toBeVisible();
  await expect(page.getByText(/会话首条.*0.0%/)).toBeVisible();
  await expect(page.getByText(/后续记录.*1 条/)).toBeVisible();
  await expect(page.getByText(/发生缓存读取的记录.*50.0%/)).toBeVisible();
  await page.getByRole("button",{name:/今日用量/}).click();
  await expect(page.getByText(Math.round(pct)+"%",{exact:true})).toBeVisible();
  await capture(page,"cache-rates");
});
