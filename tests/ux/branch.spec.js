import { test, expect, capture } from "./fixture.js";
import { reach } from "./home.js";

// 从一条回答分出新对话：前面的它都知道，后面的两边互不相干。
const button = (root, name) => root.getByRole("button", { name, exact: true });
const box = (page) => page.locator("main .composer-editor [role=textbox]:visible");
const before = (page) => page.locator("[data-before-branch]");
const said = (page, text) => page.locator("[data-talk]").getByText(text);
async function say(page, text, answer = "ack: " + text) {
  await box(page).fill(text);
  await button(page, "发送消息").click();
  await expect(page.locator("[data-talk] [data-line^=msg_]").getByText(answer).last()).toBeVisible();
  await expect(button(page, "停止执行")).toHaveCount(0);
}
async function branch(page, answer) {
  const row = page.locator("[data-line^=msg_]").filter({ hasText: answer }).filter({ has: page.locator('[data-companion-role="companion"]') }).first();
  await reach(page, row, button(row, "分支到新对话"));
}

for (const [entry, width] of [["domain", 1440], ["local", 390]])
  test.describe(entry + " " + width, () => {
    test.use({ entry, viewport: { width, height: 844 }, hasTouch: width === 390 });

    test("从中间一条回答分出新对话：记得前面的，不知道后面的，原对话不变", async ({ page, request }) => {
      test.slow(); // 两条对话各说几句，来回刷新
      await page.goto("/c");
      await say(page, "暗号是红狐");
      const from = page.url();
      await say(page, "再记一个蓝鲸");

      await branch(page, "ack: 暗号是红狐");
      await expect(page).toHaveURL(/\/c\?from=msg_/);
      await expect(before(page)).toHaveCount(2);
      await expect(before(page).last()).toContainText("ack: 暗号是红狐");
      await expect(page.locator("main")).not.toContainText("蓝鲸");
      await expect(page.locator("[data-branched-from]")).toBeVisible();
      await capture(page, "branch-new");

      // 刷新、去别处看一眼，写了一半的还在，也没有多出一条空对话。
      await box(page).fill("写了一半");
      await page.reload();
      await expect(box(page)).toHaveValue("写了一半");
      const list = await (await request.get("/api/v1/threads")).json();
      expect(list.threads).toHaveLength(1);

      await say(page, "[FAKE:RECALL] 分支里问", "听到过：");
      await expect(page).toHaveURL(/\/c\/thr_/);
      expect(page.url()).not.toBe(from);
      const answer = said(page, "听到过：").last();
      await expect(answer).toContainText("暗号是红狐");
      await expect(answer).not.toContainText("蓝鲸");
      await expect(before(page)).toHaveCount(2);
      await expect(page.locator("[data-talk]").getByText("今天", { exact: true }), "同一天只写一次").toHaveCount(1);
      await capture(page, "branch-said");

      await page.reload();
      await expect(before(page)).toHaveCount(2);
      await page.locator("[data-branched-from]").click();
      await expect(page).toHaveURL(new RegExp(new URL(from).pathname + "\\?reply="));
      await page.goto(from);
      await expect(said(page, "ack: 再记一个蓝鲸")).toBeVisible();
      await say(page, "[FAKE:RECALL] 原来那边问", "听到过：");
      await expect(said(page, "听到过：").last()).toContainText("蓝鲸");
      await expect(said(page, "听到过：").last()).not.toContainText("分支里问");
    });
  });

test("分支页上点新建对话，回到空的新对话", async ({ page }) => {
  await page.goto("/c");
  await say(page, "整理周报");
  await branch(page, "ack: 整理周报");
  await expect(before(page)).toHaveCount(2);
  await button(page, "新建对话").first().click();
  await expect(page).toHaveURL(/\/c$/);
  await expect(before(page)).toHaveCount(0);
});
