import { test, expect, capture } from "./fixture.js";
import { laptop } from "./device.js";

test.use({ entry: "domain", here: false });
const brief = "已找到漏项，先比对两份明细。";
const response = [
  "## 审核结论",
  "本次共核对 3 项，版本和接口通过了测试。**缓存迁移还需要补一名负责人。**",
  "| 变更 | 影响 | 当前进度 | 对接方 |",
  "| --- | --- | --- | --- |",
  "| 数据库升级 | 两个服务 | 通过 | 平台组 |",
  "| 缓存迁移 | 订单服务 | 待确认 | 待补充 |",
  "| 客户端协议 | 移动端 | 通过 | 客户端组 |",
  "",
  "核对时用的是 `release.json`，可在原对话继续补充。",
].join("\n");

for (const width of [390, 1440]) {
  test("会话正文使用阅读栏全宽，过程按时间列在结论之前，不重复摘要 " + width, async ({ page, site, request }) => {
    await page.setViewportSize({ width, height: 900 });
    const device = await laptop(request,site);
    try {
      await page.goto("/c");
      const identity = page.locator("[data-remote-access]");
      await expect(identity).toContainText("已登录 · 本人");
      await expect(identity.getByRole("button", {name:"退出登录"})).toBeVisible();
      if (width >= 1320) {
        await expect(page.locator(".topbar [data-remote-access]")).toHaveCount(1);
        const bar = await identity.boundingBox(), tabs = await page.getByRole("tablist", { name:"打开着的" }).boundingBox();
        expect(bar.y+bar.height).toBeLessThanOrEqual(tabs.y+tabs.height);
        expect(bar.x).toBeGreaterThanOrEqual(tabs.x+tabs.width-1);
      } else {
        await expect(page.locator("main [data-remote-access]")).toBeVisible();
      }
      await page.locator("main textarea:visible").fill("核对这次发布的三个变更，列出还在等谁。");
      await page.getByRole("button", { name:"发送消息", exact:true }).click();
      const run = await device.turn();
      run.writes(brief);
      run.uses("run1","git status --short"); run.used("run1","git status --short","release.json");
      run.thinks("s1","需要在变更清单里核对迁移负责人。");
      run.thinks("s2","");
      run.uses("run2","npm test"); run.used("run2","npm test","17 passed");
      run.writes(response);
      const result = page.locator("[data-turn-answer]").last();
      await expect(result.locator("table tbody tr")).toHaveCount(3);
      const activity = page.locator("[data-work-panel] [data-doing-card]");
      const current = page.locator('[role=treeitem][data-thread][aria-current=true]');
      if (width === 1440) {
        await expect(activity.locator('[data-bar="doing"]')).toBeVisible();
        await expect(current).toHaveClass(/is-running/);
      }
      await capture(page,"streaming");
      run.ends(response);
      await expect(page.locator('[id^="reply-"] [data-turn-answer] table tbody tr')).toHaveCount(3);
      const body=page.locator('[data-intent="answer"]').last();
      const sizes=await body.evaluate(el=>({width:el.getBoundingClientRect().width, parent:el.parentElement.getBoundingClientRect().width, pad:parseFloat(getComputedStyle(el).paddingLeft), shape:getComputedStyle(el).backgroundColor}));
      await test.info().attach("column.json", { contentType:"application/json", body:JSON.stringify(sizes) });
      expect.soft(sizes.width/sizes.parent).toBeGreaterThan(0.97);
      expect.soft(sizes.pad).toBeLessThanOrEqual(2);
      expect.soft(sizes.shape).toBe("rgba(0, 0, 0, 0)");
      const trace = page.locator("[data-trace-disclosure]").first();
      const toggle = trace.getByRole("button", { name:/^过程 2 步/ });
      await expect(toggle).toHaveAttribute("aria-expanded","false");
      expect.soft((await trace.boundingBox()).y).toBeLessThan((await body.boundingBox()).y);
      const reading = await body.evaluate(el => {
        const turn = el.closest("article");
        const measure = part => turn.querySelector(part).getBoundingClientRect();
        const engine = measure("[data-turn-executor]"), action = measure("[data-f=proc]");
        const table = measure("table"), open = measure(".table-preview-open");
        return { labelY: engine.top + engine.height / 2, actionY: action.top + action.height / 2,
          tableEnd: table.right, openEnd: open.right, columnEnd: el.getBoundingClientRect().right };
      });
      await test.info().attach("reading.json", {contentType:"application/json", body:JSON.stringify(reading)});
      expect.soft(Math.abs(reading.labelY - reading.actionY), "执行器和过程共用一行").toBeLessThan(5);
      expect.soft(reading.openEnd, "全表入口不能脱离表格").toBeLessThanOrEqual(Math.min(reading.tableEnd,reading.columnEnd)+3);
      if (width === 1440) {
        await expect(activity).toContainText("没有在做的");
        await expect(current).toBeVisible();
        await expect(current).not.toHaveClass(/is-running/);
      }
      await capture(page,"conclusion");
      await toggle.click();
      await expect(trace.locator("[data-trace-thinking]")).toHaveText(["需要在变更清单里核对迁移负责人。"]);
      await expect(trace.locator("[data-trace-cmd]")).toHaveCount(2);
      await trace.locator("[data-trace-cmd]").last().click();
      await expect(trace.locator("[data-shell-card]")).toContainText("17 passed");
      await expect(page.getByText(brief,{exact:true})).toHaveCount(1);
      expect(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth)).toBeTruthy();
      if (width===1440) {
        const editor=page.locator("main textarea:visible").first();
        await editor.fill("稍后继续核对");
        await page.setViewportSize({width:1090,height:900});
        await expect(page.locator("main [data-remote-access]")).toBeVisible();
        await expect(editor).toHaveValue("稍后继续核对");
        await page.setViewportSize({width,height:900});
        await expect(page.locator(".topbar [data-remote-access]")).toBeVisible();
        await expect(editor).toHaveValue("稍后继续核对");
        await expect(toggle).toHaveAttribute("aria-expanded","true");
      }
      await capture(page,"with-steps");
      await toggle.click();
      await expect(trace.locator("[data-trace-cmd]")).toHaveCount(0);
      await expect(result).toContainText("缓存迁移还需要补一名负责人");
      await page.reload();
      await expect(page.locator("[data-turn-answer] table tbody tr")).toHaveCount(3);
    } finally {device.leave()}
  });
}
