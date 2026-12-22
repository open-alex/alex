import { createServer } from "node:http";
import { once } from "node:events";
import { test, expect, capture } from "./fixture.js";

const feishu = "/api/v1/channels/feishu/";
const groups = [
  { chat_id: "oc_ops", name: "发布值班" },
  { chat_id: "oc_kept", name: "一直在用的群" },
];

for (const width of [390, 1440]) {
  test(width + "px 没打开的群没有回应，从渠道页打开后才回答，关上又不回答", async ({ page, request }) => {
    const mock = createServer((req, res) => {
      res.setHeader("content-type", "application/json");
      res.end(JSON.stringify(req.url.startsWith("/im/v1/chats") ? { items: groups } : { messages: [] }));
    });
    mock.listen(0, "127.0.0.1");
    await once(mock, "listening");
    try {
      const base_url = "http://127.0.0.1:" + mock.address().port;
      const config = async () => (await request.get(feishu + "config")).json();
      const saved = await request.put(feishu + "config", {
        data: { mode: "http", base_url, default_tier: "workhorse", context_window: 16, allowed_chat_ids: ["oc_kept"] },
      });
      expect(saved.ok()).toBeTruthy();
      let asked = 0;
      const colleagueAsks = async (chat_id, text) => {
        const res = await request.post(feishu + "webhook", {
          data: { chat_id, chat_type: "group", sender_id: "ou_colleague", is_mention: true, msg_type: "text", message_id: "om_" + ++asked, text },
        });
        expect(res.ok()).toBeTruthy();
        return (await res.json()).thread_id;
      };
      expect(await colleagueAsks("oc_ops", "帮我把发布分支推一下")).toBeFalsy();
      expect(await colleagueAsks("oc_ops", "在吗")).toBeFalsy();
      expect((await (await request.get("/api/v1/threads")).json()).threads ?? []).toHaveLength(0);
      expect(await colleagueAsks("oc_kept", "发布到哪一步了")).toBeTruthy();

      await page.setViewportSize({ width, height: 900 });
      await page.goto("/channels");
      const ops = page.getByRole("switch", { name: "发布值班" });
      const kept = page.getByRole("switch", { name: "一直在用的群" });
      await expect(ops).not.toBeChecked();
      await expect(kept).toBeChecked();
      await expect(page.getByText(/别人的提问会在你本人的命令行环境里跑，隔离还没做好，先别给有外人的群打开/)).toBeVisible();
      await ops.scrollIntoViewIfNeeded();
      await capture(page, "groups-closed");

      const row = page.getByRole("listitem").filter({ has: ops });
      await expect(row).toContainText("没打开");
      await ops.click();
      await expect(row).toContainText("已打开");
      await page.reload();
      await expect(ops).toBeChecked();
      await expect(kept).toBeChecked();
      await ops.scrollIntoViewIfNeeded();
      await capture(page, "groups-open");
      expect(await config()).toMatchObject({ allowed_chat_ids: ["oc_kept", "oc_ops"], context_window: 16, base_url });
      expect(await colleagueAsks("oc_ops", "发布到哪一步了")).toBeTruthy();

      await ops.click();
      await expect(row).toContainText("没打开");
      await expect(ops).not.toBeChecked();
      expect(await colleagueAsks("oc_ops", "还在吗")).toBeFalsy();
    } finally {
      mock.close();
    }
  });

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

  test(width + "px 换过机器人后本人也被拒，渠道页说清并能改成新账号，再换接法会重新问", async ({ page, request }) => {
    const mock = createServer((_, res) => {
      res.setHeader("content-type", "application/json");
      res.end(JSON.stringify({ messages: [] }));
    });
    mock.listen(0, "127.0.0.1");
    await once(mock, "listening");
    try {
      const base_url = "http://127.0.0.1:" + mock.address().port;
      const saved = await request.put(feishu + "config", {
        data: { enabled: true, mode: "http", base_url, default_tier: "workhorse", owner_open_id: "ou_last_app_00000001" },
      });
      expect(saved.ok()).toBeTruthy();
      let asked = 0;
      const iSay = async (text) => {
        const res = await request.post(feishu + "webhook", {
          data: { chat_id: "oc_dm", chat_type: "p2p", sender_id: "ou_0123456789abcdef", msg_type: "text", message_id: "om_" + ++asked, text },
        });
        expect(res.ok()).toBeTruthy();
        return (await res.json()).thread_id;
      };
      await page.setViewportSize({ width, height: 900 });
      await page.goto("/channels");
      const refused = page.getByRole("alert").filter({ hasText: "有人私聊机器人，它没有回答" });
      await expect(page.getByText("ou_last_••••0001")).toBeVisible();
      await expect(refused).toHaveCount(0);

      expect(await iSay("今天的口令是青柠")).toBeFalsy();
      await expect(refused).toContainText("今天的口令是青柠", { timeout: 12000 });
      await expect(refused).toContainText("不是你说的别点");
      await capture(page, "owner-changed");
      await refused.getByRole("button", { name: "这是我" }).click();
      await expect(refused).toBeHidden();
      expect(await (await request.get(feishu + "config")).json()).toMatchObject({ owner_open_id: "ou_0123456789abcdef", mode: "http", base_url });
      expect(await iSay("列一下仓库")).toBeTruthy();

      // lark-cli brings its own app, where the same person has another number.
      await page.route("**" + feishu + "config", (route) => {
        const sent = route.request().method() === "PUT" && { ...route.request().postDataJSON(), start_now: false };
        return route.continue(sent ? { postData: JSON.stringify(sent) } : {});
      });
      await page.getByRole("button", { name: "编辑配置" }).click();
      await page.getByText(/高级：接入模式/).click();
      await page.getByRole("combobox", { name: "运行模式" }).click();
      await page.getByRole("option", { name: /lark_cli/ }).click();
      await page.getByRole("button", { name: /保存并启动/ }).click();
      await expect(page.getByText("没填你的飞书账号，机器人现在谁都不理")).toBeVisible();
      expect((await (await request.get(feishu + "config")).json()).owner_open_id ?? "").toBe("");
    } finally {
      mock.close();
    }
  });
}
