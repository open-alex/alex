import { deflateSync } from "node:zlib";
import { feishuTown, ownerInFeishu } from "./feishu-town.js";
import { test, expect, capture } from "./fixture.js";

// A PNG with bands of colour, so that one is told from another by looking at it.
function png(deflate, width, height, colour) {
  const table = Array.from({ length: 256 }, (_, n) => { for (let k = 0; k < 8; k++) n = n & 1 ? 0xedb88320 ^ (n >>> 1) : n >>> 1; return n >>> 0; });
  const crc = (b) => { let c = ~0; for (const x of b) c = table[(c ^ x) & 255] ^ (c >>> 8); return ~c >>> 0; };
  const u32 = (n) => { const b = Buffer.alloc(4); b.writeUInt32BE(n); return b; };
  const chunk = (type, data) => { const all = Buffer.concat([Buffer.from(type), data]); return Buffer.concat([u32(data.length), all, u32(crc(all))]); };
  const rows = Buffer.alloc((width * 3 + 1) * height);
  for (let y = 0; y < height; y++) for (let x = 0; x < width; x++) for (let c = 0; c < 3; c++) rows[y * (width * 3 + 1) + 1 + x * 3 + c] = y % 80 < 40 ? colour[c] : 240;
  return Buffer.concat([Buffer.from([137, 80, 78, 71, 13, 10, 26, 10]), chunk("IHDR", Buffer.concat([u32(width), u32(height), Buffer.from([8, 2, 0, 0, 0])])), chunk("IDAT", deflate(rows)), chunk("IEND", Buffer.alloc(0))]);
}
const first = png(deflateSync, 1280, 720, [37, 99, 235]);
const report = "# 登录页检查\n\n三处文字看不清。\n";

// Works like the real one, and leaves what it made in the directory of the turn.
const claude = `#!${process.execPath}
const args = process.argv.slice(2);
if (args[0] !== "-p") { console.log("2.1.0"); process.exit(0); }
const { writeFileSync } = require("node:fs"), { deflateSync } = require("node:zlib");
const id = args.includes("--resume") ? args[args.indexOf("--resume") + 1] : require("node:crypto").randomUUID();
const line = (v) => console.log(JSON.stringify({ ...v, session_id: id }));
${png}
line({ type: "system", subtype: "init" });
const again = args.at(-1).includes("再截一张");
writeFileSync("登录页.png", again ? png(deflateSync, 640, 360, [22, 163, 74]) : png(deflateSync, 1280, 720, [37, 99, 235]));
writeFileSync("检查.md", ${JSON.stringify(report)});
const text = again ? "字调深了：\\n\\n![改过的登录页](./登录页.png)\\n\\n系统自带的是 ![壁纸](/tmp/没有/壁纸.png)。"
  : "截好了，登录页现在是这样：\\n\\n![登录页](./登录页.png)\\n\\n逐条写在 ^检查.md^ 里。".replaceAll("^", String.fromCharCode(96));
line({ type: "assistant", message: { content: [{ type: "text", text }] } });
line({ type: "result", subtype: "success", is_error: false, result: text, usage: { input_tokens: 1, output_tokens: 1 } });
`;

const works = (request) => request.put("/api/v1/tiers/workhorse", { headers: { "X-Alex-Web": "1" }, data: { candidates: [{ harness: "cc" }], is_default: true } });
const answers = (page) => page.locator("[data-turn-answer]");
const fits = async (page) => expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth), "没有横着滚").toBeLessThanOrEqual(0);
const size = (img) => img.evaluate((el) => [el.naturalWidth, el.naturalHeight]);

for (const width of [1440, 390])
  test.describe(() => {
    test.use({ entry: "domain", sealed: true, claude, viewport: { width, height: 844 } });

    test(width + "px 回答里的图直接看得到，点一下看大图；同名的图换过就是新的那张；拿不到的说为什么", async ({ page, request }) => {
      expect((await works(request)).ok()).toBeTruthy();
      await page.goto("/c");
      const say = async (text) => {
        await page.locator("main textarea:visible").fill(text);
        await page.getByRole("button", { name: "发送消息", exact: true }).click();
      };
      await say("截个登录页的图给我看看");
      const shown = answers(page).last().getByRole("img", { name: "登录页", exact: true });
      await expect(shown).toBeInViewport({ ratio: 0.9 });
      expect(await size(shown)).toEqual([1280, 720]);
      const box = await shown.boundingBox();
      expect(Math.abs(box.width / box.height - 16 / 9), "没有压扁").toBeLessThan(0.03);
      await expect(answers(page).last()).toContainText("逐条写在 检查.md");
      await fits(page);
      await capture(page, "picture-" + width);

      await page.getByRole("button", { name: "放大 登录页", exact: true }).click();
      const large = page.getByRole("dialog", { name: "登录页", exact: true });
      await expect(large.getByRole("img")).toBeInViewport({ ratio: 0.9 });
      const download = page.waitForEvent("download");
      await large.getByRole("button", { name: "下载", exact: true }).click();
      expect((await download).suggestedFilename()).toBe("登录页.png");
      await capture(page, "picture-large-" + width);
      await page.keyboard.press("Escape");
      await expect(large).toBeHidden();

      await say("字太浅了，改完再截一张");
      const next = answers(page).last();
      await expect(next).toContainText("字调深了");
      const changed = next.getByRole("img", { name: "改过的登录页", exact: true });
      await expect(changed).toBeInViewport({ ratio: 0.9 });
      expect(await size(changed)).toEqual([640, 360]);
      await expect(next).toContainText("壁纸 /tmp/没有/壁纸.png");
      await expect(next.getByRole("alert")).toHaveText("这个文件不在允许取用的目录里，请到设备上拿。");
      await expect(next.getByRole("img")).toHaveCount(1);
      await page.reload();
      await expect(answers(page).last().getByRole("img", { name: "改过的登录页", exact: true })).toBeVisible();
      const later = page.getByText("这张图后来改过，这是现在的样子。", { exact: true });
      await expect(answers(page).first().locator(later), "上面那张和那时的话对不上了").toHaveCount(1);
      await expect(later).toHaveCount(1);
      await fits(page);
      await capture(page, "picture-changed-" + width);
    });
  });

test.describe(() => {
  test.use({ entry: "domain", sealed: true, claude, viewport: { width: 1440, height: 844 } });

  test("在飞书私聊里要的图和文件，飞书收到的和设备上的一个字节不差，网页上也看得到同一张", async ({ page, request, hubHome }) => {
    test.setTimeout(60_000);
    const town = await feishuTown();
    try {
      const feishu = await ownerInFeishu(request, hubHome, town);
      expect((await works(request)).ok()).toBeTruthy();
      feishu.says("截个登录页的图发我看看");
      const got = () => town.files.find((f) => f.data.equals(first));
      await expect.poll(() => !!got(), { timeout: 20_000 }).toBe(true);
      await expect.poll(() => town.told, { timeout: 15_000 }).toContain(`![登录页](${got().key})`);
      expect(town.files.filter((f) => f.kind === "file"), "没点就不发").toEqual([]);

      // 卡片在请求里包了几层 JSON，拆开找那个按钮。
      const button = (v, label) => {
        if (typeof v === "string") { try { v = JSON.parse(v); } catch { return; } }
        if (!v || typeof v !== "object") return;
        if (v.tag === "button" && v.text?.content === label) return v.behaviors[0].value;
        for (const inner of Object.values(v)) { const found = button(inner, label); if (found) return found; }
      };
      const value = town.told.split("\n").map((body) => button(body, "发给我：检查.md")).find(Boolean);
      expect(value).toBeTruthy();
      feishu.taps(value);
      await expect.poll(() => town.files.filter((f) => f.kind === "file").map((f) => [f.name, f.data.toString()]), { timeout: 15_000 }).toEqual([["检查.md", report]]);
      await expect.poll(() => town.posts.some((p) => p.body.includes("file_v3_") && JSON.parse(p.body).msg_type === "file")).toBe(true);

      await page.goto("/");
      const shown = answers(page).last().getByRole("img", { name: "登录页", exact: true });
      await expect(shown).toBeInViewport({ ratio: 0.9 });
      expect(await size(shown)).toEqual([1280, 720]);
      await expect(page.getByText("这张图后来改过", { exact: false })).toHaveCount(0);
      await capture(page, "picture-from-feishu");
    } finally { town.close(); }
  });
});
