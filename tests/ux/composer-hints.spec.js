import { writeFile } from "node:fs/promises";
import { join } from "node:path";
import { asking as claude } from "./asking.js";
import { decider, useDecider } from "./decider.js";
import { laptop } from "./device.js";
import { test, expect, capture } from "./fixture.js";

test.use({ entry: "domain", viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true });
const box = page => page.locator("main .composer-editor [role=textbox]:visible");
const rest = page => page.locator("[data-rest-hint]");
const send = async (page, words) => {
  await box(page).fill(words);
  await page.getByRole("button", { name: "发送消息", exact: true }).tap();
  await expect(box(page)).toHaveValue("");
};

// scrollWidth 量不出末尾半个字被裁，逐行量文字本身、点击位置和相邻按钮。
function layout(hint) {
  const editor = hint.parentElement.querySelector(".composer-editor [role=textbox]");
  const area = editor.getBoundingClientRect();
  const buttons = [...hint.closest(".composer").querySelectorAll(".cbar button")].filter(el => el.offsetWidth);
  const bad = [];
  const rect = hint.getBoundingClientRect();
  if (rect.left < 0 || rect.top < 0 || rect.right > innerWidth || rect.bottom > innerHeight)
    bad.push({ outside: rect.toJSON() });
  const range = document.createRange();
  range.selectNodeContents(hint);
  const lines = [...range.getClientRects()];
  if (!lines.length) bad.push("没有可读文字");
  for (const line of lines) {
    if (line.left < 0 || line.top < 0 || line.right > innerWidth || line.bottom > innerHeight)
      bad.push({ outsideLine: line.toJSON() });
    if (line.left < area.left - 1 || line.right > area.right + 1 || line.top < area.top - 1 || line.bottom > area.bottom + 1)
      bad.push({ clipped: line.toJSON(), editor: area.toJSON() });
    if (document.elementFromPoint(line.left + line.width / 2, line.top + line.height / 2)?.closest("[role=textbox]") !== editor)
      bad.push("点提示不能输入");
  }
  for (const button of buttons) {
    const b = button.getBoundingClientRect();
    if ((b.left < area.right && b.right > area.left && b.top < area.bottom && b.bottom > area.top) ||
        b.left < 0 || b.right > innerWidth || b.bottom > innerHeight ||
        (!button.disabled && !button.contains(document.elementFromPoint(b.left + b.width / 2, b.top + b.height / 2))))
      bad.push({ button: button.getAttribute("aria-label"), bounds: b.toJSON() });
  }
  return bad;
}

// 用设置页同步字号，正在跑的任务保持在同一个页面，不靠延时猜测发送窗口。
async function sizes(page, settings, id, compact, full) {
  const hint = rest(page), input = box(page);
  await input.blur();
  await expect(input).toHaveAttribute("aria-placeholder", full);
  await expect(input).toHaveAccessibleName(full);
  await expect(hint).toHaveText(compact);
  await expect(hint).toHaveAttribute("aria-hidden", "true");
  expect(await input.evaluate(el => getComputedStyle(el.closest(".composer-box").querySelector(".composer-hint")).opacity)).toBe("0");
  for (const scale of [100, 150]) {
    const slider = settings.getByRole("slider", { name: "对话正文", exact: true });
    if (scale === 150) await slider.press("End");
    else if (await slider.getAttribute("aria-valuenow") !== "100") await settings.getByRole("button", { name: "恢复默认字号", exact: true }).click();
    await expect(slider).toHaveAttribute("aria-valuenow", String(scale));
    for (const width of [390, 320]) {
      await page.setViewportSize({ width, height: 844 });
      await expect(hint).toHaveCSS("font-size", scale === 150 ? "24px" : "16px");
      // WebKit rounds the intersection ratio for fractional line heights.
      // layout() checks the complete rectangle, every line and every hit target.
      await expect(hint).toBeInViewport();
      await expect(page.locator("[data-composer-add]")).toBeVisible();
      await expect(page.locator(".companion-composer").getByRole("button", { name: "停止执行", exact: true })).toBeVisible();
      if (id === "default") await expect(page.locator("[data-perm-trigger]")).toBeVisible();
      await expect.poll(() => hint.evaluate(layout), { message: compact + " " + width + "px " + scale + "%" }).toEqual([]);
      await capture(page, id + "-" + width + "-" + scale);
    }
  }
  await input.tap();
  await expect(hint).toHaveCount(0);
  await expect(input).toHaveAttribute("aria-placeholder", full);
  await expect(input).toHaveAccessibleName(full);
  expect(await input.evaluate(el => getComputedStyle(el.closest(".composer-box").querySelector(".composer-hint")).opacity)).toBe("1");
}

test.describe("默认权限", () => {
  test.use({ here: false });
  test("手机进行中补充会默认排队，放大字号后权限、停止、输入法选字都能用", async ({ page, request, site, context }) => {
    const device = await laptop(request, site);
    try {
      await page.goto("/c");
      await expect(rest(page)).toHaveText("描述任务…");
      await send(page, "整理值班手册");
      const job = await device.turn();
      job.writes("正在查手册。");
      await expect(page.locator("[data-live-activity]")).toContainText("正在查手册。");
      await expect(page.locator("[data-perm-trigger]")).toBeVisible();
      await expect(page.locator("[data-perm-trigger]")).toContainText("完全放开");
      const settings = await context.newPage();
      await settings.goto("/settings?section=appearance");
      await sizes(page, settings, "default", "默认排队", "接着说，默认排队，可手动插话…");
      await box(page).fill("补充一条");
      expect(await box(page).evaluate(el => [{ isComposing: true }, { keyCode: 229 }].every(flags =>
        el.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", ctrlKey: true, bubbles: true, cancelable: true, ...flags }))))).toBe(true);
      await expect(box(page)).toHaveValue("补充一条");
      await expect(page.locator("[data-user-message]")).toHaveCount(1);
      job.ends("手册已整理。");
      await expect(page.locator("[data-turn-answer]").last()).toContainText("手册已整理。");
      await expect(box(page)).toHaveValue("补充一条");

      // 无头浏览器不保证使用往返缓存。模拟文档生命周期，仍由真实 Hub
      // 重新建立事件流并回读状态。下面另一条用例保留实际整页跳转与刷新。
      await page.evaluate(() => window.dispatchEvent(new PageTransitionEvent("pagehide", { persisted: true })));
      const [events, status] = await Promise.all([
        page.waitForResponse("**/api/v1/events"),
        page.waitForResponse("**/api/v1/status"),
        page.evaluate(() => window.dispatchEvent(new PageTransitionEvent("pageshow", { persisted: true }))),
      ]);
      expect(events.ok() && status.ok()).toBe(true);
      await expect(box(page)).toHaveValue("补充一条");
      await expect(page.locator("[data-turn-answer]").last()).toContainText("手册已整理。");
    } finally { device.leave(); }
  });
});

test.describe("已有自动权限", () => {
  test.use({ initialPermission: "auto", claude });
  test("手机区分默认排队、审批后送达和可直接改口", async ({ page, request, hubHome, context }) => {
    test.setTimeout(60000);
    const tier = await request.put("/api/v1/tiers/workhorse", { data: { candidates: [{ harness: "cc" }], is_default: true } });
    expect(tier.ok(), await tier.text()).toBeTruthy();
    const settings = await context.newPage();
    await settings.goto("/settings?section=appearance");
    await page.goto("/c");
    const until = join(hubHome, "finish");
    const steps = [{ name: "Bash", input: { command: "ls 手册" }, until }];
    await send(page, "几步一起 " + Buffer.from(JSON.stringify(steps)).toString("base64"));
    // 过程展开时命令只写在上面那一行，收着时写在状态行，看得见就行。
    await expect(page.locator("main").getByText("ls 手册").first()).toBeVisible();
    await sizes(page, settings, "next", "默认排队", "接着说，默认排队，发送后可选择停下当前轮…");
    await send(page, "再整理项目说明");
    await expect(page.locator("[data-waiting]")).toHaveCount(1);
    await writeFile(until, "");
    await expect(page.locator("[data-waiting]")).toHaveCount(0);
    await expect(page.getByText("办好了")).toBeVisible();

    await page.goto("/c");
    await send(page, "打个标记 touch " + join(hubHome, "marked"));
    const card = page.locator("[data-approval-card]");
    await expect(card).toBeVisible();
    await sizes(page, settings, "approval", "审批后送达", "它在等你批准，现在说的要等你点过以后才送到…");
    const words = "标记不打了，改成说说今天几号";
    const service = await decider({ [words]: ["instead"] });
    try {
      await useDecider(request, service);
      await page.reload();
      await expect(card).toBeVisible();
      await sizes(page, settings, "change", "可直接改口", "它在等你批准，改了主意就直接说…");
      await send(page, words);
      await expect(card).toHaveCount(0);
      await expect(page.getByText("听到了：" + words)).toBeVisible();
    } finally { service.close(); }
  });
});
