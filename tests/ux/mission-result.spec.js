import { test, expect, capture } from "./fixture.js";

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
      await page.getByLabel("下一步指令").fill(lines.join("\n\n"));
      await page.getByRole("button", { name: "开始执行", exact: true }).click();
      const state = page.getByRole("region", { name: "交付核验" });
      await expect(state).toContainText("有结果，可以看了");
      await expect(state).toContainText("它给了结果，没有另外检查过。你看过没问题，就点「验收并完成」。");
      const result = page.locator("[data-execution-result]");
      await expect(result).toContainText("第 14 条要写清楚。");
      const { shown, whole } = await result.evaluate((e) => ({ shown: e.clientHeight, whole: e.scrollHeight }));
      expect(whole - shown, "结果被截掉的高度").toBeLessThanOrEqual(1);
      await expect(page.locator("main")).not.toContainText(/已回复|尚未核实交付|交付核验|独立检查记录/);
      await capture(page, "result");
      await page.goto("/progress");
      const done = page.locator("[data-progress-lane=done] .ws-item-now");
      await expect(done, "写它答了什么").toContainText("fake turn=1");
      await expect(done).not.toContainText(/已回复|未核实/);
      // 同时显示上线情况和跨日时间时，剩下的地方仍要能摆下完整编号。
      await page.route("**/api/v1/missions", async route => {
        const response = await route.fetch();
        const json = await response.json();
        json.missions[0].UpdatedAt = "2025-12-19T15:00:00Z";
        await route.fulfill({ response, json });
      });
      await page.route("**/api/v1/progress", async route => {
        const response = await route.fetch();
        const json = await response.json();
        json.replied[0].live = "none";
        await route.fulfill({ response, json });
      });
      await page.goto("/missions");
      const row = page.locator("[data-mission-row]");
      await expect(row).toContainText("有结果，可以看了");
      await expect(row).toContainText("没有上线记录");
      await capture(page, "result-number");
      expect(await row.locator(".ws-code").evaluate(el => {
        const range = document.createRange();
        range.selectNodeContents(el);
        return range.getClientRects().length;
      }), "编号只占一行").toBe(1);
    });
  });
}
