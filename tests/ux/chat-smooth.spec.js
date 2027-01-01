import { showAll } from "./sidebar.js";
import { laptop } from "./device.js";
import { test, expect, capture } from "./fixture.js";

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
      const fold = initial;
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

async function checkFrames(page, shown = 4) {
  const frames = await page.evaluate(() => window.finishChatFrames());
  await test.info().attach("frames.json", { body: JSON.stringify(frames), contentType: "application/json" });
  const max = (field) => Math.max(...frames.map((f) => f[field]));
  console.log({ steps: max("steps"), height: max("height"), initial: frames[0].height, reads: max("reads"), frames: frames.length });
  expect.soft(frames.some((f) => f.height > 0 && f.height < frames[0].height), "收起有中间帧").toBe(true);
  expect.soft(max("steps"), "收起过程中不应突然把前面的步骤全挂上来").toBe(shown);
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
      await page.locator("main .composer-editor [role=textbox]:visible").fill("逐组核对清单，整理成表格");
      await page.getByRole("button", { name: "发送消息" }).click();
      const turn = await device.turn();
      const pane = page.locator("[data-talk]");
      checkGroups(turn);
      turn.writes(report);
      const table = pane.locator("[data-turn-answer] tbody tr");
      await expect(table).toHaveCount(rows);
      const fold = pane.locator('[data-fold="proc"]'), toggle = pane.locator("[data-f=proc]");
      await expect(fold.locator("[data-trace-group]"), "挨着的命令并成一行").toHaveText("已运行 12 条命令");
      await expect(fold.locator("[data-trace-cmd]")).toHaveCount(0);
      await watch(fold);
      await capture(page, "recent");
      await toggle.click();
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
      await checkFrames(page, 0);
      await jump.click();
      await expect(page.getByText("已汇总第 5 项。", { exact: true })).toBeInViewport();
      await toggle.click();
      await fold.locator("[data-trace-group]").click();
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

  test(`首页答完，卡换成结论，左右两栏同时跟上 ${width}`, async ({ page, request, site }) => {
    const device = await laptop(request, site);
    try {
      await page.setViewportSize({ width, height: 844 });
      await page.goto("/");
      if (width === 1440) await showAll(page);
      await page.locator("main .composer-editor [role=textbox]:visible").fill("逐组核对清单");
      await page.getByRole("button", { name: "发送", exact: true }).click();
      const turn = await device.turn();
      checkGroups(turn);
      const card = page.locator("[data-doing] [data-task-card]");
      await expect(card).toContainText("12 步");
      const result = "清单已更新。";
      turn.writes(result);
      await expect(card).toContainText(result);
      const task = page.locator("#hm-threads [data-thread]").filter({ hasText: "逐组核对清单" });
      const running = page.locator('.sb-seg [data-v="run"] .num');
      const panel = page.locator("[data-work-panel] [data-doing-card]");
      if (width === 1440) {
        await expect(task).toHaveClass(/is-running/);
        await expect(running, "左栏写着有几件在做").toHaveText("1");
        await expect(panel).toContainText("逐组核对清单");
      }
      await page.evaluate((words) => {
        window.lost = 0;
        const look = () => {
          if (!document.querySelector("[data-timeline]").innerText.includes(words)) window.lost++;
          window.filming = requestAnimationFrame(look);
        };
        look();
      }, result);
      turn.ends(result);
      const row = page.locator("[data-answer]");
      await expect(row.locator("[data-turn-answer]")).toHaveText(result);
      await expect(card).toHaveCount(0);
      await expect(row.locator('[data-f="proc"]')).toBeInViewport({ ratio: 1 });
      await expect(page.locator("[data-timeline] [data-steps]")).toHaveCount(0);
      expect(await page.evaluate(() => { cancelAnimationFrame(window.filming); return window.lost; }), "换过去时结论一帧都不没").toBe(0);
      await capture(page, "compact");
      if (width === 1440) {
        await expect(panel).toContainText("没有在做的");
        await expect(task, "总台答完后左栏不应再等整页刷新").toHaveAttribute("title", /已回复/, { timeout: 450 });
        await expect(task).not.toHaveClass(/is-running/);
        await expect(running, "做完了写 0").toHaveText("0");
      }
    } finally {
      device.leave();
    }
  });
}
