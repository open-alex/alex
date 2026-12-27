import { test, expect, capture } from "./fixture.js";
import { laptop } from "./device.js";
import { answers } from "./home.js";
import { still } from "./sidebar.js";

test.use({ entry: "domain", here: false });

const summary = "已核对模板版本。";
for (const [kind, width] of [["仅有公开摘要", 390], ["只有空标记", 1440], ["工具和公开摘要交错", 1440]]) {
  test("总台过程 · " + kind, async ({ page, request, site }) => {
    await page.setViewportSize({ width, height: 860 });
    const device = await laptop(request, site);
    const mixed = kind === "工具和公开摘要交错";
    const empty = kind === "只有空标记";
    try {
      await page.goto("/");
      await page.locator("main textarea:visible").fill("核对发布模板");
      await page.getByRole("button", { name: "发送", exact: true }).click();
      const run = await device.turn();
      if (mixed) {
        run.uses("status", "git status --short");
        run.used("status", "git status --short", "template.md");
      }
      run.thinks("marker", "");
      if (!empty) run.thinks("public", summary);
      run.thinks("whitespace", " \n\t　");
      if (mixed) {
        run.uses("check", "npm test");
        run.used("check", "npm test", "16 passed");
      }
      run.ends("版本符合要求。");
      const row = answers(page, "版本符合要求。");
      await expect(row).toBeVisible();
      await page.reload();
      await expect(row).toBeVisible();
      const button = row.locator('[data-f="proc"]');
      if (empty) {
        await expect(button).toHaveCount(0);
        await capture(page, "empty");
        return;
      }
      await expect(button).toHaveAccessibleName(mixed ? /^过程 2 步/ : "思考摘要");
      await expect(button).toHaveAttribute("aria-expanded", "false");
      await expect(row.getByText(summary, { exact: true })).toHaveCount(0);
      for (let round = 0; round < 2; round++) {
        await button.click();
        await expect(button).toHaveAttribute("aria-expanded", "true");
        await expect(row.locator("[data-trace-thinking]")).toHaveText([summary]);
        await expect(row.locator("[data-trace-cmd], [data-trace-thinking]")).toHaveText(mixed ? [/git status/, summary, /npm test/] : [summary]);
        if (round === 0) {
          await capture(page, "opening");
          await still(page);
          await capture(page, "shown");
        }
        await button.click();
        await expect(button).toHaveAttribute("aria-expanded", "false");
        await expect(row.locator("[data-trace-thinking], [data-trace-cmd]")).toHaveCount(0);
        await expect(row).toContainText("版本符合要求。");
      }
      await capture(page, "closed");
      expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(0);
    } finally {
      device.leave();
    }
  });
}
