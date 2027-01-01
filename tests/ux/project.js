// What the owner does on the page of a project, the way he does it.
/** The open project: its name, and everything in it. */
export const detail = (page) => page.locator("main .k-detail");
export const part = (page, name) => detail(page).getByRole("tab", { name: new RegExp("^" + name) }).click();
export const act = async (page, name) => {
  await page.getByRole("button", { name: "这个项目的更多操作", exact: true }).click();
  await page.getByRole("menuitem", { name, exact: true }).click();
};
/** Opened from the head of the page, wherever a tab was left. */
export const talkHere = (page) => page.locator("main").getByRole("button", { name: "在项目里开对话", exact: true }).click();
/** Where the work is done: one row to a directory, known by its path. */
export const place = (page, at) => page.locator(`main [data-place="${at}"]`);
export const placeAct = async (page, row, name) => {
  await row.getByRole("button", { name: /更多操作$/ }).click();
  await page.getByRole("menuitem", { name, exact: true }).click();
};
export const talkRow = (page, id) => page.locator(`main [data-talk-row="${id}"]`);
export const inProjects = (page, name) => page.locator("main .k-list [data-project]").filter({ hasText: name });
export const pick = async (root, label, name) => {
  await root.getByRole("combobox", { name: label, exact: true }).click();
  await (root.page?.() ?? root).getByRole("option", { name }).click();
};
