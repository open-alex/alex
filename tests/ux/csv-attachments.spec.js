import { test, expect, capture } from "./fixture.js";
import { readFile } from "node:fs/promises";

test.use({ entry: "domain" });
const csv = { name: "ledger.csv", mimeType: "application/octet-stream", buffer: Buffer.from("item,qty\npen,4\nbook,7\n") };
const picture = {
  name: "proof.png", mimeType: "image/png",
  buffer: Buffer.from("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+aXXsAAAAASUVORK5CYII=", "base64"),
};

test("PNG 和 CSV 一起上传，按正文认出通用类型，刷新后下载字节不变", async ({ page }) => {
  await page.goto("/c");
  const uploaded = [];
  page.on("response", (response) => {
    if (response.url().endsWith("/api/v1/assets") && response.status() === 201) uploaded.push(response);
  });
  await page.locator("input[type=file]").setInputFiles([picture, csv]);
  await expect.poll(() => uploaded.length).toBe(2);
  const files = await Promise.all(uploaded.map((response) => response.json()));
  expect(files.find((file) => file.name === csv.name)).toMatchObject({ content_type: "text/csv", size_bytes: 22 });
  await page.locator("main .composer-editor [role=textbox]:visible").fill("核对附件");
  await page.getByRole("button", { name: "发送消息", exact: true }).click();
  await expect(page).toHaveURL(/\/c\/.+/);
  await page.reload();
  await expect(page.locator("[data-message-attachments]").getByAltText(picture.name)).toBeVisible();
  const download = page.waitForEvent("download");
  await page.getByLabel("下载 " + csv.name).click();
  expect(await readFile(await (await download).path())).toEqual(csv.buffer);
  await capture(page, "both");
});

test("二进制伪装成 CSV 时整句保留，不能只发图片", async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 850 });
  await page.goto("/c");
  await page.locator("main .composer-editor [role=textbox]:visible").fill("一起核对");
  await page.locator("input[type=file]").setInputFiles([picture, { ...csv, mimeType: "text/csv", buffer: Buffer.from([0, 1, 2, 255]) }]);
  await expect(page.getByText(/UTF-8/).first()).toBeVisible();
  await expect(page.getByRole("button", { name: "发送消息", exact: true })).toBeDisabled();
  await expect(page.locator("main .composer-editor [role=textbox]:visible")).toHaveValue("一起核对");
  await capture(page, "refused");
});
