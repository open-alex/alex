import { DatabaseSync } from "node:sqlite";
import { join } from "node:path";
import { test, expect, capture, bar, searchBox } from "./fixture.js";

// Two months of conversations, the way the owner opens them: signed in, through the domain.
test.use({ entry: "domain", volume: true });

const button = (p, name) => p.getByRole("button", { name, exact: true });
const rail = (page) => page.locator("[data-thread-rail]:visible");
const rows = (page) => rail(page).locator('a[href^="/c/"]');
const group = (page, state) => rail(page).locator(`[data-thread-state="${state}"]`);

/** Titles as the library has them: thread 0 is the latest, 299 is two months old. */
const library = {
  titles: async ({ hubHome, site: _ }, use) => {
    const db = new DatabaseSync(join(hubHome, "alex.db"), { readOnly: true });
    try {
      await use((i) => db.prepare("SELECT title FROM threads WHERE id=?").get("thr_volume_" + i).title);
    } finally { db.close(); }
  },
};
const it = test.extend(library);

async function toTheEnd(page) {
  await expect(async () => {
    await rail(page).locator("[data-thread-scroll]").evaluate((el) => el.scrollTo(0, el.scrollHeight));
    await expect(rail(page).locator("[data-thread-more]")).toHaveCount(0, { timeout: 100 });
  }).toPass({ timeout: 15_000 });
}

for (const width of [390, 1066, 1440])
  it(width + "px 三百条对话都在：数字是总数，拉到底能打开两个月前那条，新来一条也不会漏掉别的", async ({ page, request, titles }) => {
    it.setTimeout(60_000); // it goes through all of them twice
    await page.setViewportSize({ width, height: 900 });
    await page.goto("/c");
    await expect(rail(page).locator("[data-thread-total]")).toHaveText("300");
    await capture(page, "list-" + width);
    await toTheEnd(page);
    await expect(rows(page)).toHaveCount(300);
    // One more on top moves every page down by one. Nothing may slip through between two of them.
    await request.post("/api/v1/chat/send", { data: { prompt: "新来的一条", harness: "fake" } });
    await expect(rail(page).locator("[data-thread-total]")).toHaveText("301");
    await toTheEnd(page);
    await expect(rows(page)).toHaveCount(301);
    await capture(page, "list-end-" + width);
    await rows(page).filter({ hasText: titles(299) }).click();
    await expect(page).toHaveURL("/c/thr_volume_299");
    await expect(page.locator("[data-turn-answer]").first()).toBeVisible();
  });

it("搜标题和按设备筛选在全部对话里找，不只在已经取到的里面找", async ({ page, titles }) => {
  await page.goto("/c");
  const total = rail(page).locator("[data-thread-total]"), field = page.getByLabel("搜索对话");
  await expect(total).toHaveText("300");
  await field.fill(titles(299));
  await expect(rows(page)).toHaveCount(1);
  await expect(total).toHaveText("1");
  await capture(page, "search-title");
  await button(page, "清除搜索").click();
  await expect(total).toHaveText("300");
  await button(page, "全部设备").click();
  await page.locator("[data-rail-node-menu]").getByText("旧笔记本").click();
  // Three wait on it, and of the others every seventh ran there.
  const there = Array.from({ length: 300 }, (_, i) => i).filter((i) => [4, 9, 14].includes(i) || i % 7 === 0).length;
  await expect(total).toHaveText(String(there));
  await toTheEnd(page);
  await expect(rows(page)).toHaveCount(there);
  await field.fill("没有这样的标题");
  await expect(rail(page)).toContainText("没有匹配的对话");
  await expect(total).toHaveText("0");
});

for (const width of [390, 1440])
  it(width + "px 从首页点两次能打开昨晚的一条", async ({ page, titles }) => {
    await page.setViewportSize({ width, height: 900 });
    // A slow way there. What home has read already is on the list at once.
    let arrive;
    const slow = new Promise((done) => (arrive = done));
    await page.route(/\/api\/v1\/threads\?/, async (route) => { await slow; await route.continue(); });
    await page.goto("/");
    await expect(page.locator('main a[href^="/c/"]').first()).toBeVisible();
    // On the phone the list is a drawer over the page, the same tree as the desktop's side column.
    const phone = width === 390, drawer = page.getByRole("dialog", { name: "对话", exact: true });
    if (phone) await bar(page).getByRole("button", { name: "对话", exact: true }).click();
    else await page.getByRole("link", { name: "对话", exact: true }).filter({ visible: true }).click();
    const row = phone ? drawer.locator('[data-thread="thr_volume_16"]') : rows(page).filter({ hasText: titles(16) });
    await expect(row).toBeVisible();
    const all = phone ? drawer.locator(".hm-earlier") : rail(page).locator("[data-thread-total]");
    await expect(all).toHaveCount(0);
    arrive();
    await expect(all).toHaveText(phone ? "更早的 100 条" : "300");
    // The words for a new one are still at hand.
    await expect(phone ? button(drawer, "新对话") : page.locator("main textarea:visible")).toBeInViewport();
    await capture(page, "two-clicks-" + width);
    await row.click();
    await expect(page).toHaveURL("/c/thr_volume_16");
    await expect(page.locator("[data-turn-answer]").first()).toBeVisible();
  });

it("分组的箭头和实际一致；按时间看分到昨天、最近 7 天和各月", async ({ page }) => {
  await page.goto("/c");
  const ended = group(page, "ended"), head = ended.getByRole("button", { name: /^已结束/ });
  await expect(ended.locator("a").nth(19)).toBeAttached();
  await expect(head).toHaveAttribute("aria-expanded", "true");
  const others = await rail(page).locator("[data-thread-state]:not([data-thread-state=ended]) a").count();
  await expect(head).toContainText(String(300 - others));
  await head.click();
  await expect(head).toHaveAttribute("aria-expanded", "false");
  await expect(ended.locator("a")).toHaveCount(0);
  await head.click();
  await expect(ended.locator("a").first()).toBeVisible();
  await button(page, "按状态").click();
  await button(page, "时间线").click();
  await toTheEnd(page);
  const month = (days) => new Date(Date.now() - days * 86_400_000).toLocaleDateString("zh-CN", { month: "long" });
  const heads = await rail(page).locator("[data-thread-time]").allTextContents();
  expect(heads.map((h) => h.replace(/\d+$/, ""))).toEqual(expect.arrayContaining(["最近 7 天", month(30)]));
  expect(heads.some((h) => h.startsWith("更早"))).toBe(false);
  expect(heads.map((h) => Number(h.match(/\d+$/)[0])).reduce((a, b) => a + b)).toBe(300);
  await capture(page, "timeline");
});

it("改名后刷新仍在，搜索用新名字能找到；归档后数字减一，取回后恢复", async ({ page, titles }) => {
  await page.goto("/c");
  const total = rail(page).locator("[data-thread-total]");
  await expect(total).toHaveText("300");
  const row = (title) => rail(page).locator("[data-thread-row]").filter({ hasText: title });
  const choose = async (title, action) => {
    await row(title).hover();
    await button(row(title), "对话操作").click();
    await button(page.locator("[data-thread-menu]"), action).click();
  };
  const old = titles(5), name = "青石板路线图";
  await choose(old, "改名");
  const field = page.getByLabel("对话名字");
  await expect(field).toBeFocused();
  await expect(field).toHaveValue(old);
  await capture(page, "rename");
  await field.fill(name);
  await field.press("Enter");
  await expect(row(name)).toBeVisible();
  await page.reload();
  await expect(row(name)).toBeVisible();
  await expect(row(old)).toHaveCount(0);
  await page.keyboard.press("Control+k");
  await searchBox(page).fill(name);
  await page.locator("[data-search-chat]").filter({ hasText: name }).getByRole("option").first().click();
  await expect(page).toHaveURL(/\/c\/thr_volume_5(\?|$)/);
  await expect(page.locator("h1").filter({ hasText: name })).toBeVisible();

  await choose(name, "归档");
  await expect(total).toHaveText("299");
  await expect(row(name)).toHaveCount(0);
  await button(page, "按状态").click();
  await button(page, "已归档").click();
  await expect(total).toHaveText("1");
  await expect(row(name)).toBeVisible();
  await capture(page, "archived");
  await choose(name, "取回");
  await expect(rail(page)).toContainText("没有归档的对话");
  await button(page, "已归档").click();
  await button(page, "按状态").click();
  await expect(total).toHaveText("300");
  await expect(row(name)).toBeVisible();

  // Speaking in it brings it back too.
  await choose(name, "归档");
  await expect(total).toHaveText("299");
  await page.locator("main textarea:visible").fill("接着做");
  await button(page, "发送消息").click();
  await expect(total).toHaveText("300");
});

it("还在做的和等批准的不能归档，说明原因", async ({ page, request, titles }) => {
  await page.goto("/c");
  const row = (title) => rail(page).locator("[data-thread-row]").filter({ hasText: title });
  const refuse = async (title, why) => {
    await row(title).hover();
    await button(row(title), "对话操作").click();
    await button(page.locator("[data-thread-menu]"), "归档").click();
    await expect(rail(page).getByRole("alert")).toContainText(why);
    await expect(row(title)).toBeVisible();
  };
  await refuse(titles(4), "在等你");
  await capture(page, "archive-refused");
  await request.post("/api/v1/chat/send", { data: { prompt: "慢慢核对 [FAKE:SLOW]", harness: "fake" } });
  await expect(row("慢慢核对")).toBeVisible();
  await refuse("慢慢核对", "还在做");
});

it("归类只听服务端的：没做完的在「等你」，处理过的在「已结束」，「已中断」只有结果不明的", async ({ page, titles }) => {
  await page.route("**/api/v1/progress", async (route) => {
    const res = await route.fetch(), body = await res.json();
    body.owner.push({ thread_id: "thr_volume_3", title: titles(3), phase: "failed", detail: "上游没有响应，可以重试", since: new Date().toISOString() });
    body.done.push({ thread_id: "thr_volume_10", mission_id: "mis_made_up", title: titles(10), phase: "done", detail: "已推到主干", verified: true, since: new Date().toISOString() });
    await route.fulfill({ response: res, json: body });
  });
  await page.goto("/c");
  const row = (state, i) => group(page, state).locator(`a[href="/c/thr_volume_${i}"]`);
  await expect(row("owner", 3)).toContainText("上游没有响应，可以重试");
  await expect(row("ended", 12)).toContainText("没做完");
  await expect(row("interrupted", 6)).toBeVisible();
  await expect(group(page, "interrupted").locator("a")).toHaveCount(2);
  await expect(row("ended", 10)).toContainText("已推到主干");
  await expect(rail(page)).not.toContainText(/执行失败|已核验交付/);
  await capture(page, "same-lanes");
});
