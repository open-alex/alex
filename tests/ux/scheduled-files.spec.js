import { readFile } from "node:fs/promises";
import { test, expect, capture } from "./fixture.js";
import { asks } from "./tools.js";

// Only the fast tier that actually runs the task writes the two files.
const report = "磁盘正常，未发现告警。\n";
const claude = `#!${process.execPath}
if (!process.argv.includes("-p")) { console.log("qa"); process.exit(0); }
const fs = require("node:fs");
const text = "本次巡检\\n\\n![用量图](usage.png)\\n\\n![详情](report.md)";
fs.writeFileSync("report.md", ${JSON.stringify(report)});
fs.writeFileSync("usage.png", Buffer.from("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVQIHWP4z8DwHwAFgAI/ScLdtQAAAABJRU5ErkJggg==", "base64"));
console.log(JSON.stringify({type:"system",subtype:"init",session_id:"scheduled-report"}));
console.log(JSON.stringify({type:"result",subtype:"success",is_error:false,result:text}));
`;

for (const [entry, width] of [["local", 390], ["domain", 1440]]) {
  test.describe(entry, () => {
    test.use({ entry, sealed: true, claude, viewport: { width, height: 900 } });
    test("定时任务的图和报告回到原对话，首页和重启后都能打开", async ({ page, request, site }) => {
      test.setTimeout(80_000);
      const fast = await request.put("/api/v1/tiers/fast", { data: { candidates: [{ harness: "cc" }] } });
      expect(fast.ok(), await fast.text()).toBeTruthy();
      await page.goto("/c");
      await page.locator("main .composer-editor [role=textbox]:visible").fill(asks("每小时巡检，发图和报告", "schedule", { what: "do", name: "定时巡检", cron: "@every 1h", then: "生成巡检图和报告" }));
      await page.getByRole("button", { name: "发送消息", exact: true }).click();
      await expect(page.locator("[data-owner-receipt]").last()).toContainText("定好了");
      const chat = page.url();
      await page.goto("/automations");
      await page.locator('[data-trigger-row="定时巡检"]').getByRole("button", { name: "现在跑一次" }).click();
      await expect(page.locator('[data-trigger-row="定时巡检"]')).toContainText("已运行 1 次");
      const news = page.locator("[data-alex-news]").filter({ hasText: "本次巡检" });
      const check = async () => {
        await expect(news).toHaveCount(1, { timeout: 25_000 });
        await expect(news.getByRole("img", { name: "用量图" })).toBeVisible({ timeout: 12_000 });
        const file = page.waitForEvent("download");
        await news.getByRole("button", { name: "下载", exact: true }).click();
        const received = await file;
        expect(received.suggestedFilename()).toBe("report.md");
        expect(await readFile(await received.path(), "utf8")).toBe(report);
      };
      await page.goto(chat);
      await check();
      await capture(page, "schedule-" + width);
      await site.restart();
      await page.goto("/");
      await check();
      await page.goto(chat);
      await check();
    });
  });
}
