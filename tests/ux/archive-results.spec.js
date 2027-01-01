import { test, expect, capture, visit } from "./fixture.js";
import { connect, pair } from "./device.js";
<<<<<<< HEAD
import { openedItem } from "./items.js";
=======
import { body, forget, inList, list, record } from "./knowledge.js";
>>>>>>> feat/ui-v6

test.use({ entry: "domain", here: false });
const button = (root, name) => root.getByRole("button", { name, exact: true });

for (const width of [390, 1440]) {
  test("本人验收后写成能单独看懂的一条，按别名检索、回到原答复，忘记后重启不再出现 " + width, async ({ page, request, site }) => {
    test.setTimeout(60000);
    await page.setViewportSize({ width, height: 890 });
    const proof = "枫林合同第七版已核对，税率和金额均一致。";
    // 第一稿照抄催办的话，读稿时看不懂，退回去重写。
    const entry = { title: "枫林合同以第七版为准", text: "枫林合同第七版的税率和金额一致，付款按这一版。", words: ["maple"] };
    const drafts = [];
    const device = await connect(site.hub, "review", await pair(request, "review"), { answers: { "hub.ask_once": ({ prompt }) => {
      if (prompt.includes('{"unclear":[')) return { text: JSON.stringify({ unclear: prompt.includes("按上面说的") ? ["按上面说的"] : [] }) };
      if (!prompt.includes('{"notes":[')) return { text: JSON.stringify({ title: "" }) };
      if (!prompt.includes("办完的事")) return { text: JSON.stringify({ notes: [] }) };
      drafts.push(prompt);
      return { text: JSON.stringify({ notes: [drafts.length === 1 ? { ...entry, text: "按上面说的付款。" } : entry] }) };
    } } });
    expect((await request.put("/api/v1/tiers/fast", { data: { candidates: [{ harness: "fake", model: "writer", allowed_node_ids: ["review"] }] } })).ok()).toBe(true);
    const patrol = "/api/v1/settings/knowledge/patrol";
    await page.goto("/");
    await visit(page, "知识库");
    await page.getByRole("tab", { name: "来源与维护" }).click();
    await page.getByRole("button", { name: "做完的事", exact: true }).click();
    await page.getByText("归档新完成事项", { exact: true }).click();
    await expect(page.getByRole("switch", { name: "归档新完成事项" })).toBeChecked();
    // A more recent archive cannot displace current guidance for the same query.
    const live = await request.post("/api/v1/settings/memories", { data: { title: "当前合同指引", content: "枫林合同只查最新版本" } });
    expect(live.ok(), await live.text()).toBe(true);
    const made = await request.post("/api/v1/missions", { data: { title: "合同复核", goal: "检查两版合同", milestones: ["核对金额"] } });
    const mid = (await made.json()).mission.ID;
    const path = "/api/v1/missions/" + mid;
    try {
      const dispatched = await request.post(path + "/instruct", { data: { request_id: "release", instruction: "逐项核对" } });
      expect(dispatched.ok(), await dispatched.text()).toBe(true);
      const turn = await device.turn();
      device.report(turn, "session.started", {});
      device.report(turn, "assistant.message", { text: proof, mission_item_id: turn.command_id });
      device.report(turn, "session.completed", { mission_item_id: turn.command_id });
      const read = async () => (await (await request.get(path)).json());
      await expect.poll(async () => (await read()).mailbox.at(-1).status).toBe("done");
      const reply = (await read()).mailbox.at(-1).reply_message_id;
      await page.goto("/missions/" + mid + "?tab=check");
      await page.getByRole("checkbox", { name: "核对金额", exact: true }).check();
      await button(page, "验收并完成").click();
      await expect(openedItem(page)).toHaveAttribute("data-state", "done");
      const entries = async () => (await (await page.request.get("/api/v1/settings/knowledge", { headers: { "X-Alex-Web": "1" } })).json()).filter((d) => d.kind === "archive");
      await expect.poll(async () => (await entries()).map((d) => [d.title, d.content]), { timeout: 30000 }).toEqual([[entry.title, entry.text]]);
      expect(drafts).toHaveLength(2);
      expect(drafts[0]).toContain(proof);
      expect(drafts[1]).toContain("按上面说的");
      await page.goto("/knowledge");
      const search = page.getByRole("searchbox", { name: "搜知识、项目或原话" }), rows = page.locator("main .k-list [data-knowledge]");
      const findArchive = async () => {
        await list(page);
        await search.fill("Maple 付款"); // 词不用连着，别名也行
        await expect(rows).toHaveCount(1);
        await search.fill("枫林合同");
        await expect(rows.first()).toContainText("当前合同指引");
        const found = inList(page, entry.title);
        await expect(found).toContainText("归档", { timeout: 4000 });
        await found.getByRole("button").click();
      };
      await page.reload();
      await findArchive();
      const article = record(page);
      await expect(body(page)).toHaveText(entry.text);
      await expect(article).toContainText("maple");
      await expect(article).not.toContainText("检查两版合同");
      await article.getByRole("button", { name: "原来的事项" }).click();
      await expect(page).toHaveURL("/missions/" + mid);
      await page.goBack();
      const link = article.getByRole("button", { name: "原回复" });
      await link.scrollIntoViewIfNeeded();
      await capture(page, "archive");
      expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(1);
      await link.click();
      await expect(page).toHaveURL("/c/" + turn.thread_id + "?reply=" + reply);
      await expect(page.locator("#reply-" + reply)).toContainText(proof);
      await site.restart();
      await page.goto("/knowledge");
      await findArchive();
      await expect(article).toContainText(entry.text);
      await forget(page);
    } finally { device.leave(); }
    await site.restart();
    const checked = await request.post(patrol, { data: {} });
    expect((await checked.json()).reports[0].archived).toBe(0);
    await page.reload();
    await list(page);
    await page.getByRole("searchbox", { name: "搜知识、项目或原话" }).fill("枫林合同");
    await expect(page.locator("main .k-list [data-knowledge]")).toHaveCount(1);
    await expect(inList(page, "当前合同指引")).toHaveCount(1);
    await expect(page.locator("main")).not.toContainText(entry.title);
  });
}
