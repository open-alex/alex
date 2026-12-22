import { test, expect, capture } from "./fixture.js";

const feishu = "/api/v1/channels/feishu/";
for (const width of [390, 1440]) {
  test(width + "px 没填本人账号时渠道页说清谁都不理，私聊一句就能认领", async ({ page, request }) => {
    // Saved but never started, so nothing here connects to Feishu.
    const saved = await request.put(feishu + "config", {
      data: { mode: "ws", app_id: "cli_sandbox", app_secret: "sandbox", display_name: "回归机器人" },
    });
    expect(saved.ok()).toBeTruthy();
    await page.setViewportSize({ width, height: 900 });
    await page.goto("/channels");
    const warning = page.getByText("没填你的飞书账号，机器人现在谁都不理");
    await expect(warning).toBeVisible();
    const mine = page.getByRole("button", { name: "这是我" });
    await expect(mine).toHaveCount(0);
    await capture(page, "owner-missing");

    const said = await request.post(feishu + "webhook", {
      data: { chat_id: "oc_dm", chat_type: "p2p", sender_id: "ou_0123456789abcdef", msg_type: "text", message_id: "om_me", text: "今天的口令是青柠" },
    });
    expect((await said.json()).thread_id).toBeFalsy();
    await expect(page.getByText(/今天的口令是青柠/)).toBeVisible({ timeout: 9000 });
    await capture(page, "owner-claim");
    await mine.click();
    await expect(warning).toBeHidden();
    await page.reload();
    await expect(page.getByText("ou_01234••••cdef")).toBeVisible();
    await expect(warning).toBeHidden();
    expect(await (await request.get(feishu + "config")).json()).toMatchObject({
      owner_open_id: "ou_0123456789abcdef", app_id: "cli_sandbox", display_name: "回归机器人", has_app_secret: true,
    });

    // Feishu numbers the same person differently in every app, so moving to
    // another app must ask again instead of locking the owner out quietly.
    await page.route("**" + feishu + "config", (route) => {
      const sent = route.request().method() === "PUT" && { ...route.request().postDataJSON(), start_now: false };
      return route.continue(sent ? { postData: JSON.stringify(sent) } : {});
    });
    await page.getByRole("button", { name: "编辑配置" }).click();
    await page.getByLabel("App ID").fill("cli_another");
    await page.getByRole("button", { name: /保存并启动/ }).click();
    await expect(warning).toBeVisible();
  });
}
