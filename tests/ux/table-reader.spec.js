import { readFile } from "node:fs/promises";
import { laptop } from "./device.js";
import { test, expect, capture } from "./fixture.js";

test.use({ entry: "domain", here: false, permissions: ["clipboard-read", "clipboard-write"] });

const table = [
  "| 序号 | 项目 | 总数 | 说明 |", "| --- | --- | ---: | --- |",
  '| 1 | **北组** | 10 | =1+2 |',
  '| 2 | 北组 | 2 | 原文,"甲"<br>第二行 |',
  '| 3 | 北组 | 12,679 | @SUM(A1:A3) |',
  ...Array.from({ length: 121 }, (_, i) => `| ${i + 4} | 南组 | ${i} | 每一行都能查到 |`),
].join("\n");
const button = (el, name) => el.getByRole("button", { name, exact: true });

for (const [url, width] of [["/c", 1440], ["/", 390]]) {
  test(`域名 ${url} ${width} 边写边查看完整表格，按列排序、筛选、复制和导出，回到原处`, async ({ page, request, site }) => {
    const device = await laptop(request, site);
    try {
      await page.setViewportSize({ width, height: 844 });
      if (width === 390) {
        await page.goto("/settings?section=appearance");
        await page.getByRole("radiogroup", { name: "主题", exact: true }).getByRole("radio", { name: "深色", exact: true }).click();
      }
      await page.goto(url);
      const draft = page.locator("main .composer-editor [role=textbox]:visible");
      await draft.fill("列出各组的统计表格");
      await button(page, url === "/" ? "发送" : "发送消息").click();
      const turn = await device.turn();
      turn.writes(table);
      const original = page.locator("[data-turn-answer]");
      const launch = button(original, "查看完整表格").last();
      const dialog = page.getByRole("dialog", { name: "完整表格" });
      await expect(original.locator("tbody tr")).toHaveCount(124);
      await expect(launch).toBeVisible();
      await launch.click();
      await expect(dialog).toBeVisible();
      await expect(dialog).toContainText("打开时");
      const rows = dialog.locator("tbody tr");
      expect(await rows.count()).toBeLessThan(124);
      await button(dialog, "复制表格").click();
      await expect(dialog.getByRole("status")).toHaveText("已复制");
      expect(await page.evaluate(() => navigator.clipboard.readText().then((s) => s.split("\n").length))).toBe(125);
      await button(dialog, "下一页").click();
      await expect(rows.first()).not.toContainText("北组");
      const tail = "\n| 125 | 东组 | 6 | 接着写的 |";
      turn.writes(tail);
      turn.ends(table + tail);
      await expect(original.locator("tbody tr")).toHaveCount(125);
      await expect(dialog, "回答写完不能打断阅读").toBeVisible();
      const filter = dialog.getByRole("searchbox");
      await filter.fill("北组");
      await expect(rows).toHaveCount(3);
      const sort = button(dialog, "总数");
      await sort.click();
      await expect(dialog.locator("tbody td:nth-child(3)")).toHaveText(["2", "10", "12,679"]);
      await expect(sort.locator("..")).toHaveAttribute("aria-sort", "ascending");
      await capture(page, "sorted");
      await button(dialog, "复制表格").click();
      const copied = await page.evaluate(() => navigator.clipboard.readText());
      expect(copied.split("\n")).toEqual(["序号\t项目\t总数\t说明", '2\t北组\t2\t原文,"甲" 第二行', "1\t北组\t10\t'=1+2", "3\t北组\t12,679\t'@SUM(A1:A3)"]);
      const ready = page.waitForEvent("download");
      await button(dialog, "导出 CSV").click();
      const file = await ready;
      const csv = (await readFile(await file.path())).toString("utf8");
      expect(csv).toBe('\uFEFF"序号","项目","总数","说明"\r\n"2","北组","2","原文,""甲""\r\n第二行"\r\n"1","北组","10","\'=1+2"\r\n"3","北组","12,679","\'@SUM(A1:A3)"');
      await sort.click();
      await expect(rows.first()).toContainText("12,679");
      await sort.click();
      await expect(rows.first().locator("td").first()).toHaveText("1");
      await filter.fill("没有这行");
      await expect(dialog).toContainText("没有匹配的行");
      await expect(button(dialog, "导出 CSV")).toBeDisabled();
      expect(await dialog.evaluate((el) => el.scrollWidth <= el.clientWidth && el.getBoundingClientRect().right <= innerWidth)).toBe(true);
      await button(dialog, "关闭").click();
      await expect(dialog).toBeHidden();
      await draft.fill("保留我正在写的这句");
      await launch.focus();
      const pane = page.locator("[data-talk], [data-timeline]").first();
      // 手机上输入框由一行变成两行会挪动底部，等它摊开以后，再从正在读的位置打开。
      await page.locator(".composer:visible").evaluate(async (el) => {
        await new Promise(requestAnimationFrame);
        await Promise.allSettled(el.getAnimations({ subtree: true }).filter((a) => a.effect.getTiming().iterations !== Infinity).map((a) => a.finished));
      });
      await pane.hover();
      await page.mouse.wheel(0, -55);
      await expect(page.getByRole("button", { name: /滚动到最新消息/ })).toBeEnabled();
      // 开头那一下点击可能让页面先滚过去、停了跟随，这里不靠“停在最下面”找按钮。
      await launch.scrollIntoViewIfNeeded();
      await expect(launch).toBeInViewport();
      const top = await pane.evaluate(async (e) => { await new Promise(requestAnimationFrame); return e.scrollTop; });
      await launch.press("Enter");
      await expect(dialog).toBeVisible();
      await filter.fill("东组");
      await expect(rows).toHaveCount(1);
      await expect(rows.first()).toContainText("接着写的");
      await page.keyboard.press("Escape");
      await expect(dialog).toBeHidden();
      await expect(launch).toBeFocused();
      await expect(draft).toHaveValue("保留我正在写的这句");
      expect(Math.abs((await pane.evaluate((e) => e.scrollTop)) - top)).toBeLessThan(2);
      await expect(original.locator("tbody tr").first().locator("td").first()).toHaveText("1");
      await capture(page, "closed");
    } finally {
      device.leave();
    }
  });
}

test("域名窄屏横向查看宽表，首行、末列可读，导出的特殊字符按文本处理", async ({ page, request, site }) => {
  const device = await laptop(request, site);
  try {
    await page.setViewportSize({ width: 390, height: 844 });
    await page.goto("/c");
    await page.locator("main .composer-editor [role=textbox]:visible").fill("看一下各指标");
    await button(page, "发送消息").click();
    (await device.turn()).ends([
      "| =表头 | 乙 | 丙 | 丁 | 戊 | 己 | 庚 | 辛 | 壬 | 癸 |",
      "|" + " --- |".repeat(10),
      "| -2+3 | +SUM(1) | ＠说明 | ＝1 | 5 | 6 | 7 | 8 | 9 | 最后一列 |",
    ].join("\n"));
    await expect(page.locator('[id^="reply-"] [data-turn-answer] tbody tr')).toHaveCount(1);
    await button(page, "查看完整表格").click();
    const dialog = page.getByRole("dialog", { name: "完整表格" });
    const area = dialog.getByRole("region", { name: "表格内容" });
    await expect(area.getByText("=表头", { exact: true })).toBeInViewport();
    await area.evaluate((el) => { el.scrollLeft = el.scrollWidth; });
    await expect(area.getByText("最后一列", { exact: true })).toBeInViewport();
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
    const ready = page.waitForEvent("download");
    await button(dialog, "导出 CSV").click();
    const csv = await readFile(await (await ready).path(), "utf8");
    for (const value of ["=表头", "-2+3", "+SUM(1)", "＠说明", "＝1"]) expect(csv).toContain(`"'${value}"`);
    await capture(page, "last-column");
  } finally {
    device.leave();
  }
});
