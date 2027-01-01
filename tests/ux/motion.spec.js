import { test, expect, capture } from "./fixture.js";

// Observe the compositor's result on consecutive frames. Never pause or force a CSS state.
async function record(page, selector, target = null) {
  await page.evaluate(({ selector, target }) => {
    const frames = [];
    function sample(t) {
      const el = target || document.querySelector(selector);
      if (el && el.getClientRects().length) {
        const { x, y, width, height } = el.getBoundingClientRect();
        const css = getComputedStyle(el);
        frames.push({ t, x, y, width, height, opacity: +css.opacity, offset: el.closest("dialog")?.scrollTop, transform: css.transform, animation: css.animationName,
          exiting: !!el.closest("[data-leaving]"), duration: css.transitionDuration, seconds: parseFloat(css.animationDuration) });
      }
      id = requestAnimationFrame(sample);
    }
    let id = requestAnimationFrame(sample);
    window.finishSampling = () => { cancelAnimationFrame(id); return frames; };
  }, { selector, target });
}

async function readFrames(page) {
  const frames = await page.evaluate(() => window.finishSampling());
  await test.info().attach("frames.json", { body: JSON.stringify(frames, null, 2), contentType: "application/json" });
  return frames;
}

async function settle(locator) {
  await locator.evaluate(async el => {
    await new Promise(requestAnimationFrame);
    await Promise.all(el.getAnimations().map(a => a.finished));
  });
}

async function fits(locator) {
  await expect(locator).toBeVisible();
  expect(await locator.evaluate(el => {
    const r = el.getBoundingClientRect();
    return r.left >= -1 && r.right <= innerWidth + 1 && el.scrollWidth <= el.clientWidth + 1;
  }), "按钮或面板被横向裁切").toBeTruthy();
}

for (const [name, mobile, reduced] of [["桌面", false, false], ["窄屏", true, false], ["减少动态效果", false, true]]) {
  test.describe(name, () => {
    test.use({
      viewport: mobile ? { width: 390, height: 844 } : { width: 1440, height: 900 },
      reducedMotion: reduced ? "reduce" : "no-preference",
    });

    test("配对面板进出、键盘关闭和焦点复位", async ({ page }) => {
      await page.goto("/nodes");
      const open = page.getByRole("button", { name: "配对设备" });
      await fits(open);
      // Slow only Chromium's compositor, leaving the page's JS timers
      // untouched. A wall-clock unmount must not truncate a slow exit.
      const clock = reduced ? null : await page.context().newCDPSession(page);
      await clock?.send("Animation.setPlaybackRate", { playbackRate: 0.2 });
      await record(page, ".ui-dlgc__panel");
      await open.click();
      const dialog = page.getByRole("dialog");
      const panel = dialog.locator(".ui-dlgc__panel");
      await expect(dialog.getByLabel("设备名称")).toBeFocused();
      await settle(panel);
      await fits(panel);
      const end = await panel.boundingBox();
      if (mobile) expect(Math.abs(end.y + end.height - 844)).toBeLessThan(2);
      if (reduced) {
        expect(await panel.evaluate(el => parseFloat(getComputedStyle(el).animationDuration))).toBeLessThanOrEqual(0.01);
      }
      await dialog.getByLabel("设备名称").fill("MacBook Pro");
      await expect(dialog).toContainText("macbook-pro");
      await capture(page, "pair");
      await page.keyboard.press("Escape");
      await expect(dialog).toBeHidden();
      const frames = await readFrames(page);
      await clock?.send("Animation.setPlaybackRate", { playbackRate: 1 });
      await clock?.detach();
      await expect(open).toBeFocused();
      if (reduced) {
        expect(frames.filter(f => f.opacity > 0 && f.opacity < 1).length).toBeLessThanOrEqual(1);
      } else {
        for (const exiting of [false, true]) {
          const series = frames.filter(f => f.exiting === exiting)
            .map(f => mobile ? f.y - end.y : 1 - f.opacity);
          expect(series.length, "缺少动画过程帧").toBeGreaterThan(2);
          const delta = (series.at(-1) - series[0]) * (exiting ? 1 : -1);
          expect(delta, "进出方向或幅度异常").toBeGreaterThan(mobile ? 30 : 0.25);
          const key = frames.find(f => f.exiting === exiting && f.seconds);
          expect(key.seconds).toBeGreaterThanOrEqual(0.1);
          expect(key.seconds).toBeLessThanOrEqual(0.35);
          if (exiting) expect(series.at(-1), "退场动画提前截断").toBeGreaterThan(mobile ? end.height * 0.65 : 0.7);
        }
      }
    });

    test("飞书的展示模式点了就存，接入表单里改了又关掉的不存", async ({ page, request }) => {
      const config = "/api/v1/channels/feishu/config";
      await page.goto("/settings?section=feishu");
      const manual = page.getByRole("button", { name: "手动接入" }), lark = page.getByRole("radio", { name: "Lark 国际版" }), home = page.getByRole("radio", { name: "飞书国内版" });
      await fits(manual);
      await fits(page.getByRole("button", { name: "扫码接入" }));
      await capture(page, "channels");
      await manual.click();
      await expect(home).toBeChecked();
      await lark.scrollIntoViewIfNeeded();
      await fits(lark);
      await fits(home);
      await lark.click();
      await expect(lark).toBeChecked();
      await page.keyboard.press("Escape");
      await expect(manual).toBeVisible();
      await page.reload();
      await manual.click();
      await expect(home).toBeChecked();
      expect((await (await request.get(config)).json()).brand || "feishu").toBe("feishu");

      expect((await request.put(config, { data: { mode: "http", base_url: "http://127.0.0.1:1", show_process: false } })).ok()).toBeTruthy();
      await page.reload();
      const live = page.getByRole("radio", { name: "过程卡片" }), quiet = page.getByRole("radio", { name: "结果卡片" });
      await expect(quiet).toBeChecked();
      await expect(page.getByText(/用表情示意/)).toBeVisible();
      await fits(live);
      await fits(quiet);
      await live.click();
      await expect(live).toBeChecked();
      await expect(page.getByText(/边做边更新卡片/)).toBeVisible();
      await capture(page, "streaming");
      await expect.poll(async () => (await (await request.get(config)).json()).show_process).toBe(true);
      await page.reload();
      await expect(live).toBeChecked();
    });
  });
}
