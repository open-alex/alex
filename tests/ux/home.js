import { expect } from "./fixture.js";

// 首页是一条线：他说的每一句、每一句的结果都在上面，在做的和等他的收在输入框上面那一行。

/** 线上他说的这一句，不写就是最后一句。 */
export const mine = (page, text) =>
  (text ? page.locator("[data-mine]").filter({ has: page.locator("[data-user-message]").filter({ hasText: text }) }) : page.locator("[data-mine]")).last();
/** 线上的结果：答完的、没做完的。 */
export const answers = (page, text) => (text ? page.locator("[data-answer]").filter({ hasText: text }) : page.locator("[data-answer]")).last();
/** 这一句归到的那条对话。 */
export const place = (page, text) => mine(page, text).locator("[data-goes-to] a");

/** 等这一句排到线上。还在交出去、刚送到的，都还没有归到哪儿。 */
export async function settled(page) {
  await expect(page.locator("[data-landed], [data-sending]")).toHaveCount(0, { timeout: 15_000 });
}
/** 从首页进这一句的那条对话。 */
export async function enter(page, text) {
  await settled(page);
  await place(page, text).click();
}
/** 这一句进了哪条对话。 */
export async function threadOf(page, text) {
  await settled(page);
  return new URL(await place(page, text).getAttribute("href"), "http://x").pathname.split("/").pop();
}

/** 没有分类器时会接着他最后说过的那条。要另起一件，先点一下，只管这一句。 */
export async function anew(page) {
  const toggle = page.locator("[data-auto-route-toggle]");
  await expect(toggle).toHaveText(/^接着《/);
  await toggle.click();
  await expect(toggle).toHaveText("新开一件");
}

/** 输入框上面那一行，收着的时候写等他几件、在做几件。没有事就没有这一行。 */
export const bar = (page) => page.locator("[data-work-bar] > button");
export const count = (page, name) => page.locator(`[data-work-bar] [data-bar="${name}"]`);
/** 摊开那一行，等他的和在做的都列在里面。 */
export async function openBar(page) {
  await expect(async () => {
    if ((await bar(page).getAttribute("aria-expanded")) !== "true") await bar(page).click({ timeout: 2000 });
    await expect(page.locator("[data-work-panel]")).toBeVisible({ timeout: 1000 });
  }).toPass();
}
