import { laptop } from "./device.js";
import { clearDraws, countDraws, draws } from "./draws.js";
import { test, expect, capture } from "./fixture.js";
import { within } from "./home.js";
import { showAll } from "./sidebar.js";

// 一边写一边看：只画正在写的那一段。插话、翻到别处、切走、断网，写出来的字都不少、不重、不跑到别人那里。
test.use({ here: false });

const headers = { "X-Alex-Web": "1" };
const talked = (page) => page.locator("[data-talk]");
const writing = (page) => page.locator("main [data-writing]");
const sentences = (name, n) => Array.from({ length: n }, (_, i) => `${name}${i + 1}句写完。`);
const gap = (page) => page.locator("[data-talk], [data-timeline]").evaluate((el) => el.scrollHeight - el.scrollTop - el.clientHeight);

const ask = async (request, prompt, more, desk) => {
  const sent = desk ? await request.post("/api/v1/intake/send", { headers, data: { prompt } })
    : await request.post("/api/v1/chat/send", { headers, data: { prompt, harness: "fake", ...more } });
  expect(sent.ok(), await sent.text()).toBeTruthy();
  return (await sent.json()).thread_id;
};
const idle = (request, id) => expect.poll(async () => (await (await request.get("/api/v1/threads/" + id, { headers })).json()).thread.Status).toBe("completed");
/** 开一条已经说过一轮的对话，再说一句，等执行器接手。 */
async function begin(request, device, words = "整理值班手册", desk = false) {
  const first = device.turn(), id = await ask(request, words, {}, desk);
  (await first).ends("以前的回答。");
  await idle(request, id);
  const next = device.turn();
  expect(await ask(request, "接着写长的一份", { thread_id: id }, desk)).toBe(id);
  return { id, turn: await next };
}

/** 每画一帧记一次：main 里写着什么、离最下面多远。回看时每句话出现过就不再少，也没有两份。 */
const film = (page) => page.evaluate(() => {
  window.film = [];
  const look = () => {
    const pane = document.querySelector("[data-talk], [data-timeline]");
    if (pane) window.film.push({
      text: [...pane.querySelectorAll("[data-user-message], [data-turn-answer], [data-turn-progress], [data-system-notice]")].map((el) => el.textContent).join("\n"),
      gap: pane.scrollHeight - pane.scrollTop - pane.clientHeight, top: pane.scrollTop, talk: pane.dataset.talk,
    });
    window.filming = requestAnimationFrame(look);
  };
  look();
});
/** 拍到写着 last 的那一帧为止。 */
async function developed(page, last) {
  await page.waitForFunction((last) => window.film.at(-1)?.text.includes(last), last);
  return page.evaluate(() => (cancelAnimationFrame(window.filming), window.film));
}
function steady(frames, all) {
  expect(frames.length).toBeGreaterThan(5);
  const wrong = [];
  for (const words of all) {
    let seen = false;
    frames.forEach(({ text }, i) => {
      const times = text.split(words).length - 1;
      if (times > 1 || (seen && !times)) wrong.push([i, words, times]);
      seen ||= times > 0;
    });
    if (!seen) wrong.push([words, "从没出现"]);
  }
  expect(wrong.slice(0, 5), "写出来的字没有少一帧，也没有两份").toEqual([]);
}
const write = async (page, turn, words, every = 30) => {
  for (const it of words) {
    turn.writes(it);
    await page.waitForTimeout(every);
  }
};

// 主会话在首页摊开着写；别的对话平时在首页只有一张卡，中间插过话才把过程也列出来。
for (const where of ["对话页", "首页的主会话", "首页上插过话的一条"])
test(`写着的时候，已经说完的几行和做完的几步一次也不重画：${where}`, async ({ page, request, site }) => {
  await countDraws(page);
  const desk = where === "首页的主会话", home = where !== "对话页";
  if (desk) expect((await request.put("/api/v1/desk", { headers, data: { on: true } })).ok()).toBeTruthy();
  const device = await laptop(request, site, { desk });
  try {
    const { id, turn } = await begin(request, device, undefined, desk);
    if (home && !desk) await ask(request, "另外补一句", { thread_id: id });
    for (const step of ["a1", "a2", "a3"]) {
      turn.uses(step, "echo " + step);
      turn.used(step, "echo " + step, "ok");
    }
    turn.writes("开头。");
    await page.goto(home ? "/" : "/c/" + id);
    await expect(writing(page)).toContainText("开头。");
    await expect(writing(page).locator("[data-steps]")).toBeVisible();
    await page.waitForTimeout(1500);
    let round = 0;
    // 页面十秒问一次状态，问到的那一下整页会画一次。碰上了就再来一轮。
    await expect(async () => {
      const words = sentences(`第 ${++round} 轮第 `, 60);
      await clearDraws(page);
      await write(page, turn, words, 20);
      await expect(writing(page)).toContainText(words.at(-1));
      const lines = Object.entries((await draws(page)).lines), at = (is) => lines.filter(([line]) => is.test(line));
      expect(at(/^(doing|part)/).reduce((all, [, n]) => all + n, 0), "正在写的那一段在画").toBeGreaterThan(20);
      expect(at(/^(msg_|steps$)/)).toEqual([]);
    }).toPass({ timeout: 15_000 });
  } finally { device.leave(); }
});

for (const width of [1440, 390])
test(`写到一半补一句：写过的留在上面，后面的接在下面，刷新、断网、写完，每一帧都不少不重 ${width}`, async ({ page, context, request, site }) => {
  test.setTimeout(60_000);
  await page.setViewportSize({ width, height: 844 });
  const device = await laptop(request, site);
  try {
    const { id, turn } = await begin(request, device);
    const before = sentences("前面第 ", 12), after = sentences("后面第 ", 12), away = sentences("断网第 ", 4), last = sentences("最后第 ", 8);
    await page.goto("/c/" + id);
    await expect(writing(page)).toBeVisible();
    await film(page);
    await write(page, turn, before);
    await expect(writing(page)).toContainText(before.at(-1));
    await page.locator("main .composer-editor [role=textbox]:visible").fill("另外补一句");
    await page.getByRole("button", { name: "发送消息", exact: true }).click();
    await expect(page.locator("main [data-waiting]")).toHaveCount(1);
    await write(page, turn, after);
    await expect(writing(page)).toContainText(after.at(-1));
    const inOrder = async (...words) => {
      const text = await talked(page).innerText(), at = words.map((it) => text.indexOf(it));
      expect(at.every((it) => it >= 0), words.join()).toBe(true);
      expect(at).toEqual(at.toSorted((a, b) => a - b));
    };
    await inOrder(before[0], before.at(-1), "另外补一句", after[0], after.at(-1));
    await expect(writing(page)).not.toContainText("前面第");
    steady(await developed(page, after.at(-1)), [...before, ...after]);
    await capture(page, "cut");

    await page.reload();
    await expect(writing(page)).toContainText(after.at(-1));
    await inOrder(before[0], before.at(-1), "另外补一句", after[0], after.at(-1));
    await expect(writing(page)).not.toContainText("前面第");
    await film(page);
    await context.setOffline(true);
    await write(page, turn, away);
    await context.setOffline(false);
    await write(page, turn, last);
    await expect(writing(page)).toContainText(away.join("") + last.join(""));
    await page.waitForTimeout(600);
    const whole = [...before, ...after, ...away, ...last];
    turn.ends(whole.join(""));
    await expect(page.locator(`[data-line^=msg_] [data-turn-answer]`).filter({ hasText: last.at(-1) })).toHaveCount(1);
    await page.waitForTimeout(600);
    steady(await developed(page, last.at(-1)), whole);
    await inOrder(before[0], before.at(-1), "另外补一句", after[0], last.at(-1));
  } finally { device.leave(); }
});

test("写着的时候来了一条通知，没有记下断在哪：整段都在通知上面，接着长", async ({ page, request, site, hubHome }) => {
  const device = await laptop(request, site);
  try {
    const { id, turn } = await begin(request, device);
    const before = sentences("前面第 ", 6), after = sentences("后面第 ", 20);
    await page.goto("/c/" + id);
    await expect(writing(page)).toBeVisible();
    await write(page, turn, before);
    await expect(writing(page)).toContainText(before.at(-1));
    within(hubHome, (db) => {
      const one = db.prepare("SELECT * FROM messages WHERE thread_id=? AND sender_type='assistant'").get(id);
      const row = { ...one, id: "msg_told", external_msg_id: "", sender_type: "system", sender_id: "hub", content: "目录已经换好。", created_at: new Date().toISOString() };
      db.prepare(`INSERT INTO messages(${Object.keys(row)}) VALUES(${Object.keys(row).map(() => "?")})`).run(...Object.values(row));
    });
    expect((await request.patch("/api/v1/threads/" + id, { headers, data: { title: "值班手册" } })).ok()).toBeTruthy();
    await expect(page.locator("[data-system-notice]")).toHaveText("目录已经换好。");
    const above = page.locator("main [data-run-part^=part] [data-turn-answer]");
    await expect(above).toContainText(before.join(""));
    await film(page);
    await write(page, turn, after);
    await expect(above, "在上面接着长").toContainText(before.join("") + after.join(""));
    await expect(writing(page)).not.toContainText("句写完。");
    steady(await developed(page, after.at(-1)), [...before, ...after]);
    await capture(page, "above");
  } finally { device.leave(); }
});

test("写得比一屏长，每一帧都停在最下面；翻上去看，写多少都不动", async ({ page, request, site }) => {
  const device = await laptop(request, site);
  try {
    const { id, turn } = await begin(request, device);
    await page.goto("/c/" + id);
    await expect(writing(page)).toBeVisible();
    const lines = (name) => sentences(name, 40).map((it) => it + "\n\n");
    await write(page, turn, lines("先写第 "), 15);
    await expect(writing(page)).toContainText("先写第 40");
    await expect.poll(() => gap(page)).toBeLessThanOrEqual(2);
    await film(page);
    await write(page, turn, lines("跟着第 "));
    await expect(writing(page)).toContainText("跟着第 40");
    const followed = await developed(page, "跟着第 40");
    expect(followed.at(-1).top - followed[0].top, "跟着往下走了").toBeGreaterThan(300);
    expect(Math.max(...followed.map((it) => it.gap)), "没有一帧落在后面").toBeLessThanOrEqual(2);
    await talked(page).hover();
    await page.mouse.wheel(0, -500);
    await expect(page.getByRole("button", { name: /滚动到最新消息/ })).toBeVisible();
    await page.waitForTimeout(300);
    await film(page);
    await write(page, turn, lines("翻着第 "));
    await expect(writing(page)).toContainText("翻着第 40");
    const tops = (await developed(page, "翻着第 40")).map((it) => it.top);
    expect(Math.max(...tops) - Math.min(...tops), "看着的地方没动").toBeLessThanOrEqual(1);
  } finally { device.leave(); }
});

test("两条都在写，来回切，没有一帧写着另一条的字", async ({ page, request, site }) => {
  const device = await laptop(request, site);
  try {
    const a = await begin(request, device, "整理甲手册"), b = await begin(request, device, "整理乙手册");
    a.turn.writes("甲开头。");
    b.turn.writes("乙开头。");
    await page.goto("/c/" + a.id);
    await showAll(page);
    await expect(writing(page)).toContainText("甲开头。");
    await film(page);
    let on = true;
    const pen = (async () => {
      for (let i = 1; on; i++) {
        a.turn.writes(`甲${i}。`);
        b.turn.writes(`乙${i}。`);
        await page.waitForTimeout(30);
      }
    })();
    for (const [it, words] of [[b, "乙"], [a, "甲"], [b, "乙"], [a, "甲"]]) {
      await page.locator(`#hm-threads [data-thread="${it.id}"]`).click();
      await expect(page).toHaveURL("/c/" + it.id);
      await expect(writing(page)).toContainText(words + "开头。");
      await page.waitForTimeout(300);
    }
    on = false;
    await pen;
    const frames = await developed(page, "甲");
    expect(new Set(frames.map((it) => it.talk).filter(Boolean)).size).toBe(2);
    const mixed = frames.filter((it) => it.talk && it.text.includes(it.talk === a.id ? "乙开头" : "甲开头"));
    expect(mixed.slice(0, 2)).toEqual([]);
  } finally { device.leave(); }
});

test("同一条在首页、旁边的过程和另一个标签页里同时开着，几处都跟着写", async ({ page, context, request, site }) => {
  expect((await request.put("/api/v1/desk", { headers, data: { on: true } })).ok()).toBeTruthy();
  const device = await laptop(request, site, { desk: true });
  const talk = await context.newPage();
  try {
    const say = async (prompt) => {
      const turn = device.turn(), sent = await request.post("/api/v1/intake/send", { headers, data: { prompt } });
      expect(sent.ok(), await sent.text()).toBeTruthy();
      return { id: (await sent.json()).thread_id, turn: await turn };
    };
    const one = await say("先看看目录");
    one.turn.uses("s1", "ls");
    one.turn.used("s1", "ls", "ok");
    one.turn.ends("目录看过了。");
    await idle(request, one.id);
    const { id, turn } = await say("接着写长的一份");
    expect(id).toBe(one.id);
    turn.writes("开头。");
    await page.goto("/");
    await expect(writing(page)).toContainText("开头。");
    await page.locator("[data-answer] [data-f=proc]").first().click();
    await expect(page.getByRole("button", { name: "关闭" }).first()).toBeVisible();
    await talk.goto("/c/" + id);
    await expect(writing(talk)).toContainText("开头。");
    const words = sentences("第 ", 30);
    await page.bringToFront(); // 在后面的标签页一秒只画几帧
    await film(page);
    await write(page, turn, words);
    for (const at of [page, talk]) await expect(writing(at)).toContainText("开头。" + words.join(""));
    steady(await developed(page, words.at(-1)), words);
    await capture(page, "beside");
    turn.ends("开头。" + words.join(""));
    for (const at of [page, talk])
      await expect(at.locator("main [data-line^=msg_] [data-turn-answer]").filter({ hasText: words.at(-1) })).toHaveCount(1);
    for (const at of [page, talk]) await expect(at.locator("main [data-turn-answer]").filter({ hasText: words.at(-1) })).toHaveCount(1);
  } finally { device.leave(); }
});

// 写和插话的先后：字母是写一段，数字是插一句，. 是用一步，~ 是听到插话停一下再写。最后怎么收尾另说。
const orders = [["a1b2c", "停下"], ["ab1cd2e", "出错"], ["a.b1c.d2e", "停下"], ["a1~b2c", "停下"], ["a1~b2c", "写完，排着的接着做"]];
for (const [entry, list] of [["local", orders], ["domain", orders.slice(1, 4)]]) test.describe(entry, () => {
  test.use({ entry });
  for (const [order, end] of list) test(`插了几句话以后${end}，每一段还在原来的先后里，不多一份，写明答的是哪一句：${order}`, async ({ page, request, site }) => {
    const device = await laptop(request, site);
    const heard = device.turn(), id = await ask(request, "问0", {}), turn = await heard;
    await page.goto("/c/" + id);
    const want = ["问0"];
    let steps = 0, open = "";
    for (const it of order) {
      if (it === ".") { const step = "step" + ++steps; turn.uses(step, "echo " + step); turn.used(step, "echo " + step, "ok"); open = ""; continue; }
      if (it === "~") { turn.pauses(open.trim()); open = ""; continue; }
      if (/\d/.test(it)) { want.push("问" + it); await ask(request, "问" + it, { thread_id: id }); await expect(talked(page)).toContainText("问" + it); continue; }
      want.push(it);
      turn.writes(it + "段写完。\n\n");
      open += it + "段写完。\n\n";
      await expect(talked(page)).toContainText(it + "段写完");
    }
    /** 看得见的几段话，按先后，不算写明答哪一句的那一行。 */
    const shown = (at) => at.evaluate((el) => {
      const out = [];
      const walk = (n) => {
        if (n.nodeType === 3) for (const m of n.data.matchAll(/([a-z])(?=段写完)|^\s*(问\d)\s*$/g)) out.push(m[1] ?? m[2]);
        else if (n.nodeType === 1 && !n.matches("[data-in-reply-to], .hm-asked") && n.checkVisibility()) n.childNodes.forEach(walk);
      };
      walk(el);
      return out.join(" ");
    });
    if (end === "停下") await page.getByRole("button", { name: "停下", exact: true }).click();
    if (end === "出错") turn.breaks("模型断开了");
    if (end === "写完，排着的接着做") {
      turn.ends(open.trim());
      for (const [n, words] of ["x", "y"].entries()) {
        const next = await device.turn();
        next.writes(words + "段写完。");
        await expect(talked(page).locator("[data-in-reply-to]").last()).toHaveText(`回复「问${n + 1}」`);
        next.ends(words + "段写完。");
        want.push(words);
      }
    }
    if (end !== "出错") await expect(page.getByRole("button", { name: "停下", exact: true })).toHaveCount(0);
    const settled = async () => {
      // 用过几步的那一段，做完以后收进了过程。
      for (const shut of await talked(page).locator("[data-f=proc][aria-expanded=false]").all()) await shut.click();
      return shown(talked(page));
    };
    await expect.poll(settled).toBe(want.join(" "));
    await page.reload();
    await expect.poll(settled).toBe(want.join(" "));
    await page.goto("/");
    // 首页按一句一段看：插话各在各的位置，写过的一段都不重。
    await expect.poll(async () => (await shown(page.locator("[data-timeline]"))).split(" ").filter((it) => !it.startsWith("问")).join(" ")).toBe(want.filter((it) => !it.startsWith("问")).join(" "));
    await capture(page, `interjected-${entry}-${order.replace(/\W/g, "_")}`);
    device.leave();
  });
});
