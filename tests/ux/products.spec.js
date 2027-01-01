import { execFileSync } from "node:child_process";
import { mkdir, mkdtemp, realpath, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { test as base, expect, capture } from "./fixture.js";
import { more, info } from "./home.js";

const test = base.extend({
  // 不放在 Alex 自己的数据目录里，那里的文件设备不交出来。
  repo: async ({}, use) => {
    const at = await realpath(await mkdtemp(join(tmpdir(), "alex-ux-shop-")));
    await use(at);
    await rm(at, { recursive: true, force: true });
  },
  roots: async ({ repo }, use) => use([repo]),
});
// 走域名入口，由真的设备程序去查提交、交出文件，发布工具写的状态接着往下走。
test.use({ entry: "domain" });

for (const width of [390, 1440]) {
  test(width + "px 对话做出了什么列在输出内容里：提交到哪一步，图能打开，原文件删了还在", async ({ page, request, hubHome, repo }) => {
    const git = (...args) => execFileSync("git", ["-C", repo, "-c", "user.name=a", "-c", "user.email=a@example.org", ...args]).toString().trim();
    git("init", "-q");
    await writeFile(join(repo, "a.css"), "1\n2\n3\n");
    git("add", ".");
    git("commit", "-qm", "align");
    const commit = git("rev-parse", "HEAD");
    const picture = join(repo, "after.png");
    await page.setViewportSize({ width, height: 900 });
    await page.goto("/");
    await page.screenshot({ path: picture });
    const products = [
      { kind: "code", title: "结算按钮对齐", note: "手机上不再错开一截", commit: commit.slice(0, 9) },
      { kind: "picture", title: "改后的结算页", note: "手机宽度", path: picture },
      { kind: "page", title: "改动说明", note: "写清为什么会错开", url: "https://wiki.example.org/note", state: "in_effect", unchecked: "没在真手机上看" },
      { kind: "file", title: "排查记录", note: "原文", path: join(repo, "notes.md") },
      { kind: "code", title: "编出来的提交", note: "并没有", commit: "abcdef123" },
    ];
    await writeFile(join(repo, "notes.md"), "# 错开的原因\n\n基线没对齐。\n");
    const res = await request.post("/api/v1/chat/send", { data: { harness: "fake", cwd: repo, prompt: `对齐结算按钮 [FAKE:TOOL:alex_product:${JSON.stringify({ result: { title: "结算按钮不再错开", summary: "手机上也对齐了" }, products })}]` } });
    const { thread_id } = await res.json();
    const made = async () => (await (await request.get("/api/v1/threads/" + thread_id)).json()).products ?? [];
    await expect.poll(async () => (await made()).length).toBe(4); // 编出来的那条没有记下
    await rm(picture);

    await page.goto("/c/" + thread_id);
    await expect(page.getByText(/对齐结算按钮/).first()).toBeVisible();
    await expect((await info(page)).getByRole("group", { name: "做出了什么" })).toBeVisible();
    const row = (title) => page.locator("[data-product]").filter({ hasText: title });
    await expect(row("结算按钮对齐")).toContainText("已提交");
    await expect(row("结算按钮对齐")).toContainText("+3");
    await expect(row("改动说明")).toContainText("没验证：没在真手机上看");
    await expect(row("改动说明").getByRole("link", { name: "打开" })).toHaveAttribute("href", "https://wiki.example.org/note");
    await expect.poll(() => row("改后的结算页").locator("img").evaluate((el) => el.naturalWidth)).toBeGreaterThan(0);

    await mkdir(join(hubHome, "publishing"), { recursive: true });
    await writeFile(join(hubHome, "publishing", "shop.json"), JSON.stringify({ items: [{ commit, title: "align", state: "live", version: "3.1.4" }] }));
    await expect(row("结算按钮对齐")).toContainText("已上线 3.1.4", { timeout: 10_000 });
    expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(0);
    await capture(page, "products-" + width);

    // 带着文件的产物就地打开来看，手机上盖在右栏上面，关得掉。
    const panel = page.getByRole("region", { name: "文件预览" });
    await row("改后的结算页").getByRole("button", { name: "打开图片：改后的结算页" }).click();
    await expect(panel.locator("img")).toBeVisible();
    await panel.getByRole("button", { name: "关闭预览" }).click();
    await expect(panel).toBeHidden();
    await row("排查记录").getByRole("button", { name: "预览" }).click();
    await expect(panel.getByRole("heading", { name: "错开的原因" })).toBeVisible();
    await panel.getByRole("button", { name: "关闭预览" }).click();
    await expect(panel).toBeHidden();
  });
}
