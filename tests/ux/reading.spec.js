import { test, expect, capture, settledPanel } from "./fixture.js";
import { laptop } from "./device.js";
import { openNow } from "./sidebar.js";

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

// Check the rendered table edges, not only the outer answer bubble: a
// shrink-wrapped preview can leave half the reading column empty.
async function tableEdges(page, phase) {
  const rect = await page.locator("[data-turn-answer] table").last().evaluate(table => {
    const edges = el => {
      const { left, right, width } = el.getBoundingClientRect();
      return { left, right, width, center: (left + right) / 2 };
    };
    const composer = document.querySelector("main .companion-composer-dock .composer");
    return { table: edges(table), viewport: edges(table.closest("[data-table]")),
      body: edges(table.closest("[data-turn-answer]")), input: edges(composer), screen: innerWidth };
  });
  await test.info().attach(phase + "-table.json", {contentType:"application/json", body:JSON.stringify(rect)});
  const { body, table, viewport, input, screen } = rect;
  for (const part of [viewport, table]) {
    expect.soft(Math.abs(part.left - body.left), phase + "：左侧对齐正文").toBeLessThanOrEqual(1);
    expect.soft(Math.abs(part.right - body.right), phase + "：右侧铺满正文").toBeLessThanOrEqual(1);
    expect.soft(Math.abs(part.center - input.center), phase + "：与输入框共用中线").toBeLessThanOrEqual(2);
  }
  if (screen === 1440) expect.soft(Math.abs(body.width - input.width), phase + "：桌面正文宽度").toBeLessThanOrEqual(2);
}

for (const width of [390, 1440]) {
  test("会话正文使用阅读栏全宽，过程按时间列在结论之前，不重复摘要 " + width, async ({ page, site, request }) => {
    await page.setViewportSize({ width, height: 900 });
    const device = await laptop(request, site, { harnesses: [{ Harness: "codex", Status: "ready", Capabilities: { asks: true } }] });
    const release = Promise.withResolvers();
    // Observe the real HTTP responses without delaying their delivery. A
    // tool cannot point to a reply the same window has not received yet.
    const windows = [];
    page.on("requestfinished", req => {
      if (req.method() !== "GET" || !/^\/api\/v1\/threads\/thr_[^/]+$/.test(new URL(req.url()).pathname)) return;
      windows.push(req.response().then(res => res.json()).then(detail => {
        const messages = new Map((detail.messages ?? []).map(m => [m.ID, m]));
        const attached = (detail.tool_runs ?? []).filter(t => t.message_id);
        return {
          draft: !!detail.live_draft_id,
          attached: attached.length,
          orphan: attached.filter(t => messages.get(t.message_id)?.SessionID !== t.session_id).length,
        };
      }).catch(() => ({ unreadable: true })));
    });
    let switched = false;
    await page.route("**/api/v1/timeline/*", async route => {
      if (route.request().method() !== "GET") return route.continue();
      const reply = await route.fetch();
      const whole = await reply.json();
      await release.promise;
      // The executor's metadata can arrive after the panel has fully opened.
      await route.fulfill({ response: reply, json: { ...whole,
        ran: { ...whole.ran, model: "review-7", ...(switched ? { harness: "cc" } : {}) },
        usage: { input_tokens: 88, cached_input_tokens: 44, output_tokens: 12 },
      } });
    });
    await page.addInitScript(() => {
      Object.defineProperty(navigator, "clipboard", { value: { writeText: async text => { window.copied = text; } } });
    });
    try {
      const tier = await request.put("/api/v1/tiers/workhorse", { data: { candidates: [{ harness: "codex" }], is_default: true } });
      expect(tier.ok()).toBeTruthy();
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
        await expect(page.getByRole("button", { name: "等你和正在做", exact: true }), "对话页的右栏平时收着").toHaveAttribute("aria-pressed", "false");
        await openNow(page);
        await expect(activity.locator('[data-bar="doing"]')).toBeVisible();
        await expect(current).toHaveClass(/is-running/);
      }
      await tableEdges(page,"stream");
      await capture(page,"streaming");
      await page.evaluate(() => {
        const frames = [];
        let timer;
        const sample = () => {
          const answer = document.querySelector("[data-turn-answer] h2");
          const trace = document.querySelector("[data-complete-trace]");
          frames.push({ at: performance.now(), y: answer?.getBoundingClientRect().top, trace: trace?.offsetHeight,
            previews: document.querySelectorAll("[data-turn-progress]").length });
          timer = requestAnimationFrame(sample);
        };
        sample();
        window.readFrames = () => { cancelAnimationFrame(timer); return frames; };
      });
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
      await settledPanel(trace);
      const frames = await page.evaluate(() => window.readFrames());
      await test.info().attach("finish-frames.json", { body: JSON.stringify(frames), contentType: "application/json" });
      expect.soft(frames.every(frame => frame.y !== undefined && frame.previews === 1), "完成前后没有空帧或双份摘要").toBe(true);
      const positions = frames.map(frame => frame.y);
      expect.soft(Math.max(...positions) - Math.min(...positions), "短摘要完成时正文不多出一行").toBeLessThan(8);
      await tableEdges(page,"final");
      await capture(page,"conclusion");
      await toggle.click();
      await expect(trace.locator("[data-trace-thinking]")).toHaveText(["需要在变更清单里核对迁移负责人。"]);
      await expect(trace.locator("[data-trace-cmd]")).toHaveCount(2);
      await settledPanel(trace);
      const before = (await body.boundingBox()).y;
      release.resolve();
      const ran = trace.locator("[data-ran]");
      await expect(ran).toContainText("laptop");
      await settledPanel(trace);
      const after = (await body.boundingBox()).y;
      expect.soft(Math.abs(after - before), "迟到的执行信息不再挤动正文").toBeLessThan(2);
      expect.soft(((await trace.innerText()).match(/codex/gi) ?? []).length, "同一执行器只列一次").toBe(1);
      await expect.soft(ran).toContainText("review-7");
      await expect(ran).toContainText("日常主力");
      await expect(ran).toContainText("100 token");
      await expect(ran).toContainText("缓存 50%");
      expect(await ran.evaluate(el => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(1);
      const command = trace.locator("[data-trace-cmd]").last();
      await command.click();
      await expect(trace.locator("[data-shell-card]")).toContainText("17 passed");
      await settledPanel(trace);
      expect.soft((await trace.innerText()).split("npm test").length - 1, "命令完整展开后不再重复标题").toBe(1);
      await expect(command).toHaveAccessibleName(/npm test/);
      await trace.getByRole("button", { name: "复制命令与输出" }).click();
      await expect.poll(() => page.evaluate(() => window.copied)).toBe("$ npm test\n17 passed");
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
      await settledPanel(trace);
      await tableEdges(page,"tools");
      await capture(page,"with-steps");
      await command.click();
      await expect(trace.locator("[data-shell-card]")).toHaveCount(0);
      await expect(command.locator(".hm-obj")).toBeVisible();
      await expect(command).toContainText("npm test");
      await toggle.click();
      await expect(trace.locator("[data-trace-cmd]")).toHaveCount(0);
      await expect(result).toContainText("缓存迁移还需要补一名负责人");
      const observed = await Promise.all(windows);
      await test.info().attach("thread-windows.json", { contentType: "application/json", body: JSON.stringify(observed) });
      expect(observed.some(s => s.attached === 4 && !s.draft)).toBe(true);
      expect(observed.every(s => s.orphan === 0), "不能有步骤指向同一份快照之外的回复").toBe(true);
      switched = true;
      await page.reload();
      await expect(page.locator("[data-turn-answer] table tbody tr")).toHaveCount(3);
      await toggle.click();
      await expect(trace.locator("[data-turn-executor]")).toHaveText("Codex");
      await expect(trace.locator("[data-ran]")).toContainText("Claude Code");
      await expect(trace.locator("[data-ran] [title]")).toHaveAttribute("title","review-7");
    } finally {release.resolve();device.leave()}
  });
}
