import { test, expect, capture } from "./fixture.js";

// What an executor has written in front of the owner stays there, whatever
// becomes of its turn.
test.use({ entry: "domain" });

const button = (page, name) => page.getByRole("button", { name, exact: true });
const answers = (page) => page.locator("[data-turn-answer]");
const half = "手册分三章，第二";
const say = async (page, text) => {
  await page.locator("main textarea:visible").fill(text);
  await button(page, "发送消息").click();
};
const begin = async (page, text) => {
  await page.goto("/c");
  await say(page, text);
  await expect(page).toHaveURL(/\/c\/[^/]+$/);
};
const twice = async (page, check) => {
  await check();
  await page.reload();
  await check();
};

for (const width of [390, 1440]) {
  test(width + "px 写到一半点停止，半截留在原位并标明，刷新和接着说之后都还在", async ({ page }) => {
    await page.setViewportSize({ width, height: 844 });
    await begin(page, "整理值班手册 [FAKE:HALF]");
    await expect(page.getByText(half, { exact: true })).toBeVisible();
    await button(page, "停止执行").click();
    await twice(page, async () => {
      await expect(page.locator("[data-system-notice]")).toHaveText("已停止。");
      await expect(answers(page)).toHaveText([half]);
      await expect(page.locator("[data-unfinished]")).toHaveText(["停在半截"]);
    });
    await capture(page, "stopped-halfway");
    await say(page, "先做第一章");
    await twice(page, async () => {
      await expect(answers(page)).toHaveText([half, /ack: 先做第一章/]);
      await expect(page.locator("[data-unfinished]")).toHaveCount(1);
    });
  });
}

test("写到一半插一句，前半截留在那句话上面，新的回答另起，两段不粘在一起", async ({ page }) => {
  await begin(page, "整理值班手册 [FAKE:HALF]");
  await expect(page.getByText(half, { exact: true })).toBeVisible();
  await say(page, "加上附录。");
  await twice(page, async () => {
    const feed = page.locator("[data-user-message], [data-turn-answer]");
    await expect(feed).toHaveText([/整理值班手册/, half, "加上附录。", "手册分四章。加上附录。"]);
    await expect(page.locator("[data-unfinished]")).toHaveCount(1);
  });
  await capture(page, "cut-in");
});

test("长回答写完后和刷新后都是全文，不挖掉中间", async ({ page }) => {
  await begin(page, "写长一点 [FAKE:OVERSIZE]");
  await twice(page, async () => {
    await expect(answers(page)).toContainText("TAIL_MARKER");
    expect((await answers(page).textContent()).split("NOISE_BLOCK").length - 1).toBe(4500);
    await expect(page.locator("main")).not.toContainText(/截断|truncated/);
  });
});
