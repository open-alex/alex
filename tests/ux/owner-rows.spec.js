import { spawn } from "node:child_process";
import { mkdir } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { connect, pair } from "./device.js";
import { test, expect, capture, settledPanel } from "./fixture.js";
import { openBar, unfoldCards } from "./home.js";
import { itemRow, nextStep, openedItem, openItem } from "./items.js";

// “等你”里一按就生效，所以按下去的必须是看着的那一条。
test.describe.configure({ mode: "parallel" });

/** 首页的清单收在输入框上面那一行里，先摊开。事项页一次看一件，手机上先从清单里点开它。 */
const visit = async (page, path, title) => {
  if (path === "/missions" && title) return openItem(page, title, { view: "mine" });
  await page.goto(path);
  if (path === "/") await openBar(page);
  if (path === "/missions") {
    if (page.viewportSize().width < 768) await itemRow(page).first().click();
    await expect(openedItem(page)).toBeVisible();
  }
};
/** 一条审批是哪一件来问的，按编号记着。事项页上同一件事里的几个审批，写的是同一个标题。 */
const called = new Map();
const nameOf = (key, text = "") => called.get(key?.split(" ")[0]) ?? text.match(/[甲乙丙丁戊]/)?.[0];
/** 一件事，几条对话都在做它。 */
const goal = async (request, path) => path === "/missions" ? { mission_id: (await post(request, "missions", { title: "发布新版", goal: "发布新版" })).mission.ID } : {};
/** 刚摊开的清单还会挪一下，挪的时候按的不算。一直按得动、停够了才去按，机器忙时也一样。 */
const calm = (row) => row.evaluate((el) => new Promise((done) => {
  let since = performance.now();
  const step = () => {
    const all = [...el.querySelectorAll("[data-choices] button")];
    if (!all.length || all.some((b) => b.getAttribute("aria-disabled"))) since = performance.now();
    if (performance.now() - since > 800) return done();
    requestAnimationFrame(step);
  };
  step();
}));
const headers = { "X-Alex-Web": "1" };
const button = (root, name) => root.getByRole("button", { name, exact: true });
const post = async (request, path, data) => {
  const res = await request.post("/api/v1/" + path, { headers, data });
  expect(res.ok(), await res.text()).toBeTruthy();
  return res.json();
};
const send = async (request, prompt, more) => (await post(request, "chat/send", { prompt, harness: "fake", ...more })).thread_id;
const progress = async (request) => (await request.get("/api/v1/progress", { headers })).json();
const waiting = async (request) => (await progress(request)).owner.map((i) => called.get(i.thread_id) ?? i.title[0]).sort().join("");
/** 来问一次批准，记着它是谁。 */
const ask = async (request, words, more) => {
  const thread = await send(request, words + " [FAKE:APPROVAL]", more);
  called.set(thread, words[0]);
  await expect.poll(async () => {
    const it = (await progress(request)).owner.find((i) => i.thread_id === thread);
    if (it?.approval_id) called.set(it.approval_id, words[0]);
    return !!it?.approval_id;
  }).toBe(true);
  return thread;
};
/** 一件件来问批准。前一件问出来了才说下一句，先后才不看哪台设备快。 */
const asks = async (request, names, more) => {
  for (const name of names) await ask(request, name + "：推送发布分支", more);
};
const fail = async (request, title) => {
  const id = await send(request, title + " [FAKE:503]");
  await expect.poll(async () => (await (await request.get("/api/v1/threads/" + id)).json()).thread.Status).toBe("failed");
};
/** 做完一轮、后面有一件在等它的，要本人确认是否做完。 */
const ready = async (request, title, more) => {
  const { mission } = await post(request, "missions", { title, goal: title, milestones: ["写完了"] });
  await post(request, `missions/${mission.ID}/instruct`, { request_id: "r" + mission.ID, instruction: title, ...more });
  const next = (await post(request, "missions", { title: "等" + title, goal: "等" + title })).mission.ID;
  await post(request, `missions/${next}/wait`, { kind: "mission", mission_id: mission.ID, instruction: "接着做" });
  await expect.poll(async () => (await progress(request)).owner.find((i) => i.mission_id === mission.ID)?.phase).toBe("confirm");
  return mission.ID;
};
/** 这句话交到那件事里几次。排着的、存着的、对话里已经有的，都看。 */
const heard = async (request, mission, words) => {
  const read = async (path) => (await request.get("/api/v1/" + path, { headers })).json();
  const { mailbox, threads } = await read("missions/" + mission);
  let said = 0;
  for (const { ID } of threads) {
    const { messages, followups } = await read("threads/" + ID);
    said += messages.filter((m) => m.SenderType === "user" && m.Content.includes(words)).length + (followups ?? []).filter((w) => w.text === words).length;
  }
  return Math.max(mailbox?.filter((it) => it.instruction === words).length ?? 0, said);
};
/** 改一改接口的回答。换页时还没答完的那次就不管了。 */
const amend = (page, url, change) =>
  page.route(url, async (r) => {
    const json = await r.fetch().then((res) => res.json()).catch(() => null);
    await (json ? r.fulfill({ json: change(json) }) : r.abort()).catch(() => {});
  });
const long = (page) =>
  amend(page, /\/api\/v1\/(approvals\?|threads\/thr_)/, (json) => {
    for (const a of json.approvals ?? []) if (a.Shown) a.Shown.parts = [{ form: "bash", text: Array.from({ length: 24 }, (_, i) => "echo 第 " + (i + 1) + " 步").join("\n") + "\nrm -rf /data/releases" }];
    return json;
  });
/** 登记过的一件事，约定的数据。 */
const made = (n, more) => ({ thread_id: "thr_" + n, message_id: "msg_" + n, title: "第 " + n + " 件", phase: "failed", detail: "没做完：模型服务出错。", since: new Date(Date.now() - 3_600_000 + n * 1000).toISOString(), unassigned: true, ...more });
/** 清单照接口的来，再按 change 改。改完点一下刷新，等它读到。 */
const reread = async (page) => {
  const read = page.waitForResponse("**/api/v1/progress");
  await page.evaluate(() => window.dispatchEvent(new Event("online")));
  await read;
};
/** 进度由页面自己回答，不等网络，好让两次读取挨得很近。owner 写几就只给接口的前几件；window.at 是第几步。 */
const feed = (page, steps) =>
  page.addInitScript((steps) => {
    const real = window.fetch;
    let first;
    window.at = 0;
    window.fetch = async (url, how) => {
      if (url !== "/api/v1/progress") return real(url, how);
      first ??= await (await real(url, how)).json();
      first.owner.sort((a, b) => Date.parse(a.since) - Date.parse(b.since));
      const { owner, ...more } = steps[window.at];
      return Response.json({ ...first, can_answer: true, ...more, owner: owner.length ? owner : first.owner.slice(0, owner) });
    };
  }, steps);
/** 在页面里盯着，when 一成立就在那一帧按 spot 这个位置，回来说按到了什么。 */
const pressWhen = (page, count, [x, y]) =>
  page.evaluate(([count, x, y]) => new Promise((done) => {
    const step = () => {
      if ([...document.querySelectorAll("[data-owner-card] [data-row], [data-next] [data-row]")].filter((el) => el.offsetHeight).length !== count) return requestAnimationFrame(step);
      requestAnimationFrame(() => {
        const button = document.elementFromPoint(x, y)?.closest("button");
        const off = button?.getAttribute("aria-disabled");
        button?.click();
        const row = button?.closest("[data-row]");
        done([button?.textContent, row?.dataset.row, off]);
      });
    };
    step();
  }), [count, x, y]).then(([text, key, off]) => [text, nameOf(key), off]);
const centre = async (target) => {
  const box = await target.boundingBox();
  return [box.x + box.width / 2, box.y + box.height / 2];
};
/** 数一数批准发出去了几次，放行以前都没有回音。 */
const hold = async (page) => {
  let go;
  const held = new Promise((done) => (go = done));
  const sent = [];
  await page.route("**/resolve", async (r) => {
    sent.push(r.request().url());
    await held;
    await r.fallback();
  });
  return { sent, go };
};

for (const [path, width] of [["/", 1440], ["/missions", 1440], ["/", 390], ["/missions", 390]])
  test.describe(path + " " + width, () => {
    test.use({ entry: "domain", viewport: { width, height: 844 }, hasTouch: width === 390 });
    const where = (width === 390 ? "手机上" : "电脑上") + (path === "/" ? "首页" : "事项页");
    const rows = (page) => page.locator(path === "/" ? "[data-owner-card] [data-progress-card]" : "[data-next] [data-progress-card]");
    const names = async (page) => (await rows(page).evaluateAll((all) => all.map((row) => [row.dataset.row, row.innerText]))).map(([key, text]) => nameOf(key, text)).join("");
    const middle = async (target) => {
      await target.scrollIntoViewIfNeeded();
      const box = await target.boundingBox();
      return [box.x + box.width / 2, box.y + box.height / 2];
    };
    const press = (page, [x, y]) => (width === 390 ? page.touchscreen.tap(x, y) : page.mouse.click(x, y));
    const tops = (page) => rows(page).evaluateAll((all) => all.map((row) => row.getBoundingClientRect().top));
    /** 差不到半个像素算没动：入场动画收尾会差六十四分之一。 */
    const still = async (page, before) => {
      const now = await tops(page);
      expect(now.length, "处理完的留在原地").toBe(before.length);
      now.forEach((top, i) => expect(Math.abs(top - before[i]), "处理完的留在原地").toBeLessThan(0.5));
    };
    /** 在一条上连点几下，它原地写明结果，下面的一条也不动。 */
    const twice = async (page, row, verb, said, gaps) => {
      await expect(button(row, verb)).toBeEnabled();
      const spot = await middle(button(row, verb));
      const before = await tops(page);
      await press(page, spot);
      for (const gap of gaps) {
        await page.waitForTimeout(gap);
        await press(page, spot);
      }
      await expect(row).toContainText(said);
      await still(page, before);
    };

    test(where + "的批准先来的在上，连点几下只办一件，处理完的留在原地，收走时下一条先不收点击", async ({ page, request }) => {
      test.setTimeout(60_000);
      await asks(request, "甲乙丙", await goal(request, path));
      await expect.poll(() => waiting(request)).toHaveLength(3);
      await visit(page, path);
      await expect(rows(page)).toHaveCount(3);
      expect(await names(page)).toBe("甲乙丙");
      await twice(page, rows(page).nth(0), "批准", "已批准", [120, 120, 300]);
      await capture(page, "approved");
      expect(await waiting(request)).toBe("丙乙");
      await twice(page, rows(page).nth(1), "拒绝", "已拒绝", [600]);
      await capture(page, "both");
      expect(await waiting(request)).toBe("丙");
      // 收走那一刻，一帧都不差地按下去。
      const moved = page.evaluate(() => new Promise((done) => {
        const step = () => {
          const left = document.querySelectorAll("[data-approval-row]");
          if (left.length !== 1) return requestAnimationFrame(step);
          const yes = [...left[0].querySelectorAll("button")].find((b) => b.textContent === "批准");
          yes.focus();
          yes.click();
          done([yes.textContent, yes.getAttribute("aria-disabled")]);
        };
        step();
      }));
      expect(await moved).toEqual(["批准", "true"]);
      await page.waitForTimeout(400);
      expect(await waiting(request)).toBe("丙");
      await expect(button(rows(page), "批准")).toBeEnabled();
      await press(page, await middle(button(rows(page), "批准")));
      await expect.poll(() => waiting(request)).toBe("");
      await expect(rows(page)).toHaveCount(0);
    });

    test(where + "瞄准一条时来了新的批准，新的排在后面，按下去的还是看着的那条", async ({ page, request }) => {
      const one = await goal(request, path);
      await ask(request, "乙：删掉旧的发布分支", one);
      await visit(page, path);
      await expect(button(rows(page), "批准")).toBeEnabled();
      const spot = await middle(button(rows(page), "批准"));
      const [top] = await tops(page);
      await ask(request, "甲：后来的一件", one);
      await expect(rows(page)).toHaveCount(2);
      // 手机首页的清单停在底部，长高会把看着的那条往上顶，所以先只写来了一件，点了才让出地方。桌面的在右栏，接在下面，不用让。
      const came = page.locator("[data-more-came]"), below = path === "/" && width === 390;
      if (below) await expect(came).toHaveText("又来了 1 件");
      await press(page, spot);
      await expect.poll(() => waiting(request)).toBe("甲");
      expect(Math.abs((await tops(page))[0] - top)).toBeLessThan(0.5);
      await expect(rows(page).first()).toContainText("已批准");
      await capture(page, "aimed");
      if (!below) return;
      await expect(came).toHaveText("又来了 1 件");
      await came.click();
      await expect(came).toHaveCount(0);
      await unfoldCards(page);
      await rows(page).filter({ hasText: "甲" }).scrollIntoViewIfNeeded();
      await expect(button(rows(page).filter({ hasText: "甲" }), "批准")).toBeInViewport({ ratio: 1 });
    });

    test(where + "的先放着和确认做完，连点几下也只收一条", async ({ page, request }) => {
      test.setTimeout(90_000);
      for (const name of "丁丙") await fail(request, name + "同步账单");
      for (const name of "乙甲") await ready(request, name + "整理接口文档");
      if (path === "/missions") {
        // 一件件点开，每一件只有它自己的按钮，连点几下也轮不到别的。
        for (const [title, verb, said, left] of [["甲整理接口文档", "确认做完", "已确认做完", "丁丙乙"], ["乙整理接口文档", "确认做完", "已确认做完", "丁丙"], ["丙同步账单", "先放着", "已收起", "丁"], ["丁同步账单", "先放着", "已收起", ""]]) {
          await visit(page, path, title);
          await expect(rows(page)).toHaveCount(1);
          await twice(page, rows(page), verb, said, [300, 450]);
          expect(await waiting(request)).toBe([...left].sort().join(""));
        }
        await capture(page, "kept");
        await page.goto(path);
        await expect(itemRow(page)).toHaveCount(0);
        return;
      }
      await visit(page, path);
      await expect(rows(page)).toHaveCount(4);
      expect(await names(page)).toBe("甲乙丙丁");
      await twice(page, rows(page).nth(0), "确认做完", "已确认做完", [300, 450]);
      await twice(page, rows(page).nth(1), "确认做完", "已确认做完", [450]);
      expect(await waiting(request)).toBe("丁丙");
      await twice(page, rows(page).filter({ hasText: "丙同步账单" }), "先放着", "已收起", [300, 450]);
      await capture(page, "kept");
      expect(await waiting(request)).toBe("丁");
      await expect(rows(page)).toHaveCount(1);
      await twice(page, rows(page).nth(0), "先放着", "已收起", [450]);
      await expect(rows(page)).toHaveCount(0);
      expect(await waiting(request)).toBe("");
    });

    test(where + "说完下一步，很快又等确认的那件还看得见，还能接着办", async ({ page, request }) => {
      test.setTimeout(60_000);
      const id = await ready(request, "甲整理接口文档");
      await visit(page, path);
      const row = rows(page);
      const dialog = page.getByRole("dialog", { name: "说下一步" });
      for (const words of ["补一段示例", "再补一段"]) {
        await page.evaluate(() => {
          window.least = Infinity;
          const step = () => {
            for (const el of document.querySelectorAll("[data-owner-card] [data-row], [data-next] [data-row]")) window.least = Math.min(window.least, el.offsetHeight);
            window.stepping = requestAnimationFrame(step);
          };
          step();
        });
        const tall = await row.evaluate((el) => el.offsetHeight);
        await button(row, "说下一步").click();
        await dialog.getByLabel("你希望怎么做").fill(words);
        await button(dialog, "交给原事项").click();
        await expect(row).toContainText("已交给原事项");
        await expect.poll(async () => (await progress(request)).owner.map((i) => i.mission_id)).toEqual([id]);
        // 写着结果的那一会儿过去，再多看一会儿，它都在。
        await expect(button(row, "确认做完")).toBeEnabled({ timeout: 10_000 });
        await page.waitForTimeout(800);
        expect(await page.evaluate(() => (cancelAnimationFrame(window.stepping), window.least)), "从头到尾没有折起来过").toBeGreaterThan(tall * 0.8);
        expect(await row.evaluate((el) => getComputedStyle(el).opacity + getComputedStyle(el).overflow)).toBe("1visible");
      }
      await capture(page, "again");
      await button(row, "确认做完").click();
      await expect(row).toContainText("已确认做完");
      await expect(row).toHaveCount(0);
      expect(await waiting(request)).toBe("");
    });

    test(where + "说到一半，清单里来了新的、这件事又变了，写的话都还在，发得出去", async ({ page, request }) => {
      test.setTimeout(60_000);
      const id = await ready(request, "丁整理接口文档");
      let change = (own) => [made(1), made(2), made(3), made(4), ...own];
      await amend(page, "**/api/v1/progress", (json) => ({ ...json, owner: change(json.owner) }));
      await visit(page, path, "丁整理接口文档");
      const row = path === "/" ? rows(page).filter({ hasText: "丁整理接口文档" }) : rows(page);
      const dialog = page.getByRole("dialog", { name: "说下一步" });
      const words = dialog.getByLabel("你希望怎么做");
      await button(row, "说下一步").click();
      await words.fill("先别发，等我看过");
      // 只列前五件，再来一件就把它挤下去了。
      change = (own) => [made(0), made(1), made(2), made(3), made(4), ...own];
      await reread(page);
      if (path === "/") await expect(rows(page).filter({ hasText: "第 0 件" })).toHaveCount(1);
      else if (width === 1440) await expect(itemRow(page, "第 0 件")).toHaveCount(1);
      await expect(words).toHaveValue("先别发，等我看过");
      await words.press("End");
      await words.pressSequentially("再说");
      change = (own) => [...own.map((i) => ({ ...i, phase: "failed", message_id: "msg_new", revision: 9, detail: "没做完：模型服务出错。" })), made(1)];
      await reread(page);
      await expect(row).toContainText("没做完");
      await expect(words).toHaveValue("先别发，等我看过再说");
      // 在别处也说了一句，它又做了一轮，原来那一问已经过去了。
      change = (own) => own;
      await post(request, `missions/${id}/instruct`, { request_id: "elsewhere", instruction: "在别处说的" });
      await expect.poll(async () => (await progress(request)).owner.map((i) => i.mission_id)).toEqual([id]);
      await reread(page);
      await expect(dialog).toContainText("你写的时候这件事有了变化");
      await expect(words).toHaveValue("先别发，等我看过再说");
      await capture(page, "written");
      await button(dialog, "交给原事项").click();
      await expect(dialog).toHaveCount(0);
      const thread = (await progress(request)).owner[0]?.thread_id ?? (await (await request.get("/api/v1/threads")).json()).threads[0].ID;
      await expect.poll(async () => JSON.stringify((await (await request.get("/api/v1/threads/" + thread)).json()).messages)).toContain("先别发，等我看过再说");
      // 发出去了，下次打开是空的。它换了一版，卡片又是收着的。
      await expect(async () => {
        if (path === "/") await unfoldCards(page);
        await button(row, "说下一步").click({ timeout: 2000 });
      }).toPass({ timeout: 15_000 });
      await expect(words).toHaveValue("");
    });

    test(where + "回音很慢的时候接着按，只办一次，按钮上看得出正在办", async ({ page, request }) => {
      await send(request, "甲：推送发布分支 [FAKE:APPROVAL]");
      const { sent, go } = await hold(page);
      await visit(page, path);
      await expect(button(rows(page), "批准")).toBeEnabled();
      const spot = await middle(button(rows(page), "批准"));
      await press(page, spot);
      for (let i = 0; i < 3; i++) {
        await page.waitForTimeout(800);
        await press(page, spot);
        await expect(rows(page).getByRole("button", { name: "拒绝" })).toHaveAttribute("aria-disabled", "true");
      }
      await expect(rows(page).locator("[aria-busy=true]")).toHaveCount(1);
      await capture(page, "busy");
      go();
      await expect(rows(page)).toContainText("已批准");
      expect(sent).toHaveLength(1);
    });
  });

// 滚动位置是浏览器自己改的，行在内容里没动，在屏幕上动了。
for (const [path, width] of [["/missions", 1440], ["/missions", 390], ["/", 390]])
  test.describe("滚到底 " + path + " " + width, () => {
    test.use({ entry: "domain", viewport: { width, height: 420 }, hasTouch: width === 390 });
    const where = (width === 390 ? "手机上" : "电脑上") + (path === "/" ? "首页" : "事项页");
    const rows = (page) => page.locator("[data-approval-row]");
    const bottom = (page) => page.locator(path === "/" ? ".rsheet-body" : ".k-detail").filter({ has: rows(page).first() }).last();

    test(where + "滚到底时最后一条在别处批掉，顶到手指下面的那条先不收点击", async ({ page, request }) => {
      await asks(request, "甲乙丙丁", await goal(request, path));
      await visit(page, path);
      await expect(rows(page)).toHaveCount(4);
      // 批掉的那件后来做完了，会列到下面去；只留“等你”，页面才正好短一行。
      await page.addStyleTag({ content: path === "/" ? "[data-doing-card], [data-task-group], .ax-tasks-top {display:none}" : "[data-next] ~ * {display:none}" });
      if (path === "/") await settledPanel(page.locator("[data-owner-card]"));
      await bottom(page).evaluate((el) => (el.scrollTop = el.scrollHeight));
      await expect(button(rows(page).last(), "批准")).toBeEnabled();
      await page.waitForTimeout(900);
      const spot = await centre(button(rows(page).last(), "批准"));
      const pressed = pressWhen(page, 3, spot);
      const { approvals } = await (await request.get("/api/v1/approvals?status=pending", { headers })).json();
      const last = (await progress(request)).owner.find((i) => called.get(i.thread_id) === "丁").approval_id;
      expect(approvals).toHaveLength(4);
      await post(request, `approvals/${last}/resolve`, { approved: true });
      expect(await pressed).toEqual(["批准", "丙", "true"]);
      await page.waitForTimeout(500);
      expect(await waiting(request)).toBe("丙乙甲".split("").sort().join(""));
      // 停下来以后，头一下就按得动。
      await page.waitForTimeout(500);
      await page.mouse.click(...(await centre(button(rows(page).last(), "批准"))));
      await expect(rows(page).last()).toContainText("已批准");
      expect(await waiting(request)).toBe("乙甲".split("").sort().join(""));
    });

    if (path === "/missions")
      test(where + "滚到底时下面的几栏没了，接着又来一件，挪了位置的那几条都先不收点击；自己滚的不算", async ({ page, request }) => {
        await asks(request, "甲乙丙", await goal(request, path));
        await expect.poll(() => waiting(request)).toHaveLength(3);
        // 先看不到丙；第一步下面的成果、进展没了，第二步读到丙。
        await feed(page, [{ owner: 2 }, { owner: 3 }]);
        await visit(page, path);
        await expect(rows(page)).toHaveCount(2);
        const pane = bottom(page);
        const end = () => pane.evaluate((el) => (el.scrollTop = el.scrollHeight));
        await end();
        await page.waitForTimeout(900);
        await page.evaluate(() => {
          window.off = 0;
          const step = () => { window.off += document.querySelectorAll("[data-approval-row] [aria-disabled=true]").length; window.stepping = requestAnimationFrame(step); };
          step();
        });
        const from = await pane.evaluate((el) => el.scrollTop);
        await page.mouse.move(...(await centre(pane)));
        for (let i = 0; i < 4; i++) await page.mouse.wheel(0, -60);
        await expect.poll(() => pane.evaluate((el) => el.scrollTop)).toBeLessThan(from - 100);
        await page.waitForTimeout(300);
        expect(await page.evaluate(() => (cancelAnimationFrame(window.stepping), window.off)), "自己滚的不算").toBe(0);
        await end();
        await page.waitForTimeout(900);
        const seen = await page.evaluate(() => new Promise((done) => {
          const rows = () => document.querySelectorAll("[data-approval-row]");
          const top = () => rows()[1].getBoundingClientRect().top;
          const read = () => {
            window.at++;
            window.dispatchEvent(new Event("online"));
          };
          const start = top();
          let moved = 0;
          const step = () => {
            if (!moved && Math.abs(top() - start) > 20) {
              moved = performance.now();
              read();
            }
            if (rows().length < 3) return requestAnimationFrame(step);
            requestAnimationFrame(() => {
              const yes = [...rows()[1].querySelectorAll("button")].find((b) => b.textContent === "批准");
              const off = yes.getAttribute("aria-disabled");
              yes.click();
              done({ moved: moved > 0, soon: performance.now() - moved < 700, off, text: yes.textContent });
            });
          };
          for (const el of document.querySelectorAll("[data-next] ~ *")) el.style.display = "none";
          step();
        }));
        expect(seen).toEqual({ moved: true, soon: true, off: "true", text: "批准" });
        await page.waitForTimeout(400);
        expect(await waiting(request)).toHaveLength(3);
      });
  });

for (const width of [1440, 390])
  test.describe("域名入口 " + width, () => {
    test.use({ entry: "domain", viewport: { width, height: 844 } });

    test(width + "px 命令没显示全就写还有几行，想看就展开，折着也能直接批准，对话页也一样", async ({ page, request }) => {
      const thread = await send(request, "清理磁盘 [FAKE:APPROVAL]");
      await long(page);
      for (const [path, card] of [["/", "[data-approval-row]"], ["/missions", "[data-approval-row]"], ["/c/" + thread, "[data-approval-card]"]]) {
        await visit(page, path);
        const row = page.locator(card);
        await expect(row).toContainText(/还有 \d+ 行没显示/);
        const hidden = Number((await row.innerText()).match(/还有 (\d+) 行没显示/)[1]);
        const height = await row.locator("[data-approval-content] pre").evaluate((pre) => pre.clientHeight);
        expect(hidden, "一共 25 行，每行 18 像素，上边空 4").toBe(25 - Math.round((height - 4) / 18));
        await expect(button(row, "拒绝")).toBeEnabled();
        await expect(button(row, "批准")).toBeEnabled();
        await capture(page, "folded" + path.replace(/\W+/g, "-").slice(0, 6));
        await button(row, "展开").click();
        await expect(row.getByText("rm -rf /data/releases")).toBeVisible();
        await expect(row).not.toContainText("没显示");
        await expect(button(row, "批准")).toBeEnabled();
      }
      await capture(page, "open");
      // 折着，一下就批准。
      await visit(page, "/");
      const row = page.locator("[data-approval-row]");
      await expect(row).toContainText(/还有 \d+ 行没显示/);
      await calm(row);
      await button(row, "批准").click();
      await expect.poll(() => waiting(request)).toBe("");
      await page.goto("/c/" + thread);
      await expect(page.getByText(/ack: 清理磁盘/)).toBeVisible();
    });

    test(width + "px 对话页里同时等两步，在一处接着按，隔多久都只批看着的那一步", async ({ page, request }) => {
      test.setTimeout(90_000);
      const sent = [], expected = [];
      page.on("request", r => {
        const match = new URL(r.url()).pathname.match(/^\/api\/v1\/approvals\/([^/]+)\/resolve$/);
        if (match && r.method() === "POST") sent.push([match[1], r.postDataJSON().approved]);
      });
      for (const [n, gap] of [400, 1000, 1900].entries()) {
        const [a, b] = [await send(request, "甲：推送发布分支 [FAKE:APPROVAL]"), await send(request, "乙：删掉旧分支 [FAKE:APPROVAL]")];
        await expect.poll(() => waiting(request)).toBe("乙甲".split("").sort().join(""));
        // 后一步借另一条对话里真的那一件；中间它没说话，前一张卡没了，后一张正好顶上来。
        let first;
        const detail = async (id) => (await request.get("/api/v1/threads/" + id, { headers })).json();
        await page.route(new RegExp("/api/v1/threads/" + a + "(\\?|$)"), async (r) => {
          const [json, other] = await Promise.all([detail(a), detail(b)]).catch(() => []);
          first ??= json;
          await (json ? r.fulfill({ json: { ...first, approvals: [...(json.approvals ?? []), ...(other.approvals ?? [])] } }) : r.abort()).catch(() => {});
        });
        await page.goto("/c/" + a);
        const cards = page.locator("[data-approval-card]");
        await expect(cards).toHaveCount(2);
        await expect(button(cards.first(), "批准")).toBeEnabled();
        await page.waitForTimeout(900);
        const { owner } = await progress(request);
        const pending = name => owner.find(it => it.title.startsWith(name)).approval_id;
        const [firstID, secondID] = [pending("甲"), pending("乙")];
        const spot = await centre(button(cards.first(), "批准"));
        // 不等第一下的回音就按第二下。只在核对结果时等甲的真实回执，
        // 避免机器忙时把还没处理完当成漏批。保留同一位置的误触观察期。
        const [receipt] = await Promise.all([
          page.waitForResponse(r => r.request().method() === "POST" &&
            new URL(r.url()).pathname === "/api/v1/approvals/" + firstID + "/resolve", { timeout: 10_000 }),
          (async () => {
            await page.mouse.click(...spot);
            await page.waitForTimeout(gap);
            await page.mouse.click(...spot);
            await page.waitForTimeout(500);
          })(),
        ]);
        expect(receipt.ok()).toBeTruthy();
        expect(await receipt.json()).toMatchObject({ approval_id: firstID, approved: true });
        expected.push([firstID, true]);
        expect(sent, "双击只批准甲一次").toEqual(expected);
        await expect.poll(() => waiting(request), { message: "隔 " + gap + " 毫秒" }).toBe("乙");
        if (!n) await capture(page, "chat-kept");
        await expect(cards).toHaveCount(1);
        await button(cards, "拒绝").click();
        await expect(cards).toContainText("已拒绝");
        await expect.poll(() => waiting(request)).toBe("");
        await expect(cards).toHaveCount(0);
        expected.push([secondID, false]);
        expect(sent, "乙只收到本人明确点的拒绝").toEqual(expected);
      }
    });

    test(width + "px 对话页里批准没办成写在那一步上面，回音慢也只办一次，焦点到下一步", async ({ page, request }) => {
      const id = await send(request, "甲：推送发布分支 [FAKE:APPROVAL]");
      await page.goto("/c/" + id);
      const card = page.locator("[data-approval-card]");
      await expect(button(card, "批准")).toBeEnabled();
      await page.route("**/resolve", (r) => r.fulfill({ status: 502, contentType: "text/html", body: "<html><h1>502 Bad Gateway</h1></html>" }), { times: 1 });
      await button(card, "批准").click();
      await expect(page.locator("main").getByRole("alert")).toHaveText("没有连上 Alex，请稍后再试");
      await capture(page, "chat-refused");
      const { sent, go } = await hold(page);
      await button(card, "批准").focus();
      for (let i = 0; i < 3; i++) {
        await page.keyboard.press("Enter");
        await page.waitForTimeout(700);
      }
      await expect(button(card, "拒绝")).toHaveAttribute("aria-disabled", "true");
      await capture(page, "chat-busy");
      go();
      await expect(card).toContainText("已批准");
      expect(sent).toHaveLength(1);
      await expect(page.getByText(/ack: 甲：推送发布分支/)).toBeVisible();
      await expect(card).toHaveCount(0);
    });

    test(width + "px 写入的内容 Alex 也没留全的，展开了也不能批准，写明怎么办（约定的数据）", async ({ page, request }) => {
      const thread = await send(request, "写一份长文档 [FAKE:APPROVAL]");
      await amend(page, /\/api\/v1\/(approvals\?|threads\/thr_)/, (json) => {
        for (const a of json.approvals ?? []) if (a.Shown) a.Shown.parts = [{ label: "写入内容", form: "code", text: Array.from({ length: 60 }, (_, i) => "第 " + (i + 1) + " 行").join("\n"), hidden: 4000 }];
        return json;
      });
      for (const [path, card] of [["/", "[data-approval-row]"], ["/missions", "[data-approval-row]"], ["/c/" + thread, "[data-approval-card]"]]) {
        await visit(page, path);
        const row = page.locator(card);
        await button(row, "展开").click();
        await expect(row.getByText("第 60 行")).toBeVisible();
        await expect(row).toContainText("还有 4000 字没显示");
        await expect(row).toContainText("看不全，不能在这里批准");
        await expect(button(row, "拒绝")).toBeEnabled();
        await expect(button(row, "批准")).toBeDisabled();
      }
      await capture(page, "cut");
      await button(page.locator("[data-approval-card]"), "拒绝").click();
      await expect.poll(() => waiting(request)).toBe("");
    });

    test(width + "px 上面的东西自己变高把清单推下去，按钮马上看得出按不了，停稳后头一下就按得动", async ({ page, request }) => {
      await send(request, "甲：推送发布分支 [FAKE:APPROVAL]");
      // 还没开始的一件列在“等你”下面。空的分组不显示，下面得真有东西才顶得动。
      await post(request, "missions", { title: "还没开始的一件", goal: "还没开始的一件" });
      for (const path of ["/missions", "/"]) {
        await visit(page, path);
        const row = page.locator("[data-approval-row]");
        await expect(button(row, "批准")).toBeEnabled();
        await page.waitForTimeout(900);
        const [, y] = await centre(button(row, "批准"));
        // 清单自己没有重画，只是挨着它的变高了：事项页是上面的，首页桌面是这一块的头，手机的抽屉贴着底，是下面那一块。
        if (path === "/") await expect(page.locator("[data-task-group=failed]")).toContainText("还没开始的一件");
        const off = await row.evaluate((el, phone) => new Promise((done) => {
          const card = el.closest("[data-owner-card]");
          let near = card && (phone ? card.nextElementSibling : card.firstElementChild);
          if (!card) {
            let lane = el.closest("[data-next]");
            while (!lane.previousElementSibling?.offsetHeight) lane = lane.parentElement;
            near = lane.previousElementSibling;
          }
          near.style.minHeight = near.offsetHeight + 60 + "px"; // 页头是定高的，加内边距推不动
          // 数画了几帧，不看钟：机器忙时 150 毫秒里可能一帧都还没画。
          let left = 9;
          const step = () => {
            const off = [...el.querySelectorAll("[data-choices] button")].map((b) => b.getAttribute("aria-disabled"));
            if (off.every((one) => one === "true") || !--left) done(off);
            else requestAnimationFrame(step);
          };
          requestAnimationFrame(step);
        }), width === 390);
        expect(off).toEqual(["true", "true"]);
        await page.waitForTimeout(900);
        const spot = await centre(button(row, "批准"));
        expect(Math.abs(spot[1] - y)).toBeGreaterThan(20);
        if (path === "/missions") continue;
        await page.mouse.click(...spot);
        await expect(row).toContainText("已批准");
      }
    });

    test(width + "px 刚来一件，紧跟着又来一件，两件都先不收点击，没动过的照常（约定的数据）", async ({ page }) => {
      // 同一条对话里的几样，在事项页上是一件。
      await feed(page, [2, 3, 4].map((n) => ({ owner: [1, 2, 3, 4].slice(0, n).map((i) => made(i, { thread_id: "thr_1" })) })));
      await visit(page, "/missions");
      await expect(page.locator("[data-row]")).toHaveCount(2);
      await page.waitForTimeout(900);
      const seen = await page.evaluate(() => new Promise((done) => {
        const read = () => {
          window.at++;
          window.dispatchEvent(new Event("online"));
        };
        let third;
        const step = () => {
          const rows = [...document.querySelectorAll("[data-row]")];
          if (rows.length > 2 && !third) {
            third = performance.now();
            read();
          }
          if (rows.length < 4) return requestAnimationFrame(step);
          requestAnimationFrame(() => done({ soon: performance.now() - third < 700, off: rows.map((row) => row.querySelector("[data-choices] button").getAttribute("aria-disabled")) }));
        };
        read();
        step();
      }));
      expect(seen).toEqual({ soon: true, off: [null, null, "true", "true"] });
    });

    test(width + "px 刚来的一件晚一点才读到要批准什么，变高的只是它，原来那件一按就办", async ({ page, request }) => {
      const one = await goal(request, "/missions");
      await ask(request, "乙：删掉旧的发布分支", one);
      await visit(page, "/missions");
      const rows = page.locator("[data-approval-row]");
      await expect(button(rows, "批准")).toBeEnabled();
      let go;
      const held = new Promise((done) => (go = done));
      await page.route("**/api/v1/approvals?*", async (r) => {
        await held;
        await r.fallback();
      });
      await ask(request, "甲：后来的一件", one);
      await expect(rows).toHaveCount(2);
      await page.waitForTimeout(900);
      // 先盯上，再放行。
      await page.evaluate(() => {
        const [first, last] = document.querySelectorAll("[data-approval-row]");
        const yes = (row) => [...row.querySelectorAll("[data-choices] button")].at(0);
        const top = () => Math.round(yes(first).getBoundingClientRect().top);
        const [from, height] = [top(), last.offsetHeight];
        window.pressed = new Promise((done) => {
          const step = () => {
            if (last.offsetHeight - height < 20) return requestAnimationFrame(step);
            // 两帧以后，不收点击的已经看得出来。
            requestAnimationFrame(() => requestAnimationFrame(() => {
              const off = [first, last].map((row) => yes(row).getAttribute("aria-disabled"));
              const moved = top() - from;
              yes(first).click();
              done({ off, moved });
            }));
          };
          step();
        });
      });
      go();
      expect(await page.evaluate(() => window.pressed)).toEqual({ off: [null, "true"], moved: 0 });
      await expect(rows.first()).toContainText("已批准");
      await expect.poll(() => waiting(request)).toBe("甲");
      await capture(page, "newcomer-grew-" + width);
    });

    test(width + "px 英文的按钮都写得全", async ({ page, request }) => {
      const config = await (await request.get("/api/v1/config", { headers })).json();
      expect((await request.patch("/api/v1/config", { headers, data: { ...config, language: "en" } })).ok()).toBeTruthy();
      const at = new Date(Date.now() + 3_600_000).toISOString();
      const goal = (n, more) => ({ mission_id: "mis_" + n, thread_id: "thr_" + n, generation: "g" + n, revision: 1, title: "Item " + n, detail: "Waiting", since: at, ...more });
      await amend(page, "**/api/v1/progress", (json) => ({ ...json, can_answer: true, owner: [goal(1, { phase: "waiting", ask_at: at }), goal(2, { phase: "confirm" }), goal(3, { phase: "failed", message_id: "msg_3", ask_at: at })] }));
      await visit(page, "/");
      await expect(page.locator("html")).toHaveAttribute("lang", "en-GB");
      for (const [path, title, n] of [["/", "", 7], ["/missions", "Item 1", 2], ["/missions", "Item 2", 2], ["/missions", "Item 3", 3]]) {
        await visit(page, path, title);
        const all = page.locator(path === "/" ? "[data-choices] button" : "[data-choices] button:not([aria-haspopup])");
        await expect(all).toHaveCount(n);
        // Fonts differ between systems. Wider letters must move a button to the next line, never cut its words.
        const wide = await page.addStyleTag({ content: "[data-choices] button { letter-spacing: 1px !important }" });
        expect(await all.evaluateAll((list) => list.flatMap((b) => [b, ...b.querySelectorAll("*")].filter((el) => el.scrollWidth > el.clientWidth + 1 && getComputedStyle(el).overflowX !== "visible").map(() => b.textContent)))).toEqual([]);
        await capture(page, "english-wide" + path.replace("/", "-") + title.slice(-1));
        await wide.evaluate((el) => el.remove());
        expect(await all.evaluateAll((list) => list.flatMap((b) => [b, ...b.querySelectorAll("*")].filter((el) => el.scrollWidth > el.clientWidth + 1 && getComputedStyle(el).overflowX !== "visible").map(() => b.textContent)))).toEqual([]);
        await capture(page, "english" + path.replace("/", "-") + title.slice(-1));
      }
    });

    test(width + "px 批准没办成的说法和事实一致：代理连不上、回音丢了，都不给看网页代码", async ({ page, request }) => {
      test.setTimeout(120_000);
      await send(request, "推送发布分支 [FAKE:APPROVAL]");
      await visit(page, "/");
      const card = page.locator("[data-owner-card]");
      const row = page.locator("[data-approval-row]");
      await expect(button(row, "批准")).toBeEnabled();
      await page.route("**/resolve", (r) => r.fulfill({ status: 502, contentType: "text/html", body: "<html><head><title>502 Bad Gateway</title></head><body><h1>502 Bad Gateway</h1></body></html>" }), { times: 1 });
      await page.route("**/api/v1/progress", (r) => r.abort());
      await button(row, "批准").click();
      await expect(card.getByRole("alert")).toContainText("没有连上 Alex");
      await expect(card).not.toContainText(/html|Bad Gateway/i);
      await capture(page, "gateway");
      await expect(button(row, "批准")).toBeEnabled();
      await page.unroute("**/api/v1/progress");
      await expect(card.getByRole("alert")).toHaveCount(0, { timeout: 30_000 });
      await expect(button(row, "批准")).toBeEnabled();
      // 已经批下去了，只是回音断在路上。
      await page.route("**/resolve", async (r) => { await r.fetch(); await r.abort("connectionreset"); });
      await button(row, "批准").click();
      await expect(card.getByRole("alert")).toHaveText("没收到回音，以下面的清单为准");
      await capture(page, "no-reply");
      await expect(row).toHaveCount(0);
      await expect(card.getByRole("alert")).toHaveCount(0);
    });

    test(width + "px 说下一步没等到回音，再按还是那一句：没交到的补上，交到了的写明，刷新后也一样，都只说一遍", async ({ page, request }) => {
      test.setTimeout(90_000);
      const id = await ready(request, "甲整理接口文档");
      const row = nextStep(page).locator("[data-row]");
      const dialog = page.getByRole("dialog", { name: "说下一步" });
      const words = dialog.getByLabel("你希望怎么做");
      const say = async (text) => {
        await button(row, "说下一步").click();
        await words.fill(text);
        await button(dialog, "交给原事项").click();
      };
      await visit(page, "/missions");
      // 路上断了，根本没交到。
      await page.route("**/answer", (r) => r.abort("connectionreset"), { times: 1 });
      await say("把第三节补上");
      await expect(dialog.getByRole("alert")).toHaveText("没等到回音，还不知道交到没有。再按一次还是这一句，不会说两遍。");
      await expect(words).toHaveValue("把第三节补上");
      await capture(page, "ask-unheard");
      await button(dialog, "交给原事项").click();
      await expect(dialog).toHaveCount(0);
      await expect.poll(() => heard(request, id, "把第三节补上")).toBe(1);
      // 交到了，回音断在路上。
      await page.route("**/answer", async (r) => { await r.fetch(); await r.abort("connectionreset"); }, { times: 1 });
      await say("再核对一遍附录");
      await expect(dialog).toContainText("「再核对一遍附录」刚才已经交到了，没有再说一遍。");
      await expect(words).toHaveValue("");
      await expect(dialog.getByRole("alert")).toHaveCount(0);
      await capture(page, "ask-arrived");
      await button(dialog, "返回").click();
      // 交到了，页面还没读到它往前走了，就又按了一次。
      let stale;
      await page.route("**/api/v1/progress", async (r) => r.fulfill({ json: (stale ??= await (await r.fetch()).json()) }));
      await reread(page);
      await page.route("**/answer", async (r) => { await r.fetch(); await r.abort("connectionreset"); }, { times: 1 });
      await say("目录也更新一下");
      await expect(dialog.getByRole("alert")).toContainText("没等到回音");
      await expect.poll(() => heard(request, id, "目录也更新一下")).toBe(1);
      await expect.poll(async () => (await progress(request)).owner.find((i) => i.mission_id === id)?.phase).toBe("confirm");
      await button(dialog, "交给原事项").click();
      await page.unroute("**/api/v1/progress");
      await reread(page);
      await expect(words.or(row)).not.toHaveCount(0);
      // 窗口关掉了，或者还开着但字已经清空。
      await expect.poll(() => words.evaluateAll((all) => all.map((one) => one.value).join(""))).toBe("");
      await page.waitForTimeout(1000);
      expect(await heard(request, id, "目录也更新一下")).toBe(1);
      // 没等到回音就刷新了，回来再点开。
      await visit(page, "/missions", "甲整理接口文档");
      await page.route("**/answer", async (r) => { await r.fetch(); }, { times: 1 });
      await say("最后写个摘要");
      await expect.poll(() => heard(request, id, "最后写个摘要")).toBe(1);
      await expect.poll(async () => (await progress(request)).owner.find((i) => i.mission_id === id)?.phase).toBe("confirm");
      await page.reload();
      await button(row, "说下一步").click();
      await expect(dialog).toContainText("「最后写个摘要」刚才已经交到了，没有再说一遍。");
      await expect(words).toHaveValue("");
      expect(await heard(request, id, "最后写个摘要")).toBe(1);
    });

    test(width + "px 写的时候别处又交代了，变的那一刻按下去不算；先写出变成了什么，停一下，再按才交给新的一版", async ({ page, request }) => {
      const id = await ready(request, "甲整理接口文档");
      await visit(page, "/");
      const row = page.locator("[data-row]").filter({ hasText: "甲整理接口文档" });
      await calm(row);
      await button(row, "说下一步").click();
      const dialog = page.getByRole("dialog", { name: "说下一步" });
      await dialog.getByLabel("你希望怎么做").fill("可以，就按这个发布");
      const versions = [];
      page.on("request", (r) => r.url().endsWith("/answer") && versions.push(r.postDataJSON().generation));
      const watched = page.evaluate(() => new Promise((done) => {
        const seen = {};
        const step = () => {
          // 手机上清单自己也在一个抽屉里。
          const yes = [...document.querySelectorAll("[role=dialog] button")].find((b) => b.textContent === "交给原事项"), box = yes.closest("[role=dialog]");
          const news = box.innerText.includes("有了变化");
          if (news && !seen.pressed) {
            seen.pressed = performance.now();
            yes.click();
          }
          if (!seen.told && box.innerText.includes("先别动线上的数据")) seen.told = performance.now();
          if (!seen.pressed || yes.getAttribute("aria-disabled")) return requestAnimationFrame(step);
          done({ still: performance.now() - seen.told > 600, text: box.innerText });
        };
        step();
      }));
      await post(request, `missions/${id}/instruct`, { request_id: "elsewhere", instruction: "改主意了，先别动线上的数据" });
      const { still, text } = await watched;
      expect(still, "写出来以后至少停这么久").toBe(true);
      expect(text).toMatch(/后来又交代了\s*「改主意了，先别动线上的数据」/);
      expect(text).toMatch(/最新的回答[^]*ack: /);
      await capture(page, "ask-changed");
      expect(versions, "变的那一刻按的不算").toEqual([]);
      const now = (await progress(request)).owner.find((i) => i.mission_id === id).generation;
      await button(dialog, "交给原事项").click();
      await expect(dialog).toHaveCount(0);
      expect(versions).toEqual([now]);
      await expect.poll(() => heard(request, id, "可以，就按这个发布")).toBe(1);
    });

    test(width + "px 没交到，别处又交代了，看过以后再按能交给新的一版；没读到变成了什么，不能按", async ({ page, request }) => {
      const id = await ready(request, "甲整理接口文档");
      await visit(page, "/missions");
      const dialog = page.getByRole("dialog", { name: "说下一步" });
      const go = button(dialog, "交给原事项");
      await page.route("**/answer", (r) => r.abort("connectionreset"), { times: 1 });
      await button(nextStep(page), "说下一步").click();
      await dialog.getByLabel("你希望怎么做").fill("把第三节补上");
      await go.click();
      await expect(dialog.getByRole("alert")).toContainText("没等到回音");
      let read;
      const held = new Promise((done) => (read = done));
      await page.route("**/api/v1/threads/thr_*", async (r) => { await held; await r.continue(); });
      await post(request, `missions/${id}/instruct`, { request_id: "elsewhere", instruction: "先别动线上的数据" });
      await expect(dialog.locator("[data-news]")).toBeVisible();
      await page.waitForTimeout(1500);
      await expect(go).toBeDisabled();
      read();
      await expect(dialog).toContainText("「先别动线上的数据」");
      await expect(go).toBeEnabled();
      await go.click();
      await expect(dialog).toHaveCount(0);
      await expect.poll(() => heard(request, id, "把第三节补上")).toBe(1);
      expect(await heard(request, id, "先别动线上的数据")).toBe(1);
    });

    test(width + "px 设备不在线，话已经收下排着，没等到回音：写明已经交到，不说交不出去", async ({ page, request, site, hubHome }) => {
      const online = async () => (await (await request.get("/api/v1/status", { headers })).json()).nodes_online;
      const own = join(hubHome, "laptop");
      await mkdir(own);
      const laptop = spawn(resolve(process.env.UX_BIN || "./bin/alex"), ["node", "up", "--hub-url", site.hub, "--name", "laptop", "--harnesses", "fake", "--token", await pair(request, "laptop")],
        { cwd: own, env: { PATH: process.env.PATH, HOME: own, ALEX_HOME: own, TMPDIR: tmpdir() }, stdio: "ignore" });
      let id;
      try {
        await expect.poll(online).toBe(2);
        id = await ready(request, "甲整理接口文档", { node: "laptop", cwd: own });
      } finally { laptop.kill(); }
      await expect.poll(online).toBe(1);
      await visit(page, "/missions");
      await button(nextStep(page), "说下一步").click();
      const dialog = page.getByRole("dialog", { name: "说下一步" });
      await dialog.getByLabel("你希望怎么做").fill("把第三节补上");
      await page.evaluate(() => {
        window.seen = new Set();
        const step = () => {
          window.seen.add(document.querySelector("[role=dialog]")?.innerText);
          requestAnimationFrame(step);
        };
        step();
      });
      // 变成了什么读得慢，读到以前也不能乱说。
      await page.route(/\/api\/v1\/missions\/mis_\w+$/, async (r) => { await new Promise((done) => setTimeout(done, 1000)); await r.continue(); });
      await page.route("**/answer", async (r) => { await r.fetch(); await r.abort("connectionreset"); }, { times: 1 });
      await button(dialog, "交给原事项").click();
      await expect(dialog).toContainText("「把第三节补上」刚才已经交到了，没有再说一遍。");
      expect((await page.evaluate(() => [...window.seen])).join("\n"), "一帧都不能说交不出去").not.toContain("交不出去");
      expect(await heard(request, id, "把第三节补上")).toBe(1);
      await expect(dialog).toContainText("还有话就到对话里说。");
      await expect(dialog.getByLabel("你希望怎么做")).toHaveValue("");
      await capture(page, "ask-queued");
    });

    test(width + "px 没等到回音就关了对话框，那一行上写着；还在路上的时候不写，补交到了就收走", async ({ page, request }) => {
      const id = await ready(request, "甲整理接口文档");
      await ready(request, "乙整理值班手册");
      await visit(page, "/missions", "甲整理接口文档");
      const row = nextStep(page);
      const lost = page.getByText("没等到回音，不知道送到没有");
      const dialog = page.getByRole("dialog", { name: "说下一步" });
      let cut;
      const held = new Promise((done) => (cut = done));
      await page.route("**/answer", async (r) => { await held; await r.abort("connectionreset"); }, { times: 1 });
      await button(row, "说下一步").click();
      await dialog.getByLabel("你希望怎么做").fill("把第三节补上，再把附录里的链接都核对一遍");
      await button(dialog, "交给原事项").click();
      await button(dialog, "返回").click();
      await expect(dialog).toHaveCount(0);
      await page.waitForTimeout(500);
      await expect(lost).toHaveCount(0);
      cut();
      await expect(row).toContainText("「把第三节补上，再把附录里的链接都核对一遍」");
      await expect(lost).toHaveCount(1);
      expect(await page.locator("main").evaluate((el) => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(1);
      await capture(page, "row-unheard");
      await visit(page, "/missions", "乙整理值班手册");
      await expect(button(row, "说下一步")).toBeVisible();
      await expect(lost, "别的那件不写").toHaveCount(0);
      await visit(page, "/missions", "甲整理接口文档");
      await expect(row).toContainText("没等到回音，不知道送到没有");
      await button(row, "说下一步").click();
      await expect(dialog.getByLabel("你希望怎么做")).toHaveValue("把第三节补上，再把附录里的链接都核对一遍");
      await button(dialog, "交给原事项").click();
      await expect(dialog).toHaveCount(0);
      await expect(lost).toHaveCount(0);
      await expect.poll(() => heard(request, id, "把第三节补上，再把附录里的链接都核对一遍")).toBe(1);
    });

    test(width + "px 其实送到了、没等到回音就关了对话框，做完又等你时那一行不再说不知道；没送到的能点不管它了", async ({ page, request }) => {
      const id = await ready(request, "甲整理接口文档");
      await visit(page, "/missions");
      const row = nextStep(page).locator("[data-row]");
      const lost = row.getByText("不知道送到没有");
      const dialog = page.getByRole("dialog", { name: "说下一步" });
      const words = dialog.getByLabel("你希望怎么做");
      const say = async (text) => {
        await button(row, "说下一步").click();
        await words.fill(text);
        await expect(button(dialog, "交给原事项")).toBeEnabled();
        await button(dialog, "交给原事项").click();
        await expect(dialog.getByRole("alert").or(dialog.locator("[data-news]")).first()).toBeVisible();
      };
      const asks = () => expect.poll(async () => (await progress(request)).owner.some((i) => i.mission_id === id)).toBe(true);
      let cut;
      const held = new Promise((done) => (cut = done));
      await page.route("**/answer", async (r) => { await r.fetch(); await held; await r.abort("connectionreset"); }, { times: 1 });
      await button(row, "说下一步").click();
      await words.fill("把第三节补上");
      await button(dialog, "交给原事项").click();
      await button(dialog, "返回").click();
      cut();
      await expect.poll(() => heard(request, id, "把第三节补上")).toBe(1);
      await asks();
      await expect(row).toBeVisible();
      await expect(lost).toHaveCount(0);
      // 刚打开、还没读到的时候也不说。
      await page.addInitScript(() => {
        const step = () => {
          window.unsure ||= !!document.querySelector("[data-row]")?.innerText.includes("不知道送到没有");
          requestAnimationFrame(step);
        };
        step();
      });
      await page.route(/\/api\/v1\/missions\/mis_\w+$/, async (r) => { await new Promise((done) => setTimeout(done, 800)); await r.continue(); });
      const read = page.waitForResponse(/\/api\/v1\/missions\/mis_\w+$/);
      await page.reload();
      await expect(row).toBeVisible();
      await read;
      await page.waitForTimeout(300);
      expect(await page.evaluate(() => window.unsure)).toBe(false);
      await button(row, "说下一步").click();
      await expect(dialog).toContainText("「把第三节补上」刚才已经交到了，没有再说一遍。");
      await expect(words).toHaveValue("");
      await button(dialog, "返回").click();
      await page.route("**/answer", (r) => r.abort("connectionreset"), { times: 1 });
      await say("再加一段说明");
      await button(dialog, "返回").click();
      await expect(row).toContainText("没等到回音，不知道送到没有「再加一段说明」");
      await capture(page, "row-drop");
      await button(row, "不管它了").click();
      await expect(lost).toHaveCount(0);
      await page.reload();
      await expect(row).toBeVisible();
      await expect(lost).toHaveCount(0);
      await button(row, "说下一步").click();
      await expect(words).toHaveValue("");
      expect(await heard(request, id, "再加一段说明")).toBe(0);
    });

    test(width + "px 上一回说过一样的话，这一回没交到，不说成已经交到，再按能补上；别处交代的只列一遍，自动推进的步骤不算", async ({ page, request }) => {
      const id = await ready(request, "甲整理接口文档");
      const asks = () => expect.poll(async () => (await progress(request)).owner.some((i) => i.mission_id === id)).toBe(true);
      // 自动推进派的一步，约定的数据。
      await amend(page, /\/api\/v1\/missions\/mis_\w+$/, (json) => ({ ...json, mailbox: [...(json.mailbox ?? []), { id: "adv", advance: {}, instruction: "核对目标并决定下一步", status: "done", enqueued_at: new Date(Date.now() + 1000).toISOString() }] }));
      await visit(page, "/missions");
      const dialog = page.getByRole("dialog", { name: "说下一步" });
      const go = button(dialog, "交给原事项");
      const say = async () => {
        await button(nextStep(page), "说下一步").click();
        await dialog.getByLabel("你希望怎么做").fill("继续");
        await expect(go).toBeEnabled();
        await go.click();
      };
      await say();
      await expect(dialog).toHaveCount(0);
      await expect.poll(() => heard(request, id, "继续")).toBe(1);
      await asks();
      await page.waitForTimeout(1500);
      await page.route("**/answer", (r) => r.abort("connectionreset"), { times: 1 });
      await say();
      await expect(dialog.getByRole("alert")).toContainText("没等到回音");
      await post(request, `missions/${id}/instruct`, { request_id: "elsewhere", instruction: "先别动线上的数据" });
      const news = dialog.locator("[data-news]");
      await expect(news).toContainText("「先别动线上的数据」");
      await asks();
      await expect(news).toContainText("看过以后再按一次");
      expect((await news.innerText()).split("后来又交代了").length - 1).toBe(1);
      await expect(news).not.toContainText("核对目标并决定下一步");
      await expect(dialog).not.toContainText("刚才已经交到了");
      await expect(dialog.getByLabel("你希望怎么做")).toHaveValue("继续");
      await expect(go).toBeEnabled();
      await go.click();
      await expect.poll(() => heard(request, id, "继续")).toBe(2);
    });

    test(width + "px 写的时候别处已经确认做完，写明不在等你了，不能再交，字还在", async ({ page, request }) => {
      const id = await ready(request, "甲整理接口文档");
      await visit(page, "/");
      const row = page.locator("[data-row]").filter({ hasText: "甲整理接口文档" });
      await calm(row);
      await button(row, "说下一步").click();
      const dialog = page.getByRole("dialog", { name: "说下一步" });
      await dialog.getByLabel("你希望怎么做").fill("再补一段");
      const item = (await progress(request)).owner.find((i) => i.mission_id === id);
      await post(request, `missions/${id}/workspace`, { revision: item.revision, action: "complete", checked: [0] });
      await expect(dialog).toContainText("你写的时候这件事已经不在等你了");
      await expect(dialog.getByLabel("你希望怎么做")).toHaveValue("再补一段");
      await page.waitForTimeout(900);
      await expect(button(dialog, "交给原事项")).toBeDisabled();
      await expect(dialog.getByRole("link", { name: "打开对话" })).toHaveAttribute("href", "/c/" + item.thread_id);
      await capture(page, "ask-gone");
    });

    test(width + "px 在对话页里也能说下一步", async ({ page, request }) => {
      const id = await ready(request, "甲整理接口文档");
      const { thread_id } = (await progress(request)).owner.find((i) => i.mission_id === id);
      await page.goto("/c/" + thread_id);
      await button(page.getByRole("region", { name: "这件事等你决定" }), "说下一步").click();
      const dialog = page.getByRole("dialog", { name: "说下一步" });
      await dialog.getByLabel("你希望怎么做").fill("把第三节补上");
      await button(dialog, "交给原事项").click();
      await expect(dialog).toHaveCount(0);
      await expect.poll(() => heard(request, id, "把第三节补上")).toBe(1);
    });

    test(width + "px 对话页里别的步骤一直在出内容，批准的位置没动，就一直按得动，一按就办", async ({ page, request, site }) => {
      test.setTimeout(60_000);
      const laptop = await connect(site.hub, "laptop", await pair(request, "laptop"));
      const id = await send(request, "同时派三个助手查三个仓库", { node: "laptop" });
      const turn = await laptop.turn();
      const step = (i) => {
        const at = { id: "t" + i, kind: "command", tool: "shell", target: "make bench " + i };
        const text = "第 " + i + " 段：查到了一处要改的地方，先记下来。\n\n";
        laptop.report(turn, "tool.started", { ...at, status: "running" });
        laptop.report(turn, "tool.completed", { ...at, status: "ok" });
        laptop.report(turn, "assistant.delta", { text, delta: text });
      };
      laptop.report(turn, "session.started", {});
      for (let i = 0; i < 14; i++) step(i);
      laptop.report(turn, "approval.requested", { approval_id: "apr_par", kind: "tool_perm", payload: JSON.stringify({ tool: "Bash", args: { command: "git push origin main" } }) });
      await page.goto("/c/" + id);
      const card = page.locator("[data-approval-card]");
      await expect(button(card, "批准")).toBeEnabled();
      await page.waitForTimeout(1200);
      await page.evaluate(() => {
        window.seen = [];
        const step = () => {
          const b = [...document.querySelectorAll("[data-approval-card] [data-choices] button")].at(0);
          window.seen.push([b.getBoundingClientRect().top, b.getAttribute("aria-disabled") === "true"]);
          window.watching = requestAnimationFrame(step);
        };
        step();
      });
      for (let i = 20; i < 28; i++) {
        step(i);
        await page.waitForTimeout(700);
      }
      await expect(page.locator("main")).toContainText("第 27 段");
      const seen = await page.evaluate(() => (cancelAnimationFrame(window.watching), window.seen));
      const tops = seen.map(([top]) => top);
      expect(Math.max(...tops) - Math.min(...tops), "按钮在屏幕上没动").toBeLessThan(3);
      expect(seen.filter(([, off]) => off), "一直按得动").toHaveLength(0);
      const pressed = page.waitForRequest("**/apr_par/resolve", { timeout: 2000 });
      step(28);
      await page.mouse.click(...(await centre(button(card, "批准"))));
      await pressed;
      laptop.leave();
    });

    test(width + "px 切走的时候清单变了，回来先不收点击，过一会儿才按得动", async ({ page, request }) => {
      await asks(request, "甲乙丙丁", await goal(request, "/missions"));
      await expect.poll(() => waiting(request)).toHaveLength(4);
      for (const path of ["/missions", "/"]) {
        await visit(page, path);
        const rows = page.locator("[data-approval-row]");
        const names = async () => (await rows.evaluateAll((all) => all.map((row) => row.dataset.row))).map((key) => nameOf(key));
        await expect(button(rows.first(), "批准")).toBeEnabled();
        const drawer = path === "/" && width === 390;
        // 抽屉里放不下三张卡，先滚到底：少了下面一条，浏览器往回滚，上面的才会落下来。
        if (drawer) await rows.first().evaluate((el) => { const pane = el.closest(".rsheet-body"); pane.scrollTop = pane.scrollHeight; });
        await page.waitForTimeout(900);
        const [first, second, third] = await names();
        const top = async () => (await button(rows.nth(1), "批准").boundingBox()).y;
        const was = await top();
        // 手机首页看的是下面少一条，别处是少了上面一条，下面的顶上来。
        const [gone, next] = drawer ? [third, second] : [first, third];
        const see = (to) => page.evaluate((to) => {
          Object.defineProperty(document, "visibilityState", { configurable: true, get: () => to });
          Object.defineProperty(document, "hidden", { configurable: true, get: () => to === "hidden" });
          document.dispatchEvent(new Event("visibilitychange"));
        }, to);
        // 没变过，回来就能按。
        await see("hidden");
        await page.waitForTimeout(300);
        await see("visible");
        await expect(button(rows.nth(1), "批准")).toBeEnabled({ timeout: 100 });
        await see("hidden");
        const it = (await progress(request)).owner.find((i) => called.get(i.thread_id) === gone);
        await post(request, `approvals/${it.approval_id}/resolve`, { approved: true });
        await expect.poll(names).not.toContain(gone);
        expect((await names())[1]).toBe(next);
        await page.waitForTimeout(1500);
        const left = await waiting(request);
        if (drawer) expect(Math.abs((await top()) - was), "这一条在屏幕上挪了").toBeGreaterThan(20);
        // 他走开以后，这一条挪了地方。
        await button(rows.nth(1), "批准").scrollIntoViewIfNeeded();
        const spot = await centre(button(rows.nth(1), "批准"));
        await see("visible");
        await page.waitForTimeout(200);
        await page.mouse.click(...spot);
        await expect(rows.nth(1).locator("[data-early]")).toHaveText("清单刚变过，这一下没算，请再按一次");
        await page.waitForTimeout(300); // 等它完全显出来
        if (path === "/") await capture(page, "back-early");
        await page.waitForTimeout(400);
        expect(await waiting(request), "回来马上按的不算").toBe(left);
        if (path === "/") {
          await page.mouse.click(...spot);
          await expect(rows.nth(1)).toContainText("已批准");
          expect(await waiting(request)).toBe(left.replace(next, ""));
        }
      }
    });

    test(width + "px 上面变高和按下去赶在同一刻，按到的那一条不办", async ({ page, request }) => {
      await asks(request, "甲乙丙", await goal(request, "/missions"));
      await visit(page, "/missions");
      const rows = page.locator("[data-approval-row]");
      await expect(rows).toHaveCount(3);
      await page.waitForTimeout(900);
      const hit = await rows.nth(1).evaluate((el) => {
        const yes = (row) => [...row.querySelectorAll("[data-choices] button")].at(0).getBoundingClientRect();
        const spot = yes(el), above = el.previousElementSibling;
        // 把上一条正好推到手指下面，浏览器还没来得及画。
        el.closest("[data-next]").style.paddingTop = spot.top - yes(above).top + "px";
        const button = document.elementFromPoint(spot.x + spot.width / 2, spot.y + spot.height / 2).closest("button");
        button.click();
        return [button.textContent, button.closest("[data-row]") === above];
      });
      expect(hit).toEqual(["批准", true]);
      await page.waitForTimeout(500);
      expect(await waiting(request)).toHaveLength(3);
    });

    test(width + "px 一条交代过又回来等你，按钮刚拿回来的那一会儿不收点击", async ({ page, request }) => {
      await ready(request, "甲整理接口文档");
      await visit(page, "/missions");
      const row = page.locator("[data-row]");
      await button(row, "说下一步").click();
      const dialog = page.getByRole("dialog", { name: "说下一步" });
      await dialog.getByLabel("你希望怎么做").fill("把第三节补上");
      const back = page.evaluate(() => new Promise((done) => {
        let said = false;
        const step = () => {
          const row = document.querySelector("[data-row]");
          said ||= row?.dataset.said !== undefined;
          if (!said || !row || row.dataset.said !== undefined) return requestAnimationFrame(step);
          requestAnimationFrame(() => {
            const yes = [...row.querySelectorAll("[data-choices] button")].at(0);
            yes.click();
            done([yes.textContent, yes.getAttribute("aria-disabled")]);
          });
        };
        step();
      }));
      await button(dialog, "交给原事项").click();
      expect(await back).toEqual(["确认做完", "true"]);
      await page.waitForTimeout(500);
      expect(await waiting(request)).toBe("甲");
    });

    test(width + "px 整页上面多出一条，把清单推下去，按钮也先按不了；手机首页的清单停在底部，上面多什么都推不动它", async ({ page, request }) => {
      await send(request, "甲：推送发布分支 [FAKE:APPROVAL]");
      for (const path of ["/missions", "/"]) {
        await visit(page, path);
        const row = page.locator("[data-approval-row]");
        await expect(button(row, "批准")).toBeEnabled();
        await page.waitForTimeout(900);
        const [before, after, off] = await row.evaluate((el) => new Promise((done) => {
          const yes = [...el.querySelectorAll("[data-choices] button")].find((b) => b.textContent === "批准"), home = location.pathname === "/" && document.querySelector(".look"), above = document.querySelector("[data-next]")?.previousElementSibling;
          const from = yes.getBoundingClientRect().top;
          if (home) home.style.marginTop = "44px";
          else above.style.height = above.offsetHeight + 44 + "px";
          let left = 9; // 和上面一样，数帧
          const step = () => {
            const off = yes.getAttribute("aria-disabled");
            if (off === "true" || !--left) done([from, yes.getBoundingClientRect().top, off]);
            else requestAnimationFrame(step);
          };
          requestAnimationFrame(step);
        }));
        if (path === "/" && width === 390) {
          expect(Math.abs(after - before)).toBeLessThan(1);
          expect(off).toBe(null);
        } else {
          expect(after - before).toBeGreaterThan(40);
          expect(off).toBe("true");
        }
        await expect(button(row, "批准")).toBeEnabled();
      }
    });

    test(width + "px 刚批完就换到别的对话，那边不出现这边的“已批准”", async ({ page, request }) => {
      const [a, b] = [await send(request, "甲：推送发布分支 [FAKE:APPROVAL]"), await send(request, "乙：删掉旧分支 [FAKE:APPROVAL]")];
      const card = page.locator("[data-approval-card]");
      await page.goto("/c/" + b);
      await expect(card).toContainText("git push");
      const read = page.waitForResponse("**/api/v1/threads/" + a + "?*");
      await page.evaluate((to) => history.pushState(null, "", to), "/c/" + a);
      await read;
      await page.waitForTimeout(300);
      // 写着「已批准」的那一两秒里换过去，那边头一眼就得是它自己的。
      const there = page.evaluate((b) => new Promise((done) => {
        let back = false;
        const step = () => {
          const main = document.querySelector("main").innerText;
          if (!back && main.includes("已批准")) {
            back = true;
            history.back();
          } else if (back && location.pathname.endsWith(b) && document.querySelector("[data-approval-card] [data-choices] button")) {
            return requestAnimationFrame(() => done([document.querySelectorAll("[data-approval-card]").length, document.querySelector("main").innerText.includes("已批准")]));
          }
          requestAnimationFrame(step);
        };
        step();
      }), b);
      await button(card, "批准").click();
      expect(await there).toEqual([1, false]);
      expect(await waiting(request)).toBe("乙");
    });

    test(width + "px 对话页里确认做完没成要写明，再按一次能成", async ({ page, request }) => {
      const id = await ready(request, "整理接口文档");
      const item = (await progress(request)).owner.find((i) => i.mission_id === id);
      await page.goto("/c/" + item.thread_id);
      const region = page.getByRole("region", { name: "这件事等你决定" });
      await page.route("**/workspace", (r) => r.fulfill({ status: 409, contentType: "text/plain", body: "正在检查结果，检查完再确认。" }), { times: 1 });
      const confirm = button(region, "确认做完");
      const path = "/api/v1/missions/" + id + "/workspace";
      const replies = [];
      page.on("response", r => {
        if (r.request().method() === "POST" && new URL(r.url()).pathname === path)
          replies.push([r.status(), r.request().postDataJSON().action]);
      });
      // A rejection adds a line above the button. On a phone, scrolling it
      // back into view during the click would legitimately trigger the
      // movement guard. Move first, and only click a fully visible, live row.
      const readyToConfirm = async () => {
        await confirm.scrollIntoViewIfNeeded();
        await settledPanel(region);
        await expect(confirm).toBeInViewport({ ratio: 1 });
        await expect(confirm).toBeEnabled();
      };
      await readyToConfirm();
      await confirm.click();
      await expect(region.getByRole("alert")).toHaveText("正在检查结果，检查完再确认。");
      expect(replies).toEqual([[409, "complete"]]);
      await readyToConfirm();
      await capture(page, "refused");
      await confirm.click();
      await expect(region).toContainText("已确认做完");
      await capture(page, "confirmed");
      await expect.poll(() => waiting(request)).toBe("");
      expect(replies).toEqual([[409, "complete"], [200, "complete"]]);
    });
  });

test.describe("域名入口", () => {
  test.use({ entry: "domain" });

  test("事项页上办完一件，接着开下一件；下一件的按钮先不收点击，新来的不把看着的那件换掉", async ({ page, request }) => {
    await ask(request, "乙：删掉旧的发布分支");
    await ask(request, "甲：推送发布分支");
    await visit(page, "/missions");
    const row = page.locator("[data-approval-row]"), now = async () => nameOf(await row.getAttribute("data-row"));
    await expect(itemRow(page)).toHaveCount(2);
    expect(await now(), "后来的在上面，先开它").toBe("甲");
    await ask(request, "丙：清掉旧的缓存");
    await expect(itemRow(page)).toHaveCount(3);
    expect(await now(), "新来的排在上面，开着的还是它").toBe("甲");
    await expect(button(row, "批准")).toBeEnabled();
    await button(row, "批准").click();
    await expect(row).toContainText("已批准");
    // 换到下一件那一刻，一帧都不差地按下去。
    const first = await row.getAttribute("data-row");
    const pressed = await page.evaluate((first) => new Promise((done) => {
      const step = () => {
        const next = document.querySelector("[data-approval-row]");
        const yes = next && next.dataset.row !== first && [...next.querySelectorAll("button")].find((b) => b.textContent === "批准");
        if (!yes) return requestAnimationFrame(step);
        yes.click();
        done(yes.getAttribute("aria-disabled"));
      };
      step();
    }), first);
    expect(pressed).toBe("true");
    await page.waitForTimeout(500);
    expect(await waiting(request)).toBe("丙乙".split("").sort().join(""));
    await expect(button(row, "批准")).toBeEnabled();
  });

  test("用键盘批准，焦点留在这一条，收走后到下一条，再按回车不会批准别的", async ({ page, request }) => {
    await asks(request, "甲乙", await goal(request, "/missions"));
    await visit(page, "/missions");
    const rows = page.locator("[data-approval-row]");
    await expect(rows).toHaveCount(2);
    const focused = async () => nameOf(await page.evaluate(() => document.activeElement?.closest("[data-approval-row]")?.dataset.row));
    await expect(button(rows.first(), "批准")).toBeEnabled();
    await button(rows.first(), "批准").focus();
    await page.keyboard.press("Enter");
    await expect(rows.first()).toContainText("已批准");
    expect(await focused()).toBe("甲");
    await page.keyboard.press("Enter");
    await expect(rows).toHaveCount(1);
    expect(await focused()).toBe("乙");
    await capture(page, "next");
    await page.keyboard.press("Enter");
    await page.waitForTimeout(800);
    expect(await waiting(request)).toBe("乙");
    // 从这一条接着往下走，不用从页面开头走起。
    for (let i = 0; i < 4 && (await page.evaluate(() => document.activeElement.textContent)) !== "批准"; i++) await page.keyboard.press("Tab");
    await page.keyboard.press("Enter");
    await expect(rows.first()).toContainText("已批准");
    await expect(rows).toHaveCount(0);
    await capture(page, "last");
    expect(await page.evaluate(() => document.activeElement.textContent)).toContain("已批准「");
  });

  for (const path of ["/", "/missions"]) test((path === "/" ? "首页" : "事项页") + "按下去一直没有回音，半分钟内就说没收到回音，清单接着能用", async ({ page, request }) => {
    test.setTimeout(90_000);
    // 单条审批保留真实墙钟，和下面的并发超时对照。
    await send(request, "甲：推送发布分支 [FAKE:APPROVAL]");
    await visit(page, path);
    const row = page.locator("[data-approval-row]");
    await expect(button(row, "批准")).toBeEnabled();
    await page.route("**/resolve", () => {}, { times: 1 });
    await button(row, "批准").click();
    await expect(page.locator(path === "/" ? "[data-owner-card]" : "[data-next]").getByRole("alert")).toHaveText("没收到回音，以下面的清单为准", { timeout: 32_000 });
    await expect(button(row, "批准")).toBeEnabled();
    await button(row, "批准").click();
    await expect(row).toContainText("已批准");
  });

  test("先放着、确认做完、说下一步都一直没有回音，半分钟内各自写出来，都还能再按", async ({ page, request }) => {
    test.setTimeout(120_000);
    await page.clock.install();
    await fail(request, "甲整理值班手册");
    for (const title of ["乙整理接口文档", "丙整理发布说明"]) await ready(request, title);
    await visit(page, "/");
    const row = (name) => page.locator("[data-owner-card] [data-row]").filter({ hasText: name });
    // 对话框开着，后面的清单读屏读不到，按名字找就得算上它们。
    const behind = (name, act) => row(name).getByRole("button", { name: act, exact: true, includeHidden: true });
    await expect(page.locator("[data-owner-card] [data-row]")).toHaveCount(3);
    await expect(button(row("甲整理"), "先放着")).toBeEnabled();
    const targets = ["**/seen", "**/workspace", "**/answer"];
    for (const path of targets) await page.route(path, () => {}, { times: 1 });
    await button(row("丙整理"), "说下一步").click();
    const dialog = page.getByRole("dialog", { name: "说下一步" });
    await dialog.getByLabel("你希望怎么做").fill("把第三节补上");
    // 三个操作在同一时刻交出。确认请求都已发出，再推进浏览器的超时时钟。
    const started = await page.evaluate(() => Date.now() + 1000);
    await page.clock.pauseAt(new Date(started));
    const sent = Promise.all(targets.map(path => page.waitForRequest(path)));
    await button(dialog, "交给原事项").click();
    await behind("甲整理", "先放着").dispatchEvent("click");
    await behind("乙整理", "确认做完").dispatchEvent("click");
    await sent;
    await page.clock.runFor(100);
    await expect(row("甲整理").locator("[aria-busy=true]")).toHaveCount(1);
    await expect(row("乙整理").locator("[aria-busy=true]")).toHaveCount(1);
    await page.clock.fastForward(24_999 - 100);
    await expect(row("甲整理").locator("[aria-busy=true]")).toHaveCount(1);
    await expect(row("乙整理").locator("[aria-busy=true]")).toHaveCount(1);
    await expect(dialog.getByRole("alert")).toHaveCount(0);
    await page.clock.runFor(1);
    await page.clock.resume();
    await expect(dialog.getByRole("alert")).toContainText("没等到回音", { timeout: 32_000 });
    await expect(behind("甲整理", "先放着")).toBeEnabled({ timeout: 5000 });
    await expect(behind("乙整理", "确认做完")).toBeEnabled({ timeout: 5000 });
    await expect(page.locator("[data-owner-card]").getByRole("alert", { includeHidden: true })).toHaveText("没收到回音，以下面的清单为准");
    expect(await page.evaluate(() => Date.now()) - started).toBeLessThanOrEqual(32_000);
    await button(dialog, "交给原事项").click();
    await expect(dialog).toHaveCount(0);
    await button(row("甲整理"), "先放着").click();
    await button(row("乙整理"), "确认做完").click();
    await expect.poll(() => waiting(request)).not.toMatch(/[甲乙]/);
  });

  test("第一条收走时第二条还在办，办好以后也留在原来的位置", async ({ page, request }) => {
    await asks(request, "甲乙丙");
    await visit(page, "/");
    const rows = page.locator("[data-approval-row]");
    await expect(rows).toHaveCount(3);
    const names = async () => (await rows.allInnerTexts()).map((text) => text.match(/[甲乙丙]/)[0]).join("");
    await button(rows.nth(0), "批准").click();
    await expect(rows.nth(0)).toContainText("已批准");
    await page.route("**/resolve", async (r) => {
      await new Promise((done) => setTimeout(done, 6000));
      await r.fallback();
    });
    await button(rows.nth(1), "批准").click();
    await expect.poll(names).toBe("乙丙");
    await expect(rows.filter({ hasText: "乙：" })).toContainText("已批准", { timeout: 15_000 });
    expect(await names()).toBe("乙丙");
    await expect.poll(names).toBe("丙");
  });

  test("正收走的那一下它又回到清单里，还看得见，按钮也在（约定的数据）", async ({ page }) => {
    // 收走的动画放慢，好赶在中间让它回来。
    await page.addInitScript(() => {
      const animate = Element.prototype.animate;
      Element.prototype.animate = function (frames, how) {
        const slow = this.matches("[data-row]") && how?.duration === 200;
        if (slow) window.folding = true;
        return animate.call(this, frames, slow ? { ...how, duration: 3000 } : how);
      };
    });
    let there = [made(1), made(2)];
    await amend(page, "**/api/v1/progress", (json) => ({ ...json, can_answer: true, owner: there }));
    await page.route("**/api/v1/progress/seen", (r) => {
      there = [made(2)];
      return r.fulfill({ json: {} });
    });
    await visit(page, "/missions", "第 1 件");
    const rows = page.locator("[data-row]");
    await expect(rows).toHaveCount(1);
    await button(rows.first(), "先放着").click();
    await expect(rows.first()).toContainText("已收起");
    await page.waitForFunction(() => window.folding);
    there = [made(1), made(2)];
    await reread(page);
    await expect(button(rows.first(), "先放着")).toBeEnabled({ timeout: 10_000 });
    await expect(rows).toHaveCount(1);
    await expect.poll(() => rows.first().evaluate((el) => [el.offsetHeight > 60, getComputedStyle(el).opacity, getComputedStyle(el).overflow])).toEqual([true, "1", "visible"]);
    await capture(page, "came-back");
  });

  test("定时任务的一条写明类别，点名字到它那一页；说明里写了没做完就不再标一遍（约定的数据）", async ({ page }) => {
    const since = new Date(Date.now() - 3_600_000).toISOString();
    const missed = (n, path) => ({ trigger_id: "trg_" + n, trigger_name: "晨报", path, title: "第 " + n + " 个晨报", phase: "failed", detail: "「第 " + n + " 个晨报」没有按时运行。", since });
    await amend(page, "**/api/v1/progress", (json) => ({ ...json, can_answer: true, owner: [
      missed(1, "/automations"), { ...missed(2, "/c/thr_x"), thread_id: "thr_x" },
      { thread_id: "thr_y", message_id: "msg_y", title: "同步账单", phase: "failed", detail: "没做完：模型服务暂时不可用。稍后再说一次就会接着做。", since, unassigned: true },
    ] }));
    for (const path of ["/", "/missions"]) {
      await visit(page, path);
      const rows = page.locator("[data-owner-card] [data-progress-card]"), at = async (i, title) => {
        if (path === "/") return rows.nth(i);
        await openItem(page, title, { view: "mine" });
        return nextStep(page).locator("[data-progress-card]");
      };
      if (path === "/") await expect(rows).toHaveCount(3);
      else await expect(itemRow(page)).toHaveCount(3);
      for (const [i, to, name] of [[0, "/automations", "打开自动化"], [1, "/c/thr_x", "打开对话"]]) {
        const row = await at(i, "第 " + (i + 1) + " 个晨报");
        await expect(row).toContainText("定时任务");
        await expect(path === "/" ? row.getByTitle(name) : row.getByRole("link", { name })).toHaveAttribute("href", to);
        // 事项页上，开了对话的那条两处都去得了，各去各的。
        await expect(row.getByRole("link")).toHaveCount(path === "/" ? 1 : i + 1);
        if (path !== "/") await expect(row.getByRole("link", { name: "打开自动化" })).toHaveAttribute("href", "/automations");
      }
      expect((await (await at(2, "同步账单")).innerText()).match(/没做完/g)).toHaveLength(1);
      await capture(page, "trigger" + path.replace("/", "-"));
    }
  });

  test("还在检查的事项，验收并完成先不能按，写明为什么（约定的数据）", async ({ page, request }) => {
    const { mission } = await post(request, "missions", { title: "整理接口文档", goal: "整理接口文档" });
    const path = "/missions/" + mission.ID;
    await amend(page, "**/api/v1" + path, (json) => ({ ...json, delivery: { ...json.delivery, unfinished: "有改动正在检查，还没有提交" } }));
    await page.goto(path + "?tab=check");
    await expect(page.locator("main")).toContainText("有改动正在检查，还没有提交");
    await expect(button(page, "验收并完成")).toBeDisabled();
    await capture(page, "checking");
    await page.unroute("**/api/v1" + path);
    await page.goto(path + "?tab=check");
    await expect(button(page, "验收并完成")).toBeEnabled();
  });
});
