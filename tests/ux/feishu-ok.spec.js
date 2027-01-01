import { DatabaseSync } from "node:sqlite";
import { join } from "node:path";
import { test, expect, capture } from "./fixture.js";
import { feishuTown, ownerInFeishu } from "./feishu-town.js";

test.use({ entry: "domain", sealed: true });

test("手动连接飞书写明 OK 表情订阅和批准的区别", async ({ page }) => {
  await page.goto("/settings?section=feishu");
  await page.getByRole("button", { name: "手动接入" }).click();
  await expect(page.getByRole("dialog")).toContainText("im.message.reaction.created_v1");
  await expect(page.getByRole("dialog")).toContainText("im:message.reactions:read");
  await expect(page.getByRole("dialog")).toContainText("点 OK 不会批准操作");
  await capture(page, "ok-subscription");
});

test("私聊回复上点 OK 只回到这条对话，重复事件不重复派发", async ({ page, request, hubHome }) => {
  test.setTimeout(55_000);
  const town = await feishuTown();
  try {
    const feishu = await ownerInFeishu(request, hubHome, town);
    feishu.says("确认值班排期");
    const db = new DatabaseSync(join(hubHome, "alex.db"), { readOnly: true });
    try {
      const first = () => db.prepare("SELECT thread_id,coalesce(json_extract(payload_json,'$.shown.answer'),json_extract(payload_json,'$.shown.message')) card FROM outbox WHERE idempotency_key GLOB 'feishu-reply-*' AND status='sent' ORDER BY rowid LIMIT 1").get();
      await expect.poll(() => first()?.card, { timeout: 15_000 }).toBeTruthy();
      const { thread_id: thread, card } = first();
      const [app] = town.lines.keys();
      const owner = "ou_me_" + app.slice(4).replace(/0{10}$/, "");
      const react = (who) => town.happens(app, "im.message.reaction.created_v1", {
        message_id: card, operator_type: "user", user_id: { open_id: who }, reaction_type: { emoji_type: "OK" }, action_time: "1700000000000",
      });
      react("ou_other");
      react(owner);
      react(owner);
      const steps = () => db.prepare("SELECT count(*) n FROM instructions WHERE json_extract(item,'$.thread_id')=? AND status='done'").get(thread).n;
      await expect.poll(steps, { timeout: 15_000 }).toBe(2);
      await page.goto("/c/" + thread);
      await expect(page.locator("main")).toContainText("点了 OK");
      expect(steps()).toBe(2);
      await capture(page, "ok-received");
    } finally { db.close(); }
  } finally { town.close(); }
});
