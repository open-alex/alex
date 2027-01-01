import { expect } from "./fixture.js";

const phone = (page) => page.viewportSize().width < 768;

// A row opens its device: beside the list on a desktop, in place of it on a phone.
export async function inspectDevice(page, name) {
  await page.locator("[data-node-row], [data-inspecting]").first().waitFor();
  await closeDeviceSheet(page);
  const row = page.locator(`[data-node-row="${name}"]`);
  await row.click();
  const panel = page.locator("[data-inspecting]");
  await expect(panel.getByRole("heading", { name, exact: true })).toBeVisible();
  await expect(page).toHaveURL(new RegExp("/nodes/" + (await panel.getAttribute("data-inspecting")) + "$"));
  return panel;
}

export async function closeDeviceSheet(page) {
  if (!phone(page) || !await page.locator("[data-inspecting]").count()) return;
  await page.locator("main").getByRole("button", { name: "设备", exact: true }).click();
  await expect(page.locator("[data-inspecting]")).toHaveCount(0);
}

/** What only the menu of a device offers. */
export async function deviceMenu(page, device, name) {
  await page.getByRole("button", { name: device + "，更多操作", exact: true }).click();
  await page.getByRole("menuitem", { name, exact: true }).click();
}

/** 打开清单里的一个仓库，返回它的详情。 */
export async function inspectRepository(page, row) {
  const id = await row.getAttribute("data-repository-row");
  await row.click();
  const detail = page.locator("[data-repository]");
  await expect(detail).toHaveAttribute("data-repository", id);
  await expect(page).toHaveURL(/[?&]repo=/);
  return detail;
}

export async function leaveRepository(page) {
  if (phone(page)) await page.locator("main").getByRole("button", { name: "仓库", exact: true }).click();
}

/** 仓库详情里，一个在用它的项目能做的。 */
export async function repositoryMenu(page, project, name) {
  await page.locator(`[data-used-by="${project}"]`).getByRole("button", { name: project + "，更多操作", exact: true }).click();
  await page.getByRole("menuitem", { name, exact: true }).click();
}
