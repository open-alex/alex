import { test, expect, capture } from "./fixture.js";
import { connect, pair } from "./device.js";

test.use({ entry: "domain", here: false });

test("历史图片超限后带摘要换新会话，不重发附件", async ({ page, request, site }) => {
  const device = await connect(site.hub, "study", await pair(request, "study"), { harnesses: [{ Harness: "cc", Status: "ready" }] });
  try {
    const png = Buffer.from("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+aXXsAAAAASUVORK5CYII=", "base64");
    const { id } = await (await request.post("/api/v1/assets", { headers: { "Content-Type": "image/png" }, data: png })).json();
    const sent = await request.post("/api/v1/chat/send", { data: { harness: "cc", prompt: "核对旧版首页的布局", asset_ids: [id] } });
    expect(sent.ok()).toBeTruthy();
    const first = await device.turn();
    expect(first.attachments[0].id).toBe(id);
    device.report(first, "session.started", { cli_session_ref: "original" });
    device.report(first, "assistant.message", { text: "已经核对页眉" });
    device.report(first, "session.completed", {});
    await page.goto("/c/" + first.thread_id);
    await expect(page.locator("[data-talk]")).toContainText("已经核对页眉");
    await page.locator("main .composer-editor [role=textbox]:visible").fill("再看页脚");
    await page.getByRole("button", { name: "发送消息", exact: true }).click();
    const next = await device.turn();
    device.report(next, "session.started", { cli_session_ref: "original" });
    device.report(next, "session.error", { error_class: "protocol_error", message: 'API Error: 400 {"error":{"type":"image_too_large","message":"invalid input"},"request_id":"example-id"}' });
    const stop = page.locator("[data-stopped]");
    await expect(stop).toContainText("图片太大");
    await expect(stop).toContainText("摘要");
    expect(await stop.innerText()).not.toContain("example-id");
    for (const width of [1440, 390]) {
      await page.setViewportSize({ width, height: 860 });
      await capture(page, "image-limit-" + width);
    }
    await stop.getByRole("button", { name: "换新会话接着做" }).click();
    const fresh = await device.turn();
    expect(fresh.session_id).not.toBe(next.session_id);
    expect(fresh.resume_ref).toBeFalsy();
    expect(JSON.stringify(fresh)).toContain("已经核对页眉");
    expect(fresh.attachments ?? []).toHaveLength(0);
    device.report(fresh, "session.started", { cli_session_ref: "fresh" });
    device.report(fresh, "assistant.message", { text: "页脚也检查好了" });
    device.report(fresh, "session.completed", {});
    await expect(page.locator("[data-talk]")).toContainText("页脚也检查好了");
    await expect(stop.getByRole("button", { name: "换新会话接着做" })).toHaveCount(0);
  } finally { device.leave(); }
});
