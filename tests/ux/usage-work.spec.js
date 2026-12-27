import { readFile } from "node:fs/promises";
import { test, expect, capture } from "./fixture.js";
import { connect, pair } from "./device.js";

for (const [entry, width] of [["domain", 390], ["local", 1440]]) {
  test.describe(entry, () => {
    test.use({ entry, viewport: { width, height: 850 }, here: false });
    test("用量归到事项和对话，能按发起人筛选并回原处", async ({ page, request, site }) => {
      test.setTimeout(60_000);
      const device = await connect(site.hub, "usage", await pair(request, "usage"));
      const send = async (path, data, input) => {
        const response = await request.post("/api/v1/" + path, { data });
        expect(response.ok(), await response.text()).toBeTruthy();
        const turn = await device.turn();
        const mission = path.includes("missions/") ? { mission_item_id: turn.command_id } : {};
        device.report(turn, "session.started", mission);
        for (const n of input) device.report(turn, "usage.reported", { ...mission, model: "fake", input_tokens: n, output_tokens: 1 });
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
        const thread = await send("chat/send", { prompt: "单独整理一份笔记", harness: "fake" }, [400]);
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
        await capture(page, "usage-work-" + width);
        const csv = page.waitForEvent("download");
        await page.getByRole("button", { name: /CSV/ }).click();
        const exported = await readFile(await (await csv).path(), "utf8");
        expect(exported).toContain("by_work," + id + ",手册核对,3,600,0,3,");
        expect(exported).toContain("by_work," + second + ",手册核对,2,60,0,2,");
        await page.getByLabel("谁发起的").selectOption("schedule");
        await expect(section.locator("[data-usage-work]")).toHaveCount(0);
        await page.getByLabel("谁发起的").selectOption("owner");
        await expect(work).toContainText("603");
        await expect(appendix).toContainText("62 Token");
        await work.getByRole("link").click();
        await expect(page).toHaveURL("/missions/" + id);
      } finally {
        device.leave();
      }
    });
  });
}
