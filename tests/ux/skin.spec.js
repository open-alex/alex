import { test, expect, capture, wear } from "./fixture.js";

test.use({ entry: "domain", colorScheme: "light", permissions: ["clipboard-read", "clipboard-write"] });

const settings = "/settings?section=appearance";
const editor = (page, mode) => page.locator(`[data-skin-editor="${mode}"]`);
const control = (where, role, name) => where.getByRole(role, { name, exact: true });
const preset = (page, mode) => control(editor(page, mode), "combobox", "配色预设");
const ink = (page, name) => page.evaluate((name) => getComputedStyle(document.documentElement).getPropertyValue(name).trim().toUpperCase(), name);
const colour = (page, value) => expect.poll(() => ink(page, "--surface")).toBe(value);
const fits = async (where) => expect(await where.evaluate((e) => e.scrollWidth - e.clientWidth)).toBeLessThanOrEqual(1);
async function edit(page, label, value) {
  const input = editor(page, "light").getByLabel(label, { exact: true });
  await input.fill(value);
  await input.press("Enter");
}

test("浅深预设各自保存，系统和侧栏共用同一套选择，首帧已经着色", async ({ page }) => {
  await page.goto(settings);
  const light = preset(page, "light"), dark = preset(page, "dark");
  await expect(light).toHaveValue("codex");
  await expect(dark).toHaveValue("codex");
  await colour(page, "#FFFFFF");
  expect(await ink(page, "--ink")).toBe("#0D0D0D");
  expect(await ink(page, "--skin-accent")).toBe("#0285FF");
  await expect(control(editor(page, "light"), "slider", "对比度")).toHaveValue("45");
  await expect(control(editor(page, "dark"), "slider", "对比度")).toHaveValue("60");
  await page.emulateMedia({ colorScheme: "dark" });
  await colour(page, "#181818");
  expect(await ink(page, "--skin-accent")).toBe("#339CFF");
  await dark.selectOption("dracula");
  await light.selectOption("catppuccin");
  await colour(page, "#282A36");
  expect(await ink(page, "--skin-accent")).toBe("#FF79C6");
  await capture(page, "two-themes");
  await page.addInitScript(() => {
    const first = new MutationObserver(() => {
      if (!document.getElementById("root")?.firstElementChild) return;
      first.disconnect();
      window.firstSkin = [document.documentElement.dataset.theme, getComputedStyle(document.documentElement).getPropertyValue("--surface").trim()];
    });
    first.observe(document, {childList: true, subtree: true});
  });
  await page.reload();
  await expect(dark).toHaveValue("dracula");
  expect(await page.evaluate(() => window.firstSkin)).toEqual(["dark", "#282A36"]);
  await page.emulateMedia({ colorScheme: "light" });
  await colour(page, "#EFF1F5");
  expect(await ink(page, "--skin-accent")).toBe("#8839EF");
  await wear(page, "深色");
  await colour(page, "#282A36");
  await dark.selectOption("alex");
  await colour(page, "#18191E");
  await expect(light).toHaveValue("catppuccin");
  await dark.selectOption("codex");
  await colour(page, "#181818");
});

test("改字体、三色和对比度后，总台、菜单、项目、输入框、代码与图使用同一主题", async ({ page }) => {
  await page.goto(settings);
  await expect(preset(page,"light")).toBeVisible();
  await edit(page, "背景色", "#FFFAF0");
  await edit(page, "前景色", "#221932");
  await edit(page, "强调色", "#773399");
  await edit(page, "界面字体", "Georgia");
  await edit(page, "代码字体", "Courier New");
  const side = control(editor(page, "light"), "switch", "半透明侧栏");
  if (!await side.isChecked()) await side.click();
  const contrast = control(editor(page,"light"), "slider", "对比度");
  const before = await ink(page, "--border");
  await contrast.press("End");
  await expect(contrast).toHaveValue("100");
  expect(await ink(page, "--border")).not.toBe(before);
  const pointers = control(page, "switch", "使用手形光标");
  if (await pointers.isChecked()) await pointers.click();
  await expect(page.locator(".hm-nav a").first()).toHaveCSS("cursor", "default");
  await pointers.click();
  await page.reload();
  await expect(contrast).toHaveValue("100");
  await expect(side).toBeChecked();
  await expect(pointers).toBeChecked();
  await colour(page, "#FFFAF0");
  await expect(page.locator(".hm-nav a").first()).toHaveCSS("cursor", "pointer");
  await expect(page.locator(".sb").first()).toHaveCSS("backdrop-filter", /blur/);
  await page.goto("/projects");
  await expect(control(page, "heading", "项目")).toHaveCSS("color", "rgb(34, 25, 50)");
  await expect(control(page, "heading", "项目")).toHaveCSS("font-family", /Georgia/);
  await capture(page, "projects");
  await page.goto("/");
  await expect(page.locator("main textarea:visible")).toHaveCSS("font-family", /Georgia/);
  await expect(page.locator(".hm-nav a").first()).toHaveCSS("font-family", /Georgia/);
  await expect(page.locator(".app-name")).toHaveCSS("color", "rgb(34, 25, 50)");
  await page.goto("/c");
  await page.locator("main textarea:visible").fill("照着说：\n\n正文\n\n```js\nconsole.log(42)\n```\n\n```mermaid\nflowchart LR\n A[开始] --> B[结束]\n```");
  await control(page, "button", "发送消息").click();
  const answer = page.locator("[data-turn-answer]").last();
  await expect(answer.locator("p").first()).toHaveCSS("font-family", /Georgia/);
  await expect(answer.locator("pre").first()).toHaveCSS("font-family", /Courier New/);
  const img = answer.locator("[data-diagram] figure img");
  await expect(img).toBeVisible();
  // Mermaid may encode text color as a CSS calculation. Inspect the drawn
  // pixels rather than depending on how its SVG happens to express the color.
  const painted = await img.evaluate(async (e) => {
    await e.decode();
    const ctx = Object.assign(document.createElement("canvas"), { width: e.width * 2, height: e.height * 2 }).getContext("2d");
    ctx.drawImage(e, 0, 0, ctx.canvas.width, ctx.canvas.height);
    const pixels = ctx.getImageData(0, 0, ctx.canvas.width, ctx.canvas.height).data;
    const has = (r, g, b) => {
      for (let i = 0; i < pixels.length; i += 4) if (pixels[i + 3] === 255 &&
        Math.abs(pixels[i] - r) + Math.abs(pixels[i+1] - g) + Math.abs(pixels[i+2] - b) <= 4) return true;
      return false;
    };
    return { text: has(34, 25, 50), background: has(255, 250, 240) };
  });
  expect(painted).toEqual({ text: true, background: true });
  await capture(page, "reply");
});

test("320px 导入自有主题，非法内容不改原值，浅深及字号互不覆盖", async ({ page }) => {
  await page.setViewportSize({ width: 320, height: 780 });
  await page.goto(settings);
  const target = editor(page, "light");
  await expect(target).toBeVisible();
  await preset(page, "light").selectOption("catppuccin");
  await control(page, "slider", "对话正文").press("End");
  await control(target, "button", "复制主题").click();
  const raw = await page.evaluate(() => navigator.clipboard.readText());
  const config = JSON.parse(raw);
  expect(config).toMatchObject({ format: "alex-theme", version: 1, mode: "light", skin: { accent: "#8839EF", contrast: 45 } });
  await preset(page, "light").selectOption("codex");
  await control(target, "button", "导入").click();
  const dialog = page.getByRole("dialog");
  const input = dialog.getByRole("textbox");
  for (const value of ["not JSON", { ...config, mode: "dark" }, { ...config, skin: { ...config.skin, contrast: 101 } },
    { ...config, skin: { ...config.skin, foreground: config.skin.background } }, { ...config, skin: { ...config.skin, uiFont: "url(no)" } }]) {
    await input.fill(typeof value === "string" ? value : JSON.stringify(value));
    await control(dialog, "button", "应用主题").click();
    await expect(dialog.getByRole("alert")).toBeVisible();
    expect(await ink(page, "--skin-accent")).toBe("#0285FF");
  }
  await fits(dialog);
  await capture(page, "invalid");
  await input.fill(raw);
  await control(dialog, "button", "应用主题").click();
  await expect(dialog).toBeHidden();
  await page.reload();
  await colour(page, "#EFF1F5");
  await expect(preset(page, "dark")).toHaveValue("codex");
  await expect(control(page, "slider", "对话正文")).toHaveValue("150");
  await fits(page.locator("main"));
  await fits(target);
  await target.scrollIntoViewIfNeeded();
  await capture(page,"phone");
});
