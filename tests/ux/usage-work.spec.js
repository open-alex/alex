import { readFile } from "node:fs/promises";
import { test, expect, visit, settledPanel, settingsSection } from "./fixture.js";
import { captureProof } from "./demo-device.js";
import { connect, pair } from "./device.js";

// A paired device publishes its own catalog and usage over the local socket.
// No installed CLI, model account or billing service is involved.
const computer = "MacBook-Pro";
const model = "gpt-5.4";
const catalog = {
  source: "codex_model_list", default_model: model, default_effort: "medium",
  supported_efforts: ["low", "medium", "high", "xhigh"],
  models: [
    model, "gpt-5.4-mini", "gpt-5.3-codex", "gpt-5.3-codex-spark",
    "gpt-5.2-codex", "gpt-5.2", "gpt-5.1-codex-max", "gpt-5.1-codex-mini",
    "gpt-5.1-codex", "gpt-5.1", "gpt-5-codex", "gpt-5",
  ].map((id) => ({ id, label: id, is_default: id === model })),
};

for (const [entry, width] of [["domain", 390], ["local", 1440]]) {
  test.describe(entry, () => {
    test.use({ entry, viewport: { width, height: 850 }, here: false });
    test("用量归到事项和对话，能按发起人筛选并回原处", async ({ page, request, site }) => {
      test.setTimeout(60_000);
      const tier = await request.put("/api/v1/tiers/workhorse", { data: { candidates: [{ harness: "codex", model }], is_default: true } });
      expect(tier.ok(), await tier.text()).toBeTruthy();
      const device = await connect(site.hub, computer, await pair(request, computer), {
        harnesses: [{ Harness: "codex", Status: "ready", Version: "0.120.0",
          Capabilities: { catalog: { ...catalog, updated_at: new Date().toISOString() } } }],
      });
      const send = async (path, data, input, cost_usd) => {
        const response = await request.post("/api/v1/" + path, { data });
        expect(response.ok(), await response.text()).toBeTruthy();
        const turn = await device.turn();
        expect(turn.harness).toBe("codex");
        // An instruction with no model override uses the device's default.
        const used = turn.model || catalog.default_model;
        expect(used).toBe(model);
        const mission = path.includes("missions/") ? { mission_item_id: turn.command_id } : {};
        device.report(turn, "session.started", mission);
        for (const n of input) device.report(turn, "usage.reported", { ...mission, model: used, input_tokens: n, output_tokens: 1, cost_usd });
        device.report(turn, "assistant.message", { ...mission, text: "核对过了" });
        device.report(turn, "session.completed", mission);
        await expect.poll(async () => (await (await request.get("/api/v1/threads/" + turn.thread_id)).json()).session.Status).toBe("completed");
        return turn.thread_id;
      };
      try {
        const made = await request.post("/api/v1/missions", { data: { title: "手册核对", goal: "对照原文" } });
        const id = (await made.json()).mission.ID;
        const path = "missions/" + id + "/instruct";
        await send(path, { request_id: "first", instruction: "先看第一章" }, [100, 200]);
        await send(path, { request_id: "second", instruction: "再看第二章" }, [300]);
        // Two missions can share a title. A report belongs to only one instruction.
        const other = await request.post("/api/v1/missions", { data: { title: "手册核对", goal: "对照附录" } });
        const second = (await other.json()).mission.ID;
        await send("missions/" + second + "/instruct", { request_id: "first", instruction: "查附录" }, [20, 40]);
        // Only the separate conversation on desktop reports a price.
        const paid = entry === "local";
        const thread = await send("chat/send", { prompt: "单独整理一份笔记", harness: "codex", model }, [400], paid ? 0.125 : undefined);
        await page.goto("/health?view=use");
        const section = page.getByRole("region", { name: "花在哪些事上" });
        await expect(section).toBeVisible();
        await page.getByRole("button", { name: "缓存和结果的明细" }).click();
        await expect(page.getByText(/每个会话只统计最后一次状态/)).toBeVisible();
        await expect(page.locator("[data-totals] dl").last().locator("dt:text-is('中断') + dd")).toHaveText("0");
        const work = section.locator(`[data-usage-work="${id}"]`);
        const appendix = section.locator(`[data-usage-work="${second}"]`);
        await expect(appendix).toContainText("62 token");
        await expect(appendix).toContainText("1 轮");
        await expect(appendix.getByRole("link")).toHaveAttribute("href", "/missions/" + second);
        await expect(work).toContainText("603");
        await expect(work).toContainText("2 轮");
        await expect(work).not.toContainText("$");
        await expect(section.locator("[data-usage-work]")).toHaveCount(3);
        await expect(section.locator('a[href="/c/' + thread + '"]')).toBeVisible();
        await section.scrollIntoViewIfNeeded();
        expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(1);
        await captureProof(page, "usage-work-" + width);
        const heat = page.getByRole("group", { name: "近 72 天用量热力图" });
        const day = heat.locator("button").last();
        await day.focus();
        await expect(day).toHaveAccessibleName(paid ? /6 条记录 · \$0\.1250 · 费用已报 1\/6 条$/ : /6 条记录$/);
        await expect(page.getByText(/token（缓存 .*条记录/)).toBeVisible();
        // 每天那张图换成表格也是同一份数：今天是最后一行。
        const daily = page.locator("[data-usage-daily]");
        await daily.getByRole("button", { name: "看表格" }).click();
        await expect(daily.getByRole("columnheader").last()).toHaveText("Codex");
        await expect(daily.getByRole("row").last()).toContainText("1,066");
        const csv = page.waitForEvent("download");
        await page.getByRole("button", { name: /CSV/ }).click();
        const exported = await readFile(await (await csv).path(), "utf8");
        expect(exported).toContain("by_harness,codex,codex,6,1060,0,6,");
        expect(exported).toContain(`by_model,${model},${model},6,1060,0,6,`);
        expect(exported).toContain(`,${computer},6,1060,0,6,`);
        expect(exported).toContain("by_work," + id + ",手册核对,3,600,0,3,");
        expect(exported).toContain("by_work," + second + ",手册核对,2,60,0,2,");
        const [header, ...rows] = exported.split("\n");
        const amountColumn = header.split(",").indexOf("cost_usd");
        expect(amountColumn).toBe(7);
        for (const group of ["daily", "by_harness", "by_model", "by_node", "by_work"]) {
          const costs = rows.filter((line) => line.startsWith(group + ",")).map((line) => line.split(",")[amountColumn]);
          expect.soft(costs, group).toContain(paid ? "0.125000" : "");
          expect.soft(costs, group).not.toContain("0.000000");
        }
        await page.getByRole("combobox", { name: "谁发起的" }).click();
        await page.getByRole("option", { name: "定时任务", exact: true }).click();
        await expect(section.locator("[data-usage-work]")).toHaveCount(0);
        await page.getByRole("combobox", { name: "谁发起的" }).click();
        await page.getByRole("option", { name: "你", exact: true }).click();
        await expect(work).toContainText("603");
        await expect(appendix).toContainText("62 token");
        await work.getByRole("link").click();
        await expect(page).toHaveURL("/missions/" + id);

        // Six reports across four turns. The drawer of the executor shows reports.
        await visit(page, "模型");
        await settingsSection(page, "executors", "执行器与目录");
        const card = page.locator("[data-executor=codex]");
        await expect(card).toContainText(/[1-9]\d* 个模型/);
        await card.getByRole("button", { name: "Codex", exact: true }).click();
        const sheet = page.getByRole("dialog", { name: "Codex" });
        await expect(sheet.getByText(computer, { exact: true })).toBeVisible();
        await sheet.getByText(model, { exact: true }).first().scrollIntoViewIfNeeded();
        await expect(sheet.getByText(model, { exact: true })).toBeInViewport();
        await expect.soft(sheet).toContainText(/用量记录\s*6/);
        await expect(sheet).toContainText(paid ? /估算花费\s*\$0\.1250/ : /估算花费\s*—/);
        await settledPanel(sheet);
        await captureProof(page, "usage-executor-" + width);
      } finally {
        device.leave();
      }
    });
  });
}

// An old node always sent a numeric zero, including when the provider
// hadn't reported an amount. Only the new explicit flag disambiguates it.
test.describe("费用来源", () => {
  test.use({ entry: "domain", viewport: { width: 390, height: 850 }, here: false });
  test("已报零、旧版零和缺失费用分别回读，混合账单显示覆盖范围并可导出", async ({ page, request, site }) => {
    const device = await connect(site.hub, computer, await pair(request, computer), {
      harnesses: [{ Harness: "codex", Status: "ready", Capabilities: { catalog: { ...catalog, updated_at: new Date().toISOString() } } }],
    });
    const api = async path => {
      const response = await request.get("/api/v1/" + path);
      expect(response.ok()).toBe(true);
      return response.json();
    };
    const send = async (prompt, costs) => {
      const response = await request.post("/api/v1/chat/send", { data: { prompt, harness: "codex", model } });
      expect(response.ok(), await response.text()).toBeTruthy();
      const turn = await device.turn();
      device.report(turn, "session.started", {});
      for (const cost of costs) device.report(turn, "usage.reported", { model, input_tokens: 8, output_tokens: 3, ...cost });
      device.report(turn, "assistant.message", { text: "核对完毕" });
      device.report(turn, "session.completed", {});
      await expect.poll(async () => (await api("threads/" + turn.thread_id)).session.Status).toBe("completed");
      return turn.thread_id;
    };
    const reported = { cost_usd: 0, cost_reported: true };
    let free, missing, mixed;
    try {
      free = await send("核对会议室安排", [reported]);
      await page.goto("/health?view=use");
      const kpi = page.locator("[data-totals] dl > div").filter({ has: page.getByText("费用", { exact: true }) });
      await expect(kpi).toContainText("$0.0000");
      await expect(page.locator("[data-budget-spent]")).toContainText("$0.0000");
      missing = await send("准备本周小结", [{ cost_usd: 0 }, {}]);
      mixed = await send("整理项目票据", [{ cost_usd: 0.125 }, reported, {}]);
    } finally {
      device.leave();
    }
    await site.restart();
    await page.reload();
    const report = await api("telemetry/usage?range=7d");
    expect(report.totals).toMatchObject({ total_cost_usd: 0.125, runs: 6, cost_reports: 3 });
    for (const rows of [report.by_harness, report.by_model, report.by_node, report.daily]) {
      expect(rows.filter(r => r.runs)).toEqual([expect.objectContaining({ cost_usd: 0.125, runs: 6, cost_reports: 3 })]);
    }
    expect(await api("budget")).toMatchObject({daily_spend_usd: 0.125, cost_reports: 3, cost_records: 6});
    const work = id => page.locator('[data-usage-work="' + id + '"]');
    for (const [id, amount, count, total] of [[free, 0, 1, 1], [missing, 0, 0, 2], [mixed, 0.125, 2, 3]]) {
      expect((await api("threads/" + id)).session_usage).toMatchObject({cost_usd: amount, cost_reports: count, turns: total});
      expect(report.by_work.find(r => r.key === id)).toMatchObject({cost_usd: amount, cost_reports: count, runs: total, turns: 1});
    }
    await expect(page.locator("[data-totals] dl > div").filter({ has: page.getByText("费用", { exact: true }) })).toContainText("3/6");
    await expect(page.locator("[data-budget-spent]")).toContainText("3/6");
    await expect(work(free)).toContainText("$0.0000");
    await expect(work(missing)).not.toContainText("$");
    await expect(work(mixed)).toContainText("$0.1250");
    await expect(work(mixed)).toContainText("2/3");
    await page.locator("[data-totals]").scrollIntoViewIfNeeded();
    await captureProof(page, "reporting-share");
    await work(mixed).evaluate(el => el.scrollIntoView({ block: "center", behavior: "instant" }));
    expect(await page.evaluate(() => document.documentElement.scrollWidth-innerWidth)).toBeLessThanOrEqual(1);
    await captureProof(page, "reported-costs");
    const csv = page.waitForEvent("download");
    await page.getByRole("button", { name: /CSV/ }).click();
    const content = await readFile(await (await csv).path(), "utf8");
    const [heading, ...data] = content.trim().split(/\r?\n/).map(l => l.split(","));
    expect(heading.slice(-2)).toEqual(["cost_usd", "cost_reports"]);
    const cells = id => data.find(r => r[0] === "by_work" && r[1] === id).slice(-2);
    expect(cells(free)).toEqual(["0.000000", "1"]);
    expect(cells(missing)).toEqual(["", "0"]);
    expect(cells(mixed)).toEqual(["0.125000", "2"]);
    const paused = await request.patch("/api/v1/budget", { data: { daily_cost_limit_usd: 0.10 } });
    expect(paused.ok()).toBeTruthy();
    await page.goto("/health");
    await page.getByRole("button", { name: "立即巡检", exact: true }).click();
    const finding = page.locator("[data-finding=budget]");
    await expect(finding).toContainText("今天有 3/6 条用量记录上报费用，合计 $0.1250。");
    await expect(finding).toContainText("自动派发已停下");
    await finding.scrollIntoViewIfNeeded();
    await captureProof(page, "budget-coverage");
    await page.reload();
    await expect(finding).toContainText("3/6");
  });
});
