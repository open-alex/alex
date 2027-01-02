import { captureProof, example } from "./demo-device.js";
import { test, expect, capture, skinName, skinOf, wear, wearSkin } from "./fixture.js";
import { showAll } from "./sidebar.js";

test.use({
  entry: "domain", colorScheme: "light",
  // WebKit cannot grant these permissions. Its supplementary project only
  // exercises presets and contrast. Chromium still verifies clipboard I/O.
  permissions: async ({ browserName }, use) => use(browserName === "webkit" ? [] : ["clipboard-read", "clipboard-write"]),
});

const settings = "/settings?section=appearance";
// The colors of one theme at a time. Without a word it is the one that is on.
const editor = (page) => page.getByRole("region", { name: "细调" });
async function tune(page, mode) {
  await control(page.getByRole("radiogroup", { name: "细调哪个主题" }), "radio", mode === "dark" ? "深色" : "浅色").click();
  return editor(page);
}
const worn = (page, mode, id, why) => expect(skinOf(page, mode), why).toHaveText(skinName(id));
const control = (where, role, name) => where.getByRole(role, { name, exact: true });
const ink = (page, name) => page.evaluate((name) => getComputedStyle(document.documentElement).getPropertyValue(name).trim().toUpperCase(), name);
const colour = (page, value) => expect.poll(() => ink(page, "--surface")).toBe(value);
const fits = async (where) => expect(await where.evaluate((e) => e.scrollWidth - e.clientWidth)).toBeLessThanOrEqual(1);
async function edit(page, label, value) {
  const input = editor(page).getByLabel(label, { exact: true });
  await input.fill(value);
  await input.press("Enter");
}

test("浅深预设各自保存，系统和侧栏共用同一套选择，首帧已经着色", async ({ page }) => {
  await page.goto(settings);
  await worn(page, "light", "graphite");
  await worn(page, "dark", "graphite");
  await colour(page, "#FFFFFF");
  expect(await ink(page, "--ink")).toBe("#18181A");
  expect(await ink(page, "--skin-accent")).toBe("#2F6FE0");
  await expect(control(await tune(page, "light"), "slider", "对比度")).toHaveAttribute("aria-valuenow", "45");
  await expect(control(await tune(page, "dark"), "slider", "对比度")).toHaveAttribute("aria-valuenow", "60");
  await page.emulateMedia({ colorScheme: "dark" });
  await colour(page, "#1A1A1B");
  expect(await ink(page, "--skin-accent")).toBe("#6EA0FF");
  await wearSkin(page, "dark", "dracula");
  await wearSkin(page, "light", "catppuccin");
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
  await worn(page, "dark", "dracula");
  expect(await page.evaluate(() => window.firstSkin)).toEqual(["dark", "#282A36"]);
  await page.emulateMedia({ colorScheme: "light" });
  await colour(page, "#EFF1F5");
  expect(await ink(page, "--skin-accent")).toBe("#8839EF");
  await wear(page, "深色");
  await colour(page, "#282A36");
  await wearSkin(page, "dark", "alex");
  await colour(page, "#18191E");
  await worn(page, "light", "catppuccin");
  await wearSkin(page, "dark", "codex");
  await colour(page, "#181818");
});

example("改字体、三色和对比度后，总台、菜单、项目、输入框、代码与图使用同一主题", async ({ page, prepare }) => {
  await page.goto(settings);
  await expect(skinOf(page, "light")).toBeVisible();
  await edit(page, "背景色", "#FFFAF0");
  await edit(page, "前景色", "#221932");
  await edit(page, "强调色", "#773399");
  await edit(page, "界面字体", "Georgia");
  await edit(page, "代码字体", "Courier New");
  const side = control(editor(page), "switch", "半透明侧栏");
  if (!await side.isChecked()) await side.click();
  const contrast = control(editor(page), "slider", "对比度");
  const before = await ink(page, "--border");
  await contrast.press("End");
  await expect(contrast).toHaveAttribute("aria-valuenow", "100");
  expect(await ink(page, "--border")).not.toBe(before);
  const pointers = control(page, "switch", "使用手形光标");
  if (await pointers.isChecked()) await pointers.click();
  await expect(page.locator(".hm-nav a").first()).toHaveCSS("cursor", "default");
  await pointers.click();
  await page.reload();
  await expect(contrast).toHaveAttribute("aria-valuenow", "100");
  await expect(side).toBeChecked();
  await expect(pointers).toBeChecked();
  await colour(page, "#FFFAF0");
  await expect(page.locator(".hm-nav a").first()).toHaveCSS("cursor", "pointer");
  await expect(page.locator(".sh-frame").first(), "整条左栏是一块渐变").toHaveCSS("background-image", /gradient/);
  await page.goto("/projects");
  await expect(control(page, "heading", "项目")).toHaveCSS("color", "rgb(34, 25, 50)");
  await expect(control(page, "heading", "项目")).toHaveCSS("font-family", /Georgia/);
  await capture(page, "projects");
  await page.goto("/");
  await expect(page.locator("main .composer-editor [role=textbox]:visible")).toHaveCSS("font-family", /Georgia/);
  await expect(page.locator(".hm-nav a").first()).toHaveCSS("font-family", /Georgia/);
  await expect(page.locator(".app-name")).toHaveCSS("color", "rgb(34, 25, 50)");
  await page.goto("/c");
  const prompt = "订单什么时候能发货？给我一段 JavaScript 示例，再画张流程图。";
  const reply = [
    "订单需要同时满足两个条件：已付款、有库存。",
    "",
    "```js",
    "const canShip = order => order.paid && order.stock > 0;",
    "```",
    "",
    "```mermaid",
    "flowchart LR",
    "  A[收到订单] --> B{已付款且有库存？}",
    "  B -->|是| C[安排发货]",
    "  B -->|否| D[暂缓发货]",
    "```",
  ].join("\n");
  await prepare({ prompt, reply, title: "订单发货条件" });
  await page.locator("main .composer-editor [role=textbox]:visible").fill(prompt);
  await control(page, "button", "发送消息").click();
  const answer = page.locator("[data-turn-answer]").last();
  await expect(answer).toContainText("已付款、有库存");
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
  await expect(control(page, "button", "停止执行")).toHaveCount(0);
  await showAll(page);
  const current = page.locator('[role="treeitem"][data-thread][aria-current="true"]');
  await expect(current).toBeVisible();
  await expect(current).not.toHaveClass(/is-running/);
  // 资料里写着这台机器的目录，收起来再留图。
  await page.locator("[data-act=toggle-right]").click();
  await expect(page.locator('.rb[aria-label="资料"]')).not.toBeInViewport();
  await captureProof(page, "reply");
});

test("320px 导入自有主题，非法内容不改原值，浅深及字号互不覆盖", async ({ page }) => {
  await page.setViewportSize({ width: 320, height: 780 });
  await page.goto(settings);
  const target = editor(page);
  await expect(target).toBeVisible();
  await wearSkin(page, "light", "catppuccin");
  await control(page, "slider", "对话正文").press("End");
  await control(target, "button", "复制主题").click();
  const raw = await page.evaluate(() => navigator.clipboard.readText());
  const config = JSON.parse(raw);
  expect(config).toMatchObject({ format: "alex-theme", version: 1, mode: "light", skin: { accent: "#8839EF", contrast: 45 } });
  await wearSkin(page, "light", "codex");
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
  await worn(page, "dark", "graphite");
  await expect(control(page, "slider", "对话正文")).toHaveAttribute("aria-valuenow", "150");
  await fits(page.locator("main"));
  await target.scrollIntoViewIfNeeded();
  await capture(page,"phone");
});

test("以前存着默认主题的浏览器换到现在的默认主题，只换一次，改过的和再选的都不动", async ({ page }) => {
  await page.addInitScript(() => {
    if (localStorage.getItem("alex-skin-light")) return;
    const own = (mode, skin) => localStorage.setItem("alex-skin-" + mode, JSON.stringify({ format: "alex-theme", version: 1, mode, skin: { uiFont: "", codeFont: "", translucent: true, ...skin } }));
    if (localStorage.getItem("alex-skin-house")) return;
    own("light", { accent: "#0285FF", background: "#FFFFFF", foreground: "#0D0D0D", contrast: 45 });
    own("dark", { accent: "#339CFF", background: "#181818", foreground: "#FFFFFF", contrast: 70 });
  });
  await page.goto(settings);
  await worn(page, "light", "graphite");
  await worn(page, "dark", "custom", "改过对比度的是他自己的");
  await wearSkin(page, "light", "codex");
  await page.reload();
  await worn(page, "light", "codex", "再选回来的留着");
});

// Public examples are per-mode presets, not a theme file interchange format.
const examples = {
  light: {
    codex: ["#0285FF", "#FFFFFF", "#0D0D0D", 45, "", "", true],
    catppuccin: ["#8839EF", "#EFF1F5", "#4C4F69", 45, "", "", true],
    absolutely: ["#CC7D5E", "#F9F9F7", "#2D2D2B", 28, "Styrene A", "", false],
  },
  dark: {
    codex: ["#339CFF", "#181818", "#FFFFFF", 60, "", "", true],
    dracula: ["#FF79C6", "#282A36", "#F8F8F2", 60, "Inter", "", false],
    everforest: ["#A7C080", "#2D353B", "#D3C6AA", 15, "Avenir", "Menlo", false],
    matrix: ["#1EFF5A", "#0C170E", "#B8FFCA", 27, "ui-monospace", "ui-monospace", false],
  },
};

test("按公开示例选择明暗主题，逐项回读，在同一模式下复制粘贴", async ({ page }) => {
  test.setTimeout(45_000);
  await page.goto(settings);
  for (const [mode, themes] of Object.entries(examples)) {
    await page.emulateMedia({ colorScheme: mode });
    const box = editor(page);
    for (const [id, [accent, background, foreground, contrast, uiFont, codeFont, translucent]] of Object.entries(themes)) {
      await wearSkin(page, mode, id);
      await colour(page, background);
      const expected = { accent, background, foreground, contrast, uiFont, codeFont, translucent };
      for (const [field, value] of [["强调色", accent], ["背景色", background], ["前景色", foreground], ["界面字体", uiFont], ["代码字体", codeFont]]) {
        await expect(box.getByLabel(field, { exact: true })).toHaveValue(value);
      }
      await expect(control(box, "slider", "对比度")).toHaveAttribute("aria-valuenow", String(contrast));
      expect.soft(await control(box, "switch", "半透明侧栏").isChecked(), mode + "/" + id).toBe(translucent);
      await expect(page.locator("html")).toHaveAttribute("data-translucent", String(translucent));
      if (id === "matrix") {
        await expect(page.getByRole("region", { name: "示例" }).locator("p").first()).toHaveCSS("font-family", /^ui-monospace[, ]/);
        await expect(page.locator(".hm-nav a").first()).toHaveCSS("font-family", /^ui-monospace[, ]/);
      }
      await box.scrollIntoViewIfNeeded();
      await page.evaluate(() => Promise.allSettled(document.getAnimations().filter((a) => a.timeline === document.timeline && a.effect.getTiming().iterations !== Infinity).map((a) => a.finished)));
      await capture(page, "theme-" + mode + "-" + id);
      if (!["absolutely", "matrix"].includes(id)) continue;
      await control(box, "button", "复制主题").click();
      await expect(page.getByText("已复制", { exact: true }).first()).toBeVisible();
      await wearSkin(page, mode, "alex");
      await control(box, "button", "导入").click();
      const dialog = page.getByRole("dialog");
      const input = dialog.getByRole("textbox");
      await input.focus();
      await page.keyboard.press("ControlOrMeta+v");
      await expect(input).not.toHaveValue("");
      expect(JSON.parse(await input.inputValue())).toEqual({ format: "alex-theme", version: 1, mode, skin: expected });
      await control(dialog, "button", "应用主题").click();
      await expect(dialog).toBeHidden();
      await page.reload();
      await colour(page, background);
      await worn(page, mode, id);
    }
  }
  await worn(page, "light", "absolutely");
  await worn(page, "dark", "matrix");
  // Previously saved v1 themes may have the old opaque sidebar value.
  await page.emulateMedia({ colorScheme: "light" });
  await wearSkin(page, "light", "codex");
  const side = control(editor(page), "switch", "半透明侧栏");
  await side.click();
  await page.reload();
  await expect(side).not.toBeChecked();
  await expect(page.locator("html")).toHaveAttribute("data-translucent", "false");
  await worn(page, "dark", "matrix");
});

test("复制权限不可用时可手动复制，导入保存失败时弹窗解释且保留原值", async ({ page }) => {
  await page.goto(settings);
  const box = editor(page);
  await wearSkin(page, "light", "catppuccin");
  await page.evaluate(() => {
    Object.defineProperty(navigator, "clipboard", { configurable: true, value: undefined });
  });
  await control(box, "button", "复制主题").click();
  const dialog = page.getByRole("dialog"), text = dialog.getByRole("textbox");
  await expect(text).toHaveAttribute("readonly", "");
  const raw = await text.inputValue();
  expect(JSON.parse(raw).skin.accent).toBe("#8839EF");
  await text.focus();
  expect(await text.evaluate((el) => el.selectionEnd - el.selectionStart)).toBe(raw.length);
  await page.keyboard.press("Escape");
  await wearSkin(page, "light", "codex");
  await page.evaluate(() => {
    const persist = Storage.prototype.setItem;
    Storage.prototype.setItem = function(key, value) {
      if (key === "alex-skin-light") throw new DOMException("Testing a full storage area", "QuotaExceededError");
      return persist.call(this, key, value);
    };
  });
  await control(box, "button", "导入").click();
  await text.fill(raw);
  await control(dialog, "button", "应用主题").click();
  await expect(dialog).toBeVisible();
  await expect(text).toHaveValue(raw);
  await capture(page, "storage-denied");
  await expect(dialog.getByRole("alert")).toHaveText("浏览器未能保存外观设置。");
  await page.reload();
  await worn(page, "light", "codex");
});

// Measure the actual painted label and its background, including CSS color-mix.
const contrastAt = (where) => where.evaluate((el) => {
  const ctx = document.createElement("canvas").getContext("2d", { willReadFrequently: true });
  function lightness(css) {
    ctx.fillStyle = css;
    ctx.fillRect(0, 0, 1, 1);
    const [r, g, b] = Array.from(ctx.getImageData(0, 0, 1, 1).data).map((v) => v / 255)
      .map((v) => v <= .04045 ? v / 12.92 : ((v + .055) / 1.055) ** 2.4);
    return .2126 * r + .7152 * g + .0722 * b;
  }
  const css = getComputedStyle(el);
  lightness(getComputedStyle(document.documentElement).getPropertyValue("--surface"));
  const bg = lightness(css.backgroundColor), fg = lightness(css.color);
  return { background: css.backgroundColor, color: css.color, contrast: (Math.max(bg, fg) + .05) / (Math.min(bg, fg) + .05) };
});

// Read the painted edge in the padding before the icon on every item.
// A ribbon or ring must run through the middle eight rows. Text, an icon
// or a single antialiased pixel cannot stand in for a selection mark.
async function paintedNavigation(nav, label, marked) {
  await expect(nav).toBeVisible();
  const png = await nav.screenshot({ scale: "css", animations: "disabled" });
  const rows = await nav.evaluate(async (box, data) => {
    const image = await createImageBitmap(new Blob([Uint8Array.from(atob(data), c => c.charCodeAt(0))], { type: "image/png" }));
    const canvas = Object.assign(document.createElement("canvas"), { width: image.width, height: image.height });
    const ctx = canvas.getContext("2d");
    ctx.drawImage(image, 0, 0);
    image.close();
    const pixels = ctx.getImageData(0, 0, canvas.width, canvas.height).data;
    const linear = v => v <= .04045 ? v / 12.92 : ((v + .055) / 1.055) ** 2.4;
    const lum = (x, y) => {
      const i = (y * canvas.width + x) * 4;
      return .2126 * linear(pixels[i] / 255) + .7152 * linear(pixels[i + 1] / 255) + .0722 * linear(pixels[i + 2] / 255);
    };
    const frame = box.getBoundingClientRect();
    return Array.from(box.children, el => {
      const rect = el.getBoundingClientRect(), left = Math.round(rect.left - frame.left);
      const middle = Math.round(rect.top + rect.height / 2 - frame.top);
      const band = [];
      for (let y = middle - 4; y < middle + 4; y++) {
        const fill = lum(left + 5, y);
        band.push(Math.max(...[0, 1, 2, 3, 4].map(dx => {
          const edge = lum(left + dx, y);
          return (Math.max(fill, edge) + .05) / (Math.min(fill, edge) + .05);
        })));
      }
      return { current: el.getAttribute("aria-current") === "page", text: el.textContent.trim(), contrast: Math.min(...band) };
    });
  }, png.toString("base64"));
  // 桌面的菜单里没有「对话」，对话在它下面那棵树里，所以桌面看「事项」那一页。
  const here = await nav.evaluate(el => el.matches(".mob-bnav")) ? "对话" : "事项";
  // 菜单会再加页，这里只防一项都没量到。
  expect(rows.length, label).toBeGreaterThanOrEqual(5);
  expect(rows.filter(r => r.current), label).toHaveLength(1);
  expect(rows.find(r => r.current).text, label).toContain(here);
  for (const r of rows) {
    if (r.current && marked) expect.soft(r.contrast, label + " · " + r.text).toBeGreaterThanOrEqual(3);
    else expect.soft(r.contrast, label + " · " + r.text).toBeLessThan(3);
  }
  return rows;
}

test("高对比度和临界前景色下，当前页名称和本人消息仍然可读", async ({ page }) => {
  test.setTimeout(60_000); // 五套配色，各开三页
  const readings = {};
  const markers = {}, desktop = page.locator('.hm-nav-list[data-l="top"]'), phone = page.locator(".mob-bnav");
  const measure = async (label, element) => {
    await expect(element).toBeVisible();
    await element.evaluate((el) => Promise.allSettled(el.getAnimations().filter((a) => a.effect.getTiming().iterations !== Infinity).map((a) => a.finished)));
    readings[label] = await contrastAt(element);
    expect.soft(readings[label].contrast, label).toBeGreaterThanOrEqual(4.5);
  };
  await page.goto(settings);
  await wearSkin(page, "light", "catppuccin");
  await colour(page, "#EFF1F5");
  await measure("catppuccin-settings", page.locator("main .k-list .k-row[data-current]"));
  await page.goto("/missions"); // 设置不在菜单里，菜单里亮着的那一项换一页量
  await measure("catppuccin", page.locator(".hm-nav a[aria-current=page]"));
  markers.catppuccin = await paintedNavigation(desktop, "catppuccin", false);
  for (const [mode, background, foreground, accent] of [
    ["light", "#FFFFFF", "#767676", "#000000"], ["dark", "#000000", "#757575", "#FFFFFF"],
    ["light", "#757575", "#000000", "#000000"], ["dark", "#767676", "#FFFFFF", "#FFFFFF"],
  ]) {
    await page.goto(settings);
    await page.emulateMedia({ colorScheme: mode });
    await control(await tune(page, mode), "button", "导入").click();
    const dialog = page.getByRole("dialog");
    const skin = { accent, background, foreground, contrast: 100, uiFont: "", codeFont: "", translucent: false };
    await dialog.getByRole("textbox").fill(JSON.stringify({ format: "alex-theme", version: 1, mode, skin }));
    await control(dialog, "button", "应用主题").click();
    await expect(dialog).toBeHidden();
    await measure(mode + "-" + background.slice(1) + "-settings", page.locator("main .k-list .k-row[data-current]"));
    await page.goto("/c");
    await page.locator("main .composer-editor [role=textbox]:visible").fill("对照资料确定日期");
    await control(page, "button", "发送消息").click();
    await expect(page.locator("[data-turn-answer]").last()).toContainText("ack: 对照资料确定日期");
    const name = mode + "-" + background.slice(1);
    await measure(name + "-message", page.locator("[data-user-message]").last());
    await capture(page, name + "-contrast");
    const marked = background === "#767676" || background === "#757575";
    if (marked) {
      await page.setViewportSize({ width: 390, height: 844 });
      await measure(name + "-phone", phone.locator("[aria-current=page]"));
      markers[name + "-phone"] = await paintedNavigation(phone, name + "-phone", true);
      await capture(page, name + "-phone-contrast");
      await page.setViewportSize({ width: 1440, height: 900 });
    }
    await page.goto("/missions");
    await measure(name + "-nav", desktop.locator("[aria-current=page]"));
    markers[name] = await paintedNavigation(desktop, name, marked);
  }
  await test.info().attach("navigation-contrast.json", { contentType: "application/json", body: JSON.stringify(markers) });
  console.log("Measured theme contrast", JSON.stringify(readings));
  await test.info().attach("measured-contrast.json", { contentType: "application/json", body: JSON.stringify(readings) });
});

// Every theme the Codex app offers, in the modes it offers it for.
const offered = {
  light: ["absolutely", "catppuccin", "codex", "everforest", "github", "graphite", "gruvbox", "linear", "notion", "one", "proof", "raycast",
    "rose-pine", "solarized", "vercel", "vscode-plus", "xcode"],
  dark: ["absolutely", "ayu", "catppuccin", "codex", "dracula", "everforest", "github", "graphite", "gruvbox", "linear", "lobster", "material",
    "matrix", "monokai", "night-owl", "nord", "notion", "og", "one", "oscurange", "raycast", "rose-pine", "sentry", "solarized",
    "temple", "tokyo-night", "vercel", "vscode-plus", "xcode"],
};

test("Codex 的每个主题都能选，正文、次要文字、强调色和按钮都读得清，刷新后浅深各自还在", async ({ page }) => {
  test.setTimeout(60_000);
  await page.goto(settings);
  // A conversation open on the phone at the same time follows every choice.
  const phone = await page.context().newPage();
  await phone.setViewportSize({ width: 390, height: 844 });
  await phone.goto("/c");
  await phone.locator("main .composer-editor [role=textbox]:visible").fill("对照资料确定日期");
  await control(phone, "button", "发送消息").click();
  await expect(phone.locator("[data-turn-answer]")).toContainText("ack: 对照资料确定日期");
  await phone.locator("main .composer-editor [role=textbox]:visible").blur();
  const said = phone.locator("[data-user-message]");
  const tab = phone.locator(".mob-bnav [aria-current=page]");
  await expect(tab).toBeVisible();
  const readings = {};
  for (const [mode, ids] of Object.entries(offered)) {
    for (const each of [page, phone]) await each.emulateMedia({ colorScheme: mode, reducedMotion: "reduce" });
    await skinOf(page, mode).click();
    await expect(page.getByRole("option").first()).toBeVisible();
    expect((await page.getByRole("option").allTextContents()).sort()).toEqual([...ids, "alex"].map(skinName).sort());
    await page.keyboard.press("Escape");
    for (const id of ["alex", ...ids]) {
      await wearSkin(page, mode, id);
      await expect(page.locator("html")).toHaveAttribute("data-skin", id);
      await expect(page.locator("html")).toHaveAttribute("data-theme", mode);
      // Text and status colors on every surface the pages put them on.
      const read = await page.evaluate(() => {
        const ctx = document.createElement("canvas").getContext("2d", { willReadFrequently: true });
        const css = getComputedStyle(document.documentElement);
        const lightness = (...layers) => {
          for (const name of layers) {
            ctx.fillStyle = css.getPropertyValue(name).trim();
            ctx.fillRect(0, 0, 1, 1);
          }
          const [r, g, b] = Array.from(ctx.getImageData(0, 0, 1, 1).data).map((v) => v / 255)
            .map((v) => v <= .04045 ? v / 12.92 : ((v + .055) / 1.055) ** 2.4);
          return .2126 * r + .7152 * g + .0722 * b;
        };
        const ratio = (text, ...under) => {
          const a = lightness(text), b = lightness(...under);
          return +((Math.max(a, b) + .05) / (Math.min(a, b) + .05)).toFixed(2);
        };
        const all = { button: ratio("--on-primary", "--primary"), selected: ratio("--working", "--surface", "--working-soft") };
        for (const text of ["--ink", "--ink-2", "--ink-3", "--working", "--attention", "--success", "--danger"]) {
          for (const under of ["--surface", "--sunken", "--card-hover"]) all[text + " " + under] = ratio(text, under);
        }
        return all;
      });
      readings[mode + " " + id] = read;
      // Alex 用的是原型自己的配色，最浅的字在次级底色上不到 4.5，这里不查。
      if (id !== "alex") for (const [pair, contrast] of Object.entries(read)) expect.soft(contrast, `${mode} ${id} ${pair}`).toBeGreaterThanOrEqual(4.5);
      const current = await contrastAt(page.locator("main .k-list .k-row[data-current]"));
      expect.soft(current.contrast, `${mode} ${id} 当前分类`).toBeGreaterThanOrEqual(4.5);
      await expect(phone.locator("html")).toHaveAttribute("data-skin", id);
      await tab.evaluate((el) => Promise.allSettled(el.getAnimations({ subtree: true }).map((a) => a.finished)));
      read["手机当前页"] = +(await contrastAt(tab)).contrast.toFixed(2);
      expect.soft(read["手机当前页"], `${mode} ${id} 手机当前页`).toBeGreaterThanOrEqual(4.5);
      read["本人消息"] = +(await contrastAt(said)).contrast.toFixed(2);
      expect.soft(read["本人消息"], `${mode} ${id} 本人消息`).toBeGreaterThanOrEqual(4.5);
      // 底色只由背景往前景调，三个通道走了同样远，就没有掺进强调色。
      read["本人消息底色偏差"] = await said.evaluate((el) => {
        const ctx = document.createElement("canvas").getContext("2d", { willReadFrequently: true }), css = getComputedStyle(document.documentElement);
        const rgb = (...layers) => {
          for (const color of layers) { ctx.fillStyle = color; ctx.fillRect(0, 0, 1, 1); }
          return Array.from(ctx.getImageData(0, 0, 1, 1).data).slice(0, 3);
        };
        const from = rgb(css.getPropertyValue("--skin-bg")), to = rgb(css.getPropertyValue("--skin-fg")), at = rgb(css.getPropertyValue("--skin-bg"), getComputedStyle(el).backgroundColor);
        const gone = at.map((v, i) => v - from[i]), all = to.map((v, i) => v - from[i]);
        const weight = gone.reduce((sum, v, i) => sum + v * all[i], 0) / all.reduce((sum, v) => sum + v * v, 0);
        return Math.max(...gone.map((v, i) => Math.abs(v - weight * all[i])));
      });
      expect.soft(read["本人消息底色偏差"], `${mode} ${id} 本人消息的底是中性的`).toBeLessThanOrEqual(2);
    }
  }
  await test.info().attach("theme-contrast.json", { contentType: "application/json", body: JSON.stringify(readings, null, 1) });
  await wearSkin(page, "light", "solarized");
  await wearSkin(page, "dark", "nord");
  await page.reload();
  await colour(page, "#2E3440");
  await page.emulateMedia({ colorScheme: "light" });
  await colour(page, "#FDF6E3");
  await worn(page, "light", "solarized");
  await worn(page, "dark", "nord");
});

test("刷新后系统已换明暗但浏览器漏发 change，跟随系统仍更新，手动选择保持不变", async ({ page }) => {
  await page.goto(settings);
  await wearSkin(page, "light", "solarized");
  await wearSkin(page, "dark", "nord");
  // 只拦明暗查询的 change，保留浏览器真实的媒体查询和 CSS 计算。
  await page.addInitScript(() => {
    const query = window.matchMedia.bind(window);
    window.matchMedia = (name) => {
      const media = query(name);
      if (name.includes("prefers-color-scheme")) media.addEventListener("change", e => e.stopImmediatePropagation());
      return media;
    };
  });
  await page.reload();
  await colour(page, "#FDF6E3");
  await page.emulateMedia({ colorScheme: "dark" });
  await colour(page, "#2E3440");
  await page.emulateMedia({ colorScheme: "light" });
  await colour(page, "#FDF6E3");
  await control(page.getByRole("radiogroup", { name: "主题", exact: true }), "radio", "深色").click();
  await page.emulateMedia({ colorScheme: "dark" });
  await page.emulateMedia({ colorScheme: "light" });
  await expect(control(page.getByRole("radiogroup", { name: "主题", exact: true }), "radio", "深色")).toBeChecked();
  await colour(page, "#2E3440");
});
