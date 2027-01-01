import { test, expect, capture } from "./fixture.js";
import { still } from "./sidebar.js";

// /side：带着前面的内容另外问一句，放在旁边；原来那条照样做，关掉就收起来。
const button = (root, name) => root.getByRole("button", { name, exact: true });
const panes = (page) => page.locator("[data-pane-id]");
const main = (page, id) => page.locator(`[data-pane-key="${id}"]`);
const editor = (root) => root.locator(".composer-editor [role=textbox]");
async function say(root, text, answer = "ack: " + text) {
  await editor(root).fill(text);
  await button(root, "发送消息").click();
  await expect(root.locator("[data-talk] [data-line^=msg_]").getByText(answer).last()).toBeVisible();
  await expect(button(root, "停止执行")).toHaveCount(0);
}
const idOf = (page) => new URL(page.url()).pathname.split("/").pop();

test.describe("域名入口", () => {
  test.use({ entry: "domain" });
  test("正在做的时候 /side：旁边开一格马上问，知道前面的；原对话不受影响，关掉旁支就归档", async ({ page, request }) => {
    await page.goto("/c");
    await say(page.locator("main"), "暗号是红狐");
    const id = idOf(page), work = main(page, id);
    await editor(work).fill("慢慢做 [FAKE:SLOW]");
    await button(work, "发送消息").click();
    await expect(button(work, "停止执行")).toBeVisible();

    await editor(work).fill("/s");
    await expect(page.getByRole("listbox", { name: "命令" })).toBeVisible();
    await page.keyboard.press("Tab");
    await expect(editor(work)).toHaveValue("/side ");
    await page.keyboard.type("[FAKE:RECALL] 暗号是什么");
    await page.keyboard.press("Enter");
    await expect(panes(page)).toHaveCount(2);
    await expect(editor(work), "命令不留在原来的框里").toHaveValue("");
    const side = page.locator("[data-pane-id][data-on]");
    await expect(side.locator("[data-talk]").getByText("听到过：").last()).toContainText("暗号是红狐");
    await expect(side.locator(".hm-aside")).toBeVisible();
    await expect(page).toHaveURL(/\/c\/thr_/);
    const asked = idOf(page);
    expect(asked).not.toBe(id);
    await expect(work, "原来那条听不到这边问的").not.toContainText("暗号是什么");
    await expect(button(work, "停止执行"), "还在做").toBeVisible();
    await still(page);
    await capture(page, "side");

    await button(side, "关掉这条旁支").click();
    await expect(panes(page)).toHaveCount(1);
    await expect(page).toHaveURL(new RegExp(id + "$"));
    await expect(page.getByText("旁支收起来了，在「已归档」里")).toBeVisible();
    await expect.poll(async () => (await (await request.get("/api/v1/threads")).json()).threads.map((x) => x.ID)).toEqual([id]);
    await button(page, "留下").click();
    await expect.poll(async () => (await (await request.get("/api/v1/threads")).json()).threads.map((x) => x.ID)).toContain(asked);
  });
});

test("还没答过不能开旁支，写的字还在；只写 /side 就开一格等着写", async ({ page }) => {
  await page.goto("/c");
  const all = page.locator("main");
  await editor(all).fill("/side 先问一句");
  await button(all, "发送消息").click();
  await expect(all.getByRole("alert")).toContainText("还没有完整的回答");
  await expect(editor(all)).toHaveValue("/side 先问一句");
  await say(all, "整理周报");
  await editor(all).fill("/side");
  await page.keyboard.press("Enter");
  await expect(panes(page)).toHaveCount(2);
  const side = page.locator("[data-pane-id][data-on]");
  await expect(side.locator("[data-before-branch]")).toHaveCount(2);
  await expect(editor(side)).toBeFocused();
  await say(side, "另外问一句");
  await expect(panes(page)).toHaveCount(2);
});

test.describe("手机", () => {
  test.use({ viewport: { width: 390, height: 844 }, hasTouch: true });
  test("旁支单独占一页，回得去", async ({ page }) => {
    await page.goto("/c");
    const all = page.locator("main");
    await say(all, "整理周报");
    const id = idOf(page);
    await editor(all).fill("/side 另外问一句");
    await button(all, "发送消息").click();
    await expect(page.locator("[data-talk]").getByText("ack: 另外问一句")).toBeVisible();
    await expect(panes(page)).toHaveCount(1);
    expect(idOf(page)).not.toBe(id);
    await page.locator("[data-branched-from]").click();
    await expect(page).toHaveURL(new RegExp(id));
  });
});
