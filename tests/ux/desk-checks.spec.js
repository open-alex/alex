import { desk } from "./desk.js";
import { test, expect, capture } from "./fixture.js";

// Alex 自己叫醒总台核对：登记为没有新进展的，首页只记核对的时间；其余的照常说。
const button = (root, name) => root.getByRole("button", { name, exact: true });
const fits = async (page) => expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(0);
const cellOf = (page, title) => page.locator("[data-matter]").filter({ hasText: title });
const CHECKED = /\d{1,2}:\d\d 核对过，没有新进展/;

for (const [width, colorScheme] of [[1440, "dark"], [390, "light"]]) test.describe(String(width), () => {
  test.use({ entry: "domain", here: false, colorScheme, viewport: { width, height: 900 }, hasTouch: width < 768, isMobile: width < 768 });

  test("核对后没有新进展，只在那件事的格子上记时间，有了结果照常说 " + width, async ({ page, request, site }) => {
    test.setTimeout(60_000);
    const d = await desk(page, request, site);
    try {
      await page.goto("/");
      await d.says("写好值班手册，上线以后核对一遍");
      const first = await d.turn();
      await first.starts(1, "写值班手册");
      await first.settles({ as: "todo", note: "等手册上线" });
      await first.ends("派出去了，上线以后我来核对。");
      await (await d.turn()).ends("手册写好了，在排队上线。");
      await (await d.turn()).ends("手册写好了，还在排队上线。");
      const cell = cellOf(page, "写值班手册"), line = page.locator("[data-timeline]");
      await expect(cell).toContainText("手册写好了，还在排队上线。");
      await expect(cell.locator("[data-check]")).toHaveCount(0);

      const quiet = await d.turn();
      await quiet.settles({ as: "todo", note: "还在排队", unchanged: true });
      await quiet.ends("手册仍然没有上线。\n\n排在前面的还有两批，和上次看时一样。");
      await expect(cell.locator("[data-check]")).toHaveText(CHECKED);
      await expect(page.locator("[data-matter]")).toHaveCount(1);
      await expect(line).not.toContainText("手册仍然没有上线");
      await expect(cell, "上次说的还在").toContainText("手册写好了，还在排队上线。");
      await fits(page);
      await capture(page, "checked");

      // 全文一点就有，刷新以后也还是这样。
      await page.reload();
      await expect(cell.locator("[data-check]")).toHaveText(CHECKED);
      await expect(line).not.toContainText("手册仍然没有上线");
      await cell.locator("[data-f=check]").click();
      await expect(cell).toContainText("排在前面的还有两批，和上次看时一样。");
      await fits(page);
      await capture(page, "checked-open");
      await cell.locator("[data-f=check]").click();

      // 有了结果就说，没标的一样说；之前那次核对收进格子里。
      const news = await d.turn();
      await news.ends("手册上线了，打开看过，内容都对。");
      await expect(cell.locator("[data-f=cell]")).toContainText("手册上线了，打开看过，内容都对。");
      await expect(cell.locator("[data-check]")).toHaveCount(0);
      await cell.locator("[data-f=cell]").click();
      await expect(cell.locator("[data-check]")).toHaveText(CHECKED);
      await fits(page);
      await capture(page, "then-news");
    } finally { d.device.leave(); }
  });

  test("同时有失败的，标了没有新进展也照常说 " + width, async ({ page, request, site }) => {
    const d = await desk(page, request, site);
    try {
      await page.goto("/");
      await d.says("对一下三月账单");
      const first = await d.turn();
      await first.starts(1, "对三月账单");
      await first.ends("派出去了。");
      (await d.turn()).breaks("disk is gone");
      const wrong = await d.turn();
      await wrong.settles({ as: "done", unchanged: true });
      await wrong.ends("账单没对完，设备断开了。");
      const cell = cellOf(page, "对三月账单");
      await expect(cell).toContainText("账单没对完，设备断开了。");
      await expect(cell).toHaveAttribute("data-stands", "broke");
      await expect(page.locator("[data-check]")).toHaveCount(0);
      await fits(page);
      await capture(page, "broke");
    } finally { d.device.leave(); }
  });

  test("到点看的没有新进展，几次只占一行，他自己问的总有回答 " + width, async ({ page, request, site }) => {
    test.setTimeout(90_000);
    const d = await desk(page, request, site);
    const wait = { action: "wait", until: "time", seconds: 1, then: "看一眼供应商回信" };
    try {
      await page.goto("/");
      await d.says("隔一阵看一眼供应商回信");
      const first = await d.turn();
      await first.asks(wait);
      await first.ends("好的，到点就看。");
      for (const n of [1, 2]) {
        const quiet = await d.turn();
        if (n < 2) await quiet.asks(wait);
        await quiet.settles({ as: "done", unchanged: true });
        await quiet.ends(`第 ${n} 次看，供应商还没有回信。`);
      }
      const line = page.locator("[data-checked]");
      await expect(line).toHaveCount(1);
      await expect(line).toContainText(/没有新进展.*看一眼供应商回信.*\d{1,2}:\d\d 核对过/s);
      await expect(page.locator("[data-timeline]")).not.toContainText("供应商还没有回信");
      // 右栏读过进度、列出了别的事，才算数。
      await d.sends("对一下账单");
      await (await d.turn()).ends("账单对上了。");
      await page.reload();
      await expect(page.getByText(/^有结果/), "没有新进展的那件不算").toHaveText(/^有结果\s*1$/);
      await page.waitForTimeout(1000); // 事项比进度晚到，到齐以后也还是 1
      await expect(page.getByText(/^有结果/)).toHaveText(/^有结果\s*1$/);
      await expect(line).toHaveCount(1);
      await fits(page);
      await capture(page, "checked-alone");
      await line.locator("[data-f=check]").first().click();
      await expect(line).toContainText("第 2 次看，供应商还没有回信。");
      await expect(line.locator("[data-check]"), "之前那次也在").toHaveCount(1);

      await d.says("供应商回了吗");
      const his = await d.turn();
      await his.settles({ as: "done", unchanged: true });
      await his.ends("还没有回。");
      await expect(page.locator("[data-line]:not([data-matter])").filter({ hasText: "还没有回。" }).last()).toBeVisible();
    } finally { d.device.leave(); }
  });
});
