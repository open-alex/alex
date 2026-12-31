import { expect } from "./fixture.js";

// A row selects the device in place. Both the side panel and the phone sheet
// have the same link to the full page.
export async function inspectDevice(page, name) {
  const row = page.locator(`[data-node-row="${name}"]`);
  await row.click();
  const id = await row.getAttribute("data-device");
  const panel = page.locator(`[data-inspecting="${id}"]`);
  await expect(panel).toBeVisible();
  return panel;
}

export async function closeDeviceSheet(page) {
  const sheet = page.getByRole("dialog").filter({ has: page.locator("[data-inspecting]") });
  if (await sheet.isVisible()) {
    await sheet.getByRole("button", { name: "关闭", exact: true }).click();
    await expect(sheet).toBeHidden();
  }
}

export async function openDevice(page, name) {
  const panel = await inspectDevice(page, name);
  await panel.getByRole("link", { name: "设备详情" }).click();
}
