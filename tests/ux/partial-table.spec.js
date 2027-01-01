import { readFile } from "node:fs/promises";
import { join } from "node:path";
import { connect, pair } from "./device.js";
import { openFixtureDatabase } from "./fixture-db.js";
import { test, expect, capture } from "./fixture.js";
import { info } from "./home.js";
import { openedItem, part } from "./items.js";

test.use({ entry: "domain", here: false, sealed: true });

const button = (scope, name) => scope.getByRole("button", { name, exact: true });
const table = (team) => ["| 组别 | 交接时间 |", "| --- | --- |", `| ${team} | 14:30 |`].join("\n");

async function incomplete(scope, team) {
  await expect(scope).toContainText(team);
  await expect(scope).toContainText("14:30");
  await expect(scope).toContainText("原回复不完整");
  await expect(button(scope, "查看完整表格")).toHaveCount(0);
  await expect(button(scope, "导出 CSV")).toHaveCount(0);
}

test("短表被截断或只写了一半，任务、历史、对话和总台保留文字，只能导出相邻的完整表格", async ({ page, request, site, hubHome }) => {
  test.setTimeout(60_000);
  const device = await connect(site.hub, "review", await pair(request, "review"), {
    harnesses: [{ Harness: "cc", Status: "ready", Capabilities: { asks: true } }],
  });
  const post = async (url, data) => {
    const response = await request.post(url, { data });
    expect(response.ok(), await response.text()).toBeTruthy();
    return response.json();
  };
  try {
    const tier = await request.put("/api/v1/tiers/workhorse", { data: { candidates: [{ harness: "cc" }], is_default: true } });
    expect(tier.ok(), await tier.text()).toBeTruthy();
    const { mission } = await post("/api/v1/missions", {
      title: "核对交接", goal: "核对各组的交接时间", milestones: ["核对时间"],
    });
    const path = "/api/v1/missions/" + mission.ID;
    const read = async () => (await request.get(path)).json();
    let thread;
    async function answer(team, key) {
      const text = table(team);
      expect(Buffer.byteLength(text)).toBeLessThan(1200);
      await post(path + "/instruct", { thread_id: thread, request_id: key, instruction: "继续核对交接时间" });
      const turn = await device.turn();
      thread ??= turn.thread_id;
      expect(turn.thread_id).toBe(thread);
      const meta = { mission_item_id: turn.command_id };
      device.report(turn, "session.started", { ...meta, cli_session_ref: "native", permission_mode: turn.permission_mode });
      device.report(turn, "assistant.message", { ...meta, text });
      device.report(turn, "session.completed", meta);
      await expect.poll(async () => (await read()).mailbox.at(-1)).toMatchObject({
        id: turn.command_id, status: "done", result: text, reply_message_id: expect.stringMatching(/^msg_/),
      });
      return (await read()).mailbox.at(-1).reply_message_id;
    }

    const full = await answer("北区", "whole");
    const partial = new Map();
    for (const [flag, team] of [["truncated", "南区"], ["unfinished", "东区"]]) {
      const id = await answer(team, flag);
      partial.set(id, team);
      // A lost tail can leave an entirely valid, short Markdown table. Only
      // change the device's stored flags, never the text or the HTTP response.
      const db = openFixtureDatabase(join(hubHome, "alex.db"));
      try {
        expect(db.prepare("UPDATE messages SET truncated=?,unfinished=? WHERE id=? AND thread_id=? AND sender_type='assistant'")
          .run(Number(flag === "truncated"), Number(flag === "unfinished"), id, thread).changes).toBe(1);
      } finally {
        db.close();
      }
      const detail = await read();
      expect(detail.latest_result).toBe(table(team));
      expect(detail.mailbox.find(item => item.reply_message_id === full).result_incomplete).toBeFalsy();
      for (const [message, name] of partial) {
        expect(detail.mailbox.find(item => item.reply_message_id === message)).toMatchObject({
          result_incomplete: true, result: table(name),
        });
      }
      await page.goto("/c/" + thread);
      await incomplete(page.locator("#reply-" + id), team);
      // 从对话走到它是为哪件事做的，那件事的成果里也是同一句。
      await (await info(page)).getByRole("link", { name: /^查看关联事项/ }).click();
      await expect(page).toHaveURL(new RegExp("/missions/" + mission.ID));
      await expect(openedItem(page)).toBeVisible();
      await part(page, "成果");
      await incomplete(page.locator("[data-execution-result]").first(), team);
      await capture(page, "task-" + flag);
    }

    const mails = (await part(page, "进展")).locator("[data-mail]");
    await expect(mails).toHaveCount(3);
    for (const one of await mails.all()) await button(one, "执行详情").click();
    const records = page.locator("[data-execution-result]");
    await expect(records).toHaveCount(3);
    for (const team of partial.values()) await incomplete(records.filter({ hasText: team }), team);
    const neighbor = records.filter({ hasText: "北区" });
    await expect(neighbor).not.toContainText("原回复不完整");
    await button(neighbor, "查看完整表格").click();
    const dialog = page.getByRole("dialog", { name: "完整表格" });
    const download = page.waitForEvent("download");
    await button(dialog, "导出 CSV").click();
    const csv = await readFile(await (await download).path(), "utf8");
    expect(csv).toContain('"北区","14:30"');
    expect(csv).not.toMatch(/南区|东区/);
    await button(dialog, "关闭").click();

    await page.goto("/");
    const timeline = (id) => page.locator(`[data-answer="${id}"]`);
    for (const [id, team] of partial) {
      const row = timeline(id);
      await incomplete(row, team);
      const expand = row.locator('[data-f="full"][aria-expanded="false"]');
      if (await expand.count()) {
        await expand.click();
        await expect(row.locator('[data-f="full"]')).toHaveAttribute("aria-expanded", "true");
        await incomplete(row, team);
      }
    }
    await expect(button(timeline(full), "查看完整表格")).toBeVisible();
    await capture(page, "adjacent-tables");
  } finally {
    device.leave();
  }
});
