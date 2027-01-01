import { test, expect, capture } from "./fixture.js";
import { connect, pair } from "./device.js";

test.use({ entry: "domain", here: false, sealed: true });

for (const width of [1440, 390]) test(`通知没送到只标在原话上，发送方也能看到 ${width}`, async ({ page, request, site }) => {
  const device = await connect(site.hub, "desk", await pair(request, "desk"));
  const send = async (prompt) => {
    await page.goto("/c");
    await page.locator("main .composer-editor [role=textbox]:visible").fill(prompt);
    await page.getByRole("button", { name: "发送消息", exact: true }).click();
    const turn = await device.turn();
    device.report(turn, "session.started", { cli_session_ref: "native-" + turn.session_id });
    return turn;
  };
  try {
    await page.setViewportSize({ width, height: 844 });
    const target = await send("核对交接记录");
    device.report(target, "assistant.message", { text: "记录已核对" });
    device.report(target, "session.completed", {});
    await expect(page.locator("[data-turn-answer]")).toHaveText("记录已核对");
    const from = await send("更新手册");
    expect(from.thread_id).not.toBe(target.thread_id);
    const result = await device.call("node.mcp_proxy", {
      session_id: from.session_id, tool_name: "alex_session_send",
      arguments: { thread_id: target.thread_id, message: "手册更新了", kind: "notification" },
    });
    expect(result.allowed).toBe(true);
    const notice = await device.turn();
    expect(notice.thread_id).toBe(target.thread_id);
    device.report(notice, "session.started", {});
    device.report(notice, "session.error", { error_class: "model_unavailable", message: "model unavailable" });
    const receipt = page.locator("[data-system-notice]").filter({ hasText: "通知没送到" });
    await expect(receipt).toContainText("手册更新了");
    device.report(from, "assistant.message", { text: "手册已更新" });
    device.report(from, "session.completed", {});
    await page.goto("/c/" + target.thread_id);
    await expect(receipt).toContainText("手册更新了");
    await expect(page.locator("[data-turn-answer]")).toHaveText("记录已核对");
    await expect(page.locator("[data-stopped]")).toHaveCount(0);
    const detail = await (await request.get("/api/v1/threads/" + target.thread_id)).json();
    expect(detail.thread.Status).toBe("completed");
    await capture(page, "notification-" + width);
  } finally { device.leave(); }
});
