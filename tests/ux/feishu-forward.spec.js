import { test, expect, capture } from "./fixture.js";
import { feishuTown, ownerInFeishu } from "./feishu-town.js";

test.use({ entry: "domain", sealed: true });
test("私聊的合并转发按引用资料送达，读不到时说明原因", async ({ page, request, hubHome }) => {
  test.setTimeout(45_000);
  const town = await feishuTown();
  try {
    await ownerInFeishu(request, hubHome, town);
    const [app] = town.lines.keys(), chat = "oc_" + app, id = "om_forward";
    const send = (message_id) => town.happens(app, "im.message.receive_v1", {
      sender: { sender_type: "user", sender_id: { open_id: "ou_me_" + app.slice(4).replace(/0{10}$/, "") } },
      message: { message_id, chat_id: chat, chat_type: "p2p", message_type: "merge_forward", content: "Merged and Forwarded Message" },
    });
    town.messages = new Map([[id, [
      { message_id: id, chat_id: chat, msg_type: "merge_forward" },
      { upper_message_id: id, message_id: "om_one", msg_type: "text", sender: { sender_name: "小林" }, body: { content: JSON.stringify({ text: "明天下午三点彩排" }) } },
    ]]]);
    send(id);
    await expect.poll(() => town.told, { timeout: 12_000 }).toContain("已读取其中 1 条");
    const threads = async () => (await (await request.get("/api/v1/threads")).json()).threads;
    await expect.poll(async () => (await threads()).length).toBe(1);
    await page.goto("/c/" + (await threads())[0].ID);
    await expect(page.locator("main")).toContainText("已读取其中 1 条");
    await expect(page.locator("main")).not.toContainText("Merged and Forwarded Message");
    await capture(page, "quoted-forward");
    send("om_unavailable");
    await expect.poll(() => town.told).toContain("没有取到可读文字");
    expect(await threads()).toHaveLength(1);
  } finally { town.close(); }
});
