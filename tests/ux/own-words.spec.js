import { test, expect, capture } from "./fixture.js";

// Writes for as long as the page is looked at, a line at a time.
const claude = `#!${process.execPath}
if (process.argv.includes("--version")) process.exit(0);
const line = (v) => console.log(JSON.stringify(v));
line({ type: "system", subtype: "init", session_id: "native" });
let n = 0, text = "";
const more = () => {
  const words = "第 " + ++n + " 段：这里是一段普通的话。\\n\\n";
  text += words;
  line({ type: "stream_event", event: { type: "content_block_delta", delta: { type: "text_delta", text: words } } });
};
while (n < 60) more();
setInterval(more, 250);
`;
test.use({ claude });

const box = (page) => page.locator("main .composer-editor [role=textbox]:visible");
const say = async (page, text) => {
  await box(page).fill(text);
  await page.getByRole("button", { name: "发送消息", exact: true }).click();
};

for (const [entry, width] of [["local", 1440], ["domain", 390]]) {
  test.describe(() => {
    test.use({ entry });

    test(`往上翻着看时说一句，看得到自己这句；别处来的话和新写的字都不挪动正在看的地方 ${entry} ${width}`, async ({ page }) => {
      await page.setViewportSize({ width, height: 844 });
      await page.goto("/");
      const headers = { "X-Alex-Web": "1", Origin: new URL(page.url()).origin };
      const tier = await page.request.put("/api/v1/tiers/workhorse", { headers, data: { candidates: [{ harness: "cc" }], is_default: true } });
      expect(tier.ok(), await tier.text()).toBeTruthy();
      await page.goto("/c");
      await say(page, "写一段长的");
      await expect(page.getByText("第 62 段")).toBeVisible({ timeout: 15000 });
      const first = page.locator("[data-user-message]").first();
      await first.hover({ force: true }).catch(() => {});
      await page.mouse.move(width / 2, 400);
      await page.mouse.wheel(0, -20000);
      await page.waitForTimeout(300);
      const top = async () => Math.round((await first.boundingBox()).y);
      const there = await top();
      const thread = new URL(page.url()).pathname.split("/").at(-1);
      const other = await page.request.post("/api/v1/chat/send", { headers, data: { thread_id: thread, prompt: "从别的窗口说的", external_msg_id: "elsewhere" } });
      expect(other.ok(), await other.text()).toBeTruthy();
      await expect(page.getByText("从别的窗口说的")).toBeAttached();
      await page.waitForTimeout(800);
      expect(await top(), "正在看的地方没有动").toBe(there);

      await say(page, "这句是我刚说的");
      const mine = page.getByText("这句是我刚说的", { exact: true });
      await expect(mine).toBeInViewport({ ratio: 1, timeout: 5000 });
      await capture(page, "mine-in-sight");
      await page.waitForTimeout(1000);
      await expect(mine, "接着写的字没有把它挤出去").toBeInViewport({ ratio: 1 });
    });
  });
}
