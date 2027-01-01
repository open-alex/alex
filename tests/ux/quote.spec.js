import { decider, useDecider } from "./decider.js";
import { test, expect, capture } from "./fixture.js";
import { anew, answers, goes, goesTo, mine, option, place, reach, talked, threadOf, within } from "./home.js";

// 引用一句，再说自己的：Alex 看得到引用的是哪句，也接到那句所在的对话里。
const button = (root, name) => root.getByRole("button", { name, exact: true });
const box = (page) => page.locator("main .composer-editor [role=textbox]:visible");
const quoting = (page) => page.locator("[data-quoting]");
async function say(page, text) {
  await box(page).fill(text);
  await button(page, "发送").click();
  await expect(box(page)).toHaveValue("");
  await expect(answers(page, "ack: " + text)).toBeVisible();
}
async function beside(page, row, name) {
  await reach(page, row, button(row, name));
}
/** 页面交出去的那几句，照着发，另外记一份。 */
async function sent(page) {
  const all = [];
  await page.route(/\/api\/v1\/(intake|chat)\/send$/, async (r) => {
    all.push([new URL(r.request().url()).pathname.split("/").at(-2), r.request().postDataJSON()]);
    await r.continue();
  });
  return all;
}

for (const [entry, width] of [["domain", 1440], ["local", 390]])
  test.describe(entry + " " + width, () => {
    test.use({ entry, viewport: { width, height: 844 }, hasTouch: width === 390 });

    test("引用 Alex 的一条回答再说一句：跟着引用走，时间线上看得到引用的是哪句，点它回到那句", async ({ page, hubHome }) => {
      await page.goto("/");
      await say(page, "整理值班手册");
      const there = await threadOf(page, "整理值班手册");
      await anew(page);
      await say(page, "核对账单");
      const out = await sent(page);
      const id = await answers(page, "ack: 整理值班手册").getAttribute("data-line"), from = page.locator(`[data-line="${id}"]`);
      await beside(page, from, "引用这条回答");
      await expect(quoting(page)).toContainText("整理值班手册");
      await expect(quoting(page)).toContainText("fake turn=1");
      await expect(box(page)).toBeInViewport();
      await goesTo(page, "接着《整理值班手册》");
      await capture(page, "quoting");
      await say(page, "第二节再短一点");
      expect(out).toHaveLength(1);
      expect(out[0]).toMatchObject(["intake", { prompt: "第二节再短一点", quote: id }]);
      await expect(quoting(page), "只管那一句").toHaveCount(0);
      await expect(mine(page, "第二节再短一点").locator("[data-quoted]")).toContainText("fake turn=1");
      expect(await threadOf(page, "第二节再短一点")).toBe(there);
      await capture(page, "quoted");

      talked(hubHome, 20);
      await page.reload();
      await say(page, "核对完说一声");
      expect(out[1][1].quote, "没有引用的就不带").toBeUndefined();
      await expect(from).not.toBeInViewport();
      const chip = mine(page, "第二节再短一点").locator("[data-quoted]");
      await chip.scrollIntoViewIfNeeded();
      await chip.click();
      await expect(from).toBeInViewport();
      await expect(from).toHaveClass(/is-highlighted/);
      await expect(page).toHaveURL("/");
    });

    test("引用自己说过的一句；不要了点叉；离开再回来还引用着", async ({ page }) => {
      await page.goto("/");
      await say(page, "整理值班手册");
      const out = await sent(page), row = mine(page, "整理值班手册");
      await beside(page, row, "引用这句");
      await expect(quoting(page)).toContainText("你说的");
      await button(quoting(page), "去掉引用").click();
      await expect(quoting(page)).toHaveCount(0);
      await beside(page, row, "引用这句");
      await box(page).fill("这句的意思是只改第二节");
      await place(page, "整理值班手册").click();
      await expect(page).toHaveURL(/\/c\//);
      await page.goBack();
      await expect(quoting(page)).toContainText("整理值班手册");
      await expect(box(page)).toHaveValue("这句的意思是只改第二节");
      await button(page, "发送").click();
      await expect(mine(page, "这句的意思是只改第二节").locator("[data-quoted]")).toContainText("整理值班手册");
      expect(out.at(-1)[1].quote).toBe(await row.getAttribute("data-line"));
    });

    test("引用的那句已经没有了：照后端的话写出来，写好的字和引用都还在，去掉引用就发得出去", async ({ page, hubHome }) => {
      await page.goto("/");
      await say(page, "整理值班手册");
      const id = await answers(page, "ack: 整理值班手册").getAttribute("data-line"), from = page.locator(`[data-line="${id}"]`);
      await beside(page, from, "引用这条回答");
      within(hubHome, (db) => db.prepare("DELETE FROM messages WHERE id=?").run(id));
      await box(page).fill("第二节再短一点");
      await button(page, "发送").click();
      await expect(page.getByRole("alert").filter({ hasText: "你引用的那句找不到了，可能已经撤回。去掉引用再发一次" })).toBeVisible();
      await expect(box(page)).toHaveValue("第二节再短一点");
      await expect(quoting(page)).toContainText("fake turn=1");
      await expect(page.locator("[data-mine]"), "没有发出去").toHaveCount(1);
      await capture(page, "gone");
      await button(quoting(page), "去掉引用").click();
      await say(page, "第二节再短一点");
      await expect(page.getByRole("alert")).toHaveCount(0);
    });

    test("引用的那条已经接到终端里去了：不发到别的对话去，照后端的话写出来，字和引用都还在；改成新开一件就发得出去", async ({ page, request }) => {
      const headers = { "X-Alex-Web": "1" };
      await page.goto("/");
      await say(page, "整理值班手册");
      const taken = await threadOf(page, "整理值班手册");
      await anew(page);
      await say(page, "核对账单");
      await beside(page, page.locator("[data-answer]").filter({ hasText: "ack: 整理值班手册" }), "引用这条回答");
      expect((await request.post(`/api/v1/threads/${taken}/detach`, { headers, data: { reason: "x" } })).ok()).toBeTruthy();
      await box(page).fill("第二节再短一点");
      await button(page, "发送").click();
      await expect(page.getByRole("alert").filter({ hasText: "终端" })).toBeVisible();
      await expect(box(page)).toHaveValue("第二节再短一点");
      await expect(quoting(page)).toContainText("fake turn=1");
      await expect(page.locator("[data-mine]"), "没有发出去").toHaveCount(2);
      await capture(page, "in-a-terminal");
      await option(page, "归到哪件");
      await page.getByRole("menuitemradio", { name: "新开一件" }).click();
      await say(page, "第二节再短一点");
      expect(await threadOf(page, "第二节再短一点")).not.toBe(taken);
      await expect(mine(page, "第二节再短一点").locator("[data-quoted]")).toContainText("fake turn=1");
    });

    test("不能引用的不给按钮：还没进对话的、到一半接着写的、断之前一个字都没写的；断之前写了的引用写出来的那份", async ({ page }) => {
      const at = new Date(Date.now() - 60_000).toISOString(), thread = { id: "thr_1", title: "整理值班手册" };
      const said = (id, more) => ({ id, kind: "said", at, text: "他说的 " + id, thread, turn: id, from: { entry: "web" }, state: "done", ...more });
      const stop = { why: "设备中途断开", next: "说「继续」", detail: "" };
      await page.route(/\/api\/v1\/timeline(\?|$)/, (r) => r.fulfill({ json: { before: "", rows: [
        said("msg_1"), { id: "msg_1a", kind: "answer", at, text: "答的一", thread, turn: "msg_1", to: [{ id: "msg_1", text: "他说的 msg_1" }] },
        said("msg_2"), { id: "msg_2a:end", kind: "answer", at, text: "答的二", thread, turn: "msg_2", to: [{ id: "msg_2", text: "他说的 msg_2" }] },
        said("msg_3", { state: "failed" }), { id: "msg_3f", kind: "failed", at, text: "", thread, turn: "msg_3", stop },
        said("msg_4", { state: "failed" }), { id: "msg_4f", kind: "failed", at, text: "先读完了 12 张", wrote: "msg_4w", thread, turn: "msg_4", stop },
        said("wrd_5", { state: "queued", words: "wrd_5" }),
      ] } }));
      await page.goto("/");
      const tool = (id) => page.locator(`[data-line="${id}"]`).getByRole("button", { name: /^引用/, includeHidden: true });
      for (const id of ["msg_1", "msg_1a", "msg_2", "msg_4f"]) await expect(tool(id), id).toHaveCount(1);
      for (const id of ["msg_2a:end", "msg_3f", "wrd_5"]) await expect(tool(id), id).toHaveCount(0);
      const out = [];
      await page.route(/\/api\/v1\/intake\/send$/, (r) => (out.push(r.request().postDataJSON()), r.fulfill({ status: 400, json: { error: "先不发" } })));
      await beside(page, page.locator('[data-line="msg_4f"]'), "引用这条回答");
      await box(page).fill("接着读");
      await button(page, "发送").click();
      await expect.poll(() => out.map((o) => o.quote)).toEqual(["msg_4w"]);
    });

    test("归到哪件自己选：选了哪条就直接去哪条，新开就新开，引用只当上下文；只管这一句", async ({ page, request }) => {
      const service = await decider({ "金额再核一遍": ["say", "整理值班手册"], "日期也看一下": ["say", "整理值班手册"] });
      try {
        await page.goto("/");
        await say(page, "整理值班手册");
        const first = await threadOf(page, "整理值班手册");
        await anew(page);
        await say(page, "核对账单");
        const second = await threadOf(page, "核对账单");
        await useDecider(request, service);
        await page.reload();
        await goesTo(page, "自动归类");
        const out = await sent(page), id = await answers(page, "ack: 整理值班手册").getAttribute("data-line");
        const from = page.locator(`[data-line="${id}"]`);

        await beside(page, from, "引用这条回答");
        await option(page, "归到哪件");
        const menu = page.getByRole("menu", { name: "归到哪件" });
        await expect(menu.getByRole("menuitemradio")).toHaveText([/自动归类/, /接着《整理值班手册》.*引用的那句在这条里/, "新开一件", "接着《核对账单》", "接着《整理值班手册》"]);
        await capture(page, "where");
        await menu.getByRole("menuitemradio", { name: "接着《核对账单》" }).click();
        await expect(goes(page)).toHaveText("接着《核对账单》");
        await expect(quoting(page)).toBeVisible();
        await say(page, "金额再核一遍");
        expect(out.at(-1)).toMatchObject(["chat", { thread_id: second, quote: id }]);
        expect(await threadOf(page, "金额再核一遍")).toBe(second);
        await goesTo(page, "自动归类");

        await beside(page, from, "引用这条回答");
        await option(page, "归到哪件");
        await menu.getByRole("menuitemradio", { name: "新开一件" }).click();
        await say(page, "日期也看一下");
        expect(out.at(-1)).toMatchObject(["intake", { force_new_session: true, quote: id }]);
        expect([first, second]).not.toContain(await threadOf(page, "日期也看一下"));
        await goesTo(page, "自动归类");
      } finally { service.close(); }
    });
  });
