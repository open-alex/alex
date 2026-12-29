import { laptop } from "./device.js";
import { test, expect, capture, settledPanel } from "./fixture.js";

test.use({ here: false, entry: "domain" });

const rows = 120;
const report = [
  "## 检查清单", "", "| 顺序 | 核对内容 | 进展 |", "| --- | --- | --- |",
  ...Array.from({ length: rows }, (_, i) => `| ${i + 1} | 第 ${i + 1} 组的文档和演示 | 已核对 |`),
  "", "清单已更新。",
].join("\n");

const opened = (fold) => fold.evaluate(async (el) => {
  await new Promise(requestAnimationFrame);
  await Promise.all(el.getAnimations().map((motion) => motion.finished));
});

// 用浏览器实际画出的各帧看过程列表是否先变长再收起。读表格行的位置只计页面的开销，
// 不限制每帧用时，满载时也应该只读眼前的一小段。
async function watch(fold) {
  await opened(fold);
  await fold.evaluate((initial) => {
    const el = initial.closest("[data-talk], [data-timeline]");
    const measure = HTMLTableRowElement.prototype.getBoundingClientRect;
    let reads = 0;
    HTMLTableRowElement.prototype.getBoundingClientRect = function () {
      reads++;
      return measure.call(this);
    };
    const frames = [];
    let frame;
    const sample = (t) => {
      // 总台收到结果时，正在做的那一行换成正式回复。继续量新行里的过程。
      const fold = initial.isConnected ? initial : el.querySelector('[data-answer] [data-fold="proc"]');
      frames.push({
        t, reads, height: fold?.offsetHeight ?? 0, steps: fold?.querySelectorAll("[data-trace-cmd]").length ?? 0,
        answer: !!fold?.closest("[data-answer]"),
        top: el.scrollTop, gap: el.scrollHeight - el.scrollTop - el.clientHeight,
        answers: el.querySelectorAll("[data-turn-answer]").length,
        size: el.querySelector("[data-turn-answer]")?.textContent.length,
      });
      reads = 0;
      frame = requestAnimationFrame(sample);
    };
    sample(performance.now());
    window.finishChatFrames = () => {
      cancelAnimationFrame(frame);
      delete HTMLTableRowElement.prototype.getBoundingClientRect;
      return frames;
    };
  });
}

async function checkFrames(page) {
  const frames = await page.evaluate(() => window.finishChatFrames());
  await test.info().attach("frames.json", { body: JSON.stringify(frames), contentType: "application/json" });
  const max = (field) => Math.max(...frames.map((f) => f[field]));
  console.log({ steps: max("steps"), height: max("height"), initial: frames[0].height, reads: max("reads"), frames: frames.length });
  expect.soft(frames.some((f) => f.height > 0 && f.height < frames[0].height), "收起有中间帧").toBe(true);
  expect.soft(max("steps"), "收起过程中不应突然把前面的步骤全挂上来").toBe(4);
  expect.soft(max("height"), "收起不应把正在看的内容先向上推").toBeLessThanOrEqual(frames[0].height + 1);
  expect.soft(max("reads"), "每帧不从第一行量到正在读的那一行").toBeLessThan(rows / 2);
  return frames;
}

function checkGroups(turn) {
  for (let i = 1; i <= 12; i++) {
    turn.uses("step" + i, "echo " + i);
    turn.used("step" + i, "echo " + i, String(i));
  }
}

for (const width of [1440, 390]) {
  test(`长表格边写边看，过程收起不闪出早先步骤，翻到上面不被拖走 ${width}`, async ({ page, request, site }) => {
    const device = await laptop(request, site);
    try {
      await page.setViewportSize({ width, height: 844 });
      await page.goto("/c");
      await page.locator("main textarea:visible").fill("逐组核对清单，整理成表格");
      await page.getByRole("button", { name: "发送消息" }).click();
      const turn = await device.turn();
      const pane = page.locator("[data-talk]");
      checkGroups(turn);
      turn.writes(report);
      const table = pane.locator("[data-turn-answer] tbody tr");
      await expect(table).toHaveCount(rows);
      const fold = pane.locator('[data-fold="run"]');
      await expect(fold.locator("[data-earlier-steps]")).toContainText("还有 8 步");
      await expect(fold.locator("[data-trace-cmd]")).toHaveCount(4);
      await watch(fold);
      await capture(page, "recent");
      await pane.getByRole("button", { name: "收起过程", exact: true }).click();
      await expect(fold.locator("[data-steps]")).toHaveCount(0);
      await expect(fold).toBeHidden();
      await pane.evaluate((el) => el.scrollBy(0, -450));
      const jump = page.getByRole("button", { name: "滚动到最新消息" });
      await expect(jump).toBeVisible();
      const at = await pane.evaluate((el) => el.scrollTop);
      let text = report;
      for (let i = 1; i <= 5; i++) {
        const more = "\n\n已汇总第 " + i + " 项。";
        text += more;
        turn.writes(more);
        await expect(pane.locator("[data-turn-answer]")).toContainText(more.trim());
      }
      expect(Math.abs(await pane.evaluate((el) => el.scrollTop) - at)).toBeLessThan(2);
      await checkFrames(page);
      await jump.click();
      await expect(page.getByText("已汇总第 5 项。", { exact: true })).toBeInViewport();
      await pane.getByRole("button", { name: "过程", exact: true }).click();
      await fold.locator("[data-earlier-steps]").click();
      await expect(fold.locator("[data-trace-cmd]")).toHaveCount(12);
      turn.ends(text);
      await expect(pane.locator("[data-live-activity]")).toHaveCount(0);
      await expect(table).toHaveCount(rows);
      await expect(pane.locator("[data-trace-cmd]")).toHaveCount(12);
      await capture(page, "finished");
    } finally {
      device.leave();
    }
  });

  test(`首页答完自动收起最近几步，保留正文和完整过程入口 ${width}`, async ({ page, request, site }) => {
    const device = await laptop(request, site);
    try {
      await page.setViewportSize({ width, height: 844 });
      await page.goto("/");
      await page.locator("main textarea:visible").fill("逐组核对清单");
      await page.getByRole("button", { name: "发送", exact: true }).click();
      const turn = await device.turn();
      checkGroups(turn);
      const live = page.locator('[data-doing] [data-fold="run"]');
      await expect(live.locator("[data-earlier-steps]")).toContainText("还有 8 步");
      await expect(live.locator("[data-trace-cmd]")).toHaveCount(4);
      const result = "清单已更新。";
      turn.writes(result);
      await expect(page.locator("[data-doing] [data-turn-answer]")).toContainText(result);
      const task = page.locator("#hm-threads [data-thread]").filter({ hasText: "逐组核对清单" });
      const running = page.locator('.sb-seg [data-v="run"] .num');
      const panel = page.locator("[data-work-panel] [data-doing-card]");
      if (width === 1440) {
        await expect(task).toHaveClass(/is-running/);
        await expect(running, "左栏只给要本人处理的写数，在做的不写").toHaveText("");
        await expect(panel).toContainText("逐组核对清单");
      }
      await watch(live);
      turn.ends(result);
      const row = page.locator("[data-answer]");
      const toggle = row.locator('[data-f="proc"]'), fold = row.locator('[data-fold="proc"]');
      await expect(row.locator("[data-turn-answer]")).toContainText(result);
      await expect(toggle).toHaveAccessibleName(/^过程 /);
      await expect(toggle).toHaveAttribute("aria-expanded", "false");
      await expect(toggle).toBeInViewport({ ratio: 1 });
      await expect(fold.locator("[data-steps]")).toHaveCount(0);
      await expect(fold).toBeHidden();
      const frames = await checkFrames(page);
      expect(frames.some(f => f.answer && f.height > 0 && f.height < frames[0].height)).toBe(true);
      expect(frames.every(f => f.answers === 1 && f.size === result.length), "收起时结论始终可读且只有一份").toBe(true);
      await capture(page, "compact");
      if (width === 1440) {
        await expect(panel).toContainText("没有在做的");
        await expect(task, "总台答完后左栏不应再等整页刷新").toHaveAttribute("title", /已回复/, { timeout: 450 });
        await expect(task).not.toHaveClass(/is-running/);
        await expect(running).toBeEmpty();
      }
      await toggle.click();
      await expect(fold.locator("[data-trace-cmd]")).toHaveCount(12);
      await expect(fold.locator("[data-ran]")).toBeVisible();
      await opened(fold);
      await fold.locator("[data-trace-cmd]").first().click();
      await expect(fold.locator("[data-shell-card] pre")).toHaveText("$ echo 1\n1");
      await settledPanel(fold);
      await capture(page, "first-output");
    } finally {
      device.leave();
    }
  });

  test(`首页答完保留最近几步，收起不闪出全量，再展开能看全 ${width}`, async ({ page, request, site }) => {
    const device = await laptop(request, site);
    try {
      await page.setViewportSize({ width, height: 844 });
      await page.goto("/");
      await page.locator("main textarea:visible").fill("逐组核对清单");
      await page.getByRole("button", { name: "发送", exact: true }).click();
      const turn = await device.turn();
      checkGroups(turn);
      await expect(page.locator("[data-doing] [data-earlier-steps]")).toContainText("还有 8 步");
      // 本人明确重新展开的最近几步，不能随默认预览一起收掉。
      const doing = page.locator("[data-doing]");
      await doing.getByRole("button", { name: "收起过程", exact: true }).click();
      await expect(doing.locator("[data-steps]")).toHaveCount(0);
      await doing.getByRole("button", { name: "过程", exact: true }).click();
      await expect(doing.locator("[data-trace-cmd]")).toHaveCount(4);
      turn.ends("清单已更新。");
      const row = page.locator("[data-answer]");
      const fold = row.locator('[data-fold="proc"]');
      const toggle = row.locator('[data-f="proc"]');
      await expect(fold.locator("[data-ran]")).toBeVisible();
      await expect(fold.locator("[data-trace-cmd]")).toHaveCount(4);
      await watch(fold);
      await capture(page, "answered");
      await toggle.click();
      await expect(fold.locator("[data-steps]")).toHaveCount(0);
      await expect(fold).toBeHidden();
      await checkFrames(page);
      await toggle.click();
      await expect(fold.locator("[data-trace-cmd]")).toHaveCount(12);
      await expect(fold.locator("[data-trace-cmd]").last()).toContainText("echo 12");
      await opened(fold);
      await capture(page, "reopened");
    } finally {
      device.leave();
    }
  });
}
