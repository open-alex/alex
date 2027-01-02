import { test, expect, capture } from "./fixture.js";
import { group, instruct, itemRow, openedItem, part } from "./items.js";

const headers = { "X-Alex-Web": "1" };
for (const [entry, width] of [["local", 1440], ["domain", 390]]) {
  test.describe(() => {
    test.use({ entry });

    test(`事项有了结果，页面写有结果可以看了，结果看得全，不写内部说法 ${entry} ${width}`, async ({ page, request }) => {
      await page.setViewportSize({ width, height: width === 390 ? 844 : 900 });
      const made = await request.post("/api/v1/missions", { headers, data: { title: "整理值班手册", goal: "整理值班手册" } });
      expect(made.ok()).toBeTruthy();
      await page.goto("/missions/" + (await made.json()).mission.ID);
      const lines = Array.from({ length: 14 }, (_, i) => "第 " + (i + 1) + " 条要写清楚。");
      await instruct(page, lines.join("\n\n"));
      await part(page, "验收");
      const state = page.getByRole("region", { name: "交付核验" });
      await expect(state).toContainText("有结果，可以看了");
      await expect(state).toContainText("它给了结果，没有另外检查过。你看过没问题，就点「验收并完成」。");
      await part(page, "成果");
      const result = page.locator("[data-execution-result]");
      await expect(result).toContainText("第 14 条要写清楚。");
      const { shown, whole } = await result.evaluate((e) => ({ shown: e.clientHeight, whole: e.scrollHeight }));
      expect(whole - shown, "结果被截掉的高度").toBeLessThanOrEqual(1);
      await expect(page.locator("main")).not.toContainText(/已回复|尚未核实交付|交付核验|独立检查记录/);
      await capture(page, "result");
      await page.goto("/missions?view=all");
      const done = itemRow(page, "整理值班手册");
      await expect(done, "写它答了什么").toContainText("fake turn=1");
      await expect(done).not.toContainText(/已回复|未核实/);
      // 普通回复没有代码产物。即使同项目有发布，也不在旁边挂上线标签。
      await page.route("**/api/v1/missions", async route => {
        const response = await route.fetch();
        const json = await response.json();
        json.missions[0].UpdatedAt = "2025-12-19T15:00:00Z";
        await route.fulfill({ response, json });
      });
      let release;
      await page.route("**/api/v1/progress", async route => {
        const response = await route.fetch();
        const json = await response.json();
        const item = json.replied[0];
        item.live = "none";
        if (release) {
          item.matter = item.mission_id;
          item.outcome = "已经上线";
          item.outcome_at = "2026-02-01T12:00:00Z";
          json.desk = [{ id: item.matter, title: item.title, state: "delivered", mission_id: item.mission_id,
            detail: item.outcome, reply_at: item.outcome_at, live_at: release, since: item.since }];
        }
        await route.fulfill({ response, json });
      });
      await page.goto("/missions?view=all");
      const row = itemRow(page, "整理值班手册");
      await expect(row).toHaveAttribute("data-state", "review");
      await expect(group(page, "review")).toContainText("有结果");
      await expect(row).not.toContainText(/上线/);
      await row.getByRole("button").click();
      await expect(openedItem(page).locator("header, [data-next]").first()).not.toContainText(/上线/);
      const code = (await part(page, "对话与来源")).locator("[data-work-code]");
      await capture(page, "result-number");
      expect(await code.evaluate(el => {
        const range = document.createRange();
        range.selectNodeContents(el);
        return range.getClientRects().length;
      }), "编号只占一行").toBe(1);

      // The words don't change. Only a later release dates the reply.
      for (const [time, before] of [["12:01", true], ["12:00", false], ["11:59", false]]) {
        release = "2026-02-01T" + time + ":00Z";
        await page.goto("/missions?view=all");
        await expect(row).toHaveAttribute("data-state", "review");
        await expect(row).not.toContainText("有结果，可以看了");
        if (before) await expect(row).toContainText(/上线前的回复.*\d+:\d+.*已经上线/);
        else {
          await expect(row).toContainText("已经上线");
          await expect(row).not.toContainText("上线前");
        }
        if (before) await capture(page, "dated-reply-" + width);
      }
    });
  });
}
