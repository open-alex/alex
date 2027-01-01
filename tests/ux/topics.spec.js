import { decider, useDecider } from "./decider.js";
import { test, expect, capture, settledPanel } from "./fixture.js";
import { mine, reach, settled, tools, within } from "./home.js";
import { showAll, frames, NOW, openTree, sample, still, thread, threads, tree } from "./sidebar.js";

// 几条对话是一件事：从哪条开出来的就跟着哪条，本人也能归到一起、拿出来、合成一件。归不归由后端记，这里走真的接口。
const node = (page, id) => page.locator(`#hm-threads [data-node="${id}"]`);
const topics = (page) => tree(page).locator("[data-topic]");
const named = (page, text) => mine(page, text).locator("[data-topic-name]");
/** 合成一件、拆开的那几样在「整理这件事…」里面那一层。 */
const pick = async (page, name) => {
  const it = page.getByRole("menuitem", { name }), deeper = page.getByRole("menuitem", { name: /^整理这件事…/ });
  await expect(it.or(deeper).first()).toBeVisible();
  if (!(await it.count())) await deeper.click();
  await it.click();
};
const small = (page) => page.viewportSize().width < 768;
/** 树上看得见的那些行，一层一个点。 */
const seen = (page) => page.evaluate(() => [...document.querySelectorAll("#hm-threads [role=treeitem]")].filter((el) => !el.closest("[inert]")).slice(1).map((el) => "·".repeat(el.ariaLevel - 2) + el.querySelector(".t").textContent + (el.querySelector(".has-kids .s")?.textContent ?? el.dataset.topic ? " " + el.querySelector(".s").textContent : "")).join(" / "));
/** 点开这一行的选单。桌面指过去才有那个按钮，手机一直在。 */
async function ask(page, id) {
  const more = node(page, id).locator("[data-ask]");
  if (small(page)) await more.click();
  else {
    await settledPanel(tree(page));
    // A short sidebar can scroll as the button slides into place, leaving
    // the pointer over a different row. Reacquire the same conversation.
    await expect(async () => {
      await node(page, id).hover();
      await settledPanel(node(page, id));
      await expect(more).toBeVisible({ timeout: 1000 });
      await more.click({ timeout: 1500 });
    }).toPass({ timeout: 7000 });
  }
  await expect(page.getByRole("menu").last()).toBeVisible();
}
/** 线上现在有哪几句是他说的。 */
const lines = (page) => page.locator("[data-mine] [data-user-message]").allTextContents();

/** 说一句，等它答完。 */
async function say(request, data) {
  const res = await request.post("/api/v1/chat/send", { data });
  expect(res.ok()).toBe(true);
  const { thread_id: id } = await res.json();
  await expect.poll(async () => (await (await request.get("/api/v1/threads/" + id)).json()).thread.Status).toBe("completed");
  return id;
}
/** A 开出 B，B 开出 C，D 是另一件。谁从谁开出来只有后端知道，这里写好以后重启一次，照它自己的规矩归。 */
async function family(request, hubHome, site) {
  const ids = {};
  for (const [key, prompt] of [["a", "整理值班手册"], ["b", "核对联系人"], ["c", "补上缺的电话"], ["d", "写这周的周报"]]) ids[key] = await say(request, { prompt, harness: "fake" });
  within(hubHome, (db) => {
    const opened = db.prepare("UPDATE threads SET came_from=?, topic_id='', topic_by='' WHERE id=?");
    opened.run(ids.a, ids.b);
    opened.run(ids.b, ids.c);
  });
  await site.restart();
  return ids;
}
const TOGETHER = "写这周的周报 / 整理值班手册 3 条 / ·补上缺的电话 / ·核对联系人 / ·整理值班手册";

for (const [width, theme] of [[1440, "light"], [1066, "dark"], [390, "light"], [390, "dark"]])
  test.describe(`域名入口 ${width} ${theme}`, () => {
    test.use({ entry: "domain", viewport: { width, height: 900 }, colorScheme: theme, hasTouch: width < 768, isMobile: width < 768 });

    test("开出来的在一起，拿出一条，从它开出来的跟着走，撤回和原来一样；只有一条的没有这一层", async ({ page, request, hubHome, site }) => {
      const id = await family(request, hubHome, site);
      await page.goto("/");
      await settled(page);
      await expect(named(page, "核对联系人"), "这一句说的事不止一条对话").toHaveText("整理值班手册");
      await expect(named(page, "整理值班手册"), "名字就是它自己的，写有几条").toHaveText("3 条");
      await expect(named(page, "写这周的周报"), "只有一条的不写").toHaveCount(0);
      await capture(page, "line");

      await openTree(page);
      await showAll(page);
      await expect(topics(page)).toHaveCount(1);
      if ((await node(page, "t:" + id.a).getAttribute("aria-expanded")) === "false") await node(page, "t:" + id.a).click();
      await expect.poll(() => seen(page)).toBe(TOGETHER);
      await capture(page, "tree");

      await ask(page, id.b);
      await capture(page, "menu");
      await pick(page, /^不是一件事/);
      await expect(page.locator(".toast")).toContainText("从《整理值班手册》里拿出来了，连同从它开出来的 1 条");
      await expect.poll(() => seen(page), "C 是从 B 开出来的，跟着它；剩下 A 一条，没有那一层").toBe("写这周的周报 / 核对联系人 2 条 / ·补上缺的电话 / ·核对联系人 / 整理值班手册");
      await capture(page, "apart");
      expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(0);

      await page.locator(".toast").getByRole("button", { name: "撤回" }).click();
      await expect(page.locator(".toast")).toContainText("和原来一样");
      await expect.poll(() => seen(page)).toBe(TOGETHER);
      await expect(named(page, "核对联系人")).toHaveText("整理值班手册");
    });

    test("点话题的名字只看这一件，说的话接着它；刷新还在，看全部回到原来的地方", async ({ page, request, hubHome, site }) => {
      const id = await family(request, hubHome, site);
      await page.goto("/");
      await settled(page);
      await expect.poll(() => lines(page)).toHaveLength(4);
      await named(page, "核对联系人").click();
      await expect(page).toHaveURL(new RegExp("topic=" + id.a));
      await expect.poll(() => lines(page)).toEqual(["整理值班手册", "核对联系人", "补上缺的电话"]);
      const strip = page.locator("[data-only]");
      await expect(strip).toContainText("只看《整理值班手册》3 条对话");
      await expect(page.locator("[data-topic-name]"), "都是这一件，不再每行写一遍").toHaveCount(0);
      await still(page);
      await capture(page, "only");
      await page.reload();
      await expect.poll(() => lines(page), "写在地址里，刷新还在").toEqual(["整理值班手册", "核对联系人", "补上缺的电话"]);

      const box = page.locator("main .composer-editor [role=textbox]:visible");
      await box.fill("电话补好了再看一遍");
      await expect(small(page) ? page.locator("[data-chosen=dest]") : page.locator("[data-auto-route-toggle]"), "写着这句接着哪条").toContainText("接着《补上缺的电话》");
      await box.press(small(page) ? "ControlOrMeta+Enter" : "Enter");
      await expect.poll(() => lines(page)).toEqual(["整理值班手册", "核对联系人", "补上缺的电话", "电话补好了再看一遍"]);
      const { messages } = await (await request.get("/api/v1/threads/" + id.c)).json();
      expect(messages.map((m) => m.Content)).toContain("电话补好了再看一遍");
      await expect(page).toHaveURL(/topic=/);

      await strip.getByRole("button", { name: "看全部" }).click();
      await expect.poll(() => lines(page)).toHaveLength(5);
      await expect(page).toHaveURL(/\/$/);
      await expect(strip).toHaveCount(0);
      if (small(page)) await expect(page.locator("[data-chosen=dest]"), "接着哪条是只看它的时候才定的").toHaveCount(0);

      await openTree(page);
      await showAll(page);
      await ask(page, small(page) ? id.d : "t:" + id.a);
      if (small(page)) {
        await expect(page.getByRole("menuitem", { name: "只看这件事" }), "只有一条的，没有这件事").toHaveCount(0);
        await page.keyboard.press("Escape");
        if ((await node(page, "t:" + id.a).getAttribute("aria-expanded")) === "false") await node(page, "t:" + id.a).click();
        await ask(page, id.b);
      }
      await pick(page, "只看这件事");
      await expect(strip, "从左栏也能只看它，手机上抽屉跟着收起来").toBeVisible();
      if (small(page)) await expect(page.locator(".rsheet")).toHaveCount(0);
      await expect.poll(() => lines(page)).toHaveLength(4);
      expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(0);
    });
  });

for (const width of [1440, 390])
  test.describe(`从对话里 ${width}`, () => {
    test.use({ entry: "domain", viewport: { width, height: 900 }, hasTouch: width < 768, isMobile: width < 768 });

    test("看得出它和哪几条是一件事，能拿出来、撤回，也能给这条改名", async ({ page, request, hubHome, site }) => {
      const id = await family(request, hubHome, site);
      await page.goto("/c/" + id.b);
      const main = page.locator("main"), top = () => page.getByRole("menuitem", { name: /^整理这件事…/ });
      const about = async () => {
        await page.getByTitle("这条对话的更多操作").click();
        return top();
      };
      await expect(await about()).toContainText("《整理值班手册》，3 条");
      await top().click();
      await expect(page.getByRole("menu").last()).toContainText("《整理值班手册》 · 3 条");
      await still(page);
      await capture(page, "top");
      await pick(page, /^不是一件事/);
      await expect(page.locator(".toast")).toContainText("从《整理值班手册》里拿出来了，连同从它开出来的 1 条");
      await expect(await about(), "现在它是另一件，连同从它开出来的那条").toContainText("《核对联系人》，2 条");
      await page.keyboard.press("Escape");
      await page.locator(".toast").getByRole("button", { name: "撤回" }).click();
      await expect(await about()).toContainText("《整理值班手册》，3 条");

      await top().click();
      await page.keyboard.press("Escape");
      await about();
      await page.getByRole("menuitem", { name: /^改名/ }).click();
      await page.getByRole("textbox", { name: "对话名字" }).fill("核对大家的电话");
      await page.getByRole("button", { name: "改名", exact: true }).click();
      await expect(page.getByRole("dialog")).toHaveCount(0);
      await expect(main.getByRole("heading", { level: 1 })).toContainText("核对大家的电话");
      await openTree(page);
      await showAll(page);
      await expect(node(page, id.b)).toContainText("核对大家的电话");
    });
  });

test("只看一件的时候另起一件，或者说到别的事里，就回到整条线，看得到说到哪去了", async ({ page, request, hubHome, site }) => {
  const id = await family(request, hubHome, site);
  await page.goto("/?topic=" + id.c);
  await expect.poll(() => lines(page), "写里面哪一条的编号都行").toEqual(["整理值班手册", "核对联系人", "补上缺的电话"]);
  const dest = page.locator("[data-auto-route-toggle]");
  await dest.click();
  await page.getByRole("menuitemradio", { name: "新开一件" }).click();
  const box = page.locator("main .composer-editor [role=textbox]:visible");
  await box.fill("订周五的会议室");
  await box.press("Enter");
  await expect(page).toHaveURL(/\/$/);
  await expect.poll(() => lines(page)).toEqual(["整理值班手册", "核对联系人", "补上缺的电话", "写这周的周报", "订周五的会议室"]);
  await page.goBack();
  await expect(page.locator("[data-only]"), "后退回到只看着的那件").toBeVisible();
  await expect.poll(() => lines(page)).toHaveLength(3);
});

test("只看一件的时候刚说完就刷新：说的是这件，还留在这件里；另起的一件，回到整条线", async ({ page, request, hubHome, site }) => {
  const id = await family(request, hubHome, site);
  await page.goto("/?topic=" + id.a);
  await expect.poll(() => lines(page)).toHaveLength(3);
  const box = page.locator("main .composer-editor [role=textbox]:visible"), dest = page.locator("[data-auto-route-toggle]");
  /** Alex 收到了，页面还没等到回音就刷新。 */
  const cutOff = async (words) => {
    const heard = new Promise((done) => page.route(/\/api\/v1\/(chat|intake)\/send$/, async (route) => done((await route.fetch()).ok()), { times: 1 }));
    await box.fill(words);
    await box.press("Enter");
    expect(await heard).toBe(true);
    await page.reload();
  };
  await cutOff("电话补好了再看一遍");
  await expect.poll(() => lines(page)).toEqual(["整理值班手册", "核对联系人", "补上缺的电话", "电话补好了再看一遍"]);
  await still(page);
  await expect(page).toHaveURL(/topic=/);
  await expect(page.locator("[data-only]")).toBeVisible();

  await dest.click();
  await page.getByRole("menuitemradio", { name: "新开一件" }).click();
  await cutOff("订周五的会议室");
  await expect(page).toHaveURL(/\/$/);
  await expect.poll(() => lines(page)).toContain("订周五的会议室");

  // 等回音的时候去看别的了，回音来了也不拉他走。
  await page.goto("/?topic=" + id.a);
  await expect.poll(() => lines(page)).toHaveLength(4);
  let hear;
  await page.route("**/api/v1/chat/said/*", async (route) => { await new Promise((done) => (hear = done)); await route.continue(); });
  await cutOff("再核对一遍名单");
  await expect.poll(() => !!hear).toBe(true);
  await page.locator("[data-only]").getByRole("button", { name: "看全部" }).click();
  hear();
  await expect.poll(() => lines(page)).toContain("再核对一遍名单");
  await page.evaluate((id) => history.pushState(null, "", "/?topic=" + id), id.d); // 不整页重载
  await expect.poll(() => lines(page)).toEqual(["写这周的周报"]);
  await still(page);
  await expect(page).toHaveURL(/topic=/);
});

test("从气泡旁边归到一件事里，能搜；上一次改的在选单里还能撤回；整件合成一件，改名", async ({ page, request, hubHome, site }) => {
  test.setTimeout(60_000); // 要等提示自己走掉
  const id = await family(request, hubHome, site);
  await page.goto("/");
  await showAll(page);
  await settled(page);
  const row = mine(page, "写这周的周报"), tool = row.getByRole("button", { name: "这条对话归到哪件事" });
  await reach(page, row, tool);
  await pick(page, /^归到哪件事/);
  const dialog = page.getByRole("dialog", { name: "归到哪件事" });
  await expect(dialog.getByRole("button", { name: /^整理值班手册/ }), "三条是一件事，只列一次").toHaveCount(1);
  await expect(dialog.getByRole("button", { name: /写这周的周报/ }), "不列它自己").toHaveCount(0);
  await page.keyboard.type("缺的电话");
  await expect(dialog.locator(".mi"), "说过的话也找得到，列出来的是它在的那件").toHaveText([/^整理值班手册3 条对话$/]);
  await capture(page, "pick");
  await dialog.locator(".mi").click();
  await expect(page.locator(".toast")).toContainText("归到《整理值班手册》了");
  await expect(named(page, "写这周的周报")).toHaveText("整理值班手册");
  await expect(named(page, "整理值班手册")).toHaveText("4 条");
  await expect(page.locator(".toast"), "过一会儿自己走").toHaveCount(0, { timeout: 12_000 });

  await reach(page, row, tool);
  await pick(page, /^撤回上一次/);
  await expect(named(page, "写这周的周报")).toHaveCount(0);
  await expect(named(page, "整理值班手册")).toHaveText("3 条");

  // Undo reaches the message labels and the sidebar independently. Wait
  // for the restored row above the topic before aiming at its menu.
  await expect.poll(() => seen(page)).toMatch(/^写这周的周报 \/ 整理值班手册 3 条/);
  await ask(page, "t:" + id.a);
  await pick(page, /^和别的合成一件/);
  await page.getByRole("dialog", { name: "和哪件合成一件" }).getByRole("button", { name: "写这周的周报" }).click();
  await expect(page.locator(".toast")).toContainText("合成一件了，叫《写这周的周报》");
  await expect.poll(() => seen(page), "归到一起就摊开给他看").toMatch(/^写这周的周报 4 条 \/ ·/);
  await expect(topics(page)).toHaveCount(1);

  await ask(page, "t:" + id.d);
  await pick(page, /^给这件事改名/);
  await expect(page.getByRole("textbox", { name: "名字" })).toBeFocused();
  await page.keyboard.type("值班和周报");
  await page.keyboard.press("Enter");
  await expect.poll(() => seen(page)).toMatch(/^值班和周报 4 条/);
  await expect(named(page, "整理值班手册")).toHaveText("值班和周报");
});

for (const width of [1440, 390])
  test.describe(`只看一件的时候 ${width}`, () => {
    test.use({ entry: "domain", viewport: { width, height: 900 }, hasTouch: width < 768, isMobile: width < 768 });

    test("分类器开着，连说几句都接着它；引用早先一条的，去那一条；没送到的，离开这件再发还是去那里", async ({ page, request, hubHome, site }) => {
      const id = await family(request, hubHome, site);
      const service = await decider({}); // 让它判断，哪句都会新开一条
      await useDecider(request, service);
      await page.goto("/?topic=" + id.a);
      await expect.poll(() => lines(page)).toHaveLength(3);
      const box = page.locator("main .composer-editor [role=textbox]:visible"), where = small(page) ? page.locator("[data-chosen=dest]") : page.locator("[data-auto-route-toggle]");
      const says = async (words) => {
        await box.fill(words);
        await box.press(small(page) ? "ControlOrMeta+Enter" : "Enter");
      };
      const went = async (words) => {
        const { rows } = await (await request.get("/api/v1/timeline?limit=60")).json();
        return rows.filter((r) => r.kind === "said" && r.text === words).map((r) => r.thread.id);
      };
      for (const words of ["电话补好了再看一遍", "顺便把日期也改了"]) {
        await expect(where).toContainText("接着《补上缺的电话》");
        await says(words);
        await expect.poll(() => went(words)).toEqual([id.c]);
        await expect.poll(() => lines(page)).toContain(words);
      }

      const early = page.locator("[data-answer]").filter({ hasText: "ack: 整理值班手册" });
      await reach(page, early, early.getByRole("button", { name: "引用这条回答" }));
      if (!small(page)) await expect(where).toContainText("接着《整理值班手册》");
      await says("这一条再改短一点");
      await expect.poll(() => went("这一条再改短一点")).toEqual([id.a]);

      await expect(where, "接着他最后说的那条").toContainText("接着《整理值班手册》");
      await page.route("**/api/v1/chat/send", (route) => route.fulfill({ status: 503, body: "先等等" }), { times: 1 });
      await says("再补一个附录");
      await expect(box, "没送到，话回到框里").toHaveValue("再补一个附录");
      await page.locator("[data-only]").getByRole("button", { name: "看全部" }).click();
      await expect(page).toHaveURL(/\/$/);
      await expect(where).toContainText("接着《整理值班手册》");
      await box.press(small(page) ? "ControlOrMeta+Enter" : "Enter");
      await expect.poll(() => went("再补一个附录")).toEqual([id.a]);

      // 没送到、又回到框里的，再引用别的一句，就去引用的那条。
      await page.goto("/?topic=" + id.a);
      await expect(where).toContainText("接着《整理值班手册》");
      if (!small(page)) {
        await where.click();
        await expect(page.getByRole("menuitemradio", { name: "接着《整理值班手册》" }), "接着的那条不列两遍").toHaveCount(1);
        await page.keyboard.press("Escape");
      }
      await page.route("**/api/v1/chat/send", (route) => route.fulfill({ status: 503, body: "先等等" }), { times: 1 });
      await says("附录放在最后");
      await expect(box).toHaveValue("附录放在最后");
      const other = page.locator("[data-answer]").filter({ hasText: "ack: 核对联系人" });
      await reach(page, other, other.getByRole("button", { name: "引用这条回答" }));
      await box.press(small(page) ? "ControlOrMeta+Enter" : "Enter");
      await expect.poll(() => went("附录放在最后")).toEqual([id.b]);
      service.close();
    });
  });

for (const width of [1440, 390])
  test.describe(`不是一件事的 ${width}`, () => {
    test.use({ entry: "domain", viewport: { width, height: 900 }, hasTouch: width < 768, isMobile: width < 768 });

    test("问进度那条归不到哪件里：挑的时候不列它，它自己的选单里也没有这一项", async ({ page, request }) => {
      const kept = await say(request, { prompt: "整理值班手册", harness: "fake" }), other = await say(request, { prompt: "写这周的周报", harness: "fake" });
      const service = await decider({ "现在在做什么": ["overall"] });
      await useDecider(request, service);
      await page.goto("/");
      await settled(page);
      await page.locator("main .composer-editor [role=textbox]:visible").fill("现在在做什么");
      await page.getByRole("button", { name: "发送", exact: true }).click();
      await expect(mine(page, "现在在做什么")).toHaveCount(1);
      service.close();
      const { threads: all } = await (await request.get("/api/v1/threads")).json();
      const [asked] = all.map((th) => th.ID).filter((id) => ![kept, other].includes(id));
      expect(all).toHaveLength(3);
      const tool = page.getByRole("button", { name: "这条对话归到哪件事" });
      await tools(page, mine(page, "写这周的周报"));
      await expect(mine(page, "写这周的周报").locator(tool)).toHaveCount(1);
      await expect(mine(page, "现在在做什么").locator(tool)).toHaveCount(0);
      if (small(page)) await openTree(page);
      await showAll(page);
      await expect(node(page, asked), "列表里有它").toBeVisible();
      await ask(page, asked);
      await expect(page.getByRole("menuitem", { name: /^改名/ })).toBeVisible();
      await expect(page.getByRole("menuitem", { name: /^归到哪件事/ })).toHaveCount(0);
      await page.keyboard.press("Escape");
      await ask(page, other);
      await pick(page, /^归到哪件事/);
      const dialog = page.getByRole("dialog", { name: "归到哪件事" });
      await expect(dialog.locator(".mi"), "只有真归得过去的").toHaveText(["整理值班手册"]);
      await capture(page, "pick");
    });
  });

test("挑哪件事的时候先列八件，写明别的要搜", async ({ page }) => {
  await page.clock.install({ time: new Date(NOW) }); // 放久了的那一组是收着的
  await sample(page, { rows: Array.from({ length: 12 }, (_, i) => thread("n" + i, `第 ${i + 1} 件事`, "codex", "家里", -i, "10:00")) });
  await page.goto("/");
  await showAll(page);
  await expect(tree(page).getByRole("treeitem").nth(1)).toBeVisible();
  const row = tree(page).locator("[data-thread]").first();
  await ask(page, await row.getAttribute("data-thread"));
  await pick(page, /^归到哪件事/);
  const dialog = page.getByRole("dialog", { name: "归到哪件事" });
  await expect(dialog.locator(".mi")).toHaveCount(8);
  await expect(dialog).toContainText("先列最近的 8 件，别的在上面搜");
  await page.keyboard.type("第 1");
  await expect(dialog.locator(".mi")).not.toHaveCount(8);
  await expect(dialog).not.toContainText("先列最近的");
});

test("归不过去的时候写明为什么，选单不关", async ({ page, request, hubHome, site }) => {
  const id = await family(request, hubHome, site);
  await page.goto("/");
  await showAll(page);
  await settled(page);
  await ask(page, id.d);
  await pick(page, /^归到哪件事/);
  // 他点之前，在别处已经归过去了。
  expect((await request.put(`/api/v1/threads/${id.d}/topic`, { data: { with: id.a } })).ok()).toBe(true);
  const dialog = page.getByRole("dialog", { name: "归到哪件事" });
  await dialog.getByRole("button", { name: /^整理值班手册/ }).click();
  await expect(dialog.getByRole("alert")).toHaveText("本来就是这样归的");
});

test("键盘也能归：Shift+F10 打开这一行的选单，关上以后上下键接着走", async ({ page, request, hubHome, site }) => {
  const id = await family(request, hubHome, site);
  await page.goto("/");
  await showAll(page);
  await settled(page);
  await expect(node(page, id.d)).toBeVisible();
  await node(page, id.d).focus();
  await page.keyboard.press("Shift+F10");
  await expect(page.getByRole("menu", { name: "写这周的周报" })).toBeVisible();
  await expect(page.getByRole("menuitem", { name: "改名…", exact: true })).toBeFocused();
  for (const next of [/^置顶/, /^归到项目/, /^归到哪件事/, /^决定与经验/, /^终端接管/, /^复制对话 ID/, /^归档/]) {
    await page.keyboard.press("ArrowDown");
    await expect(page.getByRole("menuitem", { name: next })).toBeFocused();
  }
  await page.keyboard.press("Escape");
  await expect(page.getByRole("menu")).toHaveCount(0);
  await page.keyboard.press("ArrowDown");
  await expect(node(page, "t:" + id.a)).toBeFocused();
  await page.keyboard.press("Shift+F10");
  await expect(page.getByRole("menu", { name: "整理值班手册" })).toBeVisible();
  await page.keyboard.press("Escape");
  await node(page, "t:" + id.a).click({ button: "right" });
  await expect(page.getByRole("menuitem", { name: "只看这件事" })).toBeVisible();
  await page.getByRole("menuitem", { name: "只看这件事" }).click();
  await expect(page).toHaveURL(new RegExp("topic=" + id.a));
  await expect(node(page, "t:" + id.a), "左栏也看得出现在看的是哪件").toHaveAttribute("aria-current", "true");
});

test("他没在里面说过话的，只看它时写清楚，从那里能去看每一次", async ({ page }) => {
  const daily = { id: "thr_day1", title: "晨报", n: 2 };
  await sample(page, { rows: [...threads, thread("day1", "晨报 · 12-22 08:00", "claude", "", -1, "08:00", { topic: daily }), thread("day2", "晨报 · 12-23 08:00", "claude", "", 0, "08:00", { topic: daily })] });
  await page.route(/\/api\/v1\/timeline\?.*topic=/, (r) => r.fulfill({ json: { rows: null, before: "" } }));
  await page.goto("/?topic=thr_day1");
  await expect(page.locator("[data-only]")).toContainText("只看《晨报》2 条对话");
  await expect(page.locator("[data-blank]")).toContainText("你还没有在这件事里说过话");
  await expect(page.locator("[data-blank]").getByRole("link")).toHaveText([/晨报 · 12-2/, /晨报 · 12-2/]);
  await capture(page, "no-lines");
});

for (const calm of [false, true])
  test.describe(calm ? "减弱动效" : "动效", () => {
    test.use({ reducedMotion: calm ? "reduce" : "no-preference", viewport: { width: 1440, height: 560 } });
    test(calm ? "关掉动效时直接到位" : "拿出来的滑到新的位置；只看一件、看全部，点的那一行都不动，别的淡入", async ({ page, request, hubHome, site }) => {
      test.setTimeout(60_000); // 要重启一次，动画又放慢着看
      const id = await family(request, hubHome, site);
      // 下面还有好几屏可看，换过去以后那一行才留得住：滚到头了，谁也停不在半空。
      await say(request, { thread_id: id.c, prompt: ["还缺这些："].concat(Array.from({ length: 14 }, (_, i) => `${i + 1} 号值班电话`)).join("\n\n") });
      await page.goto("/");
      await showAll(page);
      await settled(page);
      await expect(node(page, "t:" + id.a)).toBeVisible();
      if ((await node(page, "t:" + id.a).getAttribute("aria-expanded")) === "false") await node(page, "t:" + id.a).click();
      await expect.poll(() => seen(page)).toBe("整理值班手册 3 条 / ·补上缺的电话 / ·核对联系人 / ·整理值班手册 / 写这周的周报");
      await still(page);
      await ask(page, id.c);
      const slid = await frames(page, `#hm-threads [data-node="${id.c}"]`, "top", () => pick(page, /^不是一件事/));
      if (calm) expect(slid.length, slid.join()).toBeLessThanOrEqual(2);
      else expect(slid.length, slid.join()).toBeGreaterThan(5);
      await still(page);
      await page.locator(".toast").getByRole("button", { name: "撤回" }).click();
      await expect(named(page, "补上缺的电话")).toHaveText("整理值班手册");
      await still(page);

      /** 换过去的时候，点的那一行每一帧在哪儿，别的几行最淡的时候有多淡。 */
      const watch = async (act) => {
        const line = await mine(page, "补上缺的电话").getAttribute("data-line");
        await page.evaluate((line) => {
          const tops = new Set();
          let faint = 1;
          window.stop = () => ((window.stop = undefined), { tops: [...tops], faint });
          const look = () => {
            if (!window.stop) return;
            for (const el of document.querySelectorAll("[data-timeline] [data-line]"))
              if (el.dataset.line === line) tops.add(Math.round(el.getBoundingClientRect().top));
              else faint = Math.min(faint, +getComputedStyle(el).opacity);
            requestAnimationFrame(look);
          };
          look();
        }, line);
        await act();
        await page.waitForTimeout(700);
        return page.evaluate(() => window.stop());
      };
      const stays = ({ tops, faint }) => {
        expect(Math.max(...tops) - Math.min(...tops), tops.join()).toBeLessThanOrEqual(1);
        if (calm) expect(faint).toBe(1);
        else expect(faint, "没有了的、又回来的，下面跟着换了位置的都淡入").toBeLessThan(0.9);
      };
      // Scroll as a reader does. A direct scrollTop write can race the refresh
      // after Undo and snap back to the latest answer. The link must already
      // be on screen before sampling so click() cannot scroll it into place.
      const anchor = mine(page, "补上缺的电话");
      const offset = () => anchor.evaluate(el => {
        const pane = el.closest("[data-timeline]");
        const inset = parseFloat(getComputedStyle(pane).scrollPaddingTop) || 0;
        return el.getBoundingClientRect().top - pane.getBoundingClientRect().top - inset - 30;
      });
      await page.locator("[data-timeline]").hover();
      await expect(async () => {
        const dy = await offset();
        if (Math.abs(dy) > 1) await page.mouse.wheel(0, dy);
        await expect.poll(async () => Math.abs(await offset()), { timeout: 1200 }).toBeLessThanOrEqual(1);
        await expect(named(page, "补上缺的电话")).toBeInViewport({ ratio: 1, timeout: 1000 });
      }).toPass({ timeout: 7000 });
      stays(await watch(async () => {
        await named(page, "补上缺的电话").click();
        await expect.poll(() => lines(page)).toHaveLength(4);
      }));
      stays(await watch(async () => {
        await page.locator("[data-only]").getByRole("button", { name: "看全部" }).click();
        await expect.poll(() => lines(page)).toHaveLength(5);
      }));
    });
  });
