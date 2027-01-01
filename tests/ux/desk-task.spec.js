import { capture, expect, settledPanel, test } from "./fixture.js";
import { connect, pair } from "./device.js";

test.use({ entry: "domain", here: false, sealed: true });

const title = "核对升级记录";
const said = "请对照两次升级，给出结论。";
const task = "保留原有连接。\n记录在 /tmp/" + "trace-".repeat(60) + "/data";
const goal = "给出测量结果和编号 res_" + "A".repeat(180);
const button = (root, name) => root.getByRole("button", { name, exact: true });

for (const width of [1440, 390]) {
  test(`总台派来的任务 · 原话、折叠、回复和旧通知 · ${width}`, async ({ page, request, site }) => {
    const active_session_ids = [];
    const device = await connect(site.hub, "laptop", await pair(request, "laptop"), { desk: true, active_session_ids });
    const start = async () => {
      const cmd = await device.turn();
      active_session_ids.push(cmd.session_id);
      device.report(cmd, "session.started", {});
      return cmd;
    };
    try {
      await page.setViewportSize({ width, height: 844 });
      await page.goto("/settings?section=desk");
      const on = page.getByRole("switch", { name: "总台主会话" });
      await on.click();
      await expect(on).toBeChecked();
      await expect(on).toBeEnabled();
      await page.goto("/");
      await page.locator("main .composer-editor [role=textbox]:visible").fill(said);
      await button(page, "发送").click();
      const desk = await start();
      const event_id = desk.ledger_block.match(/evt_\w+/)[0];
      const order = await device.call("node.mcp_proxy", {
        session_id: desk.session_id, tool_name: "alex_desk_start",
        arguments: { event_id, part: 1, title, task, done_when: goal },
      });
      expect(order.allowed).toBe(true);
      const run = await start();
      for (const text of [said, task, goal]) expect(run.user_prompt).toContain(text);
      device.report(run, "assistant.delta", { text: "正在核对记录" });
      await page.goto(order.result.link);
      const card = page.locator("main [data-desk-task]");
      await expect(card.getByRole("heading")).toHaveText(title);
      await expect(card).toContainText("总台派来的");
      await expect(page.locator("main [data-writing]")).toBeVisible();
      await expect(page.locator("main [data-in-reply-to]")).toHaveCount(0);
      await expect(card).not.toContainText("trace-");
      await expect(card).not.toContainText("res_");
      await capture(page, "派单");
      for (const [label, text] of [["交接详情", task], ["验收要求", goal]]) {
        const toggle = button(card, label);
        await expect(toggle).toHaveAttribute("aria-expanded", "false");
        await toggle.click();
        await settledPanel(card);
        await expect(card.locator("p")).toHaveText(text);
        expect(await card.evaluate(el => el.scrollWidth <= el.clientWidth && el.getBoundingClientRect().right <= innerWidth)).toBe(true);
        if (text === goal) {
          await expect(button(card, "交接详情")).toHaveAttribute("aria-expanded", "false");
          await expect(card.locator("p")).toBeInViewport();
          await toggle.click();
          await expect(card.locator("p")).toHaveCount(0);
        }
      }
      device.report(run, "assistant.message", { text: "核对完成" });
      device.report(run, "session.completed", {});
      await expect(page.locator("main [data-turn-answer]").last()).toContainText("核对完成");
      await expect(page.locator("main [data-in-reply-to]")).toHaveCount(0);
      const origin = card.getByRole("link", { name: "原对话" });
      const href = await origin.getAttribute("href");
      expect(href).toMatch(/^\/\?reply=msg_/);
      await origin.click();
      const target = new URL(href, site.url).searchParams.get("reply");
      const original = page.locator(`main [data-line="${target}"] [data-user-message]`);
      await expect(original).toContainText(said);
      await expect(original).toBeInViewport();

      // Reopen a saved link after newer messages have pushed the source off the first page.
      const timeline = url => url.pathname === "/api/v1/timeline";
      await page.route(timeline, async route => {
        const response = await route.fetch({ url: site.url + "/api/v1/timeline?limit=60" });
        const json = await response.json();
        if (!new URL(route.request().url()).searchParams.has("before")) {
          const row = json.rows.find(r => r.id === target);
          json.rows = Array.from({ length: 20 }, (_, i) => ({
            ...row, id: "later-" + i, turn: "later-" + i, text: "后来的问题 " + i, state: "done",
          }));
          json.before = "first";
        }
        await route.fulfill({ response, json });
      });
      await page.reload();
      await expect(page.locator('[data-line="later-19"]')).toHaveCount(1);
      await expect(original).toBeInViewport();
      await page.unroute(timeline);

      // A history from before the read-side metadata, plus the same text pasted by a user.
      await page.route(url => url.pathname === "/api/v1/threads/" + run.thread_id, async route => {
        const response = await route.fetch(), json = await response.json();
        delete json.desk_task;
        const notice = json.messages[0];
        delete notice.ExternalMsgID;
        notice.Content = "From the front desk:\nSee /c/" + desk.thread_id + "\n\nDone when: verified";
        json.messages.push({ ...notice, ID: "pasted", SenderType: "user", SenderID: "web" });
        await route.fulfill({ response, json });
      });
      await page.goto(order.result.link);
      await expect(card).toHaveCount(1);
      await expect(card.getByRole("link", { name: "原对话" })).toHaveAttribute("href", "/c/" + desk.thread_id);
      await button(card, "验收要求").click();
      await expect(card.locator("p")).toHaveText("verified");
      await expect(page.locator("main [data-user-message]").last()).toContainText("Done when: verified");
    } finally { device.leave(); }
  });
}
