import { connect, pair } from "./device.js";
import { capture, expect, test } from "./fixture.js";
import { models, runBy } from "./home.js";

// 同一个模型，每台设备从各自的服务商拿，名字的前半段不一样。
test.use({ here: false, sealed: true, entry: "domain" });
const button = (root, name) => root.getByRole("button", { name, exact: true });
const catalog = (...ids) => [{ Harness: "cc", Status: "ready", Capabilities: { asks: true, catalog: {
  default_model: ids[0], models: ids.map((id) => ({ id, label: id, supported_efforts: ["low", "medium"] })),
} } }];

test.describe("同一个模型在两台设备上叫法不同", () => {
  const devices = {};
  const ids = {};
  test.beforeEach(async ({ site, request }) => {
    const list = { study: catalog("silver-5-6", "amber"), attic: catalog("px/silver-5-6", "px/silver/silver-5-6") };
    for (const name of Object.keys(list)) devices[name] = await connect(site.hub, name, await pair(request, name), { harnesses: list[name] });
    for (const n of (await (await request.get("/api/v1/nodes")).json()).nodes) ids[n.Name] = n.ID;
  });
  test.afterEach(() => { for (const d of Object.values(devices)) d.leave(); });

  const save = async (request, candidates) =>
    expect((await request.put("/api/v1/tiers/workhorse", { data: { is_default: true, candidates } })).ok()).toBeTruthy();

  test("照一台设备的名字选好，派到另一台时换成那台的名字", async ({ page, request }) => {
    await save(request, [{ harness: "cc", model: "px/silver/silver-5-6", effort: "medium" }]);
    for (const [on, model] of [["study", "silver-5-6"], ["attic", "px/silver/silver-5-6"]]) {
      await page.goto("/c");
      await runBy(page, { on });
      await page.locator("main .composer-editor [role=textbox]:visible").fill("在" + on + "看一下");
      await button(page, "发送消息").click();
      const turn = await devices[on].turn();
      expect(turn.model).toBe(model);
      devices[on].report(turn, "session.started", { cli_session_ref: "ref-" + turn.session_id });
      devices[on].report(turn, "assistant.message", { text: on + "看过了" });
      devices[on].report(turn, "session.completed", {});
      await expect(page.locator("[data-turn-answer]").last()).toContainText(on + "看过了");
    }
  });

  test("模型只列一次，写明各设备的叫法，分开写的两项能合成一项", async ({ page, request }) => {
    await save(request, [
      { harness: "cc", model: "px/silver/silver-5-6", effort: "medium", allowed_node_ids: [ids.attic] },
      { harness: "cc", model: "silver-5-6", effort: "medium", allowed_node_ids: [ids.study] },
    ]);
    await page.goto("/settings?section=tiers");
    await button(page, "编辑日常主力").click();
    const first = page.locator('[data-tier-candidate="0"]');
    await expect(first).toContainText("silver-5-6");
    await expect(page.locator('[data-tier-candidate="1"] [data-same-model="0"]')).toContainText("和 #1 是同一个模型");
    await capture(page, "two-entries");
    await button(page, "合成一项").click();
    await expect(page.locator("[data-tier-candidate]")).toHaveCount(1);
    await expect(first.locator("[data-model-names]")).toContainText("study");
    await expect(first.locator("[data-model-names]")).toContainText("px/silver/silver-5-6");
    await capture(page, "merged");
    await button(page, "保存档位").click();
    await expect(button(page, "保存档位")).toHaveCount(0);
    await expect(page.locator("[data-default-model]").getByText("silver-5-6", { exact: true })).toBeVisible();
    await page.getByRole("button", { name: /^查看设备.*2 台报告支持/ }).click();
    await expect(page.locator("dt").filter({ hasText: /^attic$/ }).locator("+ dd")).toHaveText("px/silver/silver-5-6 · 报告支持");
    await capture(page, "default-card");
    const tier = (await (await request.get("/api/v1/tiers")).json()).tiers.find((t) => t.id === "workhorse");
    expect(tier.candidates).toHaveLength(1);
    expect([...tier.candidates[0].allowed_node_ids].sort()).toEqual([ids.attic, ids.study].sort());
    await page.goto("/c");
    const list = await models(page);
    await expect(list.getByRole("option", { name: "silver-5-6", exact: true })).toHaveCount(1);
    await expect(list.getByRole("option", { name: /^px\// })).toHaveCount(0);
  });
});
