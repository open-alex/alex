import { test, expect } from "@playwright/test";
import { knownGap } from "./known.js";

test("页面没了、接口断了、脚本写错，都不会被记成已知未修", async ({ page }) => {
  await page.close();
  await expect(knownGap("A0", () => expect(page.locator("main")).toBeVisible())).rejects.toThrow("只放同步比较");
  await expect(knownGap("A0", async () => expect(await Promise.reject(Error("down"))).toBe(1))).rejects.toThrow("只放同步比较");
  await expect(knownGap("A0", () => expect(page.missing()).toBe(1))).rejects.toThrow(TypeError);
  await expect(knownGap("A0", () => expect(1).toBe(1))).rejects.toThrow("A0 已修好");
});
