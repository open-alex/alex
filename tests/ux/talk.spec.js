import { asking } from "./asking.js";
import { laptop } from "./device.js";
import { test, expect, capture } from "./fixture.js";
import { more, reach, talked, unfold, within } from "./home.js";
import { execFileSync } from "node:child_process";
import { mkdir, writeFile } from "node:fs/promises";
import { join } from "node:path";

// 点开的一条对话：和首页是同一套气泡、步骤和输入框，再加上它自己才有的标题、改动和提示。
const headers = { "X-Alex-Web": "1" };
const box = (page) => page.locator("main .composer-editor [role=textbox]:visible");
const button = (root, name) => root.getByRole("button", { name, exact: true });
const pane = (page) => page.locator("[data-talk]");
const doing = (page) => page.locator("[data-live-activity]");
const card = (page) => page.locator("[data-approval-card]");
const said = (page, text) => page.locator(".companion-vrow").filter({ has: page.locator("[data-user-message]").filter({ hasText: text }) }).last();
const gap = (page) => pane(page).evaluate((el) => Math.round(el.scrollHeight - el.scrollTop - el.clientHeight));
/** 停在最新一行。机器忙的时候输入框可能还在摊开，等它停住了再看；没跟上的，等多久都差着一截。 */
const rests = (page, why) => expect.poll(() => gap(page), { message: why, timeout: 3000 }).toBeLessThanOrEqual(2);
const lines = (n, from = 1) => Array.from({ length: n }, (_, i) => `第 ${i + from} 条已经理好。`);
const post = async (request, path, data) => {
  const res = await request.post("/api/v1/" + path, { headers, data });
  expect(res.ok(), await res.text()).toBeTruthy();
  return res.json();
};
async function say(page, text) {
  await box(page).fill(text);
  await button(page, "发送消息").click();
  await expect(box(page)).toHaveValue("");
}
const runs = (command) => "工具请求 " + Buffer.from(JSON.stringify({ tool_name: "Bash", input: { command, description: "跑一下" } })).toString("base64");
const steps = (...all) => "几步一起 " + Buffer.from(JSON.stringify(all)).toString("base64");

for (const [entry, width] of [["domain", 1440], ["local", 1440], ["domain", 390], ["local", 390]])
  test.describe(entry + " " + width, () => {
    test.use({ entry, here: false, viewport: { width, height: 844 }, hasTouch: width === 390 });

    test("答完了，输入框一摊一收，接着说一句又断了，都停在最新一行", async ({ page, request, site }) => {
      const device = await laptop(request, site);
      const { thread_id } = await post(request, "chat/send", { prompt: "写一份流程说明", harness: "fake" });
      (await device.turn()).ends(lines(30).join("\n\n"));
      await page.goto("/c/" + thread_id);
      await expect(page.getByText("第 30 条已经理好。")).toBeVisible();
      for (let i = 1; i <= 4; i++) {
        await unfold(page);
        await page.waitForTimeout(350);
        await rests(page, `第 ${i} 次摊开`);
        await box(page).blur();
        await page.waitForTimeout(350);
        await rests(page, `第 ${i} 次收起`);
      }
      for (let i = 1; i <= 3; i++) {
        await say(page, `接着写第 ${i} 份`);
        const job = await device.turn();
        // 看到它写了字再断开，这一轮才一定已经开始了。
        job.writes(`第 ${i} 份写到一半。`);
        await expect(page.locator("[data-talk]").getByText(`第 ${i} 份写到一半。`)).toBeVisible();
        await device.restart();
        await expect(page.locator("[data-orphan-banner]")).toBeVisible();
        await page.waitForTimeout(400);
        await rests(page, `第 ${i} 份断了，那张卡片露全`);
        await button(page.locator("[data-orphan-banner]"), "继续").click();
        (await device.turn()).ends(`第 ${i} 份写好了。`);
        await expect(page.getByText(`第 ${i} 份写好了。`)).toBeVisible();
        await page.waitForTimeout(300);
        await rests(page, `第 ${i} 份写好以后`);
      }
      device.leave();
    });

    test("回音比对话里的字晚到，他说的那句也只有一份", async ({ page, request, site }) => {
      const device = await laptop(request, site);
      const { thread_id } = await post(request, "chat/send", { prompt: "先说一句", harness: "fake" });
      (await device.turn()).ends("记下了。");
      await page.goto("/c/" + thread_id);
      await expect(page.getByText("记下了。")).toBeVisible();
      await page.route("**/api/v1/chat/send", async (route) => {
        const res = await route.fetch();
        await new Promise((r) => setTimeout(r, 1200));
        await route.fulfill({ response: res });
      });
      await page.evaluate(() => {
        window.twice = 0;
        const look = () => {
          if ([...document.querySelectorAll("[data-user-message]")].filter((el) => el.textContent.includes("第二句话")).length > 1) window.twice++;
          requestAnimationFrame(look);
        };
        look();
      });
      await box(page).fill("第二句话");
      await button(page, "发送消息").click();
      (await device.turn()).ends("第二句也记下了。");
      await expect(page.getByText("第二句也记下了。")).toBeVisible();
      await page.waitForTimeout(1500);
      expect(await page.evaluate(() => window.twice), "有多少帧是两份").toBe(0);
      await expect(said(page, "第二句话")).toHaveCount(1);
      device.leave();
    });

    test("写到一半画出图来、输入框摊开又收起，都停在最新一行；往上翻了就不拉回来，点一下回到最新", async ({ page, request, site }) => {
      const device = await laptop(request, site);
      const { thread_id } = await post(request, "chat/send", { prompt: "写一份流程说明", harness: "fake" });
      const job = await device.turn();
      await page.goto("/c/" + thread_id);
      for (const line of lines(40)) job.writes(line + "\n\n");
      await expect(doing(page)).toContainText("第 40 条已经理好。");
      await expect.poll(() => gap(page)).toBeLessThanOrEqual(2);
      job.writes("```mermaid\nflowchart TD\n  A[写] --> B[画]\n  B --> C[看]\n  C --> D[改]\n```\n\n");
      const picture = doing(page).locator("[data-diagram] figure img");
      await expect(picture).toBeVisible({ timeout: 20_000 });
      await page.waitForTimeout(400);
      expect(await gap(page), "图画出来以后").toBeLessThanOrEqual(2);
      job.writes("第 41 条已经理好。\n\n");
      await expect(doing(page).getByText("第 41 条已经理好。")).toBeInViewport({ ratio: 1 });
      // 手机上写的时候底栏收走，只量输入框自己。
      const tall = () => page.locator(".companion-composer-dock .composer").evaluate((el) => el.offsetHeight);
      const before = await tall();
      await unfold(page);
      if (width === 390) await expect.poll(tall, "手机上点一下就摊开").toBeGreaterThan(before);
      await page.waitForTimeout(400);
      expect(await gap(page), "摊开以后").toBeLessThanOrEqual(2);
      await box(page).blur();
      await expect.poll(tall).toBe(before);
      await page.waitForTimeout(400);
      expect(await gap(page), "收起以后").toBeLessThanOrEqual(2);
      await capture(page, "at-the-end");

      await pane(page).hover();
      await page.mouse.wheel(0, -500);
      const down = page.getByRole("button", { name: "滚动到最新消息" });
      await expect(down).toBeVisible();
      await page.waitForTimeout(300);
      const top = await pane(page).evaluate((el) => el.scrollTop);
      for (const line of lines(5, 42)) job.writes(line + "\n\n");
      await expect(doing(page)).toContainText("第 46 条已经理好。");
      await page.waitForTimeout(300);
      expect(await pane(page).evaluate((el) => el.scrollTop), "正在看的地方不动").toBe(top);
      await down.click();
      await expect(doing(page).getByText("第 46 条已经理好。")).toBeInViewport({ ratio: 1 });
      await expect(down).toHaveCount(0);
      device.leave();
    });

    test("正在跑的那一行写着哪条命令、多久了，旁边就能停下；停下以后写过的还在，那句能改了重发", async ({ page, request, site }) => {
      const device = await laptop(request, site);
      const { thread_id } = await post(request, "chat/send", { prompt: "整理值班手册", harness: "fake" });
      const job = await device.turn();
      await page.goto("/c/" + thread_id);
      job.writes("先看看有什么。");
      job.uses("t1", "ls 手册");
      await expect(doing(page).locator("[data-trace-cmd]"), "正在跑的直接看得到").toContainText("正在运行 ls 手册");
      await expect(doing(page).locator(".hm-clock")).toHaveText(/^\d+:\d\d$/);
      await expect(doing(page).locator("[data-live-activity-header]"), "上面写着了，最下面不再写一遍").toHaveText("");
      await doing(page).locator("[data-f=proc]").click();
      await expect(doing(page).locator("[data-live-activity-header]"), "过程收起来了，就写在最下面").toHaveText("正在运行 ls 手册");
      await doing(page).locator("[data-f=proc]").click();
      await capture(page, "running");
      await button(doing(page), "停下").click();
      await expect(doing(page)).toHaveCount(0);
      await expect(button(page, "停止执行")).toHaveCount(0);
      await expect(page.locator("[data-system-notice]")).toHaveText("已停止。");
      await expect(page.locator("[data-turn-answer], [data-turn-progress]").first()).toContainText("先看看有什么。");
      const mine = said(page, "整理值班手册");
      await reach(page, mine, button(mine, "改了重发"));
      await expect(page.getByLabel("改这句话"), "就在原处改").toHaveValue("整理值班手册");
      await expect(box(page).last(), "输入框不动").toHaveValue("");
      await capture(page, "stopped");
      device.leave();
    });

    test("说过的一句在原处改了重发：它和后面的都换掉，取消就什么都不变", async ({ page, request, site }) => {
      test.slow(); // 前后五轮
      const device = await laptop(request, site);
      const answers = async (text) => (await device.turn()).ends("ack: " + text);
      const { thread_id } = await post(request, "chat/send", { prompt: "端口用 8080", harness: "fake" });
      await answers("端口用 8080");
      await page.goto("/c/" + thread_id);
      await expect(page.getByText("ack: 端口用 8080")).toBeVisible();
      for (const text of ["域名用红狐", "再加上蓝鲸"]) {
        await say(page, text);
        await answers(text);
        await expect(page.getByText("ack: " + text)).toBeVisible();
      }
      const edit = async () => {
        const mine = said(page, "域名用红狐");
        await reach(page, mine, button(mine, "改了重发"));
      };
      const field = page.getByLabel("改这句话");
      await edit();
      await field.fill("不算数");
      await field.press("Escape");
      await expect(field).toHaveCount(0);
      await expect(page.locator("main [data-user-message]")).toHaveCount(3);
      await edit();
      await expect(page.locator("[data-edit-said]")).toContainText("这句之后的对话作废，改过的文件不还原");
      await field.fill("域名用白鹭");
      await capture(page, "editing");
      await button(page.locator("[data-edit-said]"), "发送").click();
      await answers("域名用白鹭");
      await expect(page.getByText("ack: 域名用白鹭")).toBeVisible();
      await expect(field).toHaveCount(0);
      await expect(page.locator("main [data-user-message]")).toHaveText(["端口用 8080", "域名用白鹭"]);
      await capture(page, "said-anew");
      await page.reload();
      await expect(page.locator("main [data-user-message]")).toHaveText(["端口用 8080", "域名用白鹭"]);
      await expect(page.getByText("蓝鲸")).toHaveCount(0);
      device.leave();
    });

    test("还没开始的新对话写着能做什么，说了第一句就收走", async ({ page, request, site }) => {
      const device = await laptop(request, site);
      await page.goto("/c");
      const blank = page.getByRole("heading", { name: "想推进什么任务？" });
      await expect(blank).toBeInViewport({ ratio: 1 });
      await expect(page.getByText("直接提问、粘贴截图或拖入文件即可开始")).toBeInViewport({ ratio: 1 });
      await expect(box(page), "写的框就在下面").toBeInViewport({ ratio: 1 });
      await capture(page, "blank");
      await say(page, "整理值班手册");
      await expect(said(page, "整理值班手册")).toBeVisible();
      await expect(blank).toHaveCount(0);
      (await device.turn()).ends("理好了。");
      await expect(page.getByText("理好了。")).toBeVisible();
      device.leave();
    });

    test("它写出来的想法，摊开过程看得到，夹在前后两步中间；只有个记号的不列，也不算一步", async ({ page, request, site }) => {
      const device = await laptop(request, site);
      const { thread_id } = await post(request, "chat/send", { prompt: "整理值班手册", harness: "fake" });
      const job = await device.turn();
      job.uses("t1", "ls 手册");
      job.used("t1", "ls 手册", "第一章.md");
      job.thinks("r1", "目录里只有第一章，先补第二章。");
      job.thinks("r2", "");
      job.uses("t2", "wc -l 第二章.md");
      job.used("t2", "wc -l 第二章.md", "12");
      job.ends("补好了。");
      await page.goto("/c/" + thread_id);
      await expect(page.getByText("补好了。")).toBeVisible();
      const all = page.locator("[data-trace-disclosure]").last(), thoughts = page.locator("[data-trace-thinking]");
      await expect(thoughts.filter({ visible: true })).toHaveCount(0);
      await expect(all.locator("[data-f=proc]")).toHaveAttribute("aria-expanded", "false");
      await all.locator("[data-f=proc]").click();
      await expect(thoughts).toHaveText(["目录里只有第一章，先补第二章。"]);
      await expect(thoughts).toBeInViewport({ ratio: 1 });
      const y = async (row) => (await row.boundingBox()).y;
      const [first, second] = [await y(all.locator("[data-trace-cmd]").first()), await y(all.locator("[data-trace-cmd]").last())];
      expect(await y(thoughts)).toBeGreaterThan(first);
      expect(await y(thoughts)).toBeLessThan(second);
      await capture(page, "thoughts");
      device.leave();
    });

    test("引用对话里的一句再说：输入框上写着引用了什么，气泡带着它，点一下回到那句", async ({ page, request, site }) => {
      const device = await laptop(request, site);
      const { thread_id } = await post(request, "chat/send", { prompt: "整理值班手册", harness: "fake" });
      (await device.turn()).ends("手册分三章。\n\n" + lines(40).join("\n\n"));
      await page.goto("/c/" + thread_id);
      await expect(page.locator("[data-turn-answer]")).toContainText("第 40 条已经理好。");
      await pane(page).evaluate((el) => (el.scrollTop = 0));
      const first = said(page, "整理值班手册");
      await reach(page, first, button(first, "引用这句"));
      await expect(page.locator("[data-quoting]")).toContainText("整理值班手册");
      await say(page, "这件做到哪儿了");
      await expect(page.locator("[data-quoting]")).toHaveCount(0);
      const mine = said(page, "这件做到哪儿了");
      await expect(mine.locator("[data-quoted]")).toContainText("整理值班手册");
      (await device.turn()).ends("都理好了。");
      await expect(page.locator("[data-turn-answer]").last()).toContainText("都理好了。");
      await capture(page, "quoted");
      await expect(first).not.toBeInViewport();
      await mine.locator("[data-quoted]").click();
      await expect(first).toBeInViewport();
      await expect(page).toHaveURL(new RegExp("/c/" + thread_id + "$"));
      device.leave();
    });

    test("最上面先写这条对话的标题，放得下就写全，放不下的悬停看得到；关联的事项同名就只留图标", async ({ page, request, site }) => {
      if (width === 1440) await page.setViewportSize({ width, height: 900 });
      const device = await laptop(request, site);
      const { thread_id } = await post(request, "chat/send", { prompt: "整理值班手册", harness: "fake" });
      (await device.turn()).ends(lines(40).join("\n"));
      const title = "提交之后等检查跑完接着做，把手册补齐";
      const named = async (to) => expect((await request.patch("/api/v1/threads/" + thread_id, { headers, data: { title: to } })).ok()).toBeTruthy();
      await named(title);
      await expect.poll(async () => (await (await request.get("/api/v1/threads/" + thread_id, { headers })).json()).thread.Status).toBe("completed");
      await post(request, "missions", { title, goal: title, thread_id });
      await page.goto("/c/" + thread_id);
      const phone = width === 390;
      const name = page.locator(phone ? ".hm-mtop .mob-title-copy > b" : ".hm-bar > .hm-name");
      const cut = () => name.evaluate((el) => el.scrollWidth > el.clientWidth + 1 || el.scrollHeight > el.clientHeight + 1);
      await expect(name).toHaveText(title);
      expect(await cut(), "写全了").toBe(false);
      if (!phone) {
        const matter = page.getByRole("link", { name: "查看关联事项" });
        await expect(matter).toHaveAttribute("title", title);
        await expect(matter, "同名的不再写一遍").toHaveText("");
        const x = async (el) => (await el.boundingBox()).x;
        expect(await x(name)).toBeLessThan(await x(page.locator(".hm-on")));
        expect(await x(page.locator(".hm-on"))).toBeLessThan(await x(matter));
      }
      for (const colorScheme of ["dark", "light"]) {
        await page.emulateMedia({ colorScheme });
        await page.reload();
        await expect(name).toHaveText(title);
        await capture(page, "title-" + colorScheme);
      }
      const long = title + "，" + "再把每一节的负责人和交接时间都核对一遍，".repeat(8);
      await named(long);
      // 同时有事项、话题和用量，顶栏仍要留得下项目操作和用量数字。
      await page.route("**/api/v1/threads/" + thread_id + "?*", async route => {
        const response = await route.fetch();
        const json = await response.json();
        json.topic = { id: "handoff", title: "核对值班手册的交接进度和近期更新记录，提醒下一位同事继续核对", n: 3 };
        json.session_usage = { turns: 1, total_tokens: 91203, cache_hit_rate: 0.96, cost_usd: 0.12, context_window: 1000000, latest_input_tokens: 100000, context_ratio: 0.1 };
        await route.fulfill({ response, json });
      });
      await page.reload();
      await expect(name).toContainText(title);
      expect(await cut()).toBe(true);
      await expect(page.locator("[data-turn-answer]")).toContainText("第 40 条已经理好。");
      await capture(page, "title-long");
      if (phone) {
        await expect.poll(() => pane(page).evaluate(el => el.scrollTop)).toBeGreaterThan(0);
        const subtitle = await page.locator(".hm-mtop .mob-title-subrow").boundingBox();
        expect((await pane(page).boundingBox()).y, "滚动的正文从副标题下方开始").toBeGreaterThanOrEqual(subtitle.y + subtitle.height);
      } else {
        await expect(name).toHaveAttribute("title", (await name.textContent()));
        await expect(page.getByRole("link", { name: "查看关联事项" }), "名字不同就写出来").toContainText("提交之后");
        await expect(page.locator(".hm-bar .hm-toks")).toContainText("缓存 96%");
        expect(await page.locator(".hm-bar").evaluate(el => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(1);
        for (const label of [".hm-filed .ell", ".hm-toks .ell"]) {
          const text = page.locator(".hm-bar " + label);
          await expect(text).toBeVisible();
          expect.soft(await text.evaluate(el => el.scrollWidth - el.clientWidth), label + " 写全").toBeLessThanOrEqual(1);
        }
        expect(await page.locator(".hm-on > .ell").evaluate((el) => el.scrollWidth - el.clientWidth), "让的是标题，设备名写全").toBeLessThanOrEqual(0);
      }
      expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(0);
      device.leave();
    });

    test("要找的那句已经没有了，写明没有找到，还能回到最新", async ({ page, request, site }) => {
      const device = await laptop(request, site);
      const { thread_id } = await post(request, "chat/send", { prompt: "整理值班手册", harness: "fake" });
      (await device.turn()).ends("手册分三章。");
      await page.goto(`/c/${thread_id}?reply=msg_nothere`);
      const told = page.locator(".hm-banner").filter({ hasText: "没有找到这条消息" });
      await expect(told).toBeVisible();
      await expect(page.getByText("手册分三章。")).toBeVisible();
      await capture(page, "not-found");
      await button(told, "返回最新对话").click();
      await expect(page).toHaveURL(new RegExp("/c/" + thread_id + "$"));
      await expect(told).toHaveCount(0);
      device.leave();
    });

    test("很长的对话往上翻到头，再往前看还接着原来那句，一段一段翻到最早；点一下回到最新", async ({ page, request, site, hubHome }) => {
      const device = await laptop(request, site);
      const { thread_id } = await post(request, "chat/send", { prompt: "整理值班手册", harness: "fake" });
      (await device.turn()).ends("手册分三章。");
      await expect.poll(async () => (await (await request.get("/api/v1/threads/" + thread_id, { headers })).json()).messages.length).toBe(2);
      talked(hubHome, 90);
      await page.goto("/c/" + thread_id);
      const last = page.getByText("问第 90 件事", { exact: true });
      await expect(last).toBeInViewport();
      await expect(said(page, "整理值班手册")).toBeAttached();
      const older = page.locator("[data-older]");
      for (let page_ = 0; await older.count(); page_++) {
        expect(page_, "翻得到头").toBeLessThan(6);
        const top = await page.locator("[data-user-message]").first().innerText();
        await pane(page).hover();
        await expect(async () => {
          await page.mouse.wheel(0, -4000);
          await expect(older).toBeInViewport({ timeout: 300 });
        }).toPass();
        await older.click();
        await expect(page.locator("[data-user-message]").first()).not.toHaveText(top);
        await expect(page.getByText(top, { exact: true }), "刚才最上面那句还在眼前").toBeInViewport();
        await expect(page.getByText("找到的这条"), "是翻到的，不是找到的").toHaveCount(0);
        if (!page_) await capture(page, "older");
      }
      await expect(pane(page).locator("[data-user-message]").first()).toHaveText("问第 1 件事");
      await expect(last).toHaveCount(0);
      await button(page.locator(".hm-banner"), "返回最新对话").click();
      await expect(last).toBeInViewport();
      await expect.poll(() => gap(page)).toBeLessThanOrEqual(1);
      device.leave();
    });

    test("以前断过、后来接着做完了的，只留一行小字；最后断的那次才有按钮", async ({ page, request, site, hubHome }) => {
      const device = await laptop(request, site);
      const { thread_id } = await post(request, "chat/send", { prompt: "整理值班手册", harness: "fake" });
      (await device.turn()).ends("先理好第一章。");
      await expect.poll(async () => (await (await request.get("/api/v1/threads/" + thread_id, { headers })).json()).messages.length).toBe(2);
      within(hubHome, (db) => {
        const row = db.prepare("SELECT * FROM messages WHERE thread_id=? ORDER BY created_at LIMIT 1").get(thread_id);
        const told = { ...row, id: "msg_broke", sender_type: "system", sender_id: "hub-interrupted", content: "会话因 Hub 重启中断", created_at: new Date(Date.parse(row.created_at) + 1).toISOString() };
        db.prepare(`INSERT INTO messages (${Object.keys(told).join(",")}) VALUES (${Object.keys(told).map(() => "?").join(",")})`).run(...Object.values(told));
      });
      await page.goto("/c/" + thread_id);
      const old = page.locator("[data-historical-interrupt]");
      await expect(old).toHaveText("上一轮没做完就断了");
      await expect(button(page, "继续")).toHaveCount(0);
      await capture(page, "broke-before");
      device.leave();
    });
  });

for (const [entry, width] of [["domain", 1440], ["local", 390]])
  test.describe("改了文件的 " + entry + " " + width, () => {
    test.use({ entry, initialPermission: "auto", claude: asking, viewport: { width, height: 844 } });

    test("上面写着谁在哪台设备上做、改了几行；看着改动时有要批准的，标签上写着，点回去就看到；卡上能看原始请求", async ({ page, request, hubHome }) => {
      // Three CLI turns, two approval receipts and the Git diff share
      // this budget. Keep the per-interaction assertions at their usual limit.
      test.setTimeout(45_000);
      const repo = join(hubHome, "ledger");
      const git = (...args) => execFileSync("git", ["-C", repo, "-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false", ...args]);
      await mkdir(repo);
      git("init", "-q", "-b", "main");
      await writeFile(join(repo, "账单.md"), "口径一\n");
      git("add", "-A");
      git("commit", "-qm", "base");
      const { thread_id } = await post(request, "chat/send", { prompt: "账单换成口径二 " + runs(`printf '口径二\\n口径三\\n' > 账单.md`), harness: "cc", cwd: repo });
      await page.goto("/c/" + thread_id);
      await button(card(page), "批准").click();
      await expect(page.locator("[data-turn-answer]").last()).toContainText("标记打好了");
      if (width === 390) await expect(page.locator(".mob-title-btn")).toContainText(/账单换成口径二.*Claude Code · local/);
      else {
        await expect(page.locator(".hm-on")).toHaveText("local");
        await expect(page.locator("[data-turn-executor]").last()).toHaveText(/Claude/);
      }
      const talk = page.getByRole("tab", { name: "对话" }), diff = page.locator("[data-tab-diff]");
      await expect(diff).toHaveText(/代码改动\+\d+/);
      await more(page, "关闭代码改动标签");
      await expect(diff).toHaveCount(0);
      if (width === 1440) await expect(button(page, "打开代码改动标签")).toHaveText(/代码改动\+\d+/);
      await more(page, width === 390 ? "代码改动" : "打开代码改动标签");
      await expect(page.locator("[data-diff-tab-panel]")).toBeVisible();
      await expect(talk).not.toContainText("等你批准");

      await post(request, "chat/send", { prompt: "再打个标记 touch " + join(repo, "二.md"), thread_id });
      await expect(talk).toContainText("等你批准");
      await expect(card(page)).toHaveCount(0);
      await capture(page, "waits-behind");
      await talk.click();
      await expect(card(page)).toBeInViewport({ ratio: 1 });
      expect(await card(page).evaluate((el) => [...el.querySelectorAll("*")].filter((it) => it.getBoundingClientRect().right > el.getBoundingClientRect().right + 1).map((it) => it.textContent)), "再长的目录也不伸到卡外面").toEqual([]);
      await expect(card(page).locator("pre").filter({ hasText: '"command"' })).toBeHidden();
      await button(card(page), "查看原始请求数据").click();
      await expect(card(page).locator("pre").filter({ hasText: '"command"' })).toContainText("touch " + join(repo, "二.md"));
      await capture(page, "raw-request");
      await button(card(page), "拒绝").click();
      await expect(card(page)).toHaveCount(0);

      // 过程里改了文件的一步，点了直接去看它改了什么。
      await say(page, "再核对一遍 " + steps({ name: "Edit", input: { file_path: join(repo, "账单.md"), old_string: "口径一", new_string: "口径二" } }));
      const last = page.locator("[data-trace-disclosure]").last();
      await expect(page.locator("[data-turn-answer]").last()).toContainText("都结束了");
      await expect(last.locator("[data-f=proc]"), "做完自己收起").toHaveAttribute("aria-expanded", "false");
      await last.locator("[data-f=proc]").click();
      await last.locator("[data-trace-edit]").click();
      await expect(page.locator("[data-diff-tab-panel] .alex-diff-table")).toContainText("口径三");
      await expect(diff).toHaveAttribute("aria-selected", "true");
      await page.waitForTimeout(300); // 标签的底色滑过去
      await capture(page, "one-file");
      expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(1);
    });
  });
