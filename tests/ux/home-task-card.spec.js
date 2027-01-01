import { laptop } from "./device.js";
import { test, expect, capture } from "./fixture.js";
import { answers } from "./home.js";

// 交出去的事在总台只占一张卡，写了什么、跑了什么到它的对话里看；没动手的问答还是当场答他。
const box = (page) => page.locator("main .composer-editor [role=textbox]:visible");
const card = (page) => page.locator("[data-doing] [data-task-card]");
const line = (page) => page.locator("[data-timeline]");
async function say(page, text) {
  await box(page).fill(text);
  await page.getByRole("button", { name: "发送", exact: true }).click();
  await expect(box(page)).toHaveValue("");
}
const fits = async (page) => expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(0);

for (const [entry, width, colorScheme] of [["domain", 1440, "dark"], ["domain", 390, "light"], ["local", 1440, "light"]])
  test.describe(`${entry} ${width}`, () => {
    test.use({ entry, here: false, colorScheme, viewport: { width, height: 844 } });

    test("动手做的只有一张卡，越做越多也不变高；做完只留结论，过程点进对话就摊开着", async ({ page, request, site }) => {
      const device = await laptop(request, site);
      try {
        await page.goto("/");
        await say(page, "把标签做成 Chrome 那样");
        const job = await device.turn();
        job.writes("我先找到顶栏标签的代码，再动手。");
        await expect(card(page)).toContainText("我先找到顶栏标签的代码，再动手。");
        await expect(page.locator("[data-doing] [data-turn-answer], [data-doing] [data-turn-progress]"), "开场白不当回答摊开").toHaveCount(0);
        const height = async () => (await card(page).boundingBox()).height;
        const was = await height();
        for (let i = 1; i <= 6; i++) {
          job.uses("s" + i, `sed -n ${i}p TabStrip.tsx`);
          job.used("s" + i, `sed -n ${i}p TabStrip.tsx`, "x");
        }
        job.writes("\n\n标签的宽度和关闭按钮已经改好。\n\n**接着核对深色外观。**" + "这一句写得很长".repeat(30));
        await expect(card(page)).toContainText("6 步");
        await expect(card(page).locator(".hm-task-now")).toContainText("接着核对深色外观。");
        await expect(card(page).locator(".hm-task-now")).not.toContainText("*");
        expect(Math.abs((await height()) - was), "卡不跟着写的字长高").toBeLessThanOrEqual(1);
        await expect(line(page)).not.toContainText("sed -n");
        await expect(line(page)).not.toContainText("标签的宽度和关闭按钮已经改好。");
        await expect(card(page).getByRole("button", { name: "停下" })).toBeInViewport({ ratio: 1 });
        await fits(page);
        await capture(page, "card");

        await card(page).getByRole("link").click();
        await expect(page).toHaveURL(/\/c\/thr_/);
        await expect(page.locator("[data-talk] [data-steps]"), "过去就看得到做到哪").toContainText("已运行 6 条命令");
        await page.goBack();
        await expect(card(page)).toBeVisible();

        job.uses("last", "npm test");
        job.used("last", "npm test", "ok");
        await expect(card(page)).toContainText("7 步");
        job.ends("标签改好了，和 Chrome 一样能拖动。\n\n" + Array.from({ length: 12 }, (_, i) => `第 ${i + 1} 处改动已经核对过，和发布说明写的一致。`).join("\n\n"));
        await expect(card(page)).toHaveCount(0);
        await expect(answers(page)).toContainText("标签改好了，和 Chrome 一样能拖动。");
        await expect(answers(page), "刚做完也只写结论").not.toContainText("第 12 处改动");
        await expect(line(page).locator("[data-steps]")).toHaveCount(0);
        await fits(page);
        await capture(page, "done");
        await answers(page).locator("[data-f=proc]").click();
        await expect(page).toHaveURL(/\/c\/thr_.*reply=/);
        const group = page.locator("[data-trace-group]").first();
        await expect(group, "过去就摊开着").toContainText("6 条命令");
        await group.click();
        await expect(page.locator("[data-trace-cmd]").first()).toContainText("sed -n 1p");
        await capture(page, "trace");
      } finally { device.leave(); }
    });

    test("没动手、直接答他的，字一边写一边看得到，写完也是全的", async ({ page, request, site }) => {
      const device = await laptop(request, site);
      const parts = Array.from({ length: 14 }, (_, i) => `第 ${i + 1} 点说明，讲的是两种做法各自的代价和适用的场合。`);
      try {
        await page.goto("/");
        await say(page, "两种做法有什么区别");
        const job = await device.turn();
        job.writes(parts.slice(0, 7).join("\n\n"));
        await expect(page.locator("[data-doing] [data-turn-answer]")).toContainText("第 7 点说明");
        await capture(page, "answering");
        job.ends(parts.join("\n\n"));
        await expect(answers(page)).toContainText("第 14 点说明");
        await expect(card(page)).toHaveCount(0);
      } finally { device.leave(); }
    });
  });
