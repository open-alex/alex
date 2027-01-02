import { test, expect, capture, settledPanel } from "./fixture.js";
import { count, here, inPanel, matter, openBar, panel, tally, tooSmall, unfoldHere, openMade } from "./home.js";
import { openItem, part } from "./items.js";
import { publish } from "./publishing.js";

test.use({ entry: "domain", sealed: true });
const button = (area, name) => area.getByRole("button", { name, exact: true });

async function busy(page, hubHome) {
  const at = n => new Date(new Date().setHours(23, 38 - n, 0, 0)).toISOString();
  const rows = (state, count, titles, details) => Array.from({ length: count }, (_, i) =>
    matter(state + i, state, titles[i % titles.length], { detail: details[i % details.length], input: "input-" + i, since: at(i + (state === "delivered" ? 10 : 1)), released: state === "delivered" }));
  const desk = [
    ...rows("failed", 1, ["补齐退款凭证"], ["还缺两笔跨月订单的银行回单"]),
    ...rows("replied", 9, ["查一下", "再核对一次", "整理一下"], [
      "华东仓少了两箱，签收单和入库单的数量对不上。", "周五下午可以发货，承运人已确认。", "三家报价里，第二家含税总价最低。"]),
    ...rows("delivered", 37, ["修复导出", "更新明细", "核对库存"], [
      "订单导出已按本地时区显示，跨日订单也能查到。", "退款明细已补上手续费和实际到账金额。", "仓库盘点表已更新，重复的货号已合并。"]),
  ];
  // Keep the large fixture deterministic. Real Hub writes and refusals are in results.spec.
  const settled = [];
  await page.route("**/api/v1/threads/thr_*", async route => {
    const req = route.request();
    if (req.method() !== "PATCH") return route.fallback();
    const index = desk.findIndex(item => req.url().endsWith("/" + item.thread_id));
    settled.push({ ...req.postDataJSON(), of: desk[index].id });
    desk.splice(index, 1);
    await route.fulfill({ json: {} });
  });
  await page.route("**/api/v1/progress", async route => {
    const data = await (await route.fetch()).json();
    await route.fulfill({ json: { ...data, desk, workspaces: desk.slice(0, 2) } });
  });
  await publish(hubHome, [
    { title: "付款凭证可以按客户和结算月份批量下载", state: "queued", at: at(1) },
    ...["库存同步支持多仓核对，保留每次盘点的差异记录", "多仓库存统一核对，补齐差异记录", "库存同步增加分仓盘点记录"].map((title, i) =>
      ({ title, group: "inventory", version: "3.0.2852", state: "live", commit: String(i + 1).repeat(40), at: at(i + 5) })),
  ]);
  return settled;
}

for (const width of [1440, 390]) test.describe("要你处理 " + width, () => {
  const phone = width === 390;
  test.use({ viewport: { width, height: 900 }, hasTouch: phone, isMobile: phone });
  test("几组按先后列，长的先露几件，点开一件就地办掉，同一版本重报只列最新一次", async ({ page, hubHome }) => {
    const settled = await busy(page, hubHome);
    await page.goto("/");
    await expect(count(page, "needs")).toHaveCount(0);
    await openBar(page);
    if (!phone) await expect(page.getByRole("heading", { name: "没有要你处理的", exact: true }), "没做完的、有结果的都不说成要他处理").toBeVisible();
    const list = panel(page), review = inPanel(page, "review"), rows = review.locator("[data-item]");
    await expect(list.locator("[data-release=queued]")).toBeVisible();
    for (const colorScheme of ["dark", "light"]) {
      await page.emulateMedia({ colorScheme });
      await expect(page.locator("html")).toHaveAttribute("data-theme", colorScheme);
      await settledPanel(list, { parentDialog: phone });
      await capture(page, "now-" + width + "-" + colorScheme);
    }
    expect(await list.locator("[data-item-group]").evaluateAll(all => all.map(el => [el.dataset.itemGroup, el.querySelector("[data-count]").textContent].join(" "))))
      .toEqual(["stuck 1", "doing 1", "review 46"]);
    await expect(rows, "有结果的先收着").toHaveCount(0);
    await expect(list.locator("[data-nothing]")).toHaveCount(0);
    await expect(here(page, "补齐退款凭证").locator("[data-next]"), "最前面那件开着").toContainText("还缺两笔跨月订单的银行回单");
    await expect(list.locator("[data-next]")).toHaveCount(1);
    await expect(inPanel(page, "doing").locator("[data-release=queued]")).toContainText("排第 1");
    await openMade(page);
    await expect(rows).toHaveCount(5);
    await expect(rows.first()).toContainText("查一下");
    await expect(rows.first()).toContainText("华东仓少了两箱");
    if (!phone) {
      await expect(rows.last()).toBeInViewport({ ratio: 1 });
      await expect(list.locator("[data-workspaces]")).toBeInViewport({ ratio: 1 });
    } else {
      expect(await tooSmall(list), "手指点得准").toEqual([]);
    }

    await button(review, "另外 41 件").click();
    await expect(rows).toHaveCount(46);
    await button(review, "收起").click();
    await expect(rows).toHaveCount(5);

    const recent = list.locator("[data-released]"), live = recent.locator("[data-release=live]"), fold = recent.getByRole("button", { name: /^最近上线/ });
    await expect(fold).toHaveText(/最近上线3.0.2852 · \d+:\d+/);
    await expect(live).toHaveCount(0);
    await fold.click();
    await expect(live).toHaveCount(1);
    await expect(live).toContainText("库存同步支持多仓核对");
    await fold.click();

    // 不用先点开，行尾就有一个去原对话的。点开以后也写着「打开对话」，去的是同一处。
    const way = here(page, "华东仓少了两箱").first().getByRole("link", { name: /^打开「.*」的对话$/ });
    await expect(way).toHaveAttribute("href", /^\/c\/thr_/);
    await expect((await unfoldHere(page, "华东仓少了两箱")).getByRole("link", { name: "打开对话", exact: true })).toHaveAttribute("href", await way.getAttribute("href"));
    // 办掉看着的这一件，送去的就是屏幕上那一版。它走了，后面的不自己打开。
    const first = await unfoldHere(page, "查一下");
    await expect(list.locator("[data-next]"), "点开一件，另一件收起").toHaveCount(1);
    await button(first, "完成").click();
    await expect(review.locator("[data-count]")).toHaveText("45");
    expect(settled).toEqual([{ settle: "complete", input: "input-0", of: "replied0" }]);
    await expect(list.locator("[data-next]")).toHaveCount(0);
    await page.reload();
    await openBar(page);
    await expect(review.locator("[data-count]")).toHaveText("45");
  });
  test("验收说明有很多段时，先写缺什么，都齐了才说能收，核对过的提交在成果下面", async ({ page }) => {
    const verified = Array.from({ length: 7 }, (_, i) => ({ commit: String(i + 1).repeat(40), branch: "release", live: i > 1, version: "3.0.2852" }));
    const missing = ["重启后仍能读到附件", "手机端能打开附件", "失败时写明原因", "撤回后不再保留"];
    const row = (id, title, detail, standards) => matter(id, "delivered", title, { detail, standards, released: true, input: "input-" + id });
    await page.route("**/api/v1/progress", async route => {
      const data = await (await route.fetch()).json();
      await route.fulfill({ json: { ...data, workspaces: [], desk: [
        row("lacking", "附件归档", "附件按月归档，旧链接仍能打开。", { count: 0, total: 4, missing, verified }),
        row("complete", "账单导出", "账单可以按月导出。", { count: 4, total: 4, verified }),
      ] } });
    });
    await page.goto("/");
    await openBar(page);
    const lacking = await unfoldHere(page, "附件归档");
    await expect(lacking).toContainText("还缺 4 条证据");
    await expect(lacking).toContainText(missing.join("；"));
    await settledPanel(panel(page), { parentDialog: phone });
    await capture(page, "now-many-notes-" + width);
    await expect(await unfoldHere(page, "账单导出")).toContainText("标准都有证据");
    await openItem(page, "附件归档", { view: "mine", state: "review" });
    const shown = await part(page, "成果");
    await expect(shown.getByText("Alex 已核对")).toHaveCount(7);
    await expect(shown.getByText(/^\d{12} 已上线 3\.0\.2852$/)).toHaveCount(5);
  });
});

test("手机上什么都没有时，按顶上的「要你处理」也看得到写着没有", async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto("/");
  await button(page.locator(".hm-mtop"), "要你处理").click();
  await page.waitForTimeout(800); // 开了又自己关上的，要过一会儿才知道
  await expect(panel(page).locator("[data-nothing]")).toBeInViewport();
});

test("同组跨版本分开，无分组逐条保留，最近上线支持减少动态效果", async ({ page, hubHome }) => {
  const live = (title, version, n, group) => ({ title, version, group, state: "live", at: new Date(Date.now() - n * 60000).toISOString() });
  await publish(hubHome, [
    live("旧说明", "2", 2, "orders"), live("新说明", "2", 1, "orders"),
    live("前一版", "1", 3, "orders"), live("未分组", "1", 4),
    ...["校正运费", "校正日期"].map(title => ({ title, state: "queued" })),
  ]);
  await page.goto("/");
  await openBar(page);
  await expect(inPanel(page, "doing").locator("[data-release=queued]")).toHaveCount(2);
  await expect(inPanel(page, "doing").locator("[data-count]")).toHaveText("2");
  const recent = panel(page).locator("[data-released]"), fold = recent.getByRole("button");
  await settledPanel(recent);
  const height = () => recent.evaluate(el => el.getBoundingClientRect().height);
  const closed = await height();
  const frames = await recent.evaluate(async el => {
    el.querySelector("button").click();
    const samples = [];
    for (let i = 0; i < 24; i++) {
      await new Promise(resolve => requestAnimationFrame(resolve));
      samples.push(el.getBoundingClientRect().height);
    }
    return samples;
  });
  await settledPanel(recent);
  const open = await height();
  expect(frames.some(n => n > closed && n < open)).toBe(true);
  await expect(recent.locator("[data-release=live] [title]")).toHaveText(["新说明", "前一版", "未分组"]);
  await page.emulateMedia({ reducedMotion: "reduce" });
  await fold.click();
  await expect.poll(height).toBe(closed);
  expect(await recent.evaluate(el => el.getAnimations({ subtree: true }).length)).toBe(0);
});
