import { connect, pair } from "./device.js";
import { test, expect, capture } from "./fixture.js";

test.use({ entry: "domain", here: false, sealed: true });

test("同一对话两轮都下发完全放开，Antigravity 未回报实际权限时显示未确认，回报后恢复", async ({ page, request, site }) => {
  test.setTimeout(45_000);
  const active = [];
  const studio = await connect(site.hub, "studio", await pair(request, "studio"), {
    harnesses: [{ Harness: "agy", Status: "ready" }], active_session_ids: active, turn_rights: true,
  });
  const trigger = page.locator("[data-perm-trigger]:visible");
  const send = async (words) => {
    await page.locator("main textarea:visible").fill(words);
    const posted = page.waitForRequest((r) => r.method() === "POST" && r.url().endsWith("/api/v1/chat/send"));
    await page.getByRole("button", { name: "发送消息", exact: true }).click();
    expect((await posted).postDataJSON().permission_mode).toBeUndefined();
    const turn = await studio.turn();
    active.push(turn.session_id);
    expect(turn).toMatchObject({ harness: "agy", permission_mode: "bypass" });
    expect(turn.user_prompt).toContain(words);
    return turn;
  };
  const finish = async (turn, text) => {
    studio.report(turn, "assistant.message", { text });
    studio.report(turn, "session.completed", {});
    active.length = 0;
    await expect(page.locator("[data-turn-answer]").last()).toContainText(text);
  };
  try {
    const tier = await request.put("/api/v1/tiers/workhorse", { data: { candidates: [{ harness: "agy" }], is_default: true } });
    expect(tier.ok(), await tier.text()).toBeTruthy();
    await page.setViewportSize({ width: 1440, height: 880 });
    await page.goto("/c");
    await expect(trigger).toHaveText("完全放开");
    const first = await send("整理值班手册");
    const detail = () => page.evaluate(async (id) => {
      const response = await fetch("/api/v1/threads/" + id, { headers: { "X-Alex-Web": "1" } });
      if (!response.ok) throw new Error("读取对话失败 " + response.status);
      const { permission_mode, permission_actual, session } = await response.json();
      return { permission_mode, permission_actual, status: session.Status };
    }, first.thread_id);

    studio.report(first, "session.started", { cli_session_ref: "native", permission_mode: "", permission_why: "unreported" });
    const unknown = {
      permission_mode: "bypass",
      permission_actual: { mode: "", unconfirmed: true, note: expect.stringContaining("没有回报实际权限") },
    };
    await expect.poll(detail).toMatchObject(unknown);
    await expect(trigger).toHaveText("未确认");
    await expect(page.locator("[data-perm-note]")).toContainText("没有回报实际权限");
    await capture(page, "unconfirmed-desktop");
    await finish(first, "已整理值班手册。");
    await expect.poll(detail).toMatchObject({ ...unknown, status: "completed" });

    await page.setViewportSize({ width: 390, height: 844 });
    await page.reload();
    await expect(trigger).toHaveText("未确认");
    await capture(page, "unconfirmed-phone");
    const next = await send("再加一节交接流程");
    expect(next.thread_id).toBe(first.thread_id);
    expect(next.session_id).toBe(first.session_id);
    expect(next.command_id).not.toBe(first.command_id);
    studio.report(next, "session.started", { cli_session_ref: "native", permission_mode: "bypass" });
    await expect.poll(detail).toMatchObject({ permission_mode: "bypass", permission_actual: null, status: "running" });
    await expect(trigger).toHaveText("完全放开");
    await expect(page.locator("[data-perm-note]")).toHaveCount(0);
    await finish(next, "交接流程已补齐。");
    await expect.poll(detail).toMatchObject({ permission_mode: "bypass", permission_actual: null, status: "completed" });
    await page.reload();
    await expect(trigger).toHaveText("完全放开");
    await capture(page, "confirmed-phone");
  } finally {
    studio.leave();
  }
});
