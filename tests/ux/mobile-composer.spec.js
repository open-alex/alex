import { writeFile } from "node:fs/promises";
import { test, expect, capture, wearSkin } from "./fixture.js";

// 完全放开但没回报实际权限的 Claude 会在输入框上方留下两行说明。
const claude = `#!${process.execPath}
const args = process.argv.slice(2);
if (args[0] !== "-p") { console.log("2.1.0"); process.exit(0); }
const id = args.includes("--resume") ? args[args.indexOf("--resume") + 1] : require("node:crypto").randomUUID();
const line = (v) => console.log(JSON.stringify({ ...v, session_id: id }));
line({ type: "system", subtype: "init" });
const text = "Claude 收到了";
line({ type: "assistant", message: { content: [{ type: "text", text }] } });
line({ type: "result", subtype: "success", is_error: false, result: text, usage: { input_tokens: 1, output_tokens: 1 } });
`;

// 等按钮稳定再点会漏掉中间的遮挡。每一帧都量可见范围，在按钮上中下各试一次命中。
async function observe(page) {
  await page.evaluate(() => {
    window.framesSeen = [];
    const frame = (t) => {
      if (!window.framesSeen) return;
      requestAnimationFrame(frame);
      const box = document.querySelector(".companion-composer");
      const nav = document.querySelector(".mob-bnav");
      if (!box || !nav) return;
      const style = getComputedStyle(nav.closest(".mob-bnav-wrap"));
      const top = style.visibility === "visible" && +style.opacity > 0 ? nav.getBoundingClientRect().top : innerHeight;
      const view = visualViewport.height + visualViewport.offsetTop;
      const bottom = box.getBoundingClientRect().bottom;
      const controls = [...box.querySelectorAll(".composer-editor [role=textbox], .cbar button")].filter((el) => el.offsetWidth);
      const bad = [];
      let low = 0;
      for (const el of controls) {
        const b = el.getBoundingClientRect();
        low = Math.max(low, b.bottom);
        const misses = [b.top + 5, b.top + b.height / 2, b.bottom - 5].filter((y) => !el.contains(document.elementFromPoint(b.x + b.width / 2, y)));
        if (b.bottom > Math.min(top, view, bottom) + 0.5 || (!el.disabled && misses.length))
          bad.push({ name: el.getAttribute("aria-label") || "输入框", bottom: b.bottom, misses });
      }
      window.framesSeen.push({ t: Math.round(t), note: !!document.querySelector("[data-perm-note]"), top, view, bottom, low, bad });
    };
    requestAnimationFrame(frame);
  });
}

// 无头浏览器没有软键盘。分几步缩放可见范围，覆盖键盘先收和输入框先失去焦点两种顺序。
const keyboard = (page, heights) => page.evaluate(async (heights) => {
  for (const height of heights) {
    Object.defineProperty(visualViewport, "height", { value: innerHeight - height, configurable: true });
    visualViewport.dispatchEvent(new Event("resize"));
    await new Promise(requestAnimationFrame);
  }
}, heights);

const settled = (page) => page.waitForFunction(() => [...document.querySelectorAll(".companion-composer-dock, .companion-composer, .mob-bnav-wrap")]
  .every((el) => !el.getAnimations().some((a) => a.playState === "running")));

for (const width of [390, 320]) {
  test.describe(width + "px", () => {
    test.use({ entry: "domain", claude, viewport: { width, height: 880 }, hasTouch: true, isMobile: width === 320 });
    for (const calm of [false, true]) test((calm ? "减弱动效" : "正常动效") + "，权限提示出现和键盘收放时，附件、权限和发送始终按得到", async ({ page, request }) => {
      await page.emulateMedia({ reducedMotion: calm ? "reduce" : "no-preference" });
      const tier = await request.put("/api/v1/tiers/workhorse", { headers: { "X-Alex-Web": "1" }, data: { candidates: [{ harness: "cc" }], is_default: true } });
      expect(tier.ok()).toBeTruthy();
      await page.goto("/c");
      const box = page.locator("main .composer-editor [role=textbox]:visible");
      const send = page.getByRole("button", { name: "发送消息" });
      const nav = page.locator(".mob-bnav");
      const dock = page.locator(".companion-composer-dock:visible");
      await expect(box).toBeVisible();
      await expect(nav).toBeVisible();
      const tabClearance = await dock.evaluate((el) => getComputedStyle(el).paddingBottom);
      await observe(page);
      await box.fill("先记下");
      // Focus arrives before the viewport shrinks. Keep the tab clearance
      // during that real gap, even if the animation is sampled late.
      await expect(nav).toBeHidden();
      await expect(dock).toHaveCSS("padding-bottom", tabClearance);
      await capture(page, "focus");
      await send.tap();
      const note = page.locator("[data-perm-note]");
      await expect(note).toContainText("没有回报实际权限");
      await expect(note).toContainText("尚未确认");
      const receipt = page.locator("[data-perm-trigger]:visible");
      await expect(receipt).toHaveText("未确认");
      await expect(receipt.locator('[data-ic="shield"]')).toBeVisible();
      await expect(page.locator(".composer[data-bypass]")).toHaveCount(0);
      expect(await note.evaluate((el) => el.offsetHeight / parseFloat(getComputedStyle(el).lineHeight))).toBeGreaterThan(1.5);
      await capture(page, "note");
      await expect(nav).toBeVisible();
      await settled(page);
      await capture(page, "rest");

      const fullHint = "接着说《先记下》";
      await expect(box).toHaveAttribute("aria-placeholder", fullHint);
      // 整页不横向滚动也可能只露出半个字。按真实字体量空框里可见的那句话。
      const fit = await box.evaluate(el => {
        const hint = el.closest(".composer-editor-wrap").querySelector("[data-rest-hint]") ?? el;
        const style = getComputedStyle(hint);
        const canvas = document.createElement("canvas").getContext("2d");
        canvas.font = [style.fontWeight, style.fontSize, style.fontFamily].join(" ");
        const text = hint === el ? el.getAttribute("aria-placeholder") : hint.textContent;
        return { text, needed: canvas.measureText(text).width,
          space: hint.clientWidth - parseFloat(style.paddingLeft) - parseFloat(style.paddingRight) };
      });
      expect(fit.needed, fit.text).toBeLessThanOrEqual(fit.space + 1);
      await expect(box).toHaveAccessibleName(fullHint);
      const rest = page.locator("[data-rest-hint]");
      await expect(rest).toHaveText("接着说…");
      await expect(rest).toBeVisible();
      expect(await box.evaluate(el => getComputedStyle(el.closest(".composer-box").querySelector(".composer-hint")).opacity)).toBe("0");
      await box.tap();
      await expect(rest).toHaveCount(0);
      await expect(box).toHaveAttribute("aria-placeholder", fullHint);
      expect(await box.evaluate(el => getComputedStyle(el.closest(".composer-box").querySelector(".composer-hint")).opacity)).toBe("1");
      await box.fill("再记下");
      await keyboard(page, [96, 192, 336]);
      await expect(nav).toBeHidden();
      await settled(page);
      await capture(page, "keyboard");
      if (width === 320) {
        await box.blur();
        await page.waitForTimeout(180); // 模拟失焦后软键盘仍在原位
        await expect(nav).toBeHidden();
      }
      await keyboard(page, [224, 80, 0]);
      if (width === 390) await box.blur();
      await expect(nav).toBeVisible();
      await settled(page);
      await capture(page, "typing");
      const frames = await page.evaluate(() => { const log = window.framesSeen; delete window.framesSeen; return log; });
      const path = test.info().outputPath("frames.json");
      await writeFile(path, JSON.stringify(frames, null, 2));
      await test.info().attach("frames", { path, contentType: "application/json" });

      for (const button of [page.locator("[data-composer-add]"), page.locator("[data-perm-trigger]")]) {
        await button.tap();
        await expect(button).toHaveAttribute("aria-expanded", "true");
        await page.keyboard.press("Escape");
        await expect(button).toHaveAttribute("aria-expanded", "false");
      }
      await send.tap();
      await expect(page.locator("[data-turn-answer]").filter({ hasText: "Claude 收到了" })).toHaveCount(2);
      expect(frames.some((f) => f.note && f.top < 880)).toBe(true);
      expect(frames.some((f) => f.view === 544 && f.low <= 544)).toBe(true);
      expect(frames.filter((f) => f.bad.length).slice(0, 3), "底栏、键盘或输入框边缘挡住了按钮").toEqual([]);

      if (width === 320 && calm) {
        const talk = page.url();
        await page.goto("/settings?section=appearance");
        await wearSkin(page, "light", "catppuccin");
        await page.goto(talk);
        await expect(page.locator("html")).toHaveAttribute("data-skin", "catppuccin");
        await expect(rest).toBeVisible();
        await expect(box).toHaveAccessibleName(/^接着说《.+》$/);
        expect(await rest.evaluate(el => {
          const input = el.parentElement.querySelector(".composer-editor [role=textbox]");
          return el.scrollWidth <= el.clientWidth + 1 &&
            getComputedStyle(el).fontFamily === getComputedStyle(input).fontFamily &&
            getComputedStyle(el).color === getComputedStyle(input.closest(".composer-box").querySelector(".composer-hint")).color;
        }), "换肤后沿用输入框字体与占位色，文字仍然完整").toBe(true);
        await capture(page, "rest-skin");
      }
    });
  });
}
