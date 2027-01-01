import { openFixtureDatabase } from "./fixture-db.js";
import { join } from "node:path";
import { test, expect, capture, settingsSection, settledPanel, visit, wear } from "./fixture.js";

const px = (locator, prop = "fontSize") => locator.evaluate((el, prop) => parseFloat(getComputedStyle(el)[prop]), prop);

/** 一条对话，四样都有：本人的话、正文、代码块、命令输出。 */
async function conversation(page, hubHome) {
  await page.goto("/c");
  await page.locator("main .composer-editor [role=textbox]").fill("执行两组命令 [FAKE:STREAM]");
  await page.getByRole("button", { name: "发送消息", exact: true }).click();
  // 最后一段在草稿里也能看到。等正式回答落到消息行，才插入用来量字号的下一条。
  await expect(page.locator('[id^="reply-"]').getByText("检查完成，可以继续。", { exact: true })).toBeVisible({ timeout: 20000 });
  const thread = new URL(page.url()).pathname.split("/").pop();
  const db = openFixtureDatabase(join(hubHome, "alex.db"));
  try {
    db.prepare("INSERT INTO messages(id,thread_id,sender_type,sender_id,direction,content,created_at) VALUES(?,?,?,?,?,?,?)")
      .run("msg_sizes", thread, "assistant", "fake", "outbound", "改好了，先看 `make regression` 的结果。\n\n```bash\nmake regression --only 登录页\n```", new Date(Date.now() + 1000).toISOString());
  } finally { db.close(); }
  return "/c/" + thread;
}

async function sizes(page) {
  await page.reload();
  const step = page.locator("main [data-f=proc]").first();
  if (await step.getAttribute("aria-expanded") === "false") await step.click();
  if (!(await page.locator("[data-shell-card]").first().isVisible())) await page.locator("[data-trace-cmd]").first().click();
  await expect(page.locator("[data-shell-card]").first()).toBeVisible();
  await settledPanel(page.locator("[data-trace-disclosure]").first());
  const prose = page.locator(".alex-codex-prose").filter({ hasText: "改好了" });
  return {
    prose: await px(prose.locator("p").first()),
    inline: await px(prose.locator("p code")),
    mine: await px(page.locator("[data-user-message]").getByText("执行两组命令")),
    input: await px(page.locator("main .composer-editor [role=textbox]")),
    block: await px(prose.locator("pre")),
    shell: await px(page.locator("[data-shell-card]").first().locator("pre")),
  };
}

async function tabInView(page) {
  const selected = page.getByRole("tablist", { name: "打开着的" }).getByRole("tab", { selected: true });
  await expect(selected).toHaveAttribute("title", /^执行两组命令/);
  await expect(page.getByRole("button", { name: "外观和退出登录", exact: true })).toBeVisible();
  await expect.poll(() => selected.evaluate(tab => {
    const rect = el => el.getBoundingClientRect();
    const left = rect(tab.parentElement.querySelector("[data-tid=home]")).right;
    const right = rect(document.querySelector(".topbar")).left;
    const title = tab.querySelector(".tt");
    const visible = [tab, tab.querySelector(".amark"), title, tab.querySelector(".x")].every(el => {
      const r = rect(el);
      return r.left >= left - 1 && r.right <= right + 1 && r.width > 0;
    });
    return visible && rect(title).width >= 2 * parseFloat(getComputedStyle(title).fontSize);
  }), { message: "总台和右上角之间看得见选中会话、执行器、标题开头及关闭按钮" }).toBe(true);
}

const slide = async (page, name, key) => {
  const slider = page.getByRole("slider", { name, exact: true });
  await slider.focus();
  await page.keyboard.press(key);
  return slider;
};

test.describe("域名入口", () => {
  test.use({ entry: "domain" });
  test("在另一标签页调整正文与代码字号，会话同步且不丢输入", async ({ page, context, hubHome }) => {
    const talk = await conversation(page, hubHome);
    await page.goto(talk);
    const article = page.locator(".alex-codex-prose").filter({ hasText: "改好了" });
    const prose = article.locator("p").first(), code = article.locator("pre").first();
    await expect(code).toBeVisible();
    const before = { text: await px(prose), code: await px(code) };
    const composer = page.locator("main .composer-editor [role=textbox]:visible");
    await composer.fill("还需要核对一份记录");
    await page.evaluate(() => { window.originalEditor = document.querySelector("main .composer-editor [role=textbox]"); });
    const settings = await context.newPage();
    try {
      await settings.goto("/settings?section=appearance");
      await slide(settings, "对话正文", "End");
      await expect.poll(() => px(prose)).toBeCloseTo(before.text * 1.5, 1);
      expect(await px(code)).toBe(before.code);
      await slide(settings, "代码和命令输出", "Home");
      await expect.poll(() => px(code)).toBeCloseTo(before.code * 0.85, 1);
      expect(await px(prose)).toBeCloseTo(before.text * 1.5, 1);
      await capture(page, "other-tab-sized");
      await settings.getByRole("button", { name: "恢复默认字号" }).click();
      await expect.poll(() => px(prose)).toBe(before.text);
      await expect.poll(() => px(code)).toBe(before.code);
      await expect(composer).toHaveValue("还需要核对一份记录");
      expect(await composer.evaluate(el => el === window.originalEditor)).toBe(true);
    } finally {
      await settings.close();
    }
  });
  for (const width of [390, 1440])
    test(width + "px 对话正文和代码的字号分开调，刷新后还在，页面不横向滚动", async ({ page, hubHome }) => {
      test.setTimeout(75_000); // 前后十多次整页跳转，单步期限不变
      await page.setViewportSize({ width, height: 860 });
      const talk = await conversation(page, hubHome);
      const before = await sizes(page);

      await page.goto("/");
      await visit(page, "设置");
      await settingsSection(page, "appearance", "外观");
      const sample = page.getByRole("region", { name: "示例" });
      const shown = { prose: await px(sample.locator("p").first()), block: await px(sample.locator("pre")) };
      const text = await slide(page, "对话正文", "End");
      await expect(text).toHaveAttribute("aria-valuetext", "150%");
      expect(await px(sample.locator("p").first())).toBeGreaterThan(shown.prose * 1.4);
      expect(await px(sample.locator("pre"))).toBe(shown.block);
      await capture(page, "largest-text");

      await page.goto(talk);
      const bigger = await sizes(page);
      for (const part of ["prose", "inline", "mine", "input"]) expect(bigger[part], part).toBeCloseTo(before[part] * 1.5, 1);
      for (const part of ["block", "shell"]) expect(bigger[part], part).toBe(before[part]);
      if (width === 1440) await tabInView(page);
      await capture(page, "largest-conversation");

      await page.goto("/settings?section=appearance");
      await expect(page.getByRole("slider", { name: "对话正文", exact: true })).toHaveAttribute("aria-valuenow", "150");
      await slide(page, "代码和命令输出", "End");
      await page.goto(talk);
      const both = await sizes(page);
      for (const part of ["block", "shell"]) expect(both[part], part).toBeCloseTo(before[part] * 1.5, 1);
      expect(both.prose).toBe(bigger.prose);
      if (width === 1440) await tabInView(page);
      await capture(page, "largest-both");
      if (width === 390) {
        const hint = page.locator("[data-rest-hint]");
        await expect(hint).toBeVisible();
        await expect(page.locator("main .composer-editor [role=textbox]:visible")).toHaveAccessibleName(/^接着说《执行两组命令.*》$/);
        expect(await px(hint)).toBeCloseTo(both.input, 1);
        expect(await hint.evaluate(el => el.scrollWidth - el.clientWidth), "放大字号的提示也能读全").toBeLessThanOrEqual(1);
      }
      for (const path of [talk, "/", "/missions", "/knowledge", "/settings?section=appearance"]) {
        await page.goto(path);
        await expect(page.locator("main, h1").first()).toBeVisible();
        expect(await page.evaluate(() => [document.documentElement.scrollWidth, document.querySelector("main")?.scrollLeft ?? 0]), path).toEqual([width, 0]);
      }

      await page.goto("/settings?section=appearance");
      await page.getByRole("button", { name: "恢复默认字号", exact: true }).click();
      await page.goto(talk);
      expect(await sizes(page)).toEqual(before);
    });
});

test.describe("手机", () => {
  test.use({ hasTouch: true, isMobile: true, viewport: { width: 390, height: 844 } });
  test("正文调到最小，输入框也不小于 16，点进去页面不会放大", async ({ page }) => {
    await page.goto("/settings?section=appearance");
    const text = await slide(page, "对话正文", "Home");
    await expect(text).toHaveAttribute("aria-valuetext", "85%");
    for (const path of ["/c", "/"]) {
      await page.goto(path);
      expect(await px(page.locator("main .composer-editor [role=textbox]").first()), path).toBe(16);
    }
  });
});

test("深色和字号在页面露面之前就用上，设置里的开关和侧栏的是同一个", async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 860 });
  await page.goto("/settings?section=appearance");
  await page.getByRole("radiogroup", { name: "主题", exact: true }).getByRole("radio", { name: "深色", exact: true }).click();
  await slide(page, "对话正文", "End");
  await expect(page.locator("html")).toHaveAttribute("data-theme", "dark");
  await page.addInitScript(() => {
    new MutationObserver((_, all) => {
      if (!document.getElementById("root")?.firstElementChild) return;
      all.disconnect();
      window.atFirst = [document.documentElement.dataset.theme, document.documentElement.style.getPropertyValue("--type-scale-text")];
    }).observe(document, { childList: true, subtree: true });
  });
  await page.reload();
  await expect(page.getByRole("radiogroup", { name: "主题", exact: true }).getByRole("radio", { name: "深色", exact: true })).toBeChecked();
  expect(await page.evaluate(() => window.atFirst)).toEqual(["dark", "1.5"]);
  await wear(page, "浅色");
  await expect(page.getByRole("radiogroup", { name: "主题", exact: true }).getByRole("radio", { name: "浅色", exact: true })).toBeChecked();
  await expect(page.locator("html")).toHaveAttribute("data-theme", "light");
});

test("主题默认跟随系统，系统一变就跟着变，自己选过就不再跟，还能选回来", async ({ page }) => {
  const html = page.locator("html"), pick = (name) => page.getByRole("radiogroup", { name: "主题", exact: true }).getByRole("radio", { name, exact: true });
  await page.emulateMedia({ colorScheme: "light" });
  await page.goto("/settings?section=appearance");
  await expect(pick("跟随系统")).toBeChecked();
  await expect(html).toHaveAttribute("data-theme", "light");
  await page.emulateMedia({ colorScheme: "dark" });
  await expect(html).toHaveAttribute("data-theme", "dark");
  await pick("浅色").click();
  await expect(html).toHaveAttribute("data-theme", "light");
  await page.reload();
  await expect(html).toHaveAttribute("data-theme", "light");
  await pick("跟随系统").click();
  await expect(html).toHaveAttribute("data-theme", "dark");
  await page.reload();
  await expect(pick("跟随系统")).toBeChecked();
  await page.emulateMedia({ colorScheme: "light" });
  await expect(html).toHaveAttribute("data-theme", "light");
});
