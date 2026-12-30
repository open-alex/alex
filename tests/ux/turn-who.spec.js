import { laptop } from "./device.js";
import { test, expect, capture } from "./fixture.js";

test.use({ here: false, entry: "domain" });

const harnesses = [{ Harness: "codex", Status: "ready", Capabilities: { asks: true, catalog: {
  default_model: "opensource/review_v7_1_flash", default_effort: "medium", supported_efforts: ["medium", "high"],
  models: [{ id: "opensource/review_v7_1_flash", label: "opensource/review_v7_1_flash", is_default: true }, { id: "deep-9", label: "deep-9" }],
} } }];

for (const width of [1440, 390])
  test(`正在做的每一轮都写明执行器、模型和设备，没有步骤时也写 ${width}`, async ({ page, request, site }) => {
    await page.setViewportSize({ width, height: 900 });
    const device = await laptop(request, site, { harnesses });
    const send = async (data) => {
      const sent = await request.post("/api/v1/chat/send", { data: { harness: "codex", ...data } });
      expect(sent.ok(), await sent.text()).toBeTruthy();
      return sent.json();
    };
    const doing = page.locator("[data-live-activity]"), who = doing.locator("[data-turn-executor]"), ran = doing.locator("[data-ran]");
    const fits = async () => {
      const edge = await doing.evaluate((el) => {
        const box = (q) => el.querySelector(q).getBoundingClientRect();
        return { ran: box("[data-ran]"), stop: box(".hm-stop"), page: document.documentElement.scrollWidth - innerWidth };
      });
      expect(edge.ran.width, "看得见").toBeGreaterThan(40);
      expect(Math.max(edge.ran.right, edge.stop.right)).toBeLessThanOrEqual(width);
      expect(edge.page, "不撑宽页面").toBeLessThanOrEqual(0);
    };
    try {
      // 没有指定模型：写设备的默认模型。
      const { thread_id } = await send({ prompt: "查指派给我的 issue" });
      let turn = await device.turn();
      await page.goto("/c/" + thread_id);
      await expect(who).toHaveText("Codex");
      await expect(ran).toHaveText(/^opensource\/review_v7_1_flash \S+ · laptop$/);
      await expect(ran).toHaveAttribute("title", /默认模型/);
      await fits();
      await capture(page, "before-steps-" + width);
      turn.uses("a", "gh issue list");
      await expect(doing.locator("[data-trace-disclosure] [data-ran]")).toHaveText(/^opensource\/review_v7_1_flash \S+ · laptop$/);
      await expect(who, "只写一处").toHaveCount(1);
      await fits();
      await capture(page, "working-" + width);
      turn.used("a", "gh issue list", "#23");
      turn.ends("有 3 个。");
      await expect(doing).toHaveCount(0);

      // 同一个执行器接着做，换了模型：照样写，写的是换过的。
      await send({ prompt: "看第一个", thread_id, model: "deep-9", effort: "high" });
      turn = await device.turn();
      turn.uses("b", "gh issue view 23");
      await expect(who).toHaveText("Codex");
      await expect(ran).toHaveText("deep-9 高 · laptop");
      turn.ends("看完了。");
      await expect(doing).toHaveCount(0);
    } finally {
      device.leave();
    }
  });
