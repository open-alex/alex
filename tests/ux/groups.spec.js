import { test, expect, capture } from "./fixture.js";
import { group } from "./groups.js";
import { enter, mine, openBar } from "./home.js";
import { showAll, act, arrange, openTree, seek, tree } from "./sidebar.js";
import { inGroup } from "./items.js";

const waiting = async (request) => (await (await request.get("/api/v1/progress")).json()).owner.filter((it) => it.group_ask);
const fits = async (page) =>
  expect(await page.locator("main").evaluate((el) => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(1);

for (const width of [390, 1440]) {
  test(width + "px 没把握的草稿不进群，在“等你”里照着发、改了再发、不回", async ({ page, request }) => {
    test.setTimeout(60_000);
    const g = await group(request);
    try {
      await g.asks("这个找谁 [FAKE:SAY:秦悠住院了，先找林岚]");
      await expect.poll(async () => (await waiting(request)).length, { timeout: 20_000 }).toBe(1);
      await expect.poll(() => g.said.join()).toContain("请本人看一下");
      expect(g.said.join()).not.toContain("住院");

      await page.setViewportSize({ width, height: 844 });
      await page.goto("/");
      await openBar(page);
      const row = page.locator("[data-owner-card] [data-group-ask]");
      await expect(row).toContainText("发布值班");
      await expect(row).toContainText("这个找谁");
      await expect(row).toContainText("个人的事");
      await expect(row.locator("[data-draft]")).toHaveText("秦悠住院了，先找林岚");
      await capture(page, "unsure-home");
      await fits(page);
      await page.goto("/progress?show=owner");
      const card = page.locator("[data-next] [data-group-ask]"), listed = inGroup(page, "you");
      await expect(listed).toHaveCount(1);
      await listed.getByRole("button").click();
      await expect(card).toBeVisible();
      await capture(page, "unsure-progress");
      await fits(page);

      // 写了一半关掉，再打开还在，刷新也在。
      await card.getByRole("button", { name: "改了再发" }).click();
      const words = page.getByLabel("发到群里的话");
      await expect(words).toHaveValue("秦悠住院了，先找林岚");
      await words.fill("先找林岚");
      await page.getByRole("button", { name: "返回" }).click();
      await page.reload();
      await card.getByRole("button", { name: "改了再发" }).click();
      await expect(words).toHaveValue("先找林岚");
      await expect(words).toBeInViewport();
      await expect(page.getByRole("dialog")).toHaveCSS("opacity", "1");
      await capture(page, "unsure-dialog");
      await page.getByRole("button", { name: "发到群里" }).click();
      await expect(page.getByText("已发到「发布值班」")).toBeVisible();
      await expect(card).toHaveCount(0);
      expect(g.said.filter((raw) => raw.includes("先找林岚"))).toHaveLength(1);
      expect(g.said.join()).not.toContain("住院");

      await g.asks("他什么时候回来 [FAKE:SAY:住院的人下周回来]");
      await page.goto("/missions");
      await listed.filter({ hasText: "他什么时候回来" }).getByRole("button").click({ timeout: 20_000 });
      await expect(card).toContainText("他什么时候回来");
      await card.getByRole("button", { name: "照这个发" }).click();
      await expect(card).toHaveCount(0);
      expect(g.said.filter((raw) => raw.includes("住院的人下周回来"))).toHaveLength(1);

      await g.asks("还有谁 [FAKE:SAY:还有一位也住院了]");
      await page.goto("/missions");
      await listed.filter({ hasText: "还有谁" }).getByRole("button").click({ timeout: 20_000 });
      await expect(card).toContainText("还有谁");
      const before = g.said.length;
      await card.getByRole("button", { name: "不回" }).click();
      await expect(card).toHaveCount(0);
      await page.goto("/missions");
      await expect(page.getByRole("tab", { name: /^要你处理/ })).toBeVisible();
      await expect(page.getByText(/没有要你处理的|还没有事项/)).toBeVisible();
      await expect(listed).toHaveCount(0);
      expect(g.said).toHaveLength(before);
    } finally {
      g.close();
    }
  });
}

// 替身执行器登录用的是 owner@example.com。
test("回答里带着他登录用的邮箱就不进群，草稿里也没有；别人的邮箱照发", async ({ page, request }) => {
  test.setTimeout(60_000);
  const g = await group(request);
  try {
    await g.asks("找谁 [FAKE:SAY:写给 support@example.com]");
    await expect.poll(() => g.said.join(), { timeout: 20_000 }).toContain("写给 support@example.com");
    const before = g.said.length;
    await g.asks("他的邮箱是什么 [FAKE:SAY:写给 Owner@Example.com 就行]");
    await expect.poll(() => g.said.slice(before).join(), { timeout: 20_000 }).toContain("请本人看一下");
    expect(g.said.join().toLowerCase()).not.toContain("owner@example.com");
    for (const width of [390, 1440]) {
      await page.setViewportSize({ width, height: 844 });
      await page.goto("/");
      await openBar(page);
      const row = page.locator("[data-owner-card] [data-group-ask]");
      await expect(row).toContainText("里面可能带出你登录用的邮箱");
      await expect(row.locator("[data-draft]")).toHaveText("写给 〔邮箱〕 就行");
      await capture(page, "login-" + width);
      await fits(page);
    }
  } finally {
    g.close();
  }
});

test("没答上的在“等你”里写着原因，再试一次就答到群里", async ({ page, request }) => {
  test.setTimeout(60_000);
  const g = await group(request);
  try {
    await g.asks("发到哪一步了 [FAKE:FAIL:auth_invalid:0:本机没有登录]");
    await expect.poll(() => g.said.join(), { timeout: 20_000 }).toContain("现在答不了");
    expect(g.said.join()).not.toContain("没有登录");
    await page.goto("/progress?show=owner");
    const card = page.locator("[data-next] [data-group-ask]");
    await expect(card).toContainText("没答上");
    await expect(card).toContainText("本机没有登录");
    await expect(card.getByRole("button", { name: "照这个发" })).toHaveCount(0);
    await capture(page, "failed");
    const before = await card.getAttribute("data-row");
    await card.getByRole("button", { name: "再试一次" }).click();
    await expect.poll(() => g.said.filter((raw) => raw.includes("现在答不了")).length, { timeout: 20_000 }).toBe(2);
    await expect(page.locator(`[data-next] [data-group-ask]:not([data-row="${before}"])`), "又没答上，重新列出来").toBeVisible({ timeout: 15_000 });
    await expect(card, "刚办的那条写完就收走").toHaveCount(1);
    await card.getByRole("button", { name: "我来回" }).click();
    await page.getByLabel("发到群里的话").fill("发到第二批了");
    await page.getByRole("button", { name: "发到群里" }).click();
    await expect(card).toHaveCount(0);
    expect(g.said.filter((raw) => raw.includes("发到第二批了"))).toHaveLength(1);
  } finally {
    g.close();
  }
});

test("群里问了二十句，首页的话还接得上自己的对话，列表里也不混在一起", async ({ page, request }) => {
  test.setTimeout(120_000);
  const g = await group(request, { open: ["oc_ops", "oc_kept"], hears: { "网关迁移接着做": ["say", "网关迁到新机器"] } });
  const say = async (text) => {
    await page.goto("/");
    await page.locator("main textarea:visible").fill(text);
    await page.getByRole("button", { name: "发送", exact: true }).click();
    await expect(mine(page, text)).toBeVisible({ timeout: 15_000 });
  };
  const total = async (groups) => (await (await request.get("/api/v1/threads?groups=" + groups)).json()).total;
  try {
    await say("网关迁到新机器");
    for (let i = 0; i < 20; i++) await g.asks("同事问题" + i, i % 2 ? "oc_ops" : "oc_kept");
    await expect.poll(() => total("only"), { timeout: 60_000 }).toBe(20);
    await expect.poll(() => g.said.filter((raw) => raw.includes("同事问题")).length, { timeout: 60_000 }).toBe(20);

    await say("网关迁移接着做");
    expect(await total("")).toBe(1);
    await enter(page, "网关迁移接着做");
    await expect(page.locator("main")).toContainText("网关迁移接着做");
    await expect(page.locator("main")).toContainText("网关迁到新机器");

    await page.goto("/c");
    await showAll(page);
    const rows = tree(page).locator("[data-thread]");
    await expect(rows).toHaveCount(1);
    await expect(page.locator("[data-thread-total]")).toHaveText("1");
    await capture(page, "own-list");
    for (const width of [1440, 390]) {
      await page.setViewportSize({ width, height: 844 });
      await openTree(page);
      if (!(await page.getByRole("button", { name: "不再只看「群里的」" }).isVisible())) await arrange(page, "群里的");
      await expect(rows).toHaveCount(20); // 筛选后一次列全，不再折成「还有 N 条」
      await expect(tree(page).getByRole("treeitem", { name: /^还有 \d+ 条$/ })).toHaveCount(0);
      await expect(rows.filter({ hasText: "群「发布值班」" })).toHaveCount(10);
      await expect(rows.filter({ hasText: "网关迁到新机器" })).toHaveCount(0);
      expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBe(0);
      await capture(page, "group-list-" + width);
    }
    await page.setViewportSize({ width: 1440, height: 900 });
    // 平时的列表里也搜得到，写着是哪个群。
    await page.reload();
    await showAll(page);
    await expect(rows).toHaveCount(1);
    await seek(page, "同事问题7");
    await expect(rows).toHaveCount(1);
    await expect(rows).toContainText("群「发布值班」");
    await rows.click();
    await expect(page.locator("[data-read-only]")).toContainText("这里只能看");
    await capture(page, "group-found");
  } finally {
    g.close();
  }
});

test("群聊搜索结果可以置顶和取消，仍保留来源", async ({ page, request }) => {
  const g = await group(request);
  try {
    await g.asks("上线前要检查哪些项目");
    await expect.poll(() => g.said.some((raw) => raw.includes("上线前要检查哪些项目"))).toBeTruthy();
    await page.goto("/c");
    await showAll(page);
    await seek(page, "上线前要检查");
    const rows = tree(page).locator("[data-thread]");
    await expect(rows).toHaveCount(1);
    await expect(rows).toContainText("群「发布值班」");
    await act(page, rows, "置顶");
    const pinned = tree(page).getByRole("group", { name: "置顶", exact: true });
    await expect(pinned).toContainText("群「发布值班」");
    await act(page, rows, "取消置顶");
    await expect(pinned).toHaveCount(0);
    await expect(rows).toContainText("群「发布值班」");
  } finally {
    g.close();
  }
});
