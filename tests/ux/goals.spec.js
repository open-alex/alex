import { test, expect, capture } from "./fixture.js";
import { itemRow, openItem, openedItem, part } from "./items.js";

/* 立了目标以后：做出来的东西归到这个目标，每条标准指到证明它的那几样，两边互相点得到。 */

const post = async (request, path, data) => {
  const res = await request.post("/api/v1/" + path, { headers: { "X-Alex-Web": "1" }, data });
  expect(res.ok(), await res.text()).toBeTruthy();
  return res.json();
};
const report = (args) => " [FAKE:TOOL:alex_product:" + JSON.stringify(args) + "]";

for (const width of [1440, 390])
  test.describe("域名入口 " + width, () => {
    test.use({ entry: "domain", viewport: { width, height: 900 } });

    test(width + "px 从标准点到证明它的成果，再点回来；成果被换掉，那条标准就重新缺证据", async ({ page, request }) => {
      const title = "做两张骑行地图", milestones = ["洱海能全程骑", "写明制作依据", "发布到测试站"];
      const { mission } = await post(request, "missions", { title, goal: title, milestones });
      const say = async (prompt, thread_id) => {
        const sent = await post(request, "chat/send", { harness: "fake", thread_id, mission_id: thread_id ? undefined : mission.ID, prompt });
        await expect.poll(async () => (await (await request.get("/api/v1/threads/" + sent.thread_id)).json()).thread.Status).toBe("completed");
        return sent.thread_id;
      };
      const page_ = (title, more) => ({ kind: "page", title, note: title + "可以打开", url: "https://example.org/" + encodeURIComponent(title), state: "in_effect", ...more });
      const thread = await say("先做洱海" + report({
        result: { title: "洱海地图", summary: "能从头骑到尾" }, products: [page_("洱海试骑页", { for: [1] }), { kind: "finding", title: "洱海坡度表", note: "按实测", for: [1, 2] }],
        milestones: [{ number: 1, evidence: "全程骑过一遍" }, { number: 3, reason: "还没发布" }],
      }));
      await say("再做崂山" + report({ result: { title: "崂山地图", summary: "山海之间" }, products: [page_("崂山试骑页")] }), thread);

      // 两个成果都在这一件事里，清单里只有它一行。
      await openItem(page, title);
      if (width > 1000) await expect(itemRow(page)).toHaveCount(1);
      const tab = (name) => openedItem(page).getByRole("tab", { name: new RegExp("^" + name) });
      await expect(tab("目标与验收")).toHaveAttribute("aria-selected", "true");
      await expect(tab("目标与验收")).toContainText("2/3");
      await expect(openedItem(page).locator("[data-goal]")).toHaveText(title);
      const rule = (text) => openedItem(page).getByRole("listitem").filter({ hasText: text });
      await expect(rule(milestones[0]).locator("[data-made] button")).toHaveText([/洱海试骑页/, /洱海坡度表/]);
      await expect(rule(milestones[1]).locator("[data-made] button")).toHaveText([/洱海坡度表/]);
      await expect(rule(milestones[2])).toContainText("还没发布");
      await expect(rule(milestones[2]).locator("[data-made]")).toHaveCount(0);
      await capture(page, "goal-criteria-" + width);

      await rule(milestones[1]).getByRole("button", { name: /洱海坡度表/ }).click();
      await expect(tab("成果")).toHaveAttribute("aria-selected", "true");
      const view = openedItem(page).locator("[data-product-view]");
      await expect(view).toContainText("按实测");
      await expect(openedItem(page).getByRole("region", { name: "各项成果" }).getByRole("listitem")).toHaveCount(2);
      await capture(page, "goal-product-" + width);
      await view.getByRole("button", { name: "证明第 1、2 条标准" }).click();
      await expect(tab("目标与验收")).toHaveAttribute("aria-selected", "true");

      // 换掉证明它的那一样，又没说新的证明什么。
      await say("重做坡度表" + report({ result: { title: "洱海地图", summary: "换了数据" }, products: [{ kind: "finding", title: "洱海高程表", note: "换了来源", replaces: "洱海坡度表" }] }), thread);
      await page.reload();
      await part(page, "验收");
      await expect(tab("目标与验收")).toContainText("1/3");
      await expect(rule(milestones[1])).toContainText("登记过的成果已经换掉、作废或没上线，要重新交证据");
      await expect(rule(milestones[1]).locator("[data-made] button")).toHaveText([/洱海坡度表.*有了新的一版/]);
      await expect(rule(milestones[0]).locator("[data-made] button")).toHaveText([/洱海试骑页/]);
      await capture(page, "goal-lost-" + width);
    });
  });
