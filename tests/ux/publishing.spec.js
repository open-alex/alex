import { execFileSync } from "node:child_process";
import { mkdir, rename, rm, writeFile } from "node:fs/promises";
import { join } from "node:path";
import { test, expect, capture } from "./fixture.js";
import { asks } from "./tools.js";

const at = (minutes) => new Date(Date.now() - minutes * 60_000).toISOString();
const reason = ["定向检查没过", ...Array.from({ length: 12 }, (_, i) => `home.spec.js:${i + 1} 等不到右栏`), "最后一行"].join("\n");

for (const width of [1440, 390]) test.describe(width + "px", () => {
  test.use({ entry: "domain", viewport: { width, height: 900 }, hasTouch: width < 768, isMobile: width < 768 });
  test("发布：排队、检查、没过、已上线看得见，点在等的那条进对话，变了自己更新", async ({ page, request, hubHome }) => {
    const phone = width < 768;
    const write = async (items) => {
      await writeFile(join(hubHome, "publishing.tmp"), JSON.stringify({ updated: at(0), items }));
      await rename(join(hubHome, "publishing.tmp"), join(hubHome, "publishing.json"));
    };
    const repo = join(hubHome, "repo");
    await mkdir(repo);
    const git = (...args) => execFileSync("git", ["-C", repo, "-c", "user.name=x", "-c", "user.email=x@example.org", ...args]).toString().trim();
    git("init", "-q", "-b", "main");
    git("commit", "-q", "--allow-empty", "-m", "start");
    git("checkout", "-q", "-b", "work");
    git("commit", "-q", "--allow-empty", "-m", "右栏加一块");
    const commit = git("rev-parse", "HEAD");
    const sent = await request.post("/api/v1/chat/send", { data: { harness: "fake", prompt: asks("等它合进主干再核对", "wait", { until: "commit", commit, branch: "refs/heads/main", directory: repo, then: "核对线上版本" }) } });
    expect(sent.ok(), await sent.text()).toBeTruthy();
    const { thread_id } = await sent.json();
    await expect.poll(async () => (await (await request.get("/api/v1/progress")).json()).conditions?.some((w) => w.commit === commit && w.state === "waiting")).toBe(true);

    const block = page.locator("[data-publishing]:visible");
    await page.goto("/");
    await expect(page.locator(".composer-editor")).toBeVisible();
    await expect(block, "没有文件就不显示").toHaveCount(0);

    const live = (n) => ({ commit: String(n).repeat(40), title: "上线过的 " + n, state: "live", at: at(60 + n), version: "v1." + n });
    const items = [
      { commit: "a".repeat(40), title: "后申请的", state: "queued", at: at(1) },
      { commit, title: "右栏加一块", state: "queued", at: at(3) },
      { commit: "b".repeat(40), title: "正在检查的", state: "checking", at: at(5) },
      { commit: "c".repeat(40), title: "检查没过的", state: "failed", reason, at: at(9) },
      { commit: "e".repeat(40), title: "写了别的状态" + "很长".repeat(300), state: "exploded", at: "?" },
      live(1), live(2), live(3), live(4),
    ];
    await write(items);
    if (phone) {
      await expect(page.getByRole("button", { name: /发布 5 项/ })).toBeVisible();
      await capture(page, "strip");
      await page.getByRole("button", { name: /发布 5 项/ }).click();
    }
    await expect(block).toBeVisible();
    const row = (text) => block.locator("[data-release]").filter({ hasText: text });
    await expect(row("后申请的")).toContainText("排第 2，等前面 1 项检查完");
    await expect(row("右栏加一块")).toContainText("排第 1，");
    await expect(row("正在检查的")).toContainText("检查中");
    await expect(row("写了别的状态")).toContainText("状态不明");
    const why = row("检查没过的").locator("p");
    await expect(why).toHaveText(reason);
    const cut = () => why.evaluate((el) => el.scrollHeight - el.clientHeight);
    expect(await cut(), "长的先露几行").toBeGreaterThan(20);
    await row("检查没过的").getByRole("button", { name: "看全文" }).click();
    expect(await cut(), "全文都露出来").toBeLessThanOrEqual(1);
    await capture(page, "why");
    await row("检查没过的").getByRole("button", { name: "收起" }).click();
    await expect(block.locator("[data-release=live]")).toHaveCount(3);
    await expect(row("后申请的").getByRole("link"), "没有对话在等就不给链接").toHaveCount(0);
    expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(0);
    await row("后申请的").scrollIntoViewIfNeeded();
    await capture(page, "releases");
    await block.locator("summary").click();
    await expect(row("上线过的 1")).toBeHidden();
    await block.locator("summary").scrollIntoViewIfNeeded();
    await capture(page, "shut");

    items[2] = { ...items[2], state: "live", version: "v2" };
    items[1] = { ...items[1], state: "held", reason: "提交里有不该公开的内容" };
    await write(items);
    await expect(row("右栏加一块")).toContainText("扣住了");
    await expect(row("右栏加一块")).toContainText("提交里有不该公开的内容");
    await expect(row("后申请的")).toContainText("排第 1");
    await expect(row("正在检查的"), "上线了就收进最近上线").toBeHidden();
    await page.reload();
    if (phone) {
      // 总是在的入口：右上角的任务清单。
      await page.getByRole("button", { name: "任务清单", exact: true }).click();
    }
    await expect(block.locator("details"), "收起来的刷新后还收着").not.toHaveAttribute("open", "");
    await row("右栏加一块").getByRole("link").click();
    await expect(page).toHaveURL(new RegExp("/c/" + thread_id));

    await page.goto("/");
    await rm(join(hubHome, "publishing.json"));
    await expect(block).toHaveCount(0);
  });
});
