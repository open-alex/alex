import { DatabaseSync } from "node:sqlite";
import { join } from "node:path";
import { test, expect, capture, bar, searchBox } from "./fixture.js";
import { showAll, act, arrange, inGroup, openTree, seek, still } from "./sidebar.js";

// Two months of conversations, the way the owner opens them: signed in, through the domain.
test.use({ entry: "domain", volume: true });

const button = (p, name) => p.getByRole("button", { name, exact: true });
const rows = (page) => page.locator("#hm-threads [data-thread]");
const row = (page, title) => rows(page).filter({ hasText: title });
const total = (page) => page.locator("[data-thread-total]");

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

/** 更早的都取来，每一组里先放着的也都摊开。 */
async function toTheEnd(page) {
  await expect(async () => {
    for (const more of [page.locator("[data-thread-more]"), page.locator('#hm-threads [data-node$="+"]')])
      if (await more.count()) await more.first().click({ timeout: 1000 });
    await expect(page.locator('[data-thread-more], #hm-threads [data-node$="+"]')).toHaveCount(0, { timeout: 300 });
  }).toPass({ timeout: 20_000 });
}

for (const width of [390, 1066, 1440])
  it(width + "px 三百条对话都在：数字是总数，拉到底能打开两个月前那条，新来一条也不会漏掉别的", async ({ page, request, titles }) => {
    it.setTimeout(60_000); // it goes through all of them twice
    await page.setViewportSize({ width, height: 900 });
    await page.goto("/c");
    await openTree(page);
    await showAll(page);
    await expect(total(page)).toHaveText("300");
    await capture(page, "list-" + width);
    await toTheEnd(page);
    await expect(rows(page)).toHaveCount(300);
    // One more on top moves every page down by one. Nothing may slip through between two of them.
    await request.post("/api/v1/chat/send", { data: { prompt: "新来的一条", harness: "fake" } });
    await expect(total(page)).toHaveText("301");
    await toTheEnd(page);
    await expect(rows(page)).toHaveCount(301);
    await capture(page, "list-end-" + width);
    await row(page, titles(299)).click();
    await expect(page).toHaveURL("/c/thr_volume_299");
    await expect(page.locator("[data-turn-answer]").first()).toBeVisible();
  });

it("搜标题和按设备筛选在全部对话里找，不只在已经取到的里面找", async ({ page, titles }) => {
  await page.goto("/c");
  await expect(total(page)).toHaveText("300");
  await seek(page, titles(299));
  await expect(rows(page)).toHaveCount(1);
  await expect(total(page)).toHaveText("1");
  await capture(page, "search-title");
  await button(page, "清除搜索").click();
  await expect(total(page)).toHaveText("300");
  await arrange(page, "旧笔记本");
  // Three wait on it, and of the others every seventh ran there.
  const there = Array.from({ length: 300 }, (_, i) => i).filter((i) => [4, 9, 14].includes(i) || i % 7 === 0).length;
  await expect(total(page)).toHaveText(String(there));
  await toTheEnd(page);
  await expect(rows(page)).toHaveCount(there);
  await capture(page, "one-device");
  await seek(page, "没有这样的标题");
  await expect(page.getByRole("tree", { name: "对话" })).toContainText("没有匹配的对话");
  await expect(total(page)).toHaveText("0");
  // 只看哪台写在外面，点一下就都回来。
  await button(page, "清除搜索").click();
  await button(page, "不再只看「旧笔记本」").click();
  await expect(total(page)).toHaveText("300");
});

for (const width of [390, 1440])
  it(width + "px 从首页切到全部能打开昨晚的一条", async ({ page, titles }) => {
    await page.setViewportSize({ width, height: 900 });
    // A slow way there. What home has read already is on the list at once.
    let arrive;
    const slow = new Promise((done) => (arrive = done));
    await page.route(/\/api\/v1\/threads\?/, async (route) => { await slow; await route.continue(); });
    await page.goto("/");
    await expect(page.locator('main a[href^="/c/"]').first()).toBeVisible();
    // On the phone the list is a drawer over the page. On the desktop it stands in the side column, and what is more than a few is folded.
    if (width === 390) await bar(page).getByRole("button", { name: "对话", exact: true }).click();
    await showAll(page);
    if (width !== 390) await page.locator('#hm-threads [data-node$="+"]').first().click();
    await expect(row(page, titles(16))).toBeVisible();
    await expect(page.locator("[data-thread-more]")).toHaveCount(0);
    arrive();
    await expect(page.locator("[data-thread-more]")).toHaveText("更早的 100 条");
    await expect(total(page)).toHaveText("300");
    // A new one can still be begun from here.
    await expect(button(page, "新建对话")).toBeInViewport();
    await still(page);
    await capture(page, "two-clicks-" + width);
    await row(page, titles(16)).click();
    await expect(page).toHaveURL("/c/thr_volume_16");
    await expect(page.locator("[data-turn-answer]").first()).toBeVisible();
  });

it("分组的箭头和实际一致；按时间看分到昨天、最近 7 天和各月", async ({ page }) => {
  await page.goto("/c");
  await showAll(page);
  await arrange(page, "按状态");
  await toTheEnd(page);
  const ended = inGroup(page, "s:replied"), head = page.locator('[data-node="s:replied"]');
  await expect(head).toHaveAttribute("aria-expanded", "true");
  const others = await rows(page).count() - await ended.locator("[data-thread]").count();
  await expect(head.locator(".ws-count")).toHaveText(String(300 - others));
  await head.click();
  await expect(head).toHaveAttribute("aria-expanded", "false");
  await expect(ended.locator("[data-thread]")).toHaveCount(0);
  await head.click();
  await expect(ended.locator("[data-thread]").first()).toBeVisible();
  await arrange(page, "按时间");
  await toTheEnd(page);
  // A month of another year says which year.
  const month = (days) => {
    const day = new Date(Date.now() - days * 86_400_000);
    return day.toLocaleDateString("zh-CN", { month: "long", year: day.getFullYear() === new Date().getFullYear() ? undefined : "numeric" });
  };
  const heads = await page.locator('#hm-threads [data-node^="w:"]').evaluateAll((all) => all.map((el) => el.querySelector(".n").textContent + " " + el.querySelector(".ws-count").textContent));
  expect(heads.map((h) => h.replace(/ \d+$/, ""))).toEqual(expect.arrayContaining(["最近 7 天", month(30)]));
  expect(heads.some((h) => h.startsWith("更早"))).toBe(false);
  expect(heads.map((h) => Number(h.match(/\d+$/)[0])).reduce((a, b) => a + b)).toBe(300);
  await capture(page, "timeline");
});

it("改名后刷新仍在，搜索用新名字能找到；归档后数字减一，取回后恢复", async ({ page, titles }) => {
  await page.goto("/c");
  await showAll(page);
  await expect(total(page)).toHaveText("300");
  const old = titles(5), name = "青石板路线图";
  await act(page, row(page, old), "改名…");
  const field = page.getByLabel("对话名字");
  await expect(field).toBeFocused();
  await expect(field).toHaveValue(old);
  await capture(page, "rename");
  await field.fill(name);
  await field.press("Enter");
  await expect(row(page, name)).toBeVisible();
  await page.reload();
  await showAll(page);
  await expect(row(page, name)).toBeVisible();
  await expect(row(page, old)).toHaveCount(0);
  await page.keyboard.press("Control+k");
  await searchBox(page).fill(name);
  await page.locator("[data-search-chat]").filter({ hasText: name }).getByRole("option").first().click();
  await expect(page).toHaveURL(/\/c\/thr_volume_5(\?|$)/);
  await expect(page.locator("h1").filter({ hasText: name })).toBeVisible();

  await act(page, row(page, name), "归档");
  await expect(total(page)).toHaveText("299");
  await expect(row(page, name)).toHaveCount(0);
  await arrange(page, "已归档");
  await expect(total(page)).toHaveText("1");
  await expect(row(page, name)).toBeVisible();
  await capture(page, "archived");
  await act(page, row(page, name), "取回");
  await expect(page.getByRole("tree", { name: "对话" })).toContainText("没有归档的对话");
  await button(page, "不再只看「已归档」").click();
  await expect(total(page)).toHaveText("300");
  await expect(row(page, name)).toBeVisible();

  // Speaking in it brings it back too, and so does taking it back at once.
  await act(page, row(page, name), "归档");
  await expect(total(page)).toHaveText("299");
  await page.locator(".toast").getByRole("button", { name: "撤回" }).click();
  await expect(total(page)).toHaveText("300");
  await act(page, row(page, name), "归档");
  await expect(total(page)).toHaveText("299");
  await expect(page, "归档了正开着的，就离开它").not.toHaveURL(/thr_volume_5/);
  await page.goto("/c/thr_volume_5");
  await expect(page.locator("[data-archived]")).toBeVisible();
  await page.locator("main .composer-editor [role=textbox]:visible").fill("接着做");
  await button(page, "发送消息").click();
  await expect(page.locator("[data-archived]"), "接着说就回来了").toHaveCount(0);
  await showAll(page);
  await expect(total(page)).toHaveText("300");
});

it("还在做的和等批准的不能归档，说明原因", async ({ page, request, titles }) => {
  await page.goto("/c");
  await showAll(page);
  const refuse = async (title, why) => {
    await act(page, row(page, title), "归档");
    await expect(page.getByRole("menu").getByRole("alert")).toContainText(why);
    await expect(row(page, title)).toBeVisible();
    await page.keyboard.press("Escape");
    await expect(page.getByRole("menu")).toHaveCount(0);
  };
  await refuse(titles(4), "在等你");
  await capture(page, "archive-refused");
  await request.post("/api/v1/chat/send", { data: { prompt: "慢慢核对 [FAKE:SLOW]", harness: "fake" } });
  await expect(row(page, "慢慢核对")).toBeVisible();
  await refuse("慢慢核对", "还在做");
});

it("提醒已处理也保留失败结果，只有明确完成的进已完成", async ({ page, titles }) => {
  await page.route("**/api/v1/progress", async (route) => {
    const res = await route.fetch(), body = await res.json();
    body.owner.push({ thread_id: "thr_volume_3", title: titles(3), phase: "failed", detail: "上游没有响应，可以重试", since: new Date().toISOString() });
    body.done.push({ thread_id: "thr_volume_10", mission_id: "mis_made_up", title: titles(10), phase: "done", detail: "已推到主干", verified: true, since: new Date().toISOString() });
    await route.fulfill({ response: res, json: body });
  });
  await page.goto("/c");
  await showAll(page);
  await arrange(page, "按状态");
  await toTheEnd(page);
  const at = (state, i) => inGroup(page, "s:" + state).locator(`[data-thread="thr_volume_${i}"]`);
  await expect(at("failed", 3)).toHaveAttribute("title", /上游没有响应，可以重试/);
  await expect(at("failed", 12)).toHaveAttribute("title", /没做完/);
  await expect(at("unknown", 6)).toBeVisible();
  await expect(inGroup(page, "s:done").locator("[data-thread]")).toHaveCount(1);
  await expect(at("done", 10)).toHaveAttribute("title", /已推到主干/);
  expect(await rows(page).evaluateAll((all) => all.filter((el) => /执行失败|已核验交付/.test(el.textContent + el.title)).length)).toBe(0);
  await capture(page, "same-lanes");
});
