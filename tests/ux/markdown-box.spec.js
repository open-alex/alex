import { test, expect, capture } from "./fixture.js";

// 本人平时就是从域名进来的。
test.use({ entry: "domain" });

const box = (page) => page.locator("main .composer-editor [role=textbox]:visible");
const part = (page, name) => box(page).locator(".md-" + name);
const button = (page, name) => page.getByRole("button", { name, exact: true });

const DRAFT = ["## 发布前核对", "**重点：**先看 `make ship` 的结果，~~昨天那版~~不算。", "- 核对 *备份*", "  - 看 [手册](https://example.com/book)", "1. 通知值班", "> 出问题先停", "```sh", "git log -- '*.go' __init__.py", "```", "", "收尾"].join("\n");

/** 一张真的有样子的截图，不是一个点。 */
const shot = (page, width, height) => page.evaluate(async ([width, height]) => {
  const c = Object.assign(document.createElement("canvas"), { width, height }), g = c.getContext("2d");
  g.fillStyle = "#1f6feb"; g.fillRect(0, 0, width, height);
  g.fillStyle = "#fff"; g.font = "bold 120px sans-serif"; g.fillText("09:41", width / 2 - 170, height / 2 + 40);
  return c.toDataURL("image/png").split(",")[1];
}, [width, height]).then((body) => Buffer.from(body, "base64"));

for (const [path, send] of [["/", "发送"], ["/c", "发送消息"]])
  test(path + " 写着的 Markdown 当场画出来，存的和发出去的还是原样的字", async ({ page }) => {
    await page.goto(path);
    // 读屏软件念得出这是写什么的框。
    await expect(box(page)).toHaveAccessibleName(/\S/);
    await box(page).click();
    await page.keyboard.insertText(DRAFT);
    await expect(box(page)).toHaveValue(DRAFT);

    await expect(part(page, "h2")).toHaveText("发布前核对");
    expect(await part(page, "h2").evaluate((el) => parseFloat(getComputedStyle(el).fontSize) / parseFloat(getComputedStyle(el.parentElement).fontSize))).toBeGreaterThan(1.1);
    await expect(part(page, "strong")).toHaveText("重点：");
    await expect(part(page, "strong")).toHaveCSS("font-weight", "650");
    await expect(part(page, "code")).toHaveText("make ship");
    await expect(part(page, "del")).toHaveText("昨天那版");
    await expect(part(page, "em")).toHaveText("备份");
    await expect(part(page, "dot")).toHaveCount(2);
    await expect(part(page, "link")).toHaveText("手册");
    await expect(part(page, "quote")).toHaveText("出问题先停");
    // 代码里的星号和下划线就是字。
    await expect(part(page, "block").nth(1)).toHaveText("git log -- '*.go' __init__.py");
    await capture(page, "markdown");

    // 光标到了那一处，记号露出来，照常改。
    await part(page, "code").click();
    await expect(box(page).locator(".cm-line").nth(1)).toContainText("`make ship`");
    await expect(box(page).locator(".cm-line").nth(1)).not.toContainText("**");
    await page.keyboard.press("ControlOrMeta+ArrowDown");

    await page.reload();
    await expect(box(page)).toHaveValue(DRAFT);
    const sent = page.waitForRequest((r) => r.method() === "POST" && /\/api\/v1\/(chat|intake)\/send$/.test(r.url()));
    await button(page, send).click();
    expect((await sent).postDataJSON().prompt).toBe(DRAFT);
    await expect(box(page)).toHaveValue("");
  });

test("像 Markdown 又不是的字照原样显示；撤销只管这一个框", async ({ page }) => {
  await page.goto("/c");
  const plain = "#123 修好了 [图片] 2*3*4 snake_case_name\n第二行\n---";
  await box(page).fill(plain);
  await expect(box(page)).toHaveValue(plain);
  await expect(box(page).locator(".cm-line").first()).toHaveText("#123 修好了 [图片] 2*3*4 snake_case_name");
  await expect(part(page, "h")).toHaveCount(0);
  await page.keyboard.press("ControlOrMeta+Z");
  await expect(box(page)).toHaveValue("");
  await box(page).fill("先说这句");
  await button(page, "发送消息").click();
  await expect(box(page)).toHaveValue("");
  await box(page).press("ControlOrMeta+Z");
  await expect(box(page)).toHaveValue("");
});

for (const width of [1440, 390])
  test(width + "px 贴进来的图在输入框里就看得清，点开是原图，能去掉", async ({ page }) => {
    await page.setViewportSize({ width, height: 860 });
    await page.goto("/c");
    const buffer = await shot(page, 1200, 800);
    await box(page).fill("看看**这两张**");
    await page.locator("main input[type=file]").setInputFiles([1, 2].map((n) => ({ name: `截图${n}.png`, mimeType: "image/png", buffer })));
    const composer = page.locator(".composer"), first = composer.getByAltText("截图1.png");
    await expect(composer.locator("[data-pending-attachments]").getByRole("status")).toHaveCount(0);
    const { width: w, height: h } = await first.boundingBox();
    expect(Math.min(w, h)).toBeGreaterThan(90);
    const at = await first.boundingBox(), words = await box(page).boundingBox();
    expect(at.y + at.height, "图在字的上面").toBeLessThanOrEqual(words.y);
    await capture(page, "pictures");

    await button(page, "预览 截图1.png").click();
    const dialog = page.getByRole("dialog", { name: "截图1.png" });
    await expect(dialog.getByRole("img")).toBeVisible();
    await expect(dialog.getByRole("img")).toHaveJSProperty("naturalWidth", 1200);
    expect((await dialog.getByRole("img").boundingBox()).width).toBeGreaterThan(w * 2);
    await capture(page, "opened");
    await page.keyboard.press("Escape");
    await expect(dialog).toHaveCount(0);

    await button(page, "移除 截图1.png").click();
    await expect(first).toHaveCount(0);
    await page.reload();
    await expect(composer.getByAltText("截图2.png")).toHaveJSProperty("naturalWidth", 1200);
    await button(page, "发送消息").click();
    await expect(page.locator("[data-message-attachments]").getByAltText("截图2.png")).toBeVisible();
    await expect(composer.locator("[data-pending-attachments]")).toHaveCount(0);
  });

test("空框里、列表项和加粗里用输入法打字，字母不残留，选完照样画出来", async ({ page }) => {
  await page.goto("/c");
  const ime = await page.context().newCDPSession(page);
  const spell = async (letters, word) => {
    for (let i = 1; i <= letters.length; i++) await ime.send("Input.imeSetComposition", { text: letters.slice(0, i), selectionStart: i, selectionEnd: i });
    await ime.send("Input.insertText", { text: word });
  };
  await box(page).focus();
  // 提示不在能打字的那一块里面：打第一个字母时拿走它，选字会断。
  await expect(box(page)).toHaveText("");
  await spell("zhengli", "整理");
  await expect(box(page)).toHaveValue("整理");
  await page.keyboard.press("Shift+Enter");
  await page.keyboard.type("- ");
  await spell("beifen", "备份");
  await page.keyboard.type(" **");
  await spell("zhongdian", "重点");
  await page.keyboard.type("**");
  await expect(box(page)).toHaveValue("整理\n- 备份 **重点**");
  await expect(part(page, "dot")).toHaveCount(1);
  await expect(part(page, "strong")).toContainText("重点");
});
