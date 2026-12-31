import { test, expect, capture, settledPanel } from "./fixture.js";
import { openBar } from "./home.js";
import { publish } from "./publishing.js";

test.use({ entry: "domain", sealed: true });
const button = (area, name) => area.getByRole("button", { name, exact: true });

async function busy(page, hubHome) {
  const at = n => new Date(new Date().setHours(23, 38 - n, 0, 0)).toISOString();
  const rows = (state, count, titles, details) => Array.from({ length: count }, (_, i) => ({
    id: state + i, state, title: titles[i % titles.length], detail: details[i % details.length],
    thread_id: "thread-" + state + i, input: "input-" + i, since: at(i + 1), released: state === "delivered",
  }));
  const home = [
    ...rows("failed", 1, ["补齐退款凭证"], ["还缺两笔跨月订单的银行回单"]),
    ...rows("replied", 9, ["查一下", "再核对一次", "整理一下"], [
      "华东仓少了两箱，签收单和入库单的数量对不上。", "周五下午可以发货，承运人已确认。", "三家报价里，第二家含税总价最低。"]),
    ...rows("delivered", 37, ["修复导出", "更新明细", "核对库存"], [
      "订单导出已按本地时区显示，跨日订单也能查到。", "退款明细已补上手续费和实际到账金额。", "仓库盘点表已更新，重复的货号已合并。"]),
  ];
  // Keep the large fixture deterministic. Real Hub writes and refusals are in results.spec.
  await page.route("**/api/v1/threads/thread-delivered*", async route => {
    const req = route.request();
    const index = home.findIndex(item => req.url().endsWith("/" + item.thread_id));
    expect(req.method()).toBe("PATCH");
    expect(req.postDataJSON()).toEqual({ settle: "complete", input: home[index].input });
    home.splice(index, 1);
    await route.fulfill({ json: {} });
  });
  await page.route("**/api/v1/progress", async route => {
    const data = await (await route.fetch()).json();
    await route.fulfill({ json: { ...data, home, desk: undefined, workspaces: home.slice(0, 2) } });
  });
  await publish(hubHome, [
    { title: "付款凭证可以按客户和结算月份批量下载", state: "queued", at: at(1) },
    ...["库存同步支持多仓核对，保留每次盘点的差异记录", "多仓库存统一核对，补齐差异记录", "库存同步增加分仓盘点记录"].map((title, i) =>
      ({ title, group: "inventory", version: "3.0.2852", state: "live", commit: String(i + 1).repeat(40), at: at(i + 5) })),
  ]);
}

for (const width of [1440, 390]) test.describe("现在 " + width, () => {
  test.use({ viewport: { width, height: 900 }, hasTouch: width === 390, isMobile: width === 390 });
  test("各组首屏给出结论，同一版本重报只列最新一次", async ({ page, hubHome }) => {
    await busy(page, hubHome);
    await page.goto("/");
    if (width === 390) await button(page.locator(".hm-mtop"), "任务清单").click();
    else await openBar(page);
    const panel = page.locator("[data-work-panel]:visible");
    await expect(panel.locator("[data-release=queued]")).toBeVisible();
    const group = key => panel.locator('[data-task-group="' + key + '"]');
    for (const colorScheme of ["dark", "light"]) {
      await page.emulateMedia({ colorScheme });
      await expect(page.locator("html")).toHaveAttribute("data-theme", colorScheme);
      await settledPanel(panel, { parentDialog: width === 390 });
      await capture(page, "now-" + width + "-" + colorScheme);
      console.log(width, colorScheme, "panel", await panel.boundingBox());
    }
    await expect(panel).not.toContainText("没有要你定的");
    await expect(panel.locator("[data-doing-card] [data-release=queued]")).toContainText("排第 1");
    for (const [state, total] of [["failed", 1], ["replied", 9], ["delivered", 37]]) {
      const rows = group(state).locator("[data-desk-matter]");
      await expect(rows).toHaveCount(Math.min(total, 3));
      await expect(rows.last()).toBeVisible();
      if (width === 1440) await expect(rows.last()).toBeInViewport({ ratio: 1 });
      if (total > 3) await expect(button(group(state), "另外 " + (total - 3) + " 件")).toBeVisible();
    }
    await expect(group("replied").locator(".ax-task-link").first()).toHaveText(/^华东仓少了两箱.*查一下/);
    await expect(group("delivered").locator(".ax-task-link").first()).toHaveText(/^订单导出已按本地时区显示.*修复导出/);
    if (width === 1440) await expect(panel.locator("[data-workspaces]")).toBeInViewport({ ratio: 1 });
    if (width === 390) expect(await panel.locator("a:visible, button:visible, summary:visible").evaluateAll(items =>
      items.filter(el => el.getBoundingClientRect().height < 42).map(el => el.textContent))).toEqual([]);
    const recent = panel.locator(".ax-released");
    await expect(recent.locator("summary")).toContainText(/最近上线 · 3.0.2852 · \d+:\d+/);
    await expect(recent.locator("[data-release=live]").first()).toBeHidden();
    await recent.locator("summary").click();
    await expect(recent.locator("[data-release=live]")).toHaveCount(1);
    await expect(recent.locator("[data-release=live]")).toContainText("库存同步支持多仓核对");
    await settledPanel(recent);
    await recent.locator("summary").click();
    await settledPanel(recent);
    await button(panel, "批量处理").click();
    await button(group("delivered"), "全选 37 件").click();
    await expect(group("delivered").getByRole("checkbox", { checked: true })).toHaveCount(37);
    await button(panel.locator("[data-desk-batch]"), "取消").click();
    await button(group("delivered"), "收起").click();
    await expect(group("delivered").locator("[data-desk-matter]")).toHaveCount(3);
    await button(group("delivered"), "都看过了").click();
    await expect(group("delivered")).toHaveCount(0);
    await page.reload();
    if (width === 390) await button(page.locator(".hm-mtop"), "任务清单").click();
    else await openBar(page);
    await expect(group("replied").locator("summary")).toContainText("9");
    await expect(group("delivered")).toHaveCount(0);
  });
  test("验收说明有很多段时，先写缺什么，都齐了才写核对过的提交", async ({ page }) => {
    const verified = Array.from({ length: 7 }, (_, i) => ({ commit: String(i + 1).repeat(40), branch: "release", live: i > 1, version: "3.0.2852" }));
    const missing = ["重启后仍能读到附件", "手机端能打开附件", "失败时写明原因", "撤回后不再保留"];
    const row = (id, title, detail, standards) => ({ id, title, detail, standards, state: "delivered", released: true,
      thread_id: "thread-" + id, input: "input-" + id, since: new Date().toISOString() });
    await page.route("**/api/v1/progress", async route => {
      const data = await (await route.fetch()).json();
      await route.fulfill({ json: { ...data, desk: undefined, workspaces: [], home: [
        row("lacking", "附件归档", "附件按月归档，旧链接仍能打开。", { count: 0, total: 4, missing, verified }),
        row("complete", "账单导出", "账单可以按月导出。", { count: 4, total: 4, verified }),
      ] } });
    });
    await page.goto("/");
    if (width === 390) await button(page.locator(".hm-mtop"), "任务清单").click();
    else await openBar(page);
    const panel = page.locator("[data-work-panel]:visible");
    const line = title => panel.locator("[data-desk-matter]").filter({ hasText: title }).locator(".desk-meta");
    await expect(line("附件归档").locator(".desk-review")).toHaveText([/执行器自述 · 0\/4 条有证据，缺：重启后/]);
    await expect(line("账单导出").locator(".desk-review")).toHaveText([/已核对 7 个提交，5 个已上线/]);
    await expect(line("附件归档")).toHaveAttribute("title", /缺：重启后仍能读到附件.*已核对 7 个提交/);
    // Wide enough to show the count, not just the words before it.
    for (const title of ["附件归档", "账单导出"]) expect(await line(title).locator(".desk-review").evaluate(el => {
      const text = el.lastChild, range = document.createRange();
      range.setStart(text, 0);
      range.setEnd(text, text.data.search(/据|交/) + 1);
      return range.getBoundingClientRect().right <= el.getBoundingClientRect().right;
    })).toBe(true);
    await settledPanel(panel, { parentDialog: width === 390 });
    await capture(page, "now-many-notes-" + width);
  });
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
  const block = page.locator("[data-publishing]");
  await expect(block.locator("[data-release=queued]")).toHaveCount(2);
  const recent = block.locator(".ax-released");
  await settledPanel(recent);
  const height = () => recent.evaluate(el => el.getBoundingClientRect().height);
  const closed = await height();
  const frames = await recent.evaluate(async el => {
    el.querySelector("summary").click();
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
  await expect(recent.locator(".ax-release-title")).toHaveText(["新说明", "前一版", "未分组"]);
  await page.emulateMedia({ reducedMotion: "reduce" });
  await recent.locator("summary").click();
  expect(await height()).toBe(closed);
  expect(await recent.evaluate(el => el.getAnimations({ subtree: true }).length)).toBe(0);
});
