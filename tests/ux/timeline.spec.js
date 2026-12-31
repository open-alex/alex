import { decider, useDecider } from "./decider.js";
import { laptop } from "./device.js";
import { test, expect, capture } from "./fixture.js";
import { feishuTown, ownerInFeishu } from "./feishu-town.js";
import { anew, answers, bar, count, goesTo, halted, mine, openBar, place, reach, settled, talked, tally, within } from "./home.js";
import { asks } from "./tools.js";

// 首页就是一条对话：在哪儿说的都在这条线上，回答也在，回来先看到离开时发生了什么。
const headers = { "X-Alex-Web": "1" };
const box = (page) => page.locator("main textarea:visible");
const button = (root, name) => root.getByRole("button", { name, exact: true });
const rows = (page) => page.locator("[data-mine], [data-answer], [data-alex-news], [data-owner-receipt]");
const pane = (page) => page.locator("[data-timeline]");
const read = async (request, path) => (await request.get("/api/v1/" + path, { headers })).json();
const post = async (request, path, data) => {
  const res = await request.post("/api/v1/" + path, { headers, data });
  expect(res.ok(), await res.text()).toBeTruthy();
  return res.json();
};
const talks = async (request) => (await read(request, "threads")).threads ?? [];
const said = async (request, id) => ((await read(request, "threads/" + id)).messages ?? []).filter((m) => m.SenderType === "user").map((m) => m.Content);
async function say(page, text) {
  await box(page).fill(text);
  await button(page, "发送").click();
  await expect(box(page)).toHaveValue("");
}
const fits = async (page) =>
  expect(await page.locator("main").evaluate((el) => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(1);
/** 他说过的话都往前挪这么久，也就都排在结果前面：第一件的结果可能在他说第二件之前就回来了。 */
const earlier = (home, ms) => within(home, (db) => {
  for (const { id, at } of db.prepare("SELECT id, created_at AS at FROM messages WHERE sender_type='user'").all())
    db.prepare("UPDATE messages SET created_at=? WHERE id=?").run(new Date(Date.parse(at) - ms).toISOString(), id);
  for (const { id } of db.prepare("SELECT id FROM messages WHERE sender_type<>'user' ORDER BY rowid").all())
    db.prepare("UPDATE messages SET rowid=(SELECT MAX(rowid)+1 FROM messages) WHERE id=?").run(id);
});
const MINUTE = 60_000, HOUR = 60 * MINUTE;

for (const [entry, width] of [["local", 1440], ["domain", 390], ["domain", 1440], ["local", 390]])
  test.describe(entry + " " + width, () => {
    test.use({ entry, viewport: { width, height: 844 } });

    test("首页发一句，人留在首页，回答就在它下面，刷新后还在；长的刚来时是全的，刷新后只留结论，点开看全文", async ({ page }) => {
      await page.goto("/");
      await expect(page.getByText("还没有说过话")).toBeVisible();
      await say(page, "珠峰有多高");
      await expect(answers(page)).toContainText("ack: 珠峰有多高");
      await expect(page).toHaveURL("/");
      await expect(page.locator("main [data-user-message], main [data-mine]").first()).toContainText("珠峰有多高");
      const points = Array.from({ length: 12 }, (_, i) => `第 ${i + 1} 处改动已经核对过，和发布说明写的一致。`);
      await say(page, "核对发布清单 [FAKE:SAY:清单核对完了，有两处要改。\n\n" + points.join("\n\n") + "]");
      const long = answers(page, "清单核对完了，有两处要改。");
      await expect(long).toContainText("第 12 处改动");
      await expect(long.locator("[data-turn-answer]").last()).toBeInViewport();
      await fits(page);
      await capture(page, "whole");
      await page.reload();
      await expect(rows(page)).toHaveCount(4);
      await expect(rows(page).nth(1)).toContainText("ack: 珠峰有多高");
      await expect(long).toContainText("清单核对完了，有两处要改。");
      await expect(long).not.toContainText("第 12 处改动");
      await capture(page, "after-reload");
      await button(long, "看全文").click();
      await expect(long).toContainText("第 12 处改动");
      await button(long, "收起").click();
      await expect(long).not.toContainText("第 12 处改动");
      await expect(page).toHaveURL("/");
    });

    test("一件事和下一件之间隔得开，回答还是挨着它答的那句", async ({ page, request, site, hubHome }) => {
      const device = await laptop(request, site);
      try {
        await page.goto("/");
        for (const [text, result] of [["核对发布清单", "清单核对完了，有两处要改。"], ["整理值班手册", "手册理好了，一共九节。"]]) {
          await say(page, text);
          (await device.turn()).ends(result);
          await expect(answers(page, result)).toBeVisible();
        }
        /** 每一行和上一行，看得见的字之间空着多少。 */
        const gaps = () => page.locator("[data-timeline] :is([data-mine], [data-answer])").evaluateAll((all) => {
          const at = all.map((el) => el.firstElementChild.getBoundingClientRect());
          return at.slice(1).map((it, i) => Math.round(it.top - at[i].bottom));
        });
        await settled(page);
        // 新来的那行淡进来时还在动，停稳了再量。
        await page.locator("[data-timeline]").evaluate((el) => Promise.all(el.getAnimations({ subtree: true }).filter((a) => a.effect.getComputedTiming().iterations !== Infinity).map((a) => a.finished.catch(() => {}))));
        const [first, between, second] = await gaps();
        for (const near of [first, second]) expect(near, "一问一答挨着").toBeLessThanOrEqual(16);
        expect(between, "换了一件").toBeGreaterThanOrEqual(36);
        await capture(page, "asked-and-answered");
        // 两件一起交出去的，结果一件接一件地来。
        earlier(hubHome, MINUTE);
        await page.reload();
        await expect(rows(page)).toHaveCount(4);
        await expect(page.locator("[data-answer] + [data-answer]")).toHaveCount(1);
        expect((await gaps()).at(-1), "两件的结果").toBeGreaterThanOrEqual(36);
        await fits(page);
        await capture(page, "one-after-another");
      } finally { device.leave(); }
    });

    test("送到了的回音来得慢，线上先有了那句：从头到尾只看得到一份", async ({ page }) => {
      await page.route(/\/api\/v1\/(chat|intake)\/send$/, async (route) => {
        const response = await route.fetch();
        await new Promise((r) => setTimeout(r, 1500));
        await route.fulfill({ response });
      });
      await page.goto("/");
      await expect(page.getByText("还没有说过话")).toBeVisible();
      await page.evaluate(() => {
        window.copies = [];
        const step = () => {
          window.copies.push([...document.querySelectorAll("main [data-user-message]")].filter((el) => el.textContent.includes("珠峰有多高")).length);
          requestAnimationFrame(step);
        };
        step();
      });
      const replied = page.waitForResponse(/\/api\/v1\/(chat|intake)\/send$/);
      await say(page, "珠峰有多高");
      await expect(mine(page, "珠峰有多高")).toBeVisible({ timeout: 1400 });
      await capture(page, "before-the-reply");
      await replied;
      await expect(answers(page)).toContainText("ack: 珠峰有多高");
      await settled(page);
      const seen = await page.evaluate(() => window.copies);
      expect(seen.slice(seen.indexOf(1)).filter((n) => n !== 1), "说出去以后每一帧都正好一份").toEqual([]);
    });
  });

for (const width of [1440, 390])
  test.describe("三个入口 " + width, () => {
    test.use({ entry: "domain", sealed: true, viewport: { width, height: 844 } });

    test(width + "px 本机、域名、飞书各说一句，都在一条线上按时间排，写着从哪儿说的；群里的和外人的不出现", async ({ page, request, site, hubHome, browser }) => {
      test.setTimeout(60_000);
      const town = await feishuTown(), judge = await decider({});
      try {
        const feishu = await ownerInFeishu(request, hubHome, town);
        await page.goto("/");
        const desk = await browser.newPage();
        await desk.goto(site.hub + "/");
        await say(desk, "坐在电脑前说的一句");
        await expect(answers(desk, "ack: 坐在电脑前说的一句")).toBeVisible();
        await say(page, "从域名说的一句");
        await expect(answers(page, "ack: 从域名说的一句")).toBeVisible();
        feishu.says("在飞书里说的一句");
        await expect(answers(page, "ack: 在飞书里说的一句")).toBeVisible({ timeout: 15_000 });
        await useDecider(request, judge); // 群里的话要先过检查才回
        feishu.asks("同事在群里问的一句");
        await expect.poll(() => town.told, { timeout: 20_000 }).toContain("同事在群里问的一句");
        feishu.says("外人私聊的一句", "ou_stranger");
        await page.reload();
        await expect(page.locator("[data-mine]")).toHaveText([/坐在电脑前说的一句/, /从域名说的一句/, /在飞书里说的一句/]);
        expect(await page.locator("[data-mine] [data-from]").evaluateAll((all) => all.map((el) => [el.dataset.from, el.textContent])))
          .toEqual([["web", "网页"], ["domain", "域名"], ["feishu", "飞书 · 随身"]]);
        const at = await rows(page).locator("time").evaluateAll((all) => all.map((el) => Date.parse(el.dateTime)));
        expect(at).toEqual([...at].sort((a, b) => a - b));
        await expect(page.locator("main")).not.toContainText(/同事在群里|外人私聊/);
        await fits(page);
        await capture(page, "three-entries");
        await expect(desk.locator("[data-mine]"), "坐在电脑前看到的是同一条线").toHaveCount(3);
        await desk.close();
      } finally { town.close(); judge.close(); }
    });

    test(width + "px 没有分类器时三个入口接着说的都在一条对话里；点「新开一件」只管这一句；隔 25 小时就新开", async ({ page, request, site, hubHome, browser }) => {
      test.setTimeout(60_000);
      const town = await feishuTown();
      try {
        const feishu = await ownerInFeishu(request, hubHome, town);
        await page.goto("/");
        await goesTo(page, "新开一件"); // 还没有可接的，说什么都是新的一件
        await say(page, "整理手册");
        await expect(answers(page, "ack: 整理手册")).toBeVisible();
        await goesTo(page, "接着《整理手册》");
        const desk = await browser.newPage();
        await desk.goto(site.hub + "/");
        await goesTo(desk, "接着《整理手册》");
        await say(desk, "再加一节");
        await expect(answers(desk, "ack: 再加一节")).toBeVisible();
        await desk.close();
        feishu.says("写短一点");
        await expect(answers(page, "ack: 写短一点")).toBeVisible({ timeout: 15_000 });
        const all = await talks(request);
        expect(all.map((t) => t.Title)).toEqual(["整理手册"]);
        expect(await said(request, all[0].ID)).toEqual(["整理手册", "再加一节", "写短一点"]);

        await anew(page);
        await capture(page, "anew");
        await say(page, "核对账单");
        await expect(answers(page, "ack: 核对账单")).toBeVisible();
        expect((await talks(request)).map((t) => t.Title).sort()).toEqual(["整理手册", "核对账单"].sort());
        await expect(mine(page, "核对账单").locator("[data-goes-to]")).toHaveText("新开核对账单");
        await expect(mine(page, "写短一点").locator("[data-goes-to]")).toHaveText("归到整理手册");
        await goesTo(page, "接着《核对账单》"); // 只管那一句
        await say(page, "金额再核一遍");
        await expect(answers(page, "ack: 金额再核一遍")).toBeVisible();
        expect(await talks(request)).toHaveLength(2);

        earlier(hubHome, 25 * HOUR);
        await page.reload();
        await expect(page.locator("[data-mine]")).toHaveCount(5);
        await goesTo(page, "新开一件");
        await say(page, "一天以后说的");
        await expect(answers(page, "ack: 一天以后说的")).toBeVisible();
        expect(await talks(request)).toHaveLength(3);
        await capture(page, "a-day-later");
      } finally { town.close(); }
    });
  });

for (const [entry, width] of [["domain", 1440], ["local", 390]])
  test.describe("在跑的时候 " + entry + " " + width, () => {
    test.use({ entry, here: false, viewport: { width, height: 844 } });

    test("在做的那句下面是一张卡，写着做到哪、能停下；做完只留结论，全文点开看，过程到对话里看", async ({ page, request, site }) => {
      const device = await laptop(request, site);
      await page.goto("/");
      await say(page, "整理值班手册");
      const job = await device.turn();
      const doing = page.locator("[data-doing]");
      job.uses("t1", "ls 手册");
      await expect(doing.locator("[data-task-card]")).toContainText("正在运行 ls 手册");
      await expect(doing.locator("[data-trace-cmd]")).toHaveCount(0);
      await expect(count(page, "doing")).toHaveText(tally("正在做", 1));
      await openBar(page);
      await expect(page.locator("[data-doing-card] article")).toContainText("整理值班手册");
      await page.keyboard.press("Escape");
      job.used("t1", "ls 手册", "第一节.md\n第二节.md");
      for (let i = 1; i <= 40; i++) job.writes(`第 ${i} 条已经理好。\n\n`);
      await expect(doing).toContainText("第 40 条已经理好。");
      await expect(doing, "只写最近一句").not.toContainText("第 39 条已经理好。");
      await expect(button(doing, "停下")).toBeInViewport({ ratio: 1 });
      await fits(page);
      await capture(page, "writing");
      job.ends(Array.from({ length: 40 }, (_, i) => `第 ${i + 1} 条已经理好。`).join("\n\n"));
      await expect(doing).toHaveCount(0);
      await expect(answers(page)).toContainText("第 1 条已经理好。");
      await expect(answers(page)).not.toContainText(/ls 手册|第 40 条/);
      // 跑过命令又没登记收尾，手机上那一条留着，清单里写明没交代，而且只列一次。
      if (width === 390) await expect(bar(page)).toHaveText("任务清单 · 1");
      else await expect(bar(page)).toHaveCount(0);
      await capture(page, "answered");
      if (width === 390) {
        await button(page.locator(".hm-mtop"), "任务清单").click();
        await expect(page.locator("[data-task-group=failed] [data-remainder=missing]")).toContainText(/整理值班手册.*没交代/);
        await expect(page.locator("[data-task-group=replied]")).toHaveCount(0);
        await page.keyboard.press("Escape");
      }
      await page.reload();
      await expect(answers(page)).toContainText("第 1 条已经理好。");
      await expect(answers(page)).not.toContainText(/ls 手册|第 40 条/);
      await button(answers(page), "看全文").click();
      await expect(answers(page)).toContainText("第 40 条已经理好。");
      await answers(page).getByRole("button", { name: /^过程 \d+ 秒$/ }).click();
      await expect(page).toHaveURL(/\/c\/thr_/);
      const step = page.locator("[data-trace-cmd]");
      await expect(step).toContainText("ls 手册");
      await step.click();
      await expect(page.locator("[data-shell-card]"), "点开这一步看得到它的输出").toContainText("$ ls 手册\n第一节.md\n第二节.md");
      device.leave();
    });

    test("跑的途中补一句，两句对着同一个回答；说几件事时答得有先后，写清答的是哪句，点一下回到那句", async ({ page, request, site }) => {
      const device = await laptop(request, site);
      await page.goto("/");
      await say(page, "整理值班手册");
      const first = await device.turn();
      await expect(page.locator("[data-doing]")).toBeVisible();
      await anew(page);
      await say(page, "核对发布清单");
      const second = await device.turn();
      await expect(page.locator("[data-doing]")).toHaveCount(2);
      second.ends("清单对完了。");
      await expect(answers(page)).toContainText("清单对完了。");
      await expect(answers(page), "紧挨着的不用再写答的是哪句").not.toContainText("答：");
      first.ends("手册理好了。");
      await expect(answers(page)).toContainText("手册理好了。");
      await expect(answers(page).locator("[data-answers]")).toHaveText("答：整理值班手册");
      await capture(page, "out-of-order");
      await answers(page).locator("[data-answers]").click();
      await expect(mine(page, "整理值班手册")).toBeInViewport();
      await expect(page).toHaveURL("/");

      await say(page, "清单里再加一项备份");
      const third = await device.turn();
      await expect(page.locator("[data-doing]")).toHaveCount(1);
      await say(page, "顺便写上负责人");
      await expect(mine(page)).toContainText("顺便写上负责人");
      await capture(page, "added");
      third.ends("加好了。");
      const next = await device.turn();
      next.ends("都写上了。");
      await expect(answers(page)).toContainText("都写上了。");
      await page.reload();
      await expect(page.locator("[data-mine]")).toHaveCount(4);
      await expect(answers(page)).toContainText("都写上了。");
      device.leave();
    });

    test("断了的一句给接着做和先放着：接着做就回到那件里说「继续」，先放着就不再提；自己停下的写你停下了", async ({ page, request, site }) => {
      const device = await laptop(request, site);
      await page.goto("/");
      for (const words of ["生成压测报表", "整理发布说明"]) {
        if (words !== "生成压测报表") await anew(page);
        await say(page, words);
        await device.turn();
        await settled(page);
      }
      await expect(page.locator("[data-doing]")).toHaveCount(2);
      await device.restart();
      const broken = page.locator("[data-kind=failed]");
      await expect(broken).toHaveCount(2);
      await expect(broken.first()).toContainText("没做完");
      await expect(page.locator("[data-doing]")).toHaveCount(0);
      await fits(page);
      await capture(page, "broken");
      await button(broken.filter({ hasText: "整理发布说明" }), "先放着").click();
      await expect(button(broken.filter({ hasText: "整理发布说明" }), "接着做")).toHaveCount(0);
      expect((await read(request, "progress")).interrupted.map((it) => it.title)).toEqual(["生成压测报表"]);
      await box(page).fill("写了一半的下一句");
      await button(broken.filter({ hasText: "生成压测报表" }), "接着做").click();
      const again = await device.turn();
      await expect(mine(page)).toContainText("继续");
      await expect(place(page)).toHaveText("生成压测报表");
      await expect(box(page), "框里写了一半的不动").toHaveValue("写了一半的下一句");
      await expect(button(broken.filter({ hasText: "生成压测报表" }), "接着做")).toHaveCount(0);
      again.ends("报表做好了。");
      await expect(answers(page)).toContainText("报表做好了。");
      expect((await read(request, "progress")).interrupted ?? []).toEqual([]);

      await box(page).fill("");
      await say(page, "再跑一遍");
      await device.turn();
      await button(page.locator("[data-doing]"), "停下").click();
      await expect(halted(page)).toContainText("你停下了");
      await expect(page.locator("[data-doing]")).toHaveCount(0);
      await capture(page, "stopped");
      device.leave();
    });

    test("翻着以前的二百句，往上接多少页都不跳；这时来了回答也不动，写着有几条新的，点一下就到底", async ({ page, request, site, hubHome }) => {
      test.setTimeout(90_000);
      const device = await laptop(request, site);
      await page.goto("/");
      await say(page, "整理值班手册");
      (await device.turn()).ends("手册理好了。");
      await expect(answers(page)).toContainText("手册理好了。");
      talked(hubHome, 200);
      await page.reload();
      await expect(mine(page)).toContainText("问第 200 件事");
      await expect(mine(page)).toBeInViewport();
      const watch = () => pane(page).evaluate((el) => {
        const top = el.getBoundingClientRect().top;
        const row = [...el.querySelectorAll("[data-line]")].find((it) => it.getBoundingClientRect().bottom > top + 40);
        window.watched = { id: row.dataset.line, top: row.getBoundingClientRect().top, off: 0 };
        const step = () => {
          const now = el.querySelector(`[data-line="${window.watched.id}"]`);
          window.watched.off = Math.max(window.watched.off, now ? Math.abs(now.getBoundingClientRect().top - window.watched.top) : 9999);
          window.watched.next = requestAnimationFrame(step);
        };
        step();
      });
      const moved = () => page.evaluate(() => { cancelAnimationFrame(window.watched.next); return window.watched.off; });
      // 补写的历史按时间排在刚发的手册前面，最后一对问答记在补写当下。
      const history = Array.from({ length: 200 }, (_, i) => `问第 ${i + 1} 件事`);
      const questions = page.locator("[data-mine] [data-user-message]");
      let pages = 0;
      page.on("response", (r) => { if (/\/timeline\?.*before=\w/.test(r.url())) pages++; });
      await pane(page).hover();
      await expect(async () => {
        const top = await pane(page).evaluate((el) => el.scrollTop);
        if (top > 700) await page.mouse.wheel(0, -600);
        else {
          // 停住手，上面接上一页，眼前这一行一帧都不能动。
          await watch();
          await page.waitForTimeout(400);
          expect(await moved()).toBeLessThanOrEqual(1);
          await page.mouse.wheel(0, -600);
        }
        await expect(questions.first()).toHaveText(history[0], { timeout: 100 });
      }).toPass({ timeout: 60_000, intervals: [30] });
      expect(pages).toBeGreaterThan(4);
      await expect(questions).toHaveText([...history.slice(0, -1), "整理值班手册", history.at(-1)]);

      await page.mouse.wheel(0, 900);
      await page.waitForTimeout(300);
      await watch();
      await post(request, "chat/send", { prompt: "电脑上又说了一句", harness: "fake" });
      (await device.turn()).ends("这是新来的回答。");
      const pill = page.getByRole("button", { name: /滚动到最新消息/ });
      await expect(pill).toHaveText("2 条新的");
      expect(await moved(), "正在看的那一行").toBeLessThanOrEqual(1);
      await capture(page, "reading-old");
      await pill.click();
      await expect(answers(page)).toContainText("这是新来的回答。");
      await expect(answers(page)).toBeInViewport();
      await expect(pill).toHaveCount(0);
      device.leave();
    });
  });

for (const [entry, width] of [["local", 1440], ["domain", 390], ["domain", 1440], ["local", 390]])
  test.describe("离开期间 " + entry + " " + width, () => {
    test.use({ entry, viewport: { width, height: 844 } });

    const lastLooked = (home, ago) => within(home, (db) => {
      const { id } = db.prepare("SELECT id FROM messages WHERE sender_type='user' ORDER BY rowid LIMIT 1").get();
      db.prepare("INSERT INTO system_state(key,value) VALUES('timeline-seen',?1) ON CONFLICT(key) DO UPDATE SET value=?1")
        .run(JSON.stringify({ id, at: new Date(Date.now() - ago).toISOString() }));
    });
    /** 交代四件：做完两件，一件等他，一件没做完。 */
    const jobs = async (request) => {
      const say = (prompt) => post(request, "chat/send", { prompt, harness: "fake" });
      for (const prompt of ["整理值班手册", "核对发布清单", "推送发布分支 [FAKE:APPROVAL]"]) await say(prompt);
      // 出错的放在最后：同一个执行器后来又做成一件，就不算有问题了。
      await expect.poll(async () => (await read(request, "progress")).done.length).toBe(2);
      await say("同步账单 [FAKE:503]");
      await expect.poll(async () => { const p = await read(request, "progress"); return [p.done.length, p.owner.length, p.doing.length]; }).toEqual([2, 2, 0]);
    };

    test("离开两小时回来，先看到一行：做完两件、等你两件（其中一件没做完），点开是清单，刷新还在；下面从离开那一刻起往下看", async ({ page, request, hubHome }) => {
      await jobs(request);
      earlier(hubHome, 2 * HOUR + 5 * MINUTE);
      lastLooked(hubHome, 2 * HOUR);
      await page.goto("/");
      const line = page.locator("[data-away]");
      await expect(line).toHaveText("你离开的 2 小时：做完 2 件，等你 2 件，其中 1 件没做完");
      await expect(line).toBeInViewport({ ratio: 1 });
      await fits(page);
      await capture(page, "back");
      await line.getByRole("button").click();
      await expect(line.locator("[data-away-item]")).toHaveText([/推送发布分支/, /同步账单/, /整理值班手册|核对发布清单/, /整理值班手册|核对发布清单/]);
      expect(await line.locator("[data-away-item]").evaluateAll((all) => all.map((el) => el.dataset.awayItem))).toEqual(["owner", "failed", "done", "done"]);
      await capture(page, "list");
      // 分隔线在他离开前说的那几句后面、结果前面。
      const order = await page.locator("[data-line]").evaluateAll((all) => all.map((el) => (el.dataset.line === "away" ? "away" : el.dataset.doing ? "doing" : el.dataset.mine ? "said" : "answer")));
      expect(new Set(order.slice(0, order.indexOf("away")))).toEqual(new Set(["said", "doing"]));
      expect(order.slice(order.indexOf("away") + 1)).toContain("answer");
      await page.reload();
      await expect(line, "看过了也还是这一段，换设备、刷新都一样").toHaveText("你离开的 2 小时：做完 2 件，等你 2 件，其中 1 件没做完");
      await line.getByRole("button").click();
      await line.locator("[data-away-item=failed] a").click();
      await expect(page).toHaveURL(/\/c\/thr_/);
      await expect(page.locator("[data-user-message]")).toContainText("同步账单");
    });

    test("上面那条提醒晚到，离开那一行也不会被它盖住", async ({ page, request, hubHome }) => {
      for (let i = 1; i <= 6; i++) await post(request, "chat/send", { prompt: "整理第 " + i + " 份资料", harness: "fake" });
      await expect.poll(async () => (await read(request, "timeline?limit=60")).rows.filter((r) => r.kind === "answer").length).toBe(6);
      await post(request, "chat/send", { prompt: "同步账单 [FAKE:503]", harness: "fake" });
      await expect.poll(async () => (await read(request, "progress")).owner.length).toBe(1);
      earlier(hubHome, 2 * HOUR + 5 * MINUTE);
      lastLooked(hubHome, 2 * HOUR);
      await page.route(/\/api\/v1\/nodes$/, async (r) => {
        await new Promise((ok) => setTimeout(ok, 1500));
        await r.continue();
      });
      await page.goto("/");
      const top = (at) => page.locator(at).first().evaluate((el) => Math.round(el.getBoundingClientRect().top));
      await expect(page.locator("[data-away]")).toBeInViewport({ ratio: 1 });
      await expect(page.locator(".hm-banner"), "设备的消息到了才有").toHaveCount(0);
      await expect(page.locator(".hm-banner")).toBeVisible();
      await page.waitForTimeout(600);
      expect(await top("[data-away]")).toBeGreaterThanOrEqual(await page.locator(".hm-banner").evaluate((el) => Math.round(el.getBoundingClientRect().bottom)));
    });

    for (const [where, tall] of [["", 640], ["，那一行下面没几句、已经在最下面", 1200]])
    test("停在那一行以后，上面才冒出一条提示、长出一截，那一行还露全" + where, async ({ page, request, hubHome }) => {
      await page.setViewportSize({ width, height: tall });
      await jobs(request);
      earlier(hubHome, 2 * HOUR + 5 * MINUTE);
      lastLooked(hubHome, 2 * HOUR);
      let go;
      const held = new Promise((r) => (go = r));
      await page.route(/\/api\/v1\/(nodes|threads\/thr_\w+)$/, async (route) => { await held; await route.continue(); });
      await page.goto("/");
      const line = page.locator("[data-away]"), notice = page.locator("[data-trouble]");
      const down = () => line.evaluate((el) => {
        const pane = el.closest("[data-timeline]");
        return Math.round(el.getBoundingClientRect().top - pane.getBoundingClientRect().top - (parseFloat(getComputedStyle(pane).scrollPaddingTop) || 0));
      });
      await expect(line).toBeInViewport({ ratio: 1 });
      await expect(notice).toHaveCount(0);
      const was = await down(), rest = () => pane(page).evaluate((el) => el.scrollHeight - el.scrollTop - el.clientHeight);
      if (where) expect(await rest(), "停在最下面").toBeLessThanOrEqual(2);
      else expect(await rest(), "下面还有").toBeGreaterThan(2);
      go();
      await expect(notice).toBeVisible();
      await expect(page.locator("[data-doing] [data-approval-card]")).toContainText("git push origin main");
      await page.waitForTimeout(300);
      await expect(line, "提示不盖住它").toBeInViewport({ ratio: 1 });
      // 已经在最下面的，跟着新来的往下走，走到那一行顶在上沿为止。
      if (where) expect((await rest()) <= 2 || Math.abs((await down()) - 20) <= 2, "跟着最新的，那一行不出去").toBe(true);
      else expect(Math.abs((await down()) - was), "还在离上沿那么远的地方").toBeLessThanOrEqual(2);
      await capture(page, "pushed");
      // 他自己动了，就由他。
      await pane(page).hover();
      await page.mouse.wheel(0, 5000);
      await expect.poll(() => pane(page).evaluate((el) => el.scrollHeight - el.scrollTop - el.clientHeight)).toBeLessThanOrEqual(2);
    });

    test("他自己翻过以后，上面才冒出一条提示：正读的那一行在屏幕上不动", async ({ page, request, hubHome }) => {
      for (let i = 1; i <= 10; i++) await post(request, "chat/send", { prompt: `整理第 ${i} 份资料`, harness: "fake" });
      await post(request, "chat/send", { prompt: "同步账单 [FAKE:503]", harness: "fake" });
      await expect.poll(async () => { const p = await read(request, "progress"); return [p.done.length, p.owner.length]; }).toEqual([10, 1]);
      earlier(hubHome, 2 * HOUR + 5 * MINUTE);
      lastLooked(hubHome, 2 * HOUR);
      let go;
      const held = new Promise((r) => (go = r));
      await page.route(/\/api\/v1\/nodes$/, async (route) => { await held; await route.continue(); });
      await page.goto("/");
      const notice = page.locator("[data-trouble]");
      await expect(page.locator("[data-away]")).toBeInViewport({ ratio: 1 });
      const from = await pane(page).evaluate((el) => el.scrollTop);
      await pane(page).hover();
      await page.mouse.wheel(0, -200);
      await expect.poll(() => pane(page).evaluate((el) => el.scrollTop)).toBeLessThan(from - 100);
      await page.waitForTimeout(300);
      /** 眼前露全的那几句，各在屏幕上哪儿。 */
      const reads = () => pane(page).evaluate((el) => {
        const { top, bottom } = el.getBoundingClientRect();
        return [...el.querySelectorAll("[data-line]")].map((it) => [it.dataset.line, it.getBoundingClientRect()]).filter(([, at]) => at.top >= top && at.bottom <= bottom).map(([id, at]) => [id, Math.round(at.top)]);
      });
      const was = await reads();
      await expect(notice).toHaveCount(0);
      go();
      await expect(notice).toBeVisible();
      await page.waitForTimeout(300);
      const now = new Map(await reads()), kept = was.filter(([id]) => now.has(id));
      expect(kept.length, "还是那几句").toBeGreaterThanOrEqual(2);
      for (const [id, top] of kept) expect(Math.abs(now.get(id) - top), "在屏幕上没挪").toBeLessThanOrEqual(2);
      await capture(page, "reading");
    });

    test("等你几件，那一行和清单是同一个数，办完一件一起少，都办完了就写都处理了", async ({ page, request, hubHome }) => {
      await jobs(request);
      earlier(hubHome, 2 * HOUR + 5 * MINUTE);
      lastLooked(hubHome, 2 * HOUR);
      await page.goto("/");
      const line = page.locator("[data-away]"), listed = page.locator("[data-owner-card] [data-progress-card]");
      const both = async (words, n) => {
        await expect(line).toHaveText("你离开的 2 小时：做完 2 件，" + words);
        await expect(count(page, "owner")).toHaveText(n ? tally("等你", n) : []);
      };
      await both("等你 2 件，其中 1 件没做完", 2);
      // 看到最下面，这一段就记下了；没看到以前，离开的时间还在往后算。
      const bottom = await pane(page).evaluate((el) => {
        el.scrollTo(0, el.scrollHeight);
        // 滚动已经发生，浏览器下一帧才通知 scroll。此时若刚好收起菜单，
        // 触发和首屏重排相同的定位逻辑，也不能把人拉回离开时那一行。
        el.dispatchEvent(new Event("toggle"));
        return el.scrollHeight - el.scrollTop - el.clientHeight;
      });
      expect(bottom, "在 scroll 事件到达前重排，仍留在最下方").toBeLessThanOrEqual(2);
      await expect.poll(() => pane(page).evaluate(el => el.scrollHeight - el.scrollTop - el.clientHeight)).toBeLessThanOrEqual(2);
      await expect.poll(async () => Date.now() - Date.parse((await read(request, "timeline?limit=1")).seen.at)).toBeLessThan(MINUTE);
      await openBar(page);
      await expect(listed).toHaveCount(2);
      const broken = listed.filter({ hasText: "同步账单" });
      await expect(broken).toContainText("没做完");
      await expect(broken.locator("[data-choices] button")).toHaveText(["接着做", "先放着"]);
      await capture(page, "one-card");
      await button(broken, "先放着").click();
      await both("等你 1 件", 1);
      await button(listed.filter({ hasText: "git push origin main" }), "批准").click();
      await both("等你的都处理了", 0);
      await page.reload();
      await both("等你的都处理了", 0);
      await line.getByRole("button").click();
      await expect(line.locator("[data-away-item]"), "清单里只剩做完的").toHaveText([/整理值班手册|核对发布清单/, /整理值班手册|核对发布清单/]);
    });

    test("只离开十分钟，不写那一行", async ({ page, request, hubHome }) => {
      await jobs(request);
      earlier(hubHome, 15 * MINUTE);
      lastLooked(hubHome, 10 * MINUTE);
      await page.goto("/");
      await expect(page.locator("[data-mine]")).toHaveCount(4);
      await expect(page.locator("[data-away]")).toHaveCount(0);
    });

    test("等他批准的在那句话下面点开就能办，办完接着做；清单里写着等你几件、正在做几件", async ({ page, request }) => {
      await page.goto("/");
      await say(page, "推送发布分支 [FAKE:APPROVAL]");
      await expect(page.locator("[data-doing] [data-approval-card]")).toContainText("git push origin main");
      await expect(button(page.locator("[data-doing]"), "批准")).toBeEnabled();
      await expect(count(page, "owner")).toHaveText(tally("等你", 1));
      await openBar(page);
      const row = page.locator("[data-owner-card] [data-approval-row]");
      await expect(row).toContainText("git push origin main");
      await capture(page, "asking");
      await expect(button(row, "批准")).toBeEnabled();
      await button(row, "批准").click();
      await expect(answers(page)).toContainText("ack: 推送发布分支");
      await expect(page.locator("[data-owner-card]").getByRole("status")).toContainText("已批准「推送发布分支");
      await expect(bar(page), "都办完了，那一行自己收起来").toHaveCount(0, { timeout: 10_000 });
    });

    test("放错了地方的一句，在首页点「换」就挪过去，人不离开首页，新的那条里重新答", async ({ page, request }) => {
      const service = await decider({ "把日期补全": ["say", "整理值班手册"] });
      try {
        await page.goto("/");
        await say(page, "核对发布清单");
        await expect(answers(page, "ack: 核对发布清单")).toBeVisible();
        await anew(page);
        await say(page, "整理值班手册");
        await expect(answers(page, "ack: 整理值班手册")).toBeVisible();
        await useDecider(request, service);
        await page.reload();
        await goesTo(page, "自动归类");
        await say(page, "把日期补全");
        await expect(answers(page, "ack: 把日期补全")).toBeVisible();
        await expect(place(page)).toHaveText("整理值班手册");
        await button(mine(page), "换").click();
        const menu = page.getByRole("dialog", { name: "这句话该去哪儿" });
        await expect(menu).toHaveCSS("opacity", "1");
        await capture(page, "moving");
        await menu.getByRole("button", { name: /核对发布清单/ }).click();
        await expect(place(page)).toHaveText("核对发布清单");
        await expect(page).toHaveURL("/");
        await expect(page.locator("[data-mine]").filter({ hasText: "把日期补全" })).toHaveCount(1);
        await expect(answers(page, "ack: 把日期补全")).toBeVisible();
        const [, right] = [null, await place(page).getAttribute("href")];
        await expect.poll(async () => (await said(request, right.match(/thr_\w+/)[0])).at(-1)).toBe("把日期补全");
      } finally { service.close(); }
    });

    test("排着的一句能撤回，原文回到输入框；已发的能改了重发", async ({ page }) => {
      await page.goto("/");
      await say(page, "推送发布分支 [FAKE:APPROVAL]");
      await expect(page.locator("[data-doing] [data-approval-card]")).toBeVisible();
      await say(page, "顺便写个说明");
      await expect(mine(page)).toHaveAttribute("data-state", "queued");
      await capture(page, "queued");
      await button(mine(page, "顺便写个说明"), "撤回").click();
      await expect(page.locator("[data-mine]")).toHaveCount(1);
      await expect(page.locator("main [data-user-message]")).toHaveCount(1);
      await expect(box(page), "撤回的字回到框里，和对话页一样").toHaveValue("顺便写个说明");
      await box(page).fill("");
      await page.reload();
      await expect(page.locator("[data-mine] [data-user-message]")).toHaveText(["推送发布分支 [FAKE:APPROVAL]"]);
      await reach(page, mine(page), button(mine(page), "改了重发"));
      await expect(box(page)).toHaveValue("推送发布分支 [FAKE:APPROVAL]");
    });

    test("新来的淡进来，已经在的不动；设了减弱动效就直接在那儿", async ({ page, request }) => {
      for (const reduced of [false, true]) {
        await page.emulateMedia({ reducedMotion: reduced ? "reduce" : "no-preference" });
        await page.goto("/");
        await expect(pane(page)).toBeVisible();
        await page.waitForTimeout(500);
        await page.evaluate(() => {
          window.frames = [];
          const step = () => {
            for (const el of document.querySelectorAll("[data-line]")) window.frames.push([el.dataset.line, Math.min(...[el, ...el.querySelectorAll(".companion-msg")].map((it) => Number(getComputedStyle(it).opacity)))]);
            requestAnimationFrame(step);
          };
          step();
        });
        const before = await page.locator("[data-line]").evaluateAll((all) => all.map((el) => el.dataset.line));
        await post(request, "chat/send", { prompt: "电脑上说的一句", harness: "fake" });
        await expect(rows(page)).toHaveCount(reduced ? 4 : 2);
        await page.waitForTimeout(600);
        const faint = await page.evaluate(() => [...new Set(window.frames.filter(([, o]) => o < 0.99).map(([id]) => id))]);
        if (reduced) expect(faint).toEqual([]);
        else {
          expect(faint.length).toBeGreaterThan(0);
          expect(faint.filter((id) => before.includes(id)), "原来就在的一帧都不闪").toEqual([]);
        }
        expect(await page.locator("[data-line]").evaluateAll((all) => all.map((el) => getComputedStyle(el).opacity))).toEqual(Array(reduced ? 4 : 2).fill("1"));
      }
    });

    test("到点的提醒和办好的事也在线上；飞书出了问题顶上写一行，点了去渠道页", async ({ page, request }) => {
      await page.goto("/");
      await say(page, asks("提醒我 1 秒后喝水", "schedule", { what: "remind", seconds: 1, then: "喝水", name: "喝水" }));
      await expect(page.locator("[data-owner-receipt]")).toContainText("提醒你「喝水」");
      await expect(page.locator("[data-alex-news]")).toContainText("喝水", { timeout: 25_000 });
      await capture(page, "news");
      await expect(page.locator("[data-trouble]")).toHaveCount(0);
      await page.route("**/api/v1/channels/feishu/status", async (r) => {
        const json = await (await r.fetch()).json();
        await r.fulfill({ json: { ...json, configured: true, running: false, last_error: "连不上开放平台" } });
      });
      await page.reload();
      await expect(page.locator("[data-trouble]")).toContainText("飞书没连上：连不上开放平台");
      await fits(page);
      await capture(page, "trouble");
      await page.locator("[data-trouble]").click();
      await expect(page).toHaveURL("/channels");
    });
  });
