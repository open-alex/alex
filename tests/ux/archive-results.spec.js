import { test, expect, capture, visit } from "./fixture.js";
import { connect, pair } from "./device.js";

test.use({ entry: "domain", here: false });
const button = (root, name) => root.getByRole("button", { name, exact: true });

for (const width of [390, 1440]) {
  test("本人验收后，知识库可按结果检索、回到原答复，忘记后重启不再出现 " + width, async ({ page, request, site }) => {
    test.setTimeout(60000);
    await page.setViewportSize({ width, height: 890 });
    const device = await connect(site.hub, "review", await pair(request, "review"));
    const proof = "枫林合同第七版已核对，税率和金额均一致。";
    const patrol = "/api/v1/settings/knowledge/patrol";
    await page.goto("/");
    await visit(page, "知识库");
    await page.getByText("维护记录", { exact: true }).click();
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
      await page.goto("/missions/" + mid);
      await page.getByRole("checkbox", { name: "核对金额", exact: true }).check();
      await button(page, "验收并完成").click();
      await expect(button(page, "重新打开事项")).toBeVisible();
      await page.goto("/knowledge");
      await page.getByText("维护记录", { exact: true }).click();
      const inspected = page.waitForResponse(r => r.url().endsWith(patrol) && r.request().method() === "POST");
      await button(page, "立即检查").click();
      expect((await (await inspected).json()).reports[0].archived).toBe(1);
      await page.getByText("维护记录", { exact: true }).click();
      const findArchive = async () => {
        if (width === 390) await button(page, "目录").click();
        await page.getByLabel("搜索知识").fill("枫林合同");
        const entries = page.locator(".tree-entry");
        await expect(entries.first()).toContainText("当前合同指引");
        const found = entries.filter({ hasText: "合同复核" });
        await expect(found).toContainText("已完结", { timeout: 4000 });
        await found.click();
      };
      await page.reload();
      await findArchive();
      const article = page.locator("[data-wiki-article]");
      await expect(article).toContainText(proof);
      await expect(article).toContainText("检查两版合同");
      await expect(article).toContainText("已完结");
      await expect(article.getByRole("link", { name: "查看原事项" })).toHaveAttribute("href", "/missions/" + mid);
      const link = article.getByRole("link", { name: "查看原回复" });
      await expect(link).toHaveAttribute("href", "/c/" + turn.thread_id + "?reply=" + reply);
      await link.scrollIntoViewIfNeeded();
      await capture(page, "archive");
      expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(1);
      await link.click();
      await expect(page.locator("#reply-" + reply)).toContainText(proof);
      await site.restart();
      await page.goto("/knowledge");
      await findArchive();
      await expect(article).toContainText(proof);
      await button(page, "忘记").click();
      await button(page, "确认忘记").click();
      await expect(button(page, "撤销忘记")).toBeVisible();
    } finally { device.leave(); }
    await site.restart();
    const checked = await request.post(patrol, { data: {} });
    expect((await checked.json()).reports[0].archived).toBe(0);
    await page.reload();
    if (width === 390) await button(page, "目录").click();
    await expect(page.getByLabel("搜索知识")).toBeVisible();
    await page.getByLabel("搜索知识").fill("枫林合同");
    await expect(page.locator(".tree-entry")).toHaveCount(1);
    await expect(page.locator(".tree-entry")).toContainText("当前合同指引");
    await expect(page.locator("main")).not.toContainText(proof);
  });
}
