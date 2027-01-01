import { test, expect, capture } from "./fixture.js";
import { decider, useDecider } from "./decider.js";
import { mine, settled } from "./home.js";
import { checkRouteWidth } from "./route-width.js";

test.use({ entry: "domain" });

const left = "整理骑行清单，", right = "另查一下展览的开放时间", words = left + right;

for (const width of [390, 1440]) {
  test(width + "px 分开办之前看得见原话和两段，刷新后能选分开或合成一件", async ({ page, request }) => {
    const classifier = await decider();
    try {
      await page.setViewportSize({ width, height: 860 });
      classifier.split = () => ["B1", 0.999];
      await useDecider(request, classifier);
      await page.goto("/");
      await page.locator("main .composer-editor [role=textbox]:visible").fill(words);
      await page.getByRole("button", { name: "发送", exact: true }).click();
      const ask = page.locator("[data-route-question]");
      await expect(ask).toContainText(words);
      await expect(ask.locator("[data-split-part]")).toHaveText([left, right]);
      await expect(ask.getByRole("combobox"), "没有可换的旧对话时不列空菜单").toHaveCount(0);
      await expect(page.locator("[data-answer]")).toHaveCount(0);
      await expect(page.locator("[data-mine]")).toHaveCount(0);
      await expect(ask.locator("[data-split-to]")).toHaveText(["新开一条对话", "新开一条对话"]);
      await expect(ask.getByRole("button")).toHaveText(["分开做", "合成一件", "不发了"]);
      await checkRouteWidth(page, ask, "before-send", "before-send");
      await page.reload();
      const separate = width === 1440;
      await ask.getByRole("button", { name: separate ? "分开做" : "合成一件" }).click();
      await expect(ask).toHaveCount(0);
      await settled(page);
      await expect(page.locator("[data-answer]")).toHaveCount(separate ? 2 : 1);
      await page.reload();
      await expect(mine(page, words)).toBeVisible();
      await expect(mine(page, words).locator("[data-from=domain]")).toBeVisible();
      await expect(mine(page, words).locator("[data-goes-to] a")).toHaveCount(separate ? 2 : 1);
      await expect(page.locator("[data-mine]")).toHaveCount(1);
      await capture(page, "sent");
      expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(0);
    } finally {
      classifier.close();
    }
  });
}
