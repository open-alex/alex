import { expect } from "./fixture.js";

// What the owner does on the knowledge page, the way he does it.
const button = (root, name) => root.getByRole("button", { name, exact: true });
/** The open record: its words, and everything about it. */
export const record = (page) => page.locator("main .k-detail");
export const body = (page) => record(page).locator("[data-knowledge-body]");
export const inList = (page, title) => page.locator("main .k-list [data-knowledge]").filter({ hasText: title });
export const more = async (page, name) => {
  await page.locator("main").getByRole("button", { name: "更多操作", exact: true }).click();
  await page.getByRole("menuitem", { name }).click();
};
export async function note(page, title, content) {
  // On the phone an open record covers the head of the list, where the button is.
  if (page.viewportSize().width < 768 && await record(page).isVisible()) await list(page);
  await button(page, "记一条").click();
  await page.getByRole("textbox", { name: "标题" }).fill(title);
  await page.getByRole("textbox", { name: "内容" }).fill(content);
  await button(page, "保存").click();
  await expect(page.getByRole("dialog")).toHaveCount(0);
  await expect(page.locator(".toast")).toContainText("已记下");
  await expect(record(page).getByRole("heading", { name: title, exact: true })).toBeVisible();
}
/** On the phone an open record covers the list, so first the way back. */
export async function list(page, view = "全部知识") {
  const back = page.locator("main .k-detail > :first-child").getByRole("button", { name: /^(待你确认|全部知识|回收区|来源与维护)$/ });
  const tab = page.locator("main").getByRole("tab", { name: new RegExp("^" + view) });
  await back.or(tab).first().waitFor();
  if (page.viewportSize().width < 768 && await back.isVisible()) await back.click();
  await tab.click();
}
export async function open(page, title, view) {
  await list(page, view);
  await page.locator("main .k-list").getByRole("button", { name: title }).first().click();
  await expect(record(page).getByRole("heading", { name: title }).first()).toBeVisible();
}
export async function source(page, name) {
  await list(page, "来源与维护");
  await page.locator("main .k-list").getByRole("button", { name, exact: true }).click();
  await expect(record(page).getByRole("heading", { name, exact: true })).toBeVisible();
}
export async function forget(page) {
  await more(page, "忘记");
  await button(page.getByRole("alertdialog"), "忘记").click();
  await expect(button(page, "撤销忘记")).toBeVisible();
}
export async function purge(page) {
  await more(page, "彻底清理");
  const ask = page.getByRole("alertdialog"), yes = button(ask, "彻底清理");
  await expect(yes).toBeDisabled();
  await ask.getByLabel("输入「彻底清理」确认").fill("彻底清理");
  await yes.click();
  await expect(page.locator(".toast")).toContainText("已彻底清理");
}
