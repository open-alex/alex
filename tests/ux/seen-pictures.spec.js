import { laptop } from "./device.js";
import { test, expect, capture } from "./fixture.js";

// 执行器看过的图要看得见：看图的几步并成一行，下面摆着图，点一张看大的；工具带回的截图跟在那一步后面。
test.use({ here: false, entry: "domain" });

for (const width of [1440, 390]) {
  test(`看过的图列在过程里，点开看大的，刷新后还在 ${width}`, async ({ page, request, site }) => {
    await page.setViewportSize({ width, height: 900 });
    await page.goto("/");
    const shot = await page.screenshot(), asked = [];
    const device = await laptop(request, site, { answers: { "hub.turn_file": ({ path }) => {
      asked.push(path);
      if (path.includes("gone")) return;
      return { name: "a.png", size: shot.length, modified: new Date().toISOString(), data: shot.toString("base64") };
    } } });
    try {
      const sent = await request.post("/api/v1/chat/send", { data: { prompt: "对着截图核对左栏", harness: "fake" } });
      const { thread_id } = await sent.json(), turn = await device.turn();
      turn.looks("p1", "/tmp/list-1440.png", [{ id: "1.png", name: "list-1440.png" }]);
      turn.looks("p2", "/tmp/list-390.png", [{ id: "2.png", name: "list-390.png" }]);
      turn.shows("p3", "browser/browser_take_screenshot", [{ id: "3.png" }]);
      await page.goto("/c/" + thread_id);
      const main = page.locator("[data-talk]"), group = main.locator("[data-trace-group=picture]");
      for (const again of [false, true]) {
        if (again) await page.reload();
        await expect(group).toHaveText("已查看 2 张图片");
        await expect(group).toHaveAttribute("aria-expanded", "true");
        await expect(main.locator("[data-step-pictures] .ax-shot[data-state=ready]"), "看图两张，截图一张").toHaveCount(3);
      }
      await capture(page, "pictures");
      expect(asked).toContain("alex-picture:1.png");
      await main.getByRole("button", { name: "放大 list-390.png" }).click();
      const dialog = page.getByRole("dialog");
      await expect(dialog.getByRole("img", { name: "list-390.png" })).toBeVisible();
      await page.keyboard.press("Escape");
      await expect(dialog).toHaveCount(0);
      expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(0);
      await group.click();
      await expect(main.locator("[data-step-pictures]")).toHaveCount(1);
    } finally {
      device.leave();
    }
  });
}
