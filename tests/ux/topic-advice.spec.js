import { test, captureTopicPage as capture } from "./topic-device.js";
import { expect } from "./fixture.js";
import { decider } from "./decider.js";
import { answers, fresh, mine } from "./home.js";

test.use({ entry: "domain", here: false });

for (const width of [390, 1440]) {
  test(width + "px 同一件事另开对话，建议能接受或拒绝，刷新还能纠正", async ({ page, request, desk }) => {
    await page.setViewportSize({ width, height: 880 });
    const classifier = await decider();
    const a = "整理新同事入职手册", b = "把入职指南里领电脑那节补全";
    const replies = {
      [a]: "入职手册分为报到、设备领取和账号开通三节。领取电脑的地点和所需证件还有待补充。",
      [b]: "已补充领用流程。新同事办理报到后，带工牌到二楼服务台领取电脑，当场核对设备编号并签收。",
    };
    try {
      const set = await request.put("/api/v1/classifier", {
        headers: { "X-Alex-Web": "1" }, data: { on: true, topic_mode: "suggest", candidates: [{ endpoint: classifier.url, model: "local-topics" }] },
      });
      expect(set.ok()).toBe(true);
      classifier.topic = () => ["T1", 0.98];
      await page.goto("/");
      for (const text of [a, b]) {
        if (text === b) await fresh(page);
        await page.locator("main .composer-editor [role=textbox]:visible").fill(text);
        await page.getByRole("button", { name: "发送", exact: true }).click();
        await desk.answer(text, replies[text]);
        await expect(answers(page, replies[text])).toBeVisible();
      }
      const advice = page.locator("[data-topic-advice]");
      await expect(advice).toContainText(a);
      await expect(mine(page, b).locator("[data-topic-name]")).toHaveCount(0);
      await capture(page, "suggest");
      await page.reload();
      if (width === 390) {
        await advice.getByRole("button", { name: "不是一件事" }).click();
        await expect(advice).toHaveCount(0);
        await desk.restart();
        await page.goto("/");
        await expect(answers(page, replies[b])).toBeVisible();
        await expect(advice).toHaveCount(0);
        await expect(mine(page, b).locator("[data-topic-name]")).toHaveCount(0);
      } else {
        await advice.getByRole("button", { name: "归到一起" }).click();
        await expect(mine(page, b).locator("[data-topic-name]")).toHaveText(a);
        await expect(advice).toHaveCount(0);
        await capture(page, "together");
        await page.locator(".toast").getByRole("button", { name: "撤回" }).click();
        await expect(mine(page, b).locator("[data-topic-name]")).toHaveCount(0);
        await page.reload();
        await expect(answers(page, replies[b])).toBeVisible();
        await expect(advice).toHaveCount(0);
      }
      expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(0);
    } finally {
      classifier.close();
    }
  });
}

test("模型页能单独试话题，没通过时只给建议，保存后重开能看到结果", async ({ page, request }) => {
  const classifier = await decider();
  try {
    const set = await request.put("/api/v1/classifier", {
      headers: { "X-Alex-Web": "1" }, data: { on: true, candidates: [{ endpoint: classifier.url, model: "local-topics" }] },
    });
    expect(set.ok()).toBe(true);
    await page.goto("/models");
    const panel = page.getByRole("complementary", { name: "分类器" });
    const open = () => page.locator('[data-tier-row="classifier"]').click();
    await open();
    const suggest = panel.getByRole("switch", { name: /建议把同一件事/ });
    await expect(suggest).not.toBeChecked();
    await suggest.click();
    await panel.getByRole("switch", { name: "把握高时自动归类" }).click();
    await panel.getByRole("button", { name: "存下并测试话题" }).click();
    await expect(panel.getByText(/归对 0 组，误归 0 组，只给建议/)).toBeVisible();
    await panel.getByRole("button", { name: "保存", exact: true }).click();
    await expect(panel).toHaveCount(0);
    await page.reload();
    await open();
    await expect(suggest).toBeChecked();
    await expect(panel.getByText(/归对 0 组，误归 0 组，只给建议/)).toBeVisible();
    await capture(page, "topic-trial");
  } finally {
    classifier.close();
  }
});
