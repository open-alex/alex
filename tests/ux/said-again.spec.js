import { test, expect, capture } from "./fixture.js";
import { tools, waits } from "./home.js";

// What the owner has said can be taken up again: copied, changed where it stands,
// or taken back while it still waits.
const box = (page) => page.locator("main .composer-editor [role=textbox]:visible");
const button = (page, name) => page.getByRole("button", { name, exact: true });
/** 已经在对话里的那句。还在交出去、没送到的不算。 */
const said = (page, text) => page.locator("[data-user-message]:not([data-sending] *, [data-unheard] *)").filter({ hasText: text });
// The words together with what can be done with them.
const own = (page, text) => page.locator("[id^=reply-]").filter({ has: said(page, text) });
const answer = (page, text) => page.locator("[data-turn-answer]").filter({ hasText: "ack: " + text });
const say = async (page, text) => {
  await box(page).fill(text);
  await button(page, "发送消息").click();
};
const notes = { name: "notes.txt", mimeType: "text/plain", buffer: Buffer.from("release 42") };
const field = (page) => page.getByLabel("改这句话");
/** 在原处改成另一句发出去，回来这次带了几份附件。 */
const anew = async (page, was, text) => {
  await tools(page, own(page, was));
  await button(own(page, was), "改了重发").click();
  await field(page).fill(text);
  const sent = page.waitForRequest("**/api/v1/chat/send");
  await button(page.locator("[data-edit-said]"), "发送").click();
  const carried = (await sent).postDataJSON().asset_ids;
  await expect(answer(page, text)).toBeVisible();
  await expect(field(page)).toHaveCount(0);
  await expect(page.locator("[data-user-message]")).toHaveText([text]);
  await expect(page.locator("[data-message-attachments]")).toHaveCount(1);
  return carried;
};

for (const [entry, width] of [["local", 1440], ["domain", 390]]) {
  test.describe(() => {
    test.use({ entry, permissions: ["clipboard-read", "clipboard-write"] });

    test(`自己说过的话能复制，能在原处改了重发，换掉原来那句 ${entry} ${width}`, async ({ page }) => {
      await page.setViewportSize({ width, height: 844 });
      await page.goto("/c");
      await page.locator("input[type=file]").setInputFiles(notes);
      await say(page, "把周报标题改短");
      await expect(answer(page, "把周报标题改短")).toBeVisible();
      await tools(page, own(page, "把周报标题改短"));
      const again = button(own(page, "把周报标题改短"), "改了重发");
      await expect(again).toBeInViewport({ ratio: 1 });
      await capture(page, "actions");
      await button(own(page, "把周报标题改短"), "复制这句话").click();
      expect(await page.evaluate(() => navigator.clipboard.readText())).toBe("把周报标题改短");

      await again.click();
      await expect(field(page), "就在原处改").toHaveValue("把周报标题改短");
      await expect(field(page)).toBeFocused();
      await expect(box(page), "输入框不动").toHaveValue("");
      await expect(page.locator("main").getByText("notes.txt")).toHaveCount(1);
      await capture(page, "editing");
      await button(page.locator("[data-edit-said]"), "取消").click();
      await expect(said(page, "把周报标题改短")).toHaveCount(1);
      expect(await anew(page, "把周报标题改短", "把周报标题改长")).toHaveLength(1);
    });

    test(`同一句接连改两回，附件还是只带一份 ${entry} ${width}`, async ({ page }) => {
      await page.setViewportSize({ width, height: 844 });
      await page.goto("/c");
      await page.locator("input[type=file]").setInputFiles(notes);
      await say(page, "把周报标题改短");
      await expect(answer(page, "把周报标题改短")).toBeVisible();
      expect(await anew(page, "把周报标题改短", "把周报标题改长")).toHaveLength(1);
      expect(await anew(page, "把周报标题改长", "把周报标题改清楚")).toHaveLength(1);
    });

    test(`删掉还没送到的一句，字和附件回到输入框，正在写的不丢 ${entry} ${width}`, async ({ page }) => {
      await page.setViewportSize({ width, height: 844 });
      await page.goto("/c");
      await say(page, "推送发布分支 [FAKE:APPROVAL]");
      await expect(page.locator("[data-approval-card]")).toBeVisible();
      await page.locator("input[type=file]").setInputFiles(notes);
      await say(page, "顺便把日志也发我");
      const waiting = waits(page);
      await expect(waiting).toContainText("顺便把日志也发我");
      await box(page).fill("另外");
      await button(waiting, "撤回").click();
      await expect(waiting).toHaveCount(0);
      await expect(box(page)).toHaveValue("另外\n顺便把日志也发我");
      await expect(page.locator("main").getByText("notes.txt")).toBeVisible();
      await capture(page, "taken-back");
    });
  });
}

test("手机上不用悬停，点一下自己那句话就有复制和改了重发", async ({ browser, baseURL }) => {
  const phone = await browser.newContext({ baseURL, locale: "zh-CN", viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true });
  try {
    const page = await phone.newPage();
    await page.goto("/c");
    await box(page).tap();
    await page.keyboard.type("把周报标题改短");
    await button(page, "发送消息").tap();
    await expect(answer(page, "把周报标题改短")).toBeVisible();
    const again = button(own(page, "把周报标题改短"), "改了重发");
    await said(page, "把周报标题改短").tap();
    await expect(button(own(page, "把周报标题改短"), "复制这句话")).toBeInViewport({ ratio: 1 });
    await expect.poll(() => again.evaluate((e) => getComputedStyle(e.parentElement).opacity)).toBe("1");
    const { height } = await again.boundingBox();
    expect(height, "手指点得准").toBeGreaterThanOrEqual(30);
    await capture(page, "phone");
    await again.tap();
    await expect(field(page)).toHaveValue("把周报标题改短");
  } finally {
    await phone.close();
  }
});
