import { test, expect, capture } from "./fixture.js";
import { writeFile } from "node:fs/promises";
import { join } from "node:path";

// How much a device does at once: what waits says so, and the owner can change it.
// The stand-in works until the file "go" exists, and ends with the case that wrote it.
const claude = `#!${process.execPath}
if (process.argv.includes("--version")) process.exit(0);
const fs = require("node:fs");
const line = (v) => console.log(JSON.stringify(v));
line({ type: "system", subtype: "init", session_id: "native" });
(function finish() {
  if (!fs.existsSync(__filename)) return;
  if (!fs.existsSync(process.env.HOME + "/go")) return setTimeout(finish, 30);
  line({ type: "assistant", message: { content: [{ type: "text", text: "办好了" }] } });
  line({ type: "result", is_error: false, result: "办好了", usage: { input_tokens: 1, output_tokens: 1 } });
})();
`;
test.use({ claude });

for (const [entry, width] of [["local", 390], ["local", 1440], ["domain", 1440]])
  test.describe(entry === "domain" ? "域名入口" : "本机入口", () => {
    test.use({ entry });
    test(width + "px 四件在做时第五件写明排队，把设备的数字调大后马上开始", async ({ page, request, hubHome }) => {
      await page.setViewportSize({ width, height: 900 });
      for (const what of ["一", "二", "三", "四", "五"]) {
        const sent = await request.post("/api/v1/chat/send", { data: { prompt: "整理资料" + what, harness: "cc" } });
        expect((await sent.json()).queued ?? false).toBe(what === "五");
      }
      const open = async (name) => {
        if (width === 390) await page.getByRole("button", { name: "更多页面" }).click();
        await page.getByRole("link", { name: new RegExp("^" + name) }).first().click();
      };
      const doing = page.locator("[data-progress-lane=doing] article");
      await page.goto("/");
      await page.locator("[data-progress-strip]").getByRole("link", { name: /正在做/ }).click();
      await expect(doing).toHaveCount(5);
      await expect(doing.last()).toContainText("整理资料五");
      await expect(doing.last()).toContainText("排队中，第 1 个");
      await expect(doing.filter({ hasText: "排队中" })).toHaveCount(1);
      await capture(page, "waits-" + entry);

      await open("设备");
      await page.getByRole("button", { name: /^local/ }).first().click();
      const limit = page.getByRole("combobox", { name: "同时最多做几件" });
      await expect(limit).toHaveText("4");
      await expect(page.getByText("4/4", { exact: true })).toBeVisible();
      await expect(page.getByText("其中 1 个位置留给你刚说的话")).toBeVisible();
      await limit.click();
      await page.getByRole("option", { name: "5", exact: true }).click();
      await expect(page.getByText("5/5", { exact: true })).toBeVisible();
      expect(await page.locator("main").evaluate((m) => m.scrollWidth - m.clientWidth)).toBeLessThanOrEqual(1);
      await capture(page, "raised-" + entry);
      await page.reload();
      await expect(limit).toHaveText("5");
      await open("事项");
      await expect(doing).toHaveCount(5);
      await expect(doing.filter({ hasText: "排队中" })).toHaveCount(0);
      await writeFile(join(hubHome, "go"), "");
      await expect(doing).toHaveCount(0);
    });
  });
