import { laptop } from "./device.js";
import { test, expect, capture, visit } from "./fixture.js";
import { anew, answers, count, fits, here, inPanel, mine, openBar, panel, place, settled, shutBar, talked, tally, tools, unfoldHere, within } from "./home.js";
import { inGroup } from "./items.js";

// 首页那条线上，他正看着的东西不动、不没、不闪；到底就到底；断了的、离开时发生的，回来看得到。
const headers = { "X-Alex-Web": "1" };
const HOUR = 3_600_000;
const box = (page) => page.locator("main .composer-editor [role=textbox]:visible");
const button = (root, name) => root.getByRole("button", { name, exact: true });
const pane = (page) => page.locator("[data-timeline]");
const doing = (page) => page.locator("[data-doing]");
const failed = (page, text) => page.locator("[data-kind=failed]").filter({ hasText: text });
const pill = (page) => page.getByRole("button", { name: /滚动到最新消息/ });
const read = async (request, path) => (await request.get("/api/v1/" + path, { headers })).json();
const post = async (request, path, data) => {
  const res = await request.post("/api/v1/" + path, { headers, data });
  expect(res.ok(), await res.text()).toBeTruthy();
  return res.json();
};
const send = (request, prompt, more) => post(request, "chat/send", { prompt, harness: "fake", ...more });
async function say(page, text) {
  await box(page).fill(text);
  await button(page, "发送").click();
  await expect(box(page)).toHaveValue("");
}
const gap = (page) => pane(page).evaluate((el) => Math.round(el.scrollHeight - el.scrollTop - el.clientHeight));
const lines = (n) => Array.from({ length: n }, (_, i) => `第 ${i + 1} 条已经理好。`);

/** 盯住写着这几个字的那一段，每画一帧记一次：离上沿多远，淡了没有，还在不在。 */
const watch = (page, words) => page.evaluate((words) => {
  const pane = document.querySelector("[data-timeline]");
  const film = (window.film = []);
  const look = () => {
    const el = [...pane.querySelectorAll("p, [data-user-message]")].find((it) => it.innerText.trim() === words);
    if (!el) return film.push("没了");
    let shown = 1;
    for (let up = el; up !== pane; up = up.parentElement) shown *= Number(getComputedStyle(up).opacity);
    film.push(shown < 0.99 ? "淡了" : Math.round(el.getBoundingClientRect().top - pane.getBoundingClientRect().top));
  };
  const step = () => {
    // 画完这一帧以后再看，看到的就是屏上的。
    const after = new MessageChannel();
    after.port1.onmessage = look;
    after.port2.postMessage(0);
    window.filming = requestAnimationFrame(step);
  };
  look();
  step();
}, words);
/** 盯着的时候不在 at 那儿的都有哪些，差一个像素是取整。 */
const strayed = async (page, at) => {
  const film = await page.evaluate(() => { cancelAnimationFrame(window.filming); return window.film; });
  expect(film.length, "真的盯着了").toBeGreaterThan(4);
  return [...new Set(film.filter((it) => typeof it !== "number" || Math.abs(it - at) > 1))];
};
/** 往上翻到这一段，让它在离上沿 200 的地方，上面没那么多就到顶为止。返回它离上沿多远。 */
async function readAt(page, words) {
  await pane(page).hover();
  await page.mouse.wheel(0, -200);
  await expect(pill(page)).toBeVisible();
  await page.waitForTimeout(200); // 滚轮那一下走完
  const off = (go) => pane(page).evaluate((el, [words, go]) => {
    const it = [...el.querySelectorAll("p")].find((p) => p.innerText.trim() === words);
    const top = () => it.getBoundingClientRect().top - el.getBoundingClientRect().top;
    if (go) el.scrollTop += top() - 200;
    return Math.round(top());
  }, [words, go]);
  const at = await off(true);
  await page.waitForTimeout(300);
  expect(Math.abs((await off(false)) - at), "停住了").toBeLessThanOrEqual(1); // 取整会差一个像素
  return at;
}

// Each case owns its Hub, browser context and clock. Let idle workers
// pick up the 44 desktop and phone cases without raising the worker cap.
test.describe.configure({ mode: "parallel" });
for (const [entry, width] of [["domain", 1440], ["local", 390]])
  test.describe(entry + " " + width, () => {
    test.use({ entry, here: false, viewport: { width, height: 844 }, hasTouch: width === 390 });

    test("刚往上翻，滚动的事件还没到，页面正好刷新了一次，不把人送回翻之前的地方", async ({ page, request, site }) => {
      const device = await laptop(request, site);
      await page.goto("/");
      await say(page, "整理值班手册");
      const job = await device.turn();
      for (const line of lines(60)) job.writes(line + "\n\n");
      await expect(doing(page).first()).toContainText("第 60 条已经理好。");
      await readAt(page, "第 30 条已经理好。");
      await pane(page).hover();
      await page.mouse.wheel(0, -40);
      await page.waitForTimeout(100);
      const [to, now] = await pane(page).evaluate((el) => {
        const to = el.scrollTop -= 400;
        el.dispatchEvent(new Event("toggle")); // 选单关上时也会这样重新对一次位置
        return [to, el.scrollTop];
      });
      expect(now, "当场没被送回去").toBe(to);
      await page.waitForTimeout(300);
      expect(Math.abs(await pane(page).evaluate((el) => el.scrollTop) - to), "过一会儿也还在那里").toBeLessThanOrEqual(1);
      job.ends(lines(60).join("\n\n"));
      device.leave();
    });

    // 读到第 2 条时，他那句话也在屏上：回答排到另一件后面去了，要跟着的是正读的字，不是那句话。
    for (const [two, line] of [[false, 30], [true, 30], [true, 2]])
      for (const [how, over] of [["写完", "ends"], ["断了", "restart"]])
        test(`${two ? "两件" : "一件"}在跑，往上翻着读它写的第 ${line} 条，这时${how}，正读的那段一帧不动、不淡、不消失`, async ({ page, request, site }) => {
          const device = await laptop(request, site);
          await page.goto("/");
          await say(page, "整理值班手册");
          const job = await device.turn();
          if (two) {
            await expect(doing(page)).toBeVisible();
            await anew(page);
            await say(page, "核对发布清单");
            (await device.turn()).writes("在对清单。");
          }
          for (const line of lines(60)) job.writes(line + "\n\n");
          await expect(doing(page).first()).toContainText("第 60 条已经理好。");
          const at = await readAt(page, `第 ${line} 条已经理好。`);
          await watch(page, `第 ${line} 条已经理好。`);
          if (over === "ends") job.ends(lines(60).join("\n\n"));
          else await device.restart();
          const result = page.locator("[data-answer]").filter({ hasText: "第 30 条已经理好。" });
          await expect(result).toHaveCount(1);
          if (over === "restart") await expect(result).toContainText("没做完");
          await page.waitForTimeout(700);
          await capture(page, "turned");
          expect(await strayed(page, at), "离开过原处").toEqual([]);
          await expect(result, "正看着的这一轮给全文").toContainText("第 60 条已经理好。");
          device.leave();
        });

    test("往上翻过一天的开头，浮着的日期和那一行的日期不叠在一起", async ({ page, request, site, hubHome }) => {
      test.setTimeout(90_000);
      const device = await laptop(request, site);
      await page.goto("/");
      await say(page, "整理值班手册");
      (await device.turn()).ends("手册理好了。");
      await expect(answers(page)).toContainText("手册理好了。");
      talked(hubHome, 160); // 一共 26 个多小时，中间至少隔着一天
      await page.reload();
      await expect(mine(page)).toContainText("问第 160 件事");
      await page.evaluate(() => {
        const label = document.querySelector(".hm-date"), film = (window.film = { floats: 0, over: [] });
        const step = () => {
          if (Number(getComputedStyle(label).opacity) > 0.02) {
            film.floats++;
            const a = label.getBoundingClientRect();
            for (const row of document.querySelectorAll(".companion-date-marker")) {
              const b = row.getBoundingClientRect(), from = document.querySelector("[data-timeline]").getBoundingClientRect().top;
              // 手机上面那一截是顶栏，滚进去就淡没了。
              if (b.top < a.bottom && b.bottom > Math.max(a.top, from)) film.over.push([row.innerText, Math.round(b.top - a.top)]);
            }
          }
          requestAnimationFrame(step);
        };
        step();
      });
      await pane(page).hover();
      // 翻到有一天的开头在屏幕中间。刚过零点那一阵，最近的一个离最下面太近，就再往上一天。
      const opens = () => pane(page).evaluate((box) => box.scrollHeight - box.scrollTop - box.clientHeight > 900 && [...box.querySelectorAll(".companion-date-marker")]
        .some((el) => ((top) => top > 250 && top < 560)(el.getBoundingClientRect().top - box.getBoundingClientRect().top)));
      await expect(async () => {
        await page.mouse.wheel(0, -260);
        await page.waitForTimeout(60);
        expect(await opens()).toBe(true);
      }).toPass({ timeout: 40_000, intervals: [30] });
      await capture(page, "up");
      for (let i = 0; i < 45; i++) {
        await page.mouse.wheel(0, 12);
        await page.waitForTimeout(30);
      }
      await page.waitForTimeout(400);
      const film = await page.evaluate(() => window.film);
      expect(film.floats, "翻的时候写着是哪一天").toBeGreaterThan(5);
      expect(film.over).toEqual([]);
      device.leave();
    });

    test("点一下就到底：翻过几页以后点「几条新的」，正快速往外写时点它，都停在最下面接着跟", async ({ page, request, site, hubHome }) => {
      test.setTimeout(90_000);
      const device = await laptop(request, site);
      await page.goto("/");
      await say(page, "整理值班手册");
      (await device.turn()).ends("手册理好了。");
      await expect(answers(page)).toContainText("手册理好了。");
      talked(hubHome, 120);
      await page.reload();
      await expect(mine(page)).toContainText("问第 120 件事");
      const up = async (times) => {
        await pane(page).hover();
        for (let i = 0; i < times; i++) {
          await page.mouse.wheel(0, -900);
          await page.waitForTimeout(80);
        }
      };
      for (let round = 1; round <= 2; round++) {
        await expect(async () => {
          await up(4);
          expect(await page.locator("[data-line]").count(), "翻出来好几页").toBeGreaterThan(130);
        }).toPass({ timeout: 20_000, intervals: [30] });
        await send(request, `电脑上说的第 ${round} 句`);
        (await device.turn()).ends(`第 ${round} 个新回答。`);
        await expect(pill(page)).toHaveText("2 条新的");
        await pill(page).click();
        await expect(pill(page)).toHaveCount(0);
        await page.waitForTimeout(700);
        expect(await gap(page), "到底了").toBeLessThanOrEqual(2);
        await expect(answers(page, `第 ${round} 个新回答。`)).toBeInViewport({ ratio: 1 });
      }
      await say(page, "写一份长的");
      const job = await device.turn();
      let writing = true, n = 0;
      const pen = (async () => { while (writing) { job.writes(`第 ${++n} 条理好了。\n\n`); await page.waitForTimeout(40); } })();
      await page.waitForTimeout(800);
      for (let round = 1; round <= 3; round++) {
        await up(1);
        await expect(pill(page)).toBeVisible();
        await page.waitForTimeout(200);
        await pill(page).click();
        await page.waitForTimeout(700);
        await expect(pill(page), "跟着了，就不用这个按钮").toHaveCount(0);
      }
      await capture(page, "following");
      writing = false;
      await pen;
      await expect(doing(page)).toContainText(`第 ${n} 条理好了。`);
      await page.waitForTimeout(300);
      expect(await gap(page), "写到哪儿跟到哪儿").toBeLessThanOrEqual(2);
      device.leave();
    });

    test("输入框收成一行、上面又多出一条，挤在同一下里，还跟着最新的一行；自己往上翻的才不跟", async ({ page, request, site }) => {
      const device = await laptop(request, site);
      await page.goto("/");
      await say(page, "写一份长的");
      const job = await device.turn();
      for (const line of lines(60)) job.writes(line + "\n\n");
      await expect(doing(page)).toContainText("第 60 条已经理好。");
      const dock = (...heights) => page.evaluate((heights) => {
        const dock = document.querySelector(".companion-composer-dock"), pane = document.querySelector("[data-timeline]");
        for (const height of heights) {
          dock.style.marginTop = height + "px";
          void pane.scrollTop; // 排一次版，位置这时就被浏览器收回来了
        }
      }, heights);
      await dock(80);
      await page.waitForTimeout(300);
      expect(await gap(page)).toBeLessThanOrEqual(2);
      await dock(0, 30);
      await page.waitForTimeout(300);
      expect(await gap(page), "还在最下面").toBeLessThanOrEqual(2);
      job.writes("第 61 条已经理好。");
      await expect(doing(page).getByText("第 61 条已经理好。")).toBeInViewport({ ratio: 1 });
      await pane(page).hover();
      await page.mouse.wheel(0, -200);
      await expect(pill(page)).toBeVisible();
      await dock(0);
      await page.waitForTimeout(300);
      expect(await gap(page), "他翻上去了，不拉回来").toBeGreaterThan(100);
      await pill(page).click();
      await expect(pill(page)).toHaveCount(0);
      await settled(page);
      // 输入框正在不停地变高变矮，他这时往上翻，也算数。
      await pane(page).hover();
      await page.evaluate(() => {
        const dock = document.querySelector(".companion-composer-dock");
        let n = 0;
        window.moving = setInterval(() => (dock.style.marginTop = (n++ % 30) + "px"), 5);
      });
      await page.mouse.wheel(0, -200);
      await expect(pill(page)).toBeVisible();
      await page.waitForTimeout(300);
      await page.evaluate(() => clearInterval(window.moving));
      expect(await gap(page), "正变着高矮时翻的，也不拉回来").toBeGreaterThan(100);
      device.leave();
    });

    test("途中补一句，那张卡一帧都不没，还是原来那一张；答完以后看全文，补话之前写的也在", async ({ page, request, site }) => {
      const device = await laptop(request, site, { answers: { "hub.steer_turn": () => ({}) } });
      await page.goto("/");
      await say(page, "整理值班手册");
      const job = await device.turn();
      job.writes("先看看现在有什么。");
      job.uses("t1", "ls 手册");
      job.used("t1", "ls 手册");
      job.writes("第一章理好了。");
      await expect(doing(page)).toContainText("第一章理好了。");
      await expect(doing(page)).toContainText("1 步");
      await expect(doing(page)).not.toContainText("ls 手册");
      await doing(page).evaluate((el) => (el.same = true));
      await settled(page);
      await page.waitForTimeout(600);
      await page.evaluate(() => {
        window.lost = [];
        const step = () => {
          if (!document.querySelector("[data-doing] [data-task-card]")?.innerText.includes("整理值班手册")) window.lost.push("卡");
          window.filming = requestAnimationFrame(step);
        };
        step();
      });
      const lost = () => page.evaluate(() => [...new Set(window.lost)]);
      await say(page, "改成四章");
      await button(page.locator("[data-waiting]"), "插话").click();
      await expect(mine(page)).toContainText("改成四章");
      await expect(page.locator("[data-mine]")).toHaveCount(2);
      job.pauses("先看看现在有什么。第一章理好了。");
      await page.waitForTimeout(700);
      job.writes("按新的要求接着写。");
      await expect(doing(page)).toContainText("按新的要求接着写。");
      expect(await lost(), "补话前后那张卡一帧都没少").toEqual([]);
      expect(await doing(page).evaluate((el) => el.same), "还是原来那一行").toBe(true);
      await capture(page, "added");
      await page.evaluate(() => cancelAnimationFrame(window.filming));
      job.ends("按新的要求接着写。四章都写好了。");
      await expect(answers(page)).toContainText("四章都写好了。");
      await page.reload();
      await expect(answers(page)).toContainText("四章都写好了。");
      await expect(answers(page)).not.toContainText("第一章理好了。");
      await button(answers(page), "看全文").click();
      await expect(pane(page)).toContainText(/先看看现在有什么。[^]*第一章理好了。[^]*改成四章[^]*按新的要求接着写。四章都写好了。/);
      await expect(answers(page)).not.toContainText("第一章理好了。");
      await expect(pane(page).getByText("第一章理好了。", { exact: true })).toHaveCount(1);
      await capture(page, "whole");
      device.leave();
    });

    test("断了的算在「等你」里：定时任务断的、目标断的、说到一半断的都数，还没有说过话也写；清单里能接着做、能不再提", async ({ page, request, site }) => {
      test.setTimeout(60_000);
      const device = await laptop(request, site);
      const { id: daily } = await post(request, "triggers", { name: "每日巡检", kind: "cron", schedule_expr: "0 9 * * *", prompt: "巡检一遍", tier: "workhorse", enabled: true });
      await post(request, `triggers/${daily}/fire`, {});
      await device.turn();
      await page.goto("/");
      await expect(count(page, "doing")).toHaveText(tally("在做", 1));
      await device.restart();
      await expect(count(page, "needs")).toHaveText(tally("要你处理", 1));
      await openBar(page);
      await expect(await unfoldHere(page, "每日巡检")).toContainText("没做完");
      await shutBar(page);
      await expect(page.getByText("还没有说过话")).toBeVisible();
      await capture(page, "blank");

      await say(page, "生成压测报表");
      await device.turn();
      const { mission } = await post(request, "missions", { title: "登录页上线", goal: "登录页上线" });
      await send(request, "把登录页改好", { mission_id: mission.ID });
      await device.turn();
      await expect(doing(page)).toHaveCount(2);
      await device.restart();
      await expect(count(page, "needs")).toHaveText(tally("要你处理", 3));
      await expect(failed(page, "把登录页改好").getByRole("link", { name: "事项详情" })).toHaveAttribute("href", "/missions/" + mission.ID);
      await expect(failed(page, "生成压测报表").getByRole("link", { name: "事项详情" })).toHaveCount(0);

      await openBar(page);
      await expect(here(page)).toHaveCount(3);
      await expect(inPanel(page, "stuck").locator("[data-item]")).toHaveCount(3);
      await expect(count(page, "doing")).toHaveCount(0);
      await expect((await unfoldHere(page, "登录页上线")).getByRole("link", { name: "看这件事的全部" })).toHaveAttribute("href", "/missions/" + mission.ID);
      await fits(page);
      const patrol = await unfoldHere(page, "每日巡检");
      await expect(button(patrol, "先放着")).toBeEnabled();
      await capture(page, "list");
      await button(patrol, "先放着").click();
      await expect(patrol).toContainText("已收起");
      await expect(count(page, "needs")).toHaveText(tally("要你处理", 2));
      const report = await unfoldHere(page, "生成压测报表");
      await expect(here(page), "看过结果的那件收走了，清单不再挪").toHaveCount(2);
      await expect(button(report, "接着做")).toBeEnabled();
      await button(report, "接着做").click();
      await shutBar(page);
      const again = await device.turn();
      await expect(mine(page)).toContainText("继续");
      await expect(place(page)).toHaveText("生成压测报表");
      await expect(count(page, "needs")).toHaveText(tally("要你处理", 1));
      again.ends("报表做好了。");
      await expect(answers(page)).toContainText("报表做好了。");
      await page.reload();
      await expect(count(page, "needs"), "先放着的不再提").toHaveText(tally("要你处理", 1));
      device.leave();
    });

    test("断了七件，清单里先列三件，其余就地摊开，事项页也是这七件", async ({ page, request, site }) => {
      const device = await laptop(request, site);
      for (let i = 1; i <= 7; i++) {
        await send(request, `第 ${i} 份报表`);
        await device.turn();
        if (i === 4 || i === 7) await device.restart(); // 一台设备同时最多做四件
      }
      await page.goto("/");
      await expect(count(page, "needs")).toHaveText(tally("要你处理", 7));
      await openBar(page);
      const stuck = inPanel(page, "stuck").locator("[data-item]");
      await expect(stuck).toHaveCount(3);
      await panel(page).getByRole("button", { name: "另外 4 件" }).click();
      await expect(stuck).toHaveCount(7);
      await page.getByRole("link", { name: "全部事项" }).click();
      await expect(inGroup(page, "stuck")).toHaveCount(7);
      device.leave();
    });

    test.describe("离开又回来", () => {
      const hides = (page, to) => page.evaluate((to) => {
        Object.defineProperty(document, "visibilityState", { configurable: true, get: () => to });
        Object.defineProperty(document, "hidden", { configurable: true, get: () => to === "hidden" });
        document.dispatchEvent(new Event("visibilitychange"));
      }, to);
      /** 交代了四件，页面开着；再把这一刻以前的都往前挪九小时。 */
      const asleep = async (page, request, device, leave) => {
        const jobs = [];
        for (let i = 1; i <= 4; i++) {
          await send(request, `睡前交代的第 ${i} 件`);
          jobs.push(await device.turn());
        }
        await expect(doing(page)).toHaveCount(4);
        await expect.poll(async () => (await read(request, "timeline")).seen?.id).toBeTruthy();
        await leave();
        return () => jobs.forEach((job, i) => job.ends(`第 ${i + 1} 件做好了。\n\n- 改了三处\n- 都核对过\n- 没有遗漏\n- 备份也做了\n- 明早可以发\n- 要看的在第二节`));
      };
      const night = (home) => within(home, (db) => {
        const back = (at) => new Date(Date.parse(at) - 9 * HOUR).toISOString();
        for (const table of ["messages", "sessions", "threads", "instructions"])
          for (const row of db.prepare(`SELECT rowid AS n, * FROM ${table}`).all())
            for (const [name, at] of Object.entries(row)) if (/_at$/.test(name) && Date.parse(at)) db.prepare(`UPDATE ${table} SET ${name}=? WHERE rowid=?`).run(back(at), row.n);
        const seen = JSON.parse(db.prepare("SELECT value FROM system_state WHERE key='timeline-seen'").get().value);
        db.prepare("UPDATE system_state SET value=? WHERE key='timeline-seen'").run(JSON.stringify({ ...seen, at: back(seen.at) }));
      });
      const line = (page) => page.locator("[data-line=away]"), under = width === 390 ? 80 : 20; // 手机的顶栏浮在上面，占 60
      const top = (page) => line(page).evaluate((el) => Math.round(el.getBoundingClientRect().top - document.querySelector("[data-timeline]").getBoundingClientRect().top));

      for (const [how, there, back] of [
        ["页面一直开着，合盖再打开", (page) => hides(page, "hidden"), (page) => hides(page, "visible")],
        ["停在设备页走开，回来点总台", async (page) => { await visit(page, "设备"); await expect(page).toHaveURL(/nodes/); },
          (page) => page.locator("a[href='/']:visible").filter({ hasText: "总台" }).first().click()],
      ])
        test(how + "，停在「你离开的」那一行", async ({ page, request, site, hubHome }) => {
          const device = await laptop(request, site);
          await page.goto("/");
          const done = await asleep(page, request, device, () => there(page));
          night(hubHome);
          done();
          await expect.poll(async () => (await read(request, "progress")).done.length).toBe(4);
          await page.waitForTimeout(500);
          await back(page);
          await expect(line(page)).toHaveText("你离开的 9 小时：做完 4 件");
          await page.waitForTimeout(600);
          expect(await top(page), "就在最上面").toBe(under);
          await expect(page.locator("[data-away-hint]")).toHaveCount(0);
          await capture(page, "back");
          // 看过这一次就不再把他带走。
          await pane(page).hover();
          await page.mouse.wheel(0, 9000);
          await expect.poll(() => gap(page)).toBeLessThanOrEqual(2);
          await hides(page, "hidden");
          await hides(page, "visible");
          await page.waitForTimeout(500);
          expect(await gap(page)).toBeLessThanOrEqual(2);
          device.leave();
        });

      test("他正翻着看以前的，回来不动他，顶上写一条，点了才过去", async ({ page, request, site, hubHome }) => {
        const device = await laptop(request, site);
        await send(request, "整理值班手册");
        (await device.turn()).ends(lines(60).join("\n\n"));
        await expect.poll(async () => (await read(request, "progress")).done.length).toBe(1);
        await page.goto("/");
        const long = page.locator("[data-answer]").filter({ hasText: "第 1 条已经理好。" });
        await button(long, "看全文").click();
        await expect(long).toContainText("第 60 条已经理好。");
        const done = await asleep(page, request, device, async () => {
          await readAt(page, "第 30 条已经理好。");
          await hides(page, "hidden");
        });
        night(hubHome);
        done();
        await expect.poll(async () => (await read(request, "progress")).done.length).toBe(5);
        await page.waitForTimeout(500);
        await watch(page, "第 30 条已经理好。");
        await hides(page, "visible");
        const hint = page.locator("[data-away-hint]");
        await expect(hint).toHaveText("你离开的 9 小时：做完 4 件");
        await page.waitForTimeout(500);
        await capture(page, "hint");
        expect(await strayed(page, 200), "正读的那段不动").toEqual([]);
        await hint.click();
        await expect(hint).toHaveCount(0);
        await page.waitForTimeout(600);
        expect(await top(page)).toBe(under);
        device.leave();
      });
    });

    test("点进对话再返回，还在原来看的那一处，摊开的也还摊开着", async ({ page, request, site, hubHome }) => {
      test.setTimeout(60_000);
      const device = await laptop(request, site);
      await page.goto("/");
      await say(page, "整理值班手册");
      (await device.turn()).ends(lines(60).join("\n\n"));
      await expect(answers(page)).toContainText("第 60 条已经理好。");
      talked(hubHome, 60, { after: true }); // 长回答在最上面，离最下面远
      await page.reload();
      const long = page.locator("[data-answer]").filter({ hasText: "第 1 条已经理好。" });
      await expect(mine(page)).toContainText("问第 60 件事");
      await pane(page).hover();
      await expect(async () => {
        await page.mouse.wheel(0, -900);
        await expect(long).toBeInViewport({ timeout: 100 });
      }).toPass({ timeout: 20_000, intervals: [30] });
      await button(long, "看全文").click();
      await expect(long).toContainText("第 60 条已经理好。");
      await readAt(page, "第 30 条已经理好。");
      await page.locator("a[href^='/c/']:visible").first().evaluate((el) => el.click());
      await expect(page).toHaveURL(/\/c\/thr_/);
      await expect(page.locator("[data-user-message]").first()).toBeVisible();
      await page.goBack();
      await expect(page.getByText("第 30 条已经理好。", { exact: true })).toBeVisible();
      await watch(page, "第 30 条已经理好。");
      await page.waitForTimeout(600);
      expect(await strayed(page, 200), "回来第一眼就在那儿").toEqual([]);
      device.leave();
    });

    test("最下面那行到了眼前才告诉 Alex 看过了；翻着以前的，新来的不算看过", async ({ page, request, site, hubHome }) => {
      const device = await laptop(request, site);
      const told = [];
      page.on("request", (r) => { if (r.method() === "POST" && r.url().endsWith("/timeline/seen")) told.push(r.postDataJSON().id); });
      await page.goto("/");
      await say(page, "整理值班手册");
      (await device.turn()).ends("手册理好了。");
      await expect(answers(page)).toContainText("手册理好了。");
      const last = async () => (await read(request, "timeline")).rows.at(-1).id;
      const first = await last();
      await expect.poll(() => told.at(-1), "停在最下面看着，就告诉它看到了哪一行").toBe(first);
      expect((await read(request, "timeline")).seen.id).toBe(first);
      talked(hubHome, 40);
      await page.reload();
      await expect(mine(page)).toContainText("问第 40 件事");
      await expect.poll(() => told.at(-1)).toBe(await last());
      await pane(page).hover();
      await page.mouse.wheel(0, -900);
      await expect(pill(page)).toBeVisible();
      const before = told.length;
      await send(request, "电脑上又说了一句");
      (await device.turn()).ends("这是新来的回答。");
      await expect(pill(page)).toHaveText("2 条新的");
      await page.waitForTimeout(800);
      expect(told.slice(before), "没翻到，就不说看过了").toEqual([]);
      await pill(page).click();
      await expect.poll(() => told.at(-1), "翻到底了再说").toBe(await last());
      device.leave();
    });

    test("执行器用不了、定时任务等着恢复，都在顶上写一行，点了去管它的那一页", async ({ page, request, site, hubHome }) => {
      const device = await laptop(request, site, { harnesses: [{ Harness: "fake", Status: "ready" }, { Harness: "codex", Status: "needs_auth" }] });
      await page.goto("/");
      const trouble = page.locator("[data-trouble]");
      await expect(trouble).toHaveText("laptop 上的 Codex 还没有登录");
      await capture(page, "executor");
      const { id: daily } = await post(request, "triggers", { name: "每日巡检", kind: "cron", schedule_expr: "0 9 * * *", prompt: "巡检一遍", tier: "workhorse", enabled: true });
      within(hubHome, (db) => db.prepare("UPDATE triggers SET paused_by_restore=1, enabled=0 WHERE id=?").run(daily));
      await page.reload();
      await expect(trouble).toHaveText("laptop 上的 Codex 还没有登录还有 1 处");
      const { nodes } = await read(request, "nodes");
      await trouble.click();
      await expect(page).toHaveURL("/nodes/" + nodes.find((n) => n.Name === "laptop").ID);
      await device.leave();
      await page.goto("/");
      await expect(trouble).toHaveText("有 1 个定时任务等你恢复");
      await trouble.click();
      await expect(page).toHaveURL("/automations");
    });

    test("很长的一句改了重发，放回输入框的是整句；手机上也有这个按钮和复制", async ({ page, request, site }) => {
      const device = await laptop(request, site);
      const words = "发布说明要改的地方：\n" + Array.from({ length: 200 }, (_, i) => `${i + 1}. 这一处的写法要和手册一致。`).join("\n") + "\n最后把日期补全";
      expect(words.length).toBeGreaterThan(2000);
      await send(request, words);
      (await device.turn()).ends("都改好了。");
      await page.goto("/");
      await expect(answers(page)).toContainText("都改好了。");
      const row = mine(page);
      await tools(page, row);
      for (const name of ["改了重发", "复制这句话"]) {
        await button(row, name).scrollIntoViewIfNeeded();
        await expect(button(row, name)).toBeInViewport({ ratio: 1 });
        await expect.poll(() => button(row, name).evaluate((el) => { let shown = 1; for (let up = el; up; up = up.parentElement) shown *= Number(getComputedStyle(up).opacity); return shown; })).toBe(1);
      }
      await capture(page, "actions");
      await button(row, "改了重发").click();
      await expect(box(page)).toHaveValue(words);
      device.leave();
    });

    test("话送到了、线上还没读到的那一会儿，那句话一直在，不空一下，也不出现两份", async ({ page, request, site }) => {
      const device = await laptop(request, site);
      await page.goto("/");
      await say(page, "整理值班手册");
      (await device.turn()).ends("手册理好了。");
      await expect(answers(page)).toContainText("手册理好了。");
      // 线上读得慢：话送到以后，过一秒半才读到它。
      await page.route(/\/api\/v1\/timeline\?/, async (r) => {
        const answer = await r.fetch();
        await new Promise((ok) => setTimeout(ok, 1500));
        await r.fulfill({ response: answer }).catch(() => {});
      });
      await box(page).fill("顺便把日期补全");
      await page.evaluate(() => {
        window.counts = [];
        const step = () => {
          const n = [...document.querySelectorAll("[data-timeline] [data-user-message]")].filter((el) => el.innerText.includes("顺便把日期补全")).length;
          if (n || window.counts.length) window.counts.push(n);
          window.filming = requestAnimationFrame(step);
        };
        step();
      });
      await button(page, "发送").click();
      await expect(page.locator("[data-landed]"), "送到了，线上还没读到").toHaveCount(1);
      await capture(page, "landed");
      await expect(mine(page)).toContainText("顺便把日期补全", { timeout: 10_000 });
      await settled(page);
      await page.waitForTimeout(300);
      expect(await page.evaluate(() => { cancelAnimationFrame(window.filming); return [...new Set(window.counts)]; })).toEqual([1]);
      device.leave();
    });

    test("补话以后隔好几秒才停顿，之前用的那几步一直算在卡上", async ({ page, request, site }) => {
      const device = await laptop(request, site, { answers: { "hub.steer_turn": () => ({}) } });
      await page.goto("/");
      await say(page, "整理值班手册");
      const job = await device.turn();
      const steps = ["ls 手册", "wc 手册"];
      for (const it of steps) job.uses(it, it);
      job.used(steps[0], steps[0]);
      await expect(doing(page)).toContainText("2 步");
      await settled(page);
      await page.evaluate(() => {
        window.lost = [];
        const step = () => {
          const now = document.querySelector("[data-doing] [data-task-steps]")?.innerText;
          if (now !== "2 步") window.lost.push(now);
          requestAnimationFrame(step);
        };
        step();
      });
      await say(page, "改成四章");
      await button(page.locator("[data-waiting]"), "插话").click();
      await page.waitForTimeout(3500);
      expect(await page.evaluate(() => window.lost)).toEqual([]);
      device.leave();
    });

    test("打开时一步正做到一半，那步之前写的字读到以后就在，不用等答完：首页和点开的对话都是", async ({ page, request, site }) => {
      const device = await laptop(request, site);
      const { thread_id } = await send(request, "整理值班手册");
      const job = await device.turn();
      for (const [path, run] of [["/", "ls 手册"], ["/c/" + thread_id, "wc 手册"]]) {
        const words = `先跑 ${run} 看看。`;
        job.writes(words);
        job.uses(run, run);
        // 对话读得慢：那一步开始的时候页面还没开，做完的那一下先到，对话后到。
        let read;
        const slow = new Promise((ok) => (read = ok));
        const whole = new RegExp("/api/v1/threads/" + thread_id);
        await page.route(whole, (r) => slow.then(() => r.continue()));
        const live = page.waitForResponse(/\/api\/v1\/events/), asked = page.waitForRequest(whole);
        await page.goto(path);
        await Promise.all([live, asked]);
        await page.waitForTimeout(500);
        job.used(run, run);
        await page.waitForTimeout(500);
        read();
        await page.unroute(whole);
        const row = page.locator("[data-doing], [data-live-activity]").first();
        await expect(row).toContainText(path === "/" ? "1 步" : "已运行 " + run);
        await expect(row).toContainText(words);
      }
      device.leave();
    });
  });
