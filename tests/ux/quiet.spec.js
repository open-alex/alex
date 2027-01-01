import { test, expect, capture } from "./fixture.js";

// A turn in which nothing comes any more: the model does not answer, or a command
// that Claude has left running is all that goes on. What it does is named in the
// last line of what it is given.
const claude = `#!${process.execPath}
if (process.argv.includes("--version")) process.exit(0);
const fs = require("node:fs");
const line = (v) => console.log(JSON.stringify(v));
const asked = process.argv.at(-1).trim().split("\\n").at(-1);
const says = (text) => {
  line({ type: "assistant", message: { content: [{ type: "text", text }] } });
  line({ type: "result", is_error: false, result: text, usage: { input_tokens: 1, output_tokens: 1 } });
};
const thinks = () => line({ type: "stream_event", event: { type: "content_block_delta", delta: { type: "thinking_delta", thinking: "" } } });
line({ type: "system", subtype: "init", session_id: "native" });
if (asked.includes("[DEAF]")) setInterval(() => {}, 1000);
else if (asked.includes("[THINKS]")) { thinks(); setInterval(thinks, 3000); }
else if (asked.includes("[BEHIND]")) {
  const file = process.env.HOME + "/count.output";
  let n = 0;
  const from = Date.now();
  setInterval(() => fs.appendFileSync(file, "数到 " + ++n + "\\n"), 200);
  line({ type: "assistant", message: { content: [{ type: "tool_use", id: "t1", name: "Bash", input: { command: "node count.mjs", description: "Count", run_in_background: true } }] } });
  line({ type: "system", subtype: "task_started", task_id: "b1", tool_use_id: "t1", description: "Count", is_backgrounded: true });
  line({ type: "user", message: { content: [{ type: "tool_result", tool_use_id: "t1", content: "running" }] }, tool_use_result: { backgroundTaskId: "b1", backgroundOutputPath: file } });
  says("脚本跑起来了，跑完我告诉你。");
  process.on("SIGINT", () => {
    line({ type: "system", subtype: "task_notification", task_id: "b1", tool_use_id: "t1", status: "stopped", duration_ms: Date.now() - from });
    process.exit(0);
  });
} else says("办好了：" + asked);
`;
test.use({ claude });

const box = (page) => page.locator("main .composer-editor [role=textbox]:visible");
const button = (page, name) => page.getByRole("button", { name, exact: true });
const say = async (page, text) => {
  await box(page).fill(text);
  await button(page, "发送消息").click();
};
const now = (page) => page.locator("[data-live-activity-header]");

async function open(page, width) {
  await page.setViewportSize({ width, height: 844 });
  await page.goto("/");
  const tier = await page.request.put("/api/v1/tiers/workhorse", {
    headers: { "X-Alex-Web": "1", Origin: new URL(page.url()).origin }, data: { candidates: [{ harness: "cc" }], is_default: true },
  });
  expect(tier.ok(), await tier.text()).toBeTruthy();
  await page.goto("/c");
}

for (const [entry, width] of [["local", 1440], ["domain", 390]]) {
  test.describe(() => {
    test.use({ entry });

    test(`模型十几秒没有应答时写明在等什么，点一下就停下重试 ${entry} ${width}`, async ({ page }) => {
      test.setTimeout(90_000);
      await open(page, width);
      await say(page, "数一数有几个文件 [DEAF]");
      await expect(now(page)).toHaveText(/^思考中/, { timeout: 15000 });
      await expect(button(page, "停下重试")).toHaveCount(0);
      await expect(now(page)).toHaveText(/^在等模型回应，\d\ds 没有动静$/, { timeout: 30000 });
      await expect(button(page, "停下重试")).toBeVisible();
      await expect(button(page, "停止执行")).toBeVisible();
      await capture(page, "quiet");
      await page.reload(); // it is no news that the page has made up
      await expect(now(page)).toHaveText(/^在等模型回应，\d\ds 没有动静$/, { timeout: 15000 });
      await button(page, "停下重试").click();
      await expect(page.locator("[data-system-notice]")).toHaveText("已停止。", { timeout: 15000 });
      await expect(page.locator("[data-turn-answer]").last()).toHaveText("办好了：继续", { timeout: 15000 });
      await expect(now(page)).toHaveCount(0);
      await capture(page, "again");
    });

    test(`后台的命令还在跑时写明在等它，停下以后写明停在哪 ${entry} ${width}`, async ({ page }) => {
      test.setTimeout(60_000);
      await open(page, width);
      await say(page, "起一个数数的脚本 [BEHIND]");
      await expect(page.locator("[data-turn-answer]").last()).toHaveText("脚本跑起来了，跑完我告诉你。", { timeout: 15000 });
      await expect(now(page)).toHaveText(/^在等后台的「node count\.mjs」跑完/, { timeout: 5000 });
      await capture(page, "behind");
      await page.waitForTimeout(1500);
      await say(page, "/stop");
      const notice = page.locator("[data-system-notice]");
      await expect(notice).toHaveText(/^已停止。后台的「node count\.mjs」跑了 \d+ 秒，最后输出的是「数到 \d+」。$/, { timeout: 15000 });
      const order = await page.evaluate(() => {
        const at = (words) => [...document.querySelectorAll("main *")].filter((e) => !e.children.length && e.textContent.includes(words)).at(-1).getBoundingClientRect().top;
        return [at("跑完我告诉你"), at("/stop"), at("已停止。后台")];
      });
      expect(order, "先是它说的，再是停，最后写停在哪").toEqual([...order].sort((a, b) => a - b));
      await capture(page, "cut-short");
    });
  });
}

test("模型还在想时不当作没有应答", async ({ page }) => {
  test.setTimeout(60_000);
  await open(page, 1440);
  await say(page, "想一想 [THINKS]");
  await expect(now(page)).toHaveText(/^思考中/, { timeout: 15000 });
  await page.waitForTimeout(18_000);
  await expect(now(page)).toHaveText(/^思考中/);
  await expect(button(page, "停下重试")).toHaveCount(0);
});
