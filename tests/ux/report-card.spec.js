import { laptop } from "./device.js";
import { test, expect, capture } from "./fixture.js";
import { answers, within } from "./home.js";

// 交出去的一件事做完了，总台上来一张汇报卡。没改文件、一会儿就答完的，还是平常的样子。
const box = (page) => page.locator("main .composer-editor [role=textbox]:visible");
async function say(page, text) {
  await box(page).fill(text);
  await page.getByRole("button", { name: "发送", exact: true }).click();
  await expect(box(page)).toHaveValue("");
}
/** 把正在做的这一轮说成是这么久以前派出去的。 */
const began = (home, minutes) => within(home, (db) => {
  const at = new Date(Date.now() - minutes * 60_000).toISOString();
  db.prepare("UPDATE instructions SET item=json_set(item,'$.started_at',?) WHERE rowid=(SELECT MAX(rowid) FROM instructions WHERE source='chat')").run(at);
  db.prepare("UPDATE messages SET created_at=? WHERE rowid=(SELECT MAX(rowid) FROM messages WHERE sender_type='user')").run(at);
});
const fits = async (page) => expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(0);

for (const [entry, width, colorScheme] of [["domain", 1440, "dark"], ["domain", 390, "light"]])
  test.describe(`${entry} ${width}`, () => {
    test.use({ entry, here: false, colorScheme, viewport: { width, height: 844 } });

    test("做得久的一件做完来汇报：状态、用时、结论，全文原地展开，能进对话也能回到那句话；随口一问照旧", async ({ page, request, site, hubHome }) => {
      const device = await laptop(request, site);
      try {
        await page.goto("/");
        await say(page, "把发布说明核对一遍");
        const job = await device.turn();
        job.uses("s1", "npm test");
        job.used("s1", "npm test", "ok");
        await expect(page.locator("[data-doing]")).toBeVisible();
        began(hubHome, 12);
        job.ends("发布说明有两处写错，已经改好。\n\n" + Array.from({ length: 12 }, (_, i) => `第 ${i + 1} 处核对过，和代码一致。`).join("\n\n"));
        const card = page.locator("[data-report=done]");
        await expect(card).toBeInViewport();
        await expect(card.locator("[data-report-state]")).toHaveText("做完了");
        await expect(card.locator("[data-report-took]")).toHaveText("用时 12 分钟");
        await expect(card).toContainText("把发布说明核对一遍");
        await expect(card.locator("[data-turn-answer]"), "刚看着它做完，也只写结论").toHaveText("发布说明有两处写错，已经改好。");
        await fits(page);
        await capture(page, "report");
        await card.getByRole("button", { name: "看全文" }).click();
        await expect(card).toContainText("第 12 处核对过");
        await card.getByRole("button", { name: "收起" }).click();
        await expect(card).not.toContainText("第 12 处核对过");
        await card.locator("[data-answers]").click();
        await expect(page.locator("[data-line].is-highlighted")).toContainText("把发布说明核对一遍");
        await card.getByRole("link", { name: "打开对话" }).click();
        await expect(page).toHaveURL(/\/c\/thr_/);
        await expect(page.locator("[data-talk]")).toContainText("第 12 处核对过");

        await page.goto("/");
        await say(page, "一共几处");
        (await device.turn()).ends("两处。");
        await expect(answers(page)).toContainText("两处。");
        await expect(answers(page).locator("[data-report]")).toHaveCount(0);
      } finally { device.leave(); }
    });

    test("做了两分钟以上，派出去的那张卡原地写它最近说的一句和已用时间，不多出一行", async ({ page, request, site, hubHome }) => {
      const device = await laptop(request, site);
      try {
        await page.goto("/");
        await say(page, "把手册逐节核对");
        const job = await device.turn();
        const now = page.locator("[data-doing] [data-live-activity-header]"), lines = page.locator("[data-timeline] [data-line]");
        job.writes("先核对第一节。");
        job.uses("s1", "sed -n 1p 手册");
        await expect(now, "没多久的只写它说的那句").toHaveText("先核对第一节。");
        began(hubHome, 3);
        await page.reload();
        await expect(now).toHaveText("现在在做：先核对第一节。");
        await expect(page.locator("[data-doing] [data-task-card] span.num[data-now]")).toHaveText(/^3:\d\d$/);
        const many = await lines.count();
        job.used("s1", "sed -n 1p 手册", "ok");
        job.writes("第一节对上了，**接着看第二节**。");
        job.uses("s2", "sed -n 2p 手册");
        await expect(now).toHaveText("现在在做：第一节对上了，接着看第二节。");
        expect(await lines.count()).toBe(many);
        await fits(page);
        await capture(page, "doing");
      } finally { device.leave(); }
    });

    test("做得久的一件没做完，卡上写着没做完和为什么，能接着做", async ({ page, request, site, hubHome }) => {
      const device = await laptop(request, site);
      try {
        await page.goto("/");
        await say(page, "把备份拷过去");
        const job = await device.turn();
        job.writes("先拷了一半。");
        await expect(page.locator("[data-doing]")).toBeVisible();
        began(hubHome, 7);
        job.breaks("disk is gone");
        const card = page.locator("[data-report=failed]");
        await expect(card.locator("[data-report-state]")).toHaveText("没做完");
        await expect(card.locator("[data-report-took]")).toHaveText("用时 7 分钟");
        await expect(card.getByRole("button", { name: "接着做" })).toBeInViewport();
        await fits(page);
        await capture(page, "failed");
      } finally { device.leave(); }
    });
  });
