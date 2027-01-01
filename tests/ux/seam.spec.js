import { test, expect, capture } from "./fixture.js";
import { copies } from "./home.js";

// Writes a table slowly, and what it is told to go on with it writes the way it
// is asked to: from the line it broke off in, with what belongs to it.
const claude = `#!${process.execPath}
if (process.argv.includes("--version")) process.exit(0);
const line = (v) => console.log(JSON.stringify(v));
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
// What the Hub hands along stands in a file that a hook gives to Claude.
const settings = process.argv[process.argv.indexOf("--settings") + 1];
const hook = process.argv.includes("--settings") && JSON.parse(settings).hooks?.UserPromptSubmit?.[0].hooks[0].command;
const given = hook ? JSON.parse(require("child_process").execSync(hook).toString()).hookSpecificOutput.additionalContext : "";
const weeks = (from) => Array.from({ length: 9 - from }, (_, i) => "| 第 " + (from + i) + " 周 | **热身**以后按节奏练习 | " + (from + i) * 200 + " 米 |").join("\\n");
const [, again] = given.split("断在这里：\\n");
const broke = again?.split("\\n\\n")[0];
const from = process.argv.join(" ").includes("那一行") ? 5 : 1; // it may also go on with the row alone
const text = broke
  ? "| 周 | 做什么 | 多远 |\\n| --- | --- | --- |\\n" + weeks(from) + "\\n\\n每周末歇一天。"
  : "计划一共八周，慢慢加量。\\n\\n| 周 | 做什么 | 多远 |\\n| --- | --- | --- |\\n" + weeks(1);
(async () => {
  line({ type: "system", subtype: "init", session_id: "native" });
  const all = broke ? text : text.slice(0, text.indexOf("第 5 周") + 12);
  for (const more of all.match(/[^]{1,6}/g)) {
    line({ type: "stream_event", event: { type: "content_block_delta", delta: { type: "text_delta", text: more } } });
    await sleep(broke ? 40 : 10);
  }
  if (!broke) return setInterval(() => {}, 1000);
  line({ type: "assistant", message: { content: [{ type: "text", text }] } });
  line({ type: "result", is_error: false, result: text, usage: { input_tokens: 1, output_tokens: 1 } });
})();
`;
test.use({ claude });

const box = (page) => page.locator("main .composer-editor [role=textbox]:visible");
const button = (page, name) => page.getByRole("button", { name, exact: true });
const say = async (page, text) => {
  await box(page).fill(text);
  await button(page, "发送消息").click();
};

for (const [entry, width] of [["local", 1440], ["domain", 390]]) {
  test.describe(() => {
    test.use({ entry });

    test(`表格写到一半停下再接着写，最后只有一张完整的表，没有露出来的竖线，也没有两份 ${entry} ${width}`, async ({ page }) => {
      test.setTimeout(60_000);
      await page.setViewportSize({ width, height: 844 });
      await page.goto("/");
      const tier = await page.request.put("/api/v1/tiers/workhorse", {
        headers: { "X-Alex-Web": "1", Origin: new URL(page.url()).origin }, data: { candidates: [{ harness: "cc" }], is_default: true },
      });
      expect(tier.ok(), await tier.text()).toBeTruthy();
      await page.goto("/c");
      await say(page, "给我一张八周的游泳计划表");
      const said = page.locator("[data-turn-answer]");
      await expect(said).toContainText("第 5 周", { timeout: 15000 });
      await button(page, "停止执行").click();
      await expect(page.locator("[data-system-notice]")).toHaveText("已停止。", { timeout: 15000 });
      await expect(page.locator("[data-unfinished]")).toHaveCount(1);
      await capture(page, "broken");
      await say(page, "接着写");
      await expect(page.getByText("每周末歇一天。")).toBeVisible({ timeout: 20000 });
      await expect(copies(page)).toHaveCount(2);
      for (const again of [false, true]) {
        if (again) await page.reload();
        await expect(said.first()).toHaveText("计划一共八周，慢慢加量。");
        await expect(page.locator("main table")).toHaveCount(1);
        await expect(page.locator("main table thead th")).toHaveText(["周", "做什么", "多远"]);
        await expect(page.locator("main table tbody tr")).toHaveCount(8);
        await expect(page.locator("[data-unfinished]")).toHaveCount(0);
        expect((await said.allInnerTexts()).join("\n")).not.toMatch(/\||\*\*/);
      }
      await capture(page, "whole");
    });
  });
}

test("接着写时只从断掉的那一行往下写，前面写完的几行还在，每一行只有一份 390", async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto("/");
  const tier = await page.request.put("/api/v1/tiers/workhorse", {
    headers: { "X-Alex-Web": "1", Origin: new URL(page.url()).origin }, data: { candidates: [{ harness: "cc" }], is_default: true },
  });
  expect(tier.ok(), await tier.text()).toBeTruthy();
  await page.goto("/c");
  await say(page, "给我一张八周的游泳计划表");
  await expect(page.locator("[data-turn-answer]")).toContainText("第 5 周", { timeout: 15000 });
  await button(page, "停止执行").click();
  await expect(page.locator("[data-system-notice]")).toHaveText("已停止。", { timeout: 15000 });
  await say(page, "从那一行接着写");
  await expect(page.getByText("每周末歇一天。")).toBeVisible({ timeout: 20000 });
  await expect(copies(page)).toHaveCount(2);
  for (const again of [false, true]) {
    if (again) await page.reload();
    await expect(page.locator("main table")).toHaveCount(2);
    await expect(page.locator("main table tbody tr td:first-child")).toHaveText([1, 2, 3, 4, 5, 6, 7, 8].map((n) => `第 ${n} 周`));
    await expect(page.locator("[data-unfinished]")).toHaveCount(0);
  }
  await capture(page, "from-the-row");
});
