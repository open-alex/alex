import { test, expect, capture, settledPanel } from "./fixture.js";
import { decider } from "./decider.js";
import { fits, here, inPanel, openBar, panel, unfoldHere } from "./home.js";
import { inGroup, nextStep, openItem, part } from "./items.js";
import { counts, only } from "./sidebar.js";
import { asks } from "./tools.js";

test.use({ entry: "domain", sealed: true });

const button = (root, name) => root.getByRole("button", { name, exact: true });
const wrap = (text, reply, items) => asks(text, "wrap", items) + " [FAKE:SAY:" + reply + "]";

/** 先不开判断服务，每句各进一条对话。 */
async function replay(request) {
  expect((await request.put("/api/v1/classifier", { data: { on: false, candidates: [] } })).ok()).toBeTruthy();
  return async (prompt, thread_id) => {
    const sent = await request.post("/api/v1/chat/send", { data: { harness: "fake", prompt, thread_id } });
    expect(sent.ok(), await sent.text()).toBeTruthy();
    const id = (await sent.json()).thread_id;
    await expect.poll(async () => (await (await request.get("/api/v1/threads/" + id)).json()).thread.Status).toBe("completed");
    return id;
  };
}

for (const width of [1440, 390]) {
  test("几条对话要他做同一件事，等你只列一条，每条都进得去，一次了结 " + width, async ({ page, request }) => {
    test.setTimeout(60_000);
    await page.setViewportSize({ width, height: 900 });
    const send = await replay(request);
    const wide = "把甲机、乙机、丙机升级到 2.4", narrow = "给甲机和乙机点升级", other = "看过方案后告诉我能不能开工";
    const small = await send(wrap("状态没有更新", "要你点一下升级。", { need_owner: [narrow] }));
    const large = await send(wrap("登录误报排查", "升级后才生效。", { need_owner: [wide] }));
    await send(wrap("导出页改版", "方案在这里。", { need_owner: [other] }));
    await send(wrap("登录页改版", "方案写好了。", { need_owner: [other] }));
    const read = async () => {
      const p = await (await request.get("/api/v1/progress")).json();
      return (p.desk ?? p.home).filter((it) => it.state === "owner");
    };
    expect(await read(), "没有比过之前各列各的").toHaveLength(4);
    const model = await decider();
    model.covers = (done, asked) => done.asks_him_to === wide && asked.asks_him_to === narrow;
    try {
      const on = await request.put("/api/v1/classifier", { data: { on: true, candidates: [{ endpoint: model.url, model: "test-model" }] } });
      expect(on.ok(), await on.text()).toBeTruthy();
      await expect.poll(async () => (await read()).length).toBe(3);
      const reply = (await read()).find((it) => it.title === wide).same[0].reply;

      await page.goto("/");
      await openBar(page);
      await expect(inPanel(page, "you").locator("[data-item]")).toHaveCount(3);
      await expect(here(page, other), "一样的话，说的是两件事").toHaveCount(2);
      await expect(here(page, narrow)).toHaveCount(0);
      const row = await unfoldHere(page, wide);
      await expect(row).toContainText("2 条对话都在等这件事");
      const sources = row.locator("[data-source]");
      await expect(sources).toHaveCount(2);
      await expect(sources.nth(1)).toContainText(narrow);
      await expect(row.getByRole("button", { name: "其他处理" }), "继续哪一条要进去说").toHaveCount(0);
      await settledPanel(panel(page), { parentDialog: width === 390 });
      await fits(page);
      await capture(page, "same-home-" + width);

      await page.goto("/");
      if (width === 390) await button(page.locator(".mob-bnav"), "对话").click();
      await counts(page, "等你", 3);
      await only(page, "等你");
      const left = page.locator(".hm-tree-list [data-remainder=need_owner]").filter({ hasText: wide });
      await expect(left.locator("[data-source]")).toHaveCount(2);
      await expect(button(left, "继续")).toHaveCount(0);
      await settledPanel(left, { parentDialog: width === 390 });
      await capture(page, "same-left-" + width);
      await left.locator(`[data-source="${small}"] a`).click();
      await expect(page).toHaveURL(new RegExp("/c/" + small + "[?]reply=" + reply));
      await expect(page.getByText("要你点一下升级。", { exact: true }).filter({ visible: true }).last()).toBeInViewport();

      // 拆开以后各列各的，再比也不合回去。
      const item = await openItem(page, wide, { view: "mine", state: "you" });
      const talk = await part(page, "对话与来源");
      for (const id of [small, large]) await expect(talk.locator(`a[href^="/c/${id}"]`)).toBeVisible();
      await expect(item).toContainText("2 条对话都在等这件事");
      await capture(page, "same-item-" + width);
      await button(talk, "拆开").click();
      await expect.poll(async () => (await read()).length).toBe(4);
      expect((await request.put("/api/v1/classifier", { data: { on: true, candidates: [{ endpoint: model.url, model: "test-model" }] } })).ok()).toBeTruthy();
      await page.goto("/missions");
      await expect(inGroup(page, "you")).toHaveCount(4);

      // 两条对话又各提了一件同样的事，点一次完成，两边都了结，别的还在。
      model.covers = (done, asked) => done.asks_him_to === "给打印机换墨盒并补纸" && asked.asks_him_to === "给打印机换墨盒";
      const ends = (tid, title) => send(wrap("再看看", "还差这一步。", { need_owner: [title] }), tid);
      await ends(small, "给打印机换墨盒");
      await ends(large, "给打印机换墨盒并补纸");
      await expect.poll(async () => (await read()).find((it) => it.title === "给打印机换墨盒并补纸")?.same?.length).toBe(1);
      await openItem(page, "给打印机换墨盒并补纸", { view: "mine", state: "you" });
      await button(nextStep(page), "完成").click();
      await expect.poll(async () => (await read()).map((it) => it.title).sort()).toEqual([wide, narrow, other, other].sort());
      await page.goto("/missions");
      await expect(inGroup(page, "you")).toHaveCount(4);
    } finally { model.close(); }
  });
}
