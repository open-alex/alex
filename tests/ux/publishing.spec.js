import { useEnglish } from "./english.js";
import { execFileSync } from "node:child_process";
import { mkdir, rm } from "node:fs/promises";
import { join } from "node:path";
import { test, expect, capture } from "./fixture.js";
import { fits, inPanel, openBar, panel, shutBar } from "./home.js";
import { openFixtureDatabase } from "./fixture-db.js";
import { publish } from "./publishing.js";
import { asks } from "./tools.js";
import { inGroup, nextStep, noteOf, openItem } from "./items.js";

const at = (minutes) => new Date(Date.now() - minutes * 60_000).toISOString();
/** 右栏里的一条发布。 */
const release = (page, text) => panel(page).locator("[data-release]").filter(text ? { hasText: text } : {});
const reason = ["定向检查没过", ...Array.from({ length: 12 }, (_, i) => `home.spec.js:${i + 1} 等不到右栏`), "最后一行"].join("\n");

/** 真的登记一个等待：等一处提交的发布结果，给了分支就等它进分支。 */
async function waitsFor(request, hubHome, title, branch) {
  const repo = join(hubHome, "repo");
  await mkdir(repo, { recursive: true });
  const git = (...args) => execFileSync("git", ["-C", repo, "-c", "user.name=x", "-c", "user.email=x@example.org", ...args]).toString().trim();
  git("init", "-q", "-b", "main");
  git("commit", "-q", "--allow-empty", "-m", "start");
  git("checkout", "-q", "-b", "work");
  git("commit", "-q", "--allow-empty", "-m", "右栏加一块");
  const commit = git("rev-parse", "HEAD");
  if (!branch) await publish(hubHome, [{ commit, title: "右栏加一块", state: "queued", at: at(3) }]);
  const until = branch ? { until: "commit", branch: "refs/heads/" + branch, directory: repo } : { until: "release" };
  const sent = await request.post("/api/v1/chat/send", { data: { harness: "fake", prompt: asks(title, "wait", { ...until, commit, then: "核对线上版本" }) } });
  expect(sent.ok(), await sent.text()).toBeTruthy();
  await expect.poll(async () => (await (await request.get("/api/v1/progress")).json()).conditions?.some((w) => w.commit === commit && w.state === "waiting")).toBe(true);
  return { commit, thread_id: (await sent.json()).thread_id };
}

for (const width of [1440, 390]) test.describe(width + "px", () => {
  test.use({ entry: "domain", viewport: { width, height: 900 }, hasTouch: width < 768, isMobile: width < 768 });
  test("发布：排队、检查、没过、已上线看得见，点在等的那条进对话，变了自己更新", async ({ page, request, hubHome }) => {
    const phone = width < 768;
    const write = (items) => publish(hubHome, items);
    const { commit, thread_id } = await waitsFor(request, hubHome, "上线以后再核对");
    await rm(join(hubHome, "publishing"), { recursive: true });

    await page.goto("/");
    await openBar(page);
    await expect(release(page), "没有文件就不显示").toHaveCount(0);

    const live = (n) => ({ commit: String(n).repeat(40), title: "上线过的 " + n, state: "live", at: at(60 + n), version: "v1." + n });
    const items = [
      { commit: "a".repeat(40), title: "后申请的", state: "queued", at: at(1) },
      { commit, title: "右栏加一块", state: "queued", at: at(3) },
      { commit: "b".repeat(40), title: "正在检查的", state: "checking", at: at(5) },
      { commit: "c".repeat(40), title: "检查没过的", state: "failed", reason, at: at(9) },
      { commit: "e".repeat(40), title: "写了别的状态" + "很长".repeat(300), state: "exploded", at: "?" },
      live(1), live(2), live(3), live(4),
    ];
    await shutBar(page);
    await write(items);
    if (phone) {
      await expect(page.locator("[data-releases-going]")).toHaveText("发布 5");
      await capture(page, "strip");
    }
    await openBar(page);
    const row = (text) => release(page, text), lately = panel(page).locator("[data-released]");
    // 轮着来的算在做，没上线的另列一组。
    await expect(inPanel(page, "doing").locator("[data-release]")).toHaveCount(3);
    await expect(inPanel(page, "held").locator("[data-release]")).toHaveCount(2);
    await expect(row("后申请的")).toContainText("排第 2");
    await expect(row("右栏加一块")).toContainText("排第 1");
    await expect(row("正在检查的")).toContainText("上线检查中");
    await expect(row("正在检查的").getByTitle(/^正在检查的 · bbbbbbbbb/)).toBeVisible();
    await expect(row("写了别的状态")).toContainText("状态不明");
    const failed = inPanel(page, "held").locator("[role=listitem]:has([data-release-why])"), why = failed.locator("[data-release-why]");
    await expect(why).toHaveText(reason);
    const cut = () => why.evaluate((el) => el.scrollHeight - el.clientHeight);
    expect(await cut(), "长的先露几行").toBeGreaterThan(20);
    await failed.getByRole("button", { name: "看全文" }).click();
    expect(await cut(), "全文都露出来").toBeLessThanOrEqual(1);
    await capture(page, "why");
    await failed.getByRole("button", { name: "收起" }).click();
    const fold = lately.getByRole("button", { name: /^最近上线/ });
    await expect(fold).toHaveAttribute("aria-expanded", "false");
    await expect(row("上线过的 1")).toHaveCount(0);
    await fold.click();
    await expect(lately.locator("[data-release=live]"), "只列最近三条").toHaveCount(3);
    await expect(row("后申请的").getByRole("link"), "没有对话在等就不给链接").toHaveCount(0);
    await fits(page);
    await row("后申请的").scrollIntoViewIfNeeded();
    await capture(page, "releases");
    await fold.click();
    await expect(row("上线过的 1")).toHaveCount(0);

    items[2] = { ...items[2], state: "live", version: "v2" };
    items[1] = { ...items[1], state: "held", reason: "提交里有不该公开的内容" };
    await write(items);
    await expect(row("右栏加一块")).toContainText("扣住了");
    await expect(inPanel(page, "held")).toContainText("提交里有不该公开的内容");
    await expect(row("后申请的")).toContainText("排第 1");
    await expect(row("正在检查的"), "上线了就收进最近上线").toHaveCount(0);
    await page.reload();
    await openBar(page);
    await expect(fold, "平时收着").toHaveAttribute("aria-expanded", "false");
    await row("右栏加一块").getByRole("link").click();
    await expect(page).toHaveURL(new RegExp("/c/" + thread_id));

    await page.goto("/");
    await openBar(page);
    await expect(release(page)).toHaveCount(4);
    await rm(join(hubHome, "publishing", "site.json"));
    await expect(release(page)).toHaveCount(0);
  });

  test("事项页：发布一有结果，等上线的几秒内就接着做；发布里一时没有它不算结果", async ({ page, request, hubHome }) => {
    const { commit, thread_id } = await waitsFor(request, hubHome, "右栏加一块，上线后核对");
    const other = { commit: "b".repeat(40), title: "正在检查的", state: "checking", at: at(5) };
    const mine = (more) => publish(hubHome, [{ commit, title: "右栏加一块", at: at(3), ...more }, other]);
    // 清单里那一行和打开以后「下一步」的第一句，写的是同一句。
    const card = nextStep(page), now = card.locator("[data-slot=card-title]");

    await publish(hubHome, [other]);
    await page.goto("/progress?show=waiting");
    await expect(noteOf(inGroup(page, "wait").first())).toHaveText("改好了，等着上线，发布里没有它的记录");
    await openItem(page, "右栏加一块，上线后核对", { view: "going", state: "wait" });
    await expect(now, "发布里没有它就不说它在排队").toHaveText("改好了，等着上线，发布里没有它的记录");
    await expect(card.getByRole("link", { name: "看发布", exact: true })).toHaveCount(0);
    await page.waitForTimeout(5000); // 比看一次发布的间隔长
    await expect(now, "也不为这个来问他").toHaveText("改好了，等着上线，发布里没有它的记录");
    await mine({ state: "queued" });
    await expect(now).toHaveText("排队上线，排第 1，等前面 1 项检查完");
    await mine({ state: "failed", reason });
    const went = async () => (await (await request.get("/api/v1/waits?thread=" + thread_id)).json()).waits.map((w) => w.state);
    await expect.poll(went, { message: "不等到下一分钟", timeout: 15_000 }).toEqual(["met"]);
    await page.goto("/progress?show=waiting");
    await expect(page.getByText("没有在做的", { exact: true })).toBeVisible();
    await expect(inGroup(page, "wait")).toHaveCount(0);
    await page.goto("/c/" + thread_id);
    await capture(page, "went-on");
  });

  test("事项页：等上线的写明排第几、在检查、没过为什么、已上线，点得到总台的发布", async ({ page, request, hubHome }) => {
    const { commit } = await waitsFor(request, hubHome, "右栏加一块，上线后核对");
    // 有结果就提前查的那一下先压住，好把每一步写着什么看清；提前查见上一条。
    const db = openFixtureDatabase(join(hubHome, "alex.db"));
    db.exec("CREATE TRIGGER later BEFORE UPDATE OF next_run_at ON triggers BEGIN SELECT RAISE(IGNORE); END");
    db.close();
    const others = [
      { commit: "b".repeat(40), title: "正在检查的", state: "checking", at: at(5) },
      ...Array.from({ length: 3 }, (_, i) => ({ commit: String(i + 1).repeat(40), title: "上线过的 " + i, state: "live", at: at(60 + i), version: "v1." + i })),
    ];
    const mine = (more) => publish(hubHome, [{ commit, title: "右栏加一块", at: at(3), ...more }, ...others]);
    const card = nextStep(page), now = card.locator("[data-slot=card-title]"), see = card.getByRole("link", { name: "看发布", exact: true });

    await publish(hubHome, others);
    await openItem(page, "右栏加一块，上线后核对", { view: "going", state: "wait" });
    await expect(now, "发布里没有它就不说它在排队").toHaveText("改好了，等着上线，发布里没有它的记录");
    await expect(see).toHaveCount(0);
    await mine({ state: "queued" });
    await expect(now).toHaveText("排队上线，排第 1，等前面 1 项检查完");
    for (const colorScheme of ["light", "dark"]) {
      await page.emulateMedia({ colorScheme });
      await expect(see).toBeVisible();
      expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(0);
      expect(await now.evaluate((el) => el.scrollHeight - el.clientHeight + Math.max(0, el.scrollWidth - el.clientWidth)), "这一句看得全").toBeLessThanOrEqual(1);
      await capture(page, "stage-" + colorScheme);
    }
    await mine({ state: "checking" });
    await expect(now).toHaveText("正在检查，过了就上线");
    await mine({ state: "held", reason: "等待复核" });
    await expect(now).toHaveText("发布扣住了：等待复核");
    await mine({ state: "unexpected" });
    await expect(now).toHaveText("在发布里，状态不明");
    await mine({ state: "failed", reason });
    await expect(now).toHaveText("没过检查：定向检查没过");
    await expect(card.locator("[data-stage-why]")).toContainText("home.spec.js:1 等不到右栏");
    await capture(page, "stage-failed");

    await see.click();
    await expect(page).toHaveURL("/");
    const failed = release(page).and(page.locator("[data-release=failed]"));
    await expect(failed).toBeInViewport();
    await expect(failed).toContainText("右栏加一块");
    await expect(panel(page).getByRole("list", { name: "没上线的" })).toContainText("home.spec.js:1 等不到右栏");
    await expect(inPanel(page, "doing").locator("[data-release]").filter({ hasText: "右栏加一块" }), "已经没过的不再列成在做或排队").toHaveCount(0);
    await capture(page, "stage-release");
    await shutBar(page);

    await mine({ state: "live", version: "v2" });
    await page.goto("/progress?show=waiting");
    await expect(noteOf(inGroup(page, "wait").first())).toHaveText("已上线，Alex 查到后接着做");
    await openItem(page, "右栏加一块，上线后核对", { view: "going", state: "wait" });
    await expect(now).toHaveText("已上线，Alex 查到后接着做");
  });

  test("事项页：不走发布的写明等哪个分支、谁来合", async ({ page, request, hubHome }) => {
    await waitsFor(request, hubHome, "右栏加一块，合进去后核对", "main");
    await page.goto("/progress?show=waiting");
    await expect(noteOf(inGroup(page, "wait").first())).toHaveText("改好了，等它进 main，由你或别的任务合入");
    await openItem(page, "右栏加一块，合进去后核对", { view: "going", state: "wait" });
    const card = nextStep(page);
    await expect(card.locator("[data-slot=card-title]")).toHaveText("改好了，等它进 main，由你或别的任务合入");
    await expect(card.getByRole("link", { name: "看发布" })).toHaveCount(0);
    await capture(page, "stage-branch");
  });

  test("两个项目各写各的：各排各的队，写明是谁的，项目页只列自己的", async ({ page, request, hubHome }) => {
    const headers = { "X-Alex-Web": "1" };
    const [node] = (await (await request.get("/api/v1/nodes")).json()).nodes;
    const shop = join(hubHome, "shop");
    execFileSync("git", ["init", "-q", shop]);
    execFileSync("git", ["-C", shop, "remote", "add", "origin", "https://example.org/me/shop.git"]);
    await request.post("/api/v1/projects/map", { headers, data: { Action: "scan", Nodes: [node.ID] } });
    expect((await request.post("/api/v1/projects", { headers, data: { name: "小店", description: "", mission_ids: [], folders: [{ node_id: node.ID, path: shop }] } })).ok()).toBe(true);
    const [{ id }] = await (await request.get("/api/v1/projects", { headers })).json();
    await publish(hubHome, [
      { commit: "a".repeat(40), title: "修结算页", state: "queued", at: at(1) },
      { commit: "b".repeat(40), title: "换首页图", state: "failed", reason: "用例红了", at: at(9) },
    ], "shop-tool", "example.org/me/shop");
    await publish(hubHome, [
      { commit: "c".repeat(40), title: "加夜班表", state: "queued", at: at(2) },
      { commit: "d".repeat(40), title: "改排班", state: "checking", at: at(3) },
    ], "rota");

    await page.goto("/");
    if (width < 768) await expect(page.locator("[data-releases-going]")).toHaveText("发布 4");
    await openBar(page);
    const row = (text) => release(page, text);
    await expect(row("修结算页")).toContainText("小店 · 排第 1");
    await expect(row("修结算页"), "别的项目在检查，不耽误它").not.toContainText("等前面");
    await expect(row("加夜班表")).toContainText("rota · 排第 1");
    await row("修结算页").scrollIntoViewIfNeeded();
    await capture(page, "two-boards");

    await page.goto("/projects/" + id);
    await page.getByRole("tab", { name: "发布" }).click();
    const mine = page.locator("main").getByRole("region", { name: "发布" });
    await expect(mine.locator("[data-release]")).toHaveCount(2);
    await expect(mine).toContainText("用例红了");
    await mine.getByRole("button", { name: "换首页图" }).click();
    await expect(page.getByRole("dialog", { name: "发布详情" })).toContainText("用例红了");
    await page.keyboard.press("Escape");
    await expect(page.getByRole("dialog")).toHaveCount(0);
    expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(0);
    await capture(page, "project");
  });
});

test.describe("紧凑桌面", () => {
  test.use({ entry: "domain", viewport: { width: 1066, height: 768 }, colorScheme: "dark" });
  test("英文深色发布队列显示顺序、检查、扣住和未知状态", async ({ page, request, hubHome }) => {
    await useEnglish(request);
    await publish(hubHome, ["checking", "queued", "held", "unexpected"].map((state, i) => ({
      commit: String(i + 1).repeat(40), title: "Build " + i, state, at: at(10 - i),
    })));
    await page.goto("/");
    await openBar(page);
    for (const [i, label] of ["Checking", "No. 1 in line", "On hold", "Status unknown"].entries()) {
      await expect(release(page, "Build " + i)).toContainText(label);
    }
    await fits(page);
    await capture(page, "queue-en-dark");
  });
});
