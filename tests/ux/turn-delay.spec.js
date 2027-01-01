import { test, expect, capture } from "./fixture.js";
import { here, inPanel, openBar } from "./home.js";

test.use({ entry: "domain" });

test("长时间没有新动静的回合在首页和原对话显示相同提示，恢复后消失", async ({ page }) => {
  // Let a real running turn stand in for the long one. The Hub clock and
  // actual threshold crossings are exercised in TestTurnDelay.
  const text = "25 分钟没有新动静";
  let still = true;
  await page.route("**/api/v1/progress", async route => {
    const response = await route.fetch();
    const json = await response.json();
    if (still) for (const item of json.doing) {
      item.delay = { kind: "silent", text };
      item.since = new Date(Date.now() - 25 * 60_000).toISOString();
    }
    await route.fulfill({ response, json });
  });
  await page.goto("/c");
  await page.locator(".composer-editor [role=textbox]:visible").fill("整理这周的会议记录 [FAKE:SLOW]");
  await page.getByRole("button", { name: "发送消息" }).click();
  await expect(page).toHaveURL(/\/c\/[^/]+$/);
  const url = page.url();
  const status = page.locator("[data-live-activity] .ax-now-what");
  await expect(status).toHaveText(text);
  await capture(page, "turn-delay-chat");
  await page.goto("/");
  const card = page.locator("[data-task-card]");
  await expect(card.locator("[data-now]")).toHaveText(text);
  await openBar(page);
  await expect(inPanel(page, "doing")).toContainText(text);
  await expect(here(page, text), "只在「在做」里，不算等他").toHaveCount(1);
  await capture(page, "turn-delay-home");
  await card.getByRole("link").click();
  await expect(page).toHaveURL(url);
  await expect(status).toHaveText(text);
  still = false;
  await page.reload();
  await expect(status).toBeVisible();
  await expect(status).not.toHaveText(text);
});
