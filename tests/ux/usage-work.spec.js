import { readFile } from "node:fs/promises";
import { test, expect, visit, settledPanel } from "./fixture.js";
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
        await page.goto("/telemetry");
        const section = page.getByRole("region", { name: "花在哪件事" });
        await expect(section).toBeVisible();
        await expect(page.getByText(/每个会话只统计最后一次状态/)).toBeVisible();
        await expect(page.getByText("中断 0", { exact: true })).toBeVisible();
        const work = section.locator(`[data-usage-work="${id}"]`);
        const appendix = section.locator(`[data-usage-work="${second}"]`);
        await expect(appendix).toContainText("62 Token");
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
        const heat = page.getByRole("img", { name: "近 72 天用量热力矩阵" });
        const day = heat.locator("button").last();
        await day.focus();
        await expect(day).toHaveAttribute("title", /\d+ 条记录$/);
        await expect(day).toHaveAccessibleName(/\d+ 条记录$/);
        await expect(page.getByText(/Token（缓存 .*条记录/)).toBeVisible();
        const bars = page.locator('button[aria-label*="tokens, "]:not([title])');
        await expect(bars.last()).toHaveAccessibleName(/\d+ 条记录$/);
        const csv = page.waitForEvent("download");
        await page.getByRole("button", { name: /CSV/ }).click();
        const exported = await readFile(await (await csv).path(), "utf8");
        expect(exported).toContain("by_harness,codex,codex,6,1060,0,6,");
        expect(exported).toContain(`by_model,${model},${model},6,1060,0,6,`);
        expect(exported).toContain(`,${computer},6,1060,0,6,`);
        expect(exported).toContain("by_work," + id + ",手册核对,3,600,0,3,");
        expect(exported).toContain("by_work," + second + ",手册核对,2,60,0,2,");
        const rows = exported.split("\n").slice(1);
        for (const group of ["daily", "by_harness", "by_model", "by_node", "by_work"]) {
          const costs = rows.filter((line) => line.startsWith(group + ",")).map((line) => line.split(",").at(-1));
          expect.soft(costs, group).toContain(paid ? "0.125000" : "");
          expect.soft(costs, group).not.toContain("0.000000");
        }
        await page.getByLabel("谁发起的").selectOption("schedule");
        await expect(section.locator("[data-usage-work]")).toHaveCount(0);
        await page.getByLabel("谁发起的").selectOption("owner");
        await expect(work).toContainText("603");
        await expect(appendix).toContainText("62 Token");
        await work.getByRole("link").click();
        await expect(page).toHaveURL("/missions/" + id);

        // Six reports across four turns. The model card and its drawer both show reports.
        await visit(page, "模型");
        const overview = page.locator("section").filter({ has: page.getByRole("heading", { name: "执行器概览" }) });
        const card = overview.locator("[data-interactive]").filter({ hasText: "Codex" });
        await expect(card).toContainText(model);
        await expect.soft(card).toContainText(/用量记录\s*6/);
        await card.click();
        const sheet = page.getByRole("complementary", { name: "Codex 执行器详情" });
        await expect(sheet.getByText(computer, { exact: true })).toBeVisible();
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
