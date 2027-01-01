import { expect } from "./fixture.js";

/* 事项页：左边是清单，右边是打开的那一件。手机上先清单，再那一件。 */

/** 清单里的一行，写着它是哪种状态（data-state）。 */
export const itemRow = (page, text) => page.locator("[data-items] [data-item]").filter(text ? { hasText: text } : {});
/** 打开着的那一件，和它上面「下一步」那一块。 */
export const openedItem = (page) => page.locator("[data-item-page]");
export const nextStep = (page) => page.locator("[data-next]");
/** 换一个视图：「要你处理」「进行中」「完成」「全部」。 */
export async function view(page, name) {
  const tab = page.getByRole("tablist", { name: "事项的视图" }).getByRole("tab", { name: new RegExp("^" + name) });
  await tab.click();
  await expect(tab).toHaveAttribute("aria-selected", "true");
  return tab;
}
/** 一行里标题下面那一句。 */
export const noteOf = (row) => row.locator("[data-slot=item-description] > span").first();
/** 清单里一组的每一行。手机上没点开哪件时，看得见的就是清单。 */
export const group = (page, state) => page.locator(`[data-item-group=${state}]`);
export const inGroup = (page, state) => group(page, state).locator("[data-item]");
/** 从清单里点开一件。text 是行里的字，也可以直接给那一行。view 是哪个视图，state 是它应该在哪一组。 */
export async function openItem(page, text, { view = "all", state, site = "", path } = {}) {
  const at = path ?? site + "/missions" + (view === "mine" ? "" : "?view=" + view);
  await page.goto(at);
  const row = (text.first ? text : itemRow(page, text)).first();
  await expect(row).toBeVisible();
  if (state) await expect(row).toHaveAttribute("data-state", state);
  // 清单分三处读，成果读到以后，同一行会从对话的编号换成成果的。所以记的是点下去那一刻它的编号。
  await page.evaluate(() => addEventListener("click", (e) => { window.clickedItem = e.target.closest("[data-item]")?.dataset.item; }, { capture: true, once: true }));
  await row.getByRole("button").first().click();
  const id = await page.evaluate(() => window.clickedItem);
  await expect(page).toHaveURL(new RegExp("/missions/" + id.replace(/[^\w]/g, ".")));
  await expect(openedItem(page)).toBeVisible();
  return openedItem(page);
}
/** 手机上从那一件回到清单。 */
export const back = (page) => page.getByRole("button", { name: "事项", exact: true }).click();
/** 换到「成果」「验收」「进展」「对话与来源」。立了目标的，验收那一页叫「目标与验收」。 */
export async function part(page, name) {
  const tab = openedItem(page).getByRole("tablist", { name: "事项内容" }).getByRole("tab", { name: new RegExp("^(目标与)?" + name) });
  await tab.click();
  await expect(tab).toHaveAttribute("aria-selected", "true");
  return openedItem(page).getByRole("tabpanel");
}
/** 批量处理：勾上这几件，返回下面那一条按钮。不写名字就先一件不勾。 */
export async function batch(page, ...names) {
  await expect(itemRow(page).first()).toBeVisible(); // 清单还没读到时，没有可以勾的
  await page.getByRole("button", { name: "事项，更多操作", exact: true }).click();
  await page.getByRole("menuitem", { name: "批量处理" }).click();
  for (const name of names) await page.getByRole("checkbox", { name: "选择 " + name }).check();
  return page.locator("[data-batch]");
}
/** 「更多操作」里的一项。 */
export async function more(page, name) {
  // 手机上它在顶上那一条里。
  await page.getByRole("button", { name: "这件事，更多操作", exact: true }).click();
  await page.getByRole("menuitem", { name }).click();
}
/** 问他选哪个做法：点一个，再说「就这么定」。 */
export async function choose(card, name) {
  await card.getByRole("radio", { name: new RegExp("^" + name) }).check();
  await card.getByRole("button", { name: "就这么定", exact: true }).click();
}
/** 打开「交代下一步」，写好，要的话就交出去。 */
export async function instruct(page, words, { send = true } = {}) {
  const run = await part(page, "进展");
  await run.getByRole("button", { name: /^(交代下一步|恢复并接着做)$/ }).click();
  const dialog = page.getByRole("dialog", { name: "交代下一步" });
  await dialog.getByLabel("下一步指令").fill(words);
  if (!send) return dialog;
  await dialog.getByRole("button", { name: /^(开始执行|恢复并执行)$/ }).click();
  await expect(dialog).toHaveCount(0);
  return run;
}
/** 一段里的字超出多宽。清单的底色有意向两边各伸出 12px，落在这一栏的留白里，不算；看字有没有出它那一行，外面能不能横着滚。 */
export const spill = (section) => section.evaluate((el) => {
  const over = [...el.querySelectorAll("*")].filter((x) => x.clientWidth && getComputedStyle(x).overflowX === "visible" && x.closest(".k-rows") && !x.matches(".k-rows")).map((x) => x.scrollWidth - x.clientWidth);
  for (let up = el.parentElement; up; up = up.parentElement) if (getComputedStyle(up).overflowX !== "visible" || up === document.documentElement) over.push(up.scrollWidth - up.clientWidth);
  return Math.max(...over);
});
