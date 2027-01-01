import { test, expect, capture, pickFrom } from "./fixture.js";
import { asks } from "./tools.js";
import { back, group, inGroup, itemRow, openedItem, openItem } from "./items.js";

const button = (root, name) => root.getByRole("button", { name, exact: true });
const post = async (request, path, data) => {
  const res = await request.post("/api/v1/" + path, { headers: { "X-Alex-Web": "1" }, data });
  expect(res.ok(), await res.text()).toBeTruthy();
  return res.json();
};
const goal = async (request, title, milestones = []) => (await post(request, "missions", { title, goal: title, milestones })).mission.ID;
/** 一条对话做出一样东西。 */
const made = async (request, title, note) => {
  const { thread_id } = await post(request, "chat/send", { harness: "fake", prompt: title + " [FAKE:TOOL:alex_product:" + JSON.stringify({ result: { title, summary: note }, products: [{ kind: "finding", title: title + "的结论", note }] }) + "]" });
  const all = async () => (await (await request.get("/api/v1/results")).json()).results.find((r) => r.title === title && r.state === "done");
  await expect.poll(async () => !!(await all())).toBe(true);
  return { thread: thread_id, result: (await all()).id };
};

for (const width of [1440, 390])
  test.describe("域名入口 " + width, () => {
    test.use({ entry: "domain", viewport: { width, height: 900 } });

    test(width + "px 三页合成一页以后，旧地址都落到对的那一组、那一件，带的参数还管用", async ({ page, request }) => {
      const waiting = await goal(request, "整理值班手册"), over = await goal(request, "旧的发布步骤");
      const { result, thread } = await made(request, "对好一月账单", "金额一致");
      const { mission } = await (await request.get("/api/v1/missions/" + over)).json();
      await post(request, `missions/${over}/workspace`, { revision: mission.CurrentRevisionNo, action: "delete" });
      const tab = page.getByRole("tablist", { name: "事项的视图" }).getByRole("tab", { selected: true }), search = page.getByRole("searchbox", { name: "搜标题、编号、成果或原话" });
      for (const [old, to, view, state, title] of [
        ["/progress", "/missions", "要你处理"],
        ["/progress?show=idle", "/missions?at=idle", "进行中", "todo", "整理值班手册"],
        ["/progress?show=done", "/missions?at=done", "完成", "done", "对好一月账单"],
        ["/results", "/missions?view=all", "全部", "done", "对好一月账单"],
        ["/missions?status=已归档", null, "全部", "off", "旧的发布步骤"],
      ]) {
        await page.goto(old);
        if (to) await expect(page, old).toHaveURL(to);
        await expect(tab, old).toContainText(view);
        if (state) await expect(group(page, state), old).toBeInViewport();
        if (title) await expect(inGroup(page, state), old).toContainText(title);
      }
      await page.goto("/results?q=金额一致");
      await expect(search).toHaveValue("金额一致");
      await expect(itemRow(page)).toHaveCount(1);
      for (const [old, title] of [["/results/" + result, "对好一月账单"], ["/missions/" + waiting, "整理值班手册"], ["/missions/" + thread, "对好一月账单"]]) {
        await page.goto(old);
        await expect(openedItem(page).getByRole("heading", { name: title }), old).toBeVisible();
      }
      // 没有这一件，说没找到，也有路可走。
      await page.goto("/results/res_gone");
      await expect(page.getByText("没找到这件事")).toBeVisible();
      await button(page, "看全部").click();
      await expect(page).toHaveURL("/missions?view=all");
    });

    test(width + "px 按上线情况筛得出来；每天都做的同名几条收成一行，点开一条不少（约定的数据）", async ({ page, request }) => {
      const since = (n) => new Date(Date.now() - n * 3600e3).toISOString();
      const talk = (id, title, more) => ({ thread_id: "thr_" + id, title, phase: "done", detail: "已回复", since: since(1), unassigned: true, ...more });
      // 先读好：在替身里现取，取到一半页面刷新了，这一条就断在半路。
      const real = await (await request.get("/api/v1/progress")).json();
      await page.route("**/api/v1/progress", (route) => route.fulfill({ json: { ...real,
        doing: [talk("queued", "改好了的登录页", { phase: "running", live: "queued" })],
        done: [talk("live", "! 上线了的**首页**", { live: "live", live_at: since(2) }), talk("talk", "只是回复过的"), ...[1, 2, 3].map((n) => talk("day" + n, "每日巡检", { since: since(24 * n) })), ...[1, 2].map((n) => talk("two" + n, "对账", { since: since(24 * n) }))],
      } }));
      await page.goto("/missions");
      const filter = async (name) => {
        await page.locator("main").getByRole("button", { name: /^筛选/ }).click();
        await pickFrom(page, "按上线情况筛选", name);
        // 下拉框收完了，Esc 才轮到筛选；筛选收完了，再点才是打开。
        await expect(page.getByRole("option")).toHaveCount(0);
        await page.keyboard.press("Escape");
        await expect(page.getByRole("combobox", { name: "按上线情况筛选", exact: true })).toHaveCount(0);
      };
      for (const [name, title] of [["已上线", "上线了的首页"], ["排队上线", "改好了的登录页"]]) {
        await filter(name);
        await expect(itemRow(page)).toHaveCount(1);
        await expect(itemRow(page), "回复里的记号不留在清单上").toContainText(title);
        await expect(itemRow(page)).not.toContainText(/[*!]/);
      }
      await page.reload();
      await expect(itemRow(page), "刷新以后还是这样筛").toContainText("改好了的登录页");
      await filter("不限");
      await page.goto("/missions?view=done");
      const daily = itemRow(page, "每日巡检"), same = page.getByRole("button", { name: "《每日巡检》同名 3 条" });
      await expect(daily).toHaveCount(1);
      await expect(itemRow(page, "对账"), "两条看得清，不收").toHaveCount(2);
      await expect(page.locator("[data-same]")).toHaveCount(1);
      await capture(page, "same-" + width);
      await same.click();
      await expect(daily).toHaveCount(3);
      await daily.nth(2).getByRole("button").click();
      await expect(page).toHaveURL(/missions\/thr_day3/);
      await page.reload();
      if (width > 768) await expect(daily, "开着的那条在里面，收不起来").toHaveCount(3);
      await expect(openedItem(page)).toHaveAttribute("data-item-page", "thr_day3");
    });

    test(width + "px 数据还没到就能打字，到了以后字还在、光标也没跑", async ({ page, request }) => {
      await goal(request, "整理值班手册");
      await goal(request, "对好一月账单");
      const held = new Promise((go) => (page.held = go));
      await page.route(/\/api\/v1\/(progress|results|missions)(\?|$)/, async (route) => { await held; await route.fallback(); });
      await page.goto("/missions?view=all");
      const search = page.getByRole("searchbox", { name: "搜标题、编号、成果或原话" });
      await search.click();
      await page.keyboard.type("值班");
      page.held();
      await expect(itemRow(page)).toHaveCount(1);
      await expect(search).toBeFocused();
      await page.keyboard.type("手册");
      await expect(search).toHaveValue("值班手册");
      await expect(itemRow(page)).toContainText("整理值班手册");

      // 找不到时页面也不换样子：还在同一个框里接着打，筛选开着就一直开着。
      await page.keyboard.type("第九版");
      await expect(page.getByText("没有匹配的事项")).toBeVisible();
      await expect(search).toBeFocused();
      await page.keyboard.type("附录");
      await expect(search).toHaveValue("值班手册第九版附录");
      await capture(page, "none-found-" + width);

      // 刚打完、还没去总台搜的那一下，清单就已经按打的字筛了。时钟停住，就一直是那一下。
      await search.fill("");
      await expect(itemRow(page)).toHaveCount(2);
      await page.clock.install();
      await page.clock.pauseAt(Date.now() + 1000);
      await search.fill("值班");
      await expect(itemRow(page)).toHaveCount(1);
      await expect(itemRow(page)).toContainText("整理值班手册");
    });

    test(width + "px 数据还没到就点开筛选，到了以后还开着，哪怕一件都没有", async ({ page }) => {
      const held = new Promise((go) => (page.held = go));
      await page.route(/\/api\/v1\/(progress|results|missions)(\?|$)/, async (route) => { await held; await route.fallback(); });
      await page.goto("/missions");
      await page.locator("main").getByRole("button", { name: /^筛选/ }).click();
      const ship = page.getByRole("combobox", { name: "按上线情况筛选", exact: true });
      await expect(ship).toBeVisible();
      page.held();
      await expect(page.getByText("还没有事项")).toBeVisible();
      await expect(ship).toBeVisible();
    });

    test(width + "px 在对话里定下的目标做出了东西，做着和结束以后都只有一行，成果的旧地址也打开它", async ({ page, request }) => {
      const title = "核对一月账单", material = { result: { title: "一月账单", summary: "金额一致" }, products: [{ kind: "finding", title: "对账结论", note: "金额一致" }] };
      const { thread_id } = await post(request, "chat/send", { harness: "fake", prompt: asks(title, "goal", { goal: title }) + " [FAKE:TOOL:alex_product:" + JSON.stringify(material) + "]" });
      const thread = async () => (await (await request.get("/api/v1/threads/" + thread_id)).json()).thread;
      await expect.poll(async () => (await thread()).Status).toBe("completed");
      const mid = (await thread()).MissionID, [made] = (await (await request.get("/api/v1/results")).json()).results;
      expect([!!mid, made.mission_id], "成果写着是为哪个目标做的").toEqual([true, mid]);
      const only = async (when) => {
        await page.goto("/missions?view=all");
        await expect(itemRow(page), when).toHaveCount(1);
        await expect(itemRow(page), when).toHaveAttribute("data-item", mid);
        await page.goto("/results/" + made.id);
        await expect(openedItem(page), when).toHaveAttribute("data-item-page", mid);
        await expect(openedItem(page), when).toContainText("对账结论");
      };
      await only("还没收");
      const { mission } = await (await request.get("/api/v1/missions/" + mid)).json();
      await post(request, `missions/${mid}/workspace`, { revision: mission.CurrentRevisionNo, action: "complete", checked: [] });
      await only("收了以后");
      await expect(openedItem(page)).toHaveAttribute("data-state", "done");
      await capture(page, "one-row-" + width);
    });

    test(width + "px 批量收尾：勾上的一起完成，没成的写明为什么、还勾着，成的不再列", async ({ page, request }) => {
      const ids = [await goal(request, "甲事"), await goal(request, "乙事"), await goal(request, "丙事", ["核对数量"])];
      const status = async () => Promise.all(ids.map(async (id) => (await (await request.get("/api/v1/missions/" + id)).json()).mission.Status));
      await page.goto("/missions?view=going");
      await expect(itemRow(page)).toHaveCount(3);
      const act = async (name) => { await button(page, "事项，更多操作").click(); await page.getByRole("menuitem", { name }).click(); };
      await act("批量处理");
      const bar = page.locator("[data-batch]"), tick = (name) => page.getByRole("checkbox", { name: "选择 " + name });
      await expect(button(bar, "完成")).toBeDisabled();
      await tick("甲事").check();
      await expect(bar).toContainText("已选 1 件");
      await page.getByRole("checkbox", { name: "全选待开始" }).check();
      await expect(bar).toContainText("已选 3 件");
      await capture(page, "batch-" + width);
      await button(bar, "完成").click();
      await expect(bar.getByRole("alert")).toContainText("丙事");
      await expect(itemRow(page)).toHaveCount(1);
      await expect(tick("丙事")).toBeChecked();
      expect(await status()).toEqual(["completed", "completed", "active"]);
      await capture(page, "batch-left-" + width);
      await button(bar, "归档").click();
      await expect(page.locator(".toast")).toContainText("「丙事」归档了");
      await expect.poll(status).toEqual(["completed", "completed", "archived"]);
      await page.goto("/missions?view=all&state=off");
      await expect(itemRow(page)).toHaveText([/丙事/]);
    });

    test(width + "px 每件事写到一半的话各留各的，换一件、刷新都还在，发出去只进它那条对话", async ({ page, request }) => {
      const first = await made(request, "对好一月账单", "金额一致"), second = await made(request, "对好二月账单", "差了两块");
      const words = page.getByRole("textbox", { name: "哪里要改" }), said = async (id) => (await (await request.get("/api/v1/threads/" + id)).json()).messages.filter((m) => m.SenderType === "user").map((m) => m.Content).join("\n");
      await openItem(page, "对好一月账单");
      await words.fill("把小数点对齐");
      if (width === 390) { await back(page); await itemRow(page, "对好二月账单").click(); } else await button(page, "上一件").click();
      await expect(openedItem(page).getByRole("heading", { name: "对好二月账单" })).toBeVisible();
      await expect(words).toHaveValue("");
      await words.fill("标出差在哪");
      await page.reload();
      await expect(words).toHaveValue("标出差在哪");
      await button(openedItem(page), "发送").click();
      await expect(words).toHaveValue("");
      await expect.poll(() => said(second.thread)).toContain("标出差在哪");
      expect(await said(first.thread)).not.toContain("标出差在哪");
      await page.goto("/missions/" + first.result);
      await expect(words).toHaveValue("把小数点对齐");
      expect(await said(first.thread)).not.toContain("把小数点对齐");
    });
  });
