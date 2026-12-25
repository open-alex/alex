import { DatabaseSync } from "node:sqlite";
import { join } from "node:path";
import { decider, useDecider } from "./decider.js";
import { connect, pair } from "./device.js";
import { test, expect, capture } from "./fixture.js";
import { feishuTown, ownerInFeishu } from "./feishu-town.js";
import { anew, answers, bar, count, enter, mine, openBar, place, settled } from "./home.js";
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
const within = (home, work) => {
  const db = new DatabaseSync(join(home, "alex.db"));
  try {
    db.exec("PRAGMA busy_timeout=5000");
    return work(db);
  } finally { db.close(); }
};
/** 他说过的话都往前挪这么久。先后不变。 */
const earlier = (home, ms) => within(home, (db) => {
  for (const { id, at } of db.prepare("SELECT id, created_at AS at FROM messages WHERE sender_type='user'").all())
    db.prepare("UPDATE messages SET created_at=? WHERE id=?").run(new Date(Date.parse(at) - ms).toISOString(), id);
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
        const toggle = page.locator("[data-auto-route-toggle]");
        await expect(toggle, "还没有可接的，说什么都是新的一件").toHaveCount(0);
        await say(page, "整理手册");
        await expect(answers(page, "ack: 整理手册")).toBeVisible();
        await expect(toggle).toHaveText("接着《整理手册》");
        const desk = await browser.newPage();
        await desk.goto(site.hub + "/");
        await expect(desk.locator("[data-auto-route-toggle]")).toHaveText("接着《整理手册》");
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
        await expect(toggle, "只管那一句").toHaveText("接着《核对账单》");
        await say(page, "金额再核一遍");
        await expect(answers(page, "ack: 金额再核一遍")).toBeVisible();
        expect(await talks(request)).toHaveLength(2);

        earlier(hubHome, 25 * HOUR);
        await page.reload();
        await expect(page.locator("[data-mine]")).toHaveCount(5);
        await expect(toggle).toHaveCount(0);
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

    /** 一台由用例说了算的设备。 */
    const laptop = async (request, site) => {
      const token = await pair(request, "laptop");
      let at;
      const answers = { "hub.interrupt_turn": () => { device.report(at, "session.error", { error_class: "protocol_error", message: "interrupted" }); return {}; } };
      let device = await connect(site.hub, "laptop", token, { answers });
      const turn = async () => {
        const it = (at = await device.turn());
        device.report(it, "session.started", {});
        return {
          uses: (id, target) => device.report(it, "tool.started", { id, kind: "command", tool: "shell", target, status: "running" }),
          used: (id, target) => device.report(it, "tool.completed", { id, kind: "command", tool: "shell", target, status: "ok" }),
          writes: (text) => device.report(it, "assistant.delta", { text }),
          ends: (text) => { device.report(it, "assistant.message", { text }); device.report(it, "session.completed", {}); },
        };
      };
      return {
        turn,
        leave: () => device.leave(),
        /** 设备重启，回来时手上什么都没有。 */
        restart: async () => { device.leave(); device = await connect(site.hub, "laptop", token, { seq: device.seq(), answers }); },
      };
    };

    test("在做的那句下面看得到正在干什么，写出来的字一直在眼前，做完就换成回答；过程能收能开", async ({ page, request, site }) => {
      const device = await laptop(request, site);
      await page.goto("/");
      await say(page, "整理值班手册");
      const job = await device.turn();
      const doing = page.locator("[data-doing]");
      job.uses("t1", "ls 手册");
      await expect(doing).toContainText("正在执行 1 条命令");
      await expect(count(page, "doing")).toHaveText("正在做 1");
      await expect(bar(page)).toContainText("整理值班手册");
      job.used("t1", "ls 手册");
      for (let i = 1; i <= 40; i++) job.writes(`第 ${i} 条已经理好。\n\n`);
      await expect(doing).toContainText("第 40 条已经理好。");
      await expect(doing.getByText("第 40 条已经理好。")).toBeInViewport();
      await expect(button(doing, "停下")).toBeInViewport({ ratio: 1 });
      await fits(page);
      await capture(page, "writing");
      await button(doing, "收起过程").click();
      await expect(doing).not.toContainText("第 40 条已经理好。");
      await button(doing, "过程").click();
      await expect(doing).toContainText("第 40 条已经理好。");
      job.ends(Array.from({ length: 40 }, (_, i) => `第 ${i + 1} 条已经理好。`).join("\n\n"));
      await expect(doing).toHaveCount(0);
      await expect(answers(page).getByText("第 40 条已经理好。"), "看着它写完的，不收起来").toBeInViewport();
      await expect(bar(page)).toHaveCount(0);
      await capture(page, "answered");
      await page.reload();
      await expect(answers(page)).toContainText("第 1 条已经理好。");
      await expect(answers(page)).not.toContainText(/ls 手册|第 40 条/);
      await button(answers(page), "看全文").click();
      await expect(answers(page)).toContainText("第 40 条已经理好。");
      await answers(page).getByText(/执行了 1 条命令|执行了 1 次操作/).click();
      await expect(answers(page)).toContainText("ls 手册");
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
      await expect(answers(page).locator("[data-answers]")).toHaveText("答：「整理值班手册」");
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

    test("断了的一句给接着做和收起：接着做就回到那件里说「继续」，收起后不再提；自己停下的写你停下了", async ({ page, request, site }) => {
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
      await button(broken.filter({ hasText: "整理发布说明" }), "收起").click();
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
      await expect(mine(page)).toContainText("你停下了");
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
      // 二百句问答，每句长短不一。先后按写进去的次序。
      within(hubHome, (db) => {
        const one = db.prepare("SELECT * FROM messages WHERE sender_type='user' ORDER BY rowid LIMIT 1").get();
        const from = Date.now() - 200 * 10 * MINUTE;
        const names = Object.keys(one);
        const add = db.prepare(`INSERT INTO messages(${names}) VALUES(${names.map(() => "?")})`);
        db.exec("BEGIN");
        for (let i = 1; i <= 200; i++)
          for (const mineToo of [true, false])
            add.run(...Object.values({ ...one, id: `msg_old_${i}_${mineToo ? "a" : "b"}`, external_msg_id: "", sender_type: mineToo ? "user" : "assistant", sender_id: mineToo ? "web" : "fake",
              direction: mineToo ? "inbound" : "outbound", content: mineToo ? `问第 ${i} 件事` : `第 ${i} 件的结果。` + "核对过了，和写的一致。".repeat(i % 7), created_at: new Date(from + i * 10 * MINUTE).toISOString() }));
        db.exec("COMMIT");
      });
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
      // 一直往上翻到第一句，中间要接好几页。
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
        await expect(page.locator("[data-mine] [data-user-message]").first()).toHaveText("整理值班手册", { timeout: 100 });
      }).toPass({ timeout: 60_000, intervals: [30] });
      expect(pages).toBeGreaterThan(4);
      await expect(page.locator("[data-mine]")).toHaveCount(201);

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

for (const [entry, width] of [["local", 1440], ["domain", 390]])
  test.describe("离开期间 " + entry + " " + width, () => {
    test.use({ entry, viewport: { width, height: 844 } });

    const lastLooked = (home, ago) => within(home, (db) => {
      const { id } = db.prepare("SELECT id FROM messages WHERE sender_type='user' ORDER BY rowid LIMIT 1").get();
      db.prepare("INSERT INTO system_state(key,value) VALUES('timeline-seen',?1) ON CONFLICT(key) DO UPDATE SET value=?1")
        .run(JSON.stringify({ id, at: new Date(Date.now() - ago).toISOString() }));
    });
    /** 交代四件：做完两件，一件等他，一件没做完。 */
    const jobs = async (request) => {
      for (const prompt of ["整理值班手册", "核对发布清单", "推送发布分支 [FAKE:APPROVAL]", "同步账单 [FAKE:503]"]) await post(request, "chat/send", { prompt, harness: "fake" });
      await expect.poll(async () => { const p = await read(request, "progress"); return [p.done.length, p.owner.length, p.doing.length]; }).toEqual([2, 2, 0]);
    };

    test("离开两小时回来，先看到一行：做完两件、没做完一件、等你一件，点开是清单，刷新还在；下面从离开那一刻起往下看", async ({ page, request, hubHome }) => {
      await jobs(request);
      earlier(hubHome, 2 * HOUR + 5 * MINUTE);
      lastLooked(hubHome, 2 * HOUR);
      await page.goto("/");
      const line = page.locator("[data-away]");
      await expect(line).toHaveText("你离开的 2 小时：做完 2 件，没做完 1 件，等你 1 件");
      await expect(line).toBeInViewport({ ratio: 1 });
      await fits(page);
      await capture(page, "back");
      await line.getByRole("button").click();
      await expect(line.locator("[data-away-item]")).toHaveText([/推送发布分支/, /同步账单/, /整理值班手册|核对发布清单/, /整理值班手册|核对发布清单/]);
      expect(await line.locator("[data-away-item]").evaluateAll((all) => all.map((el) => el.dataset.awayItem))).toEqual(["owner", "failed", "done", "done"]);
      await capture(page, "list");
      // 分隔线在他离开前说的那几句后面、结果前面。
      const order = await page.locator("[data-line]").evaluateAll((all) => all.map((el) => (el.dataset.line === "away" ? "away" : el.querySelector("[data-doing]") ? "doing" : el.querySelector("[data-mine]") ? "said" : "answer")));
      expect(new Set(order.slice(0, order.indexOf("away")))).toEqual(new Set(["said", "doing"]));
      expect(order.slice(order.indexOf("away") + 1)).toContain("answer");
      await page.reload();
      await expect(line, "看过了也还是这一段，换设备、刷新都一样").toHaveText("你离开的 2 小时：做完 2 件，没做完 1 件，等你 1 件");
      await line.getByRole("button").click();
      await line.locator("[data-away-item=failed] a").click();
      await expect(page).toHaveURL(/\/c\/thr_/);
      await expect(page.locator("[data-user-message]")).toContainText("同步账单");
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
      const waits = page.locator("[data-asks]");
      await expect(waits).toHaveText("等你批准，点开看");
      await expect(bar(page)).toContainText("等你 1");
      await expect(page.locator("[data-work-panel]")).toHaveCount(0);
      await waits.click();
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
        await expect(page.locator("[data-auto-route-toggle]")).toHaveText("自动接上");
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

    test("排着的一句能删，没发出去的能重发；改了重发是放回输入框", async ({ page, request }) => {
      await page.goto("/");
      await say(page, "推送发布分支 [FAKE:APPROVAL]");
      await expect(page.locator("[data-asks]")).toBeVisible();
      await say(page, "顺便写个说明");
      await expect(mine(page)).toHaveAttribute("data-state", "queued");
      await capture(page, "queued");
      await button(mine(page), "删除").click();
      await expect(page.locator("[data-mine]")).toHaveCount(1);
      await expect(page.locator("main [data-user-message]")).toHaveCount(1);
      await expect(box(page), "删掉的字回到框里，和对话页一样").toHaveValue("顺便写个说明");
      await box(page).fill("");
      if (width === 1440) {
        await mine(page).hover();
        await button(mine(page), "改了重发").click();
        await expect(box(page)).toHaveValue("推送发布分支 [FAKE:APPROVAL]");
      }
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
            for (const el of document.querySelectorAll("[data-line]")) window.frames.push([el.dataset.line, Number(getComputedStyle(el).opacity)]);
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
