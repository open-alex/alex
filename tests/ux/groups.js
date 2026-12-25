import { expect } from "@playwright/test";
import { once } from "node:events";
import { createServer } from "node:http";
import { decider, useDecider } from "./decider.js";

const feishu = "/api/v1/channels/feishu/";

/**
 * 飞书的替身，机器人往外说的话都收在 said 里。judged 为假就不开分类器，hears 是分类器怎么听本人的话。
 * 群里的话里带着“住院”的，检查时算带出了私事。
 */
export async function group(request, { judged = true, open = ["oc_ops"], hears = {} } = {}) {
  const said = [];
  const mock = createServer(async (req, res) => {
    let raw = "";
    for await (const chunk of req) raw += chunk;
    if (req.method === "POST") said.push(raw);
    res.setHeader("content-type", "application/json");
    res.end(JSON.stringify(req.url.startsWith("/im/v1/chats") ? { items: [{ chat_id: "oc_ops", name: "发布值班" }, { chat_id: "oc_kept", name: "一直在用的群" }] } : { messages: [] }));
  }).listen(0, "127.0.0.1");
  await once(mock, "listening");
  const judge = await decider(hears, undefined, {}, {}, [], ["住院"]);
  const judges = () => useDecider(request, judge);
  if (judged) await judges();
  const base_url = "http://127.0.0.1:" + mock.address().port;
  const saved = await request.put(feishu + "config", {
    data: { mode: "http", base_url, default_tier: "workhorse", context_window: 16, display_name: "回归机器人", allowed_chat_ids: open },
  });
  expect(saved.ok()).toBeTruthy();
  let n = 0;
  return {
    said,
    base_url,
    judges,
    /** 同事 @ 它说一句。 */
    asks: async (text, chat_id = "oc_ops") => {
      const res = await request.post(feishu + "webhook", {
        data: { chat_id, chat_type: "group", sender_id: "ou_colleague", is_mention: true, msg_type: "text", message_id: "om_" + ++n, text },
      });
      expect(res.ok()).toBeTruthy();
    },
    close: () => { mock.closeAllConnections(); mock.close(); judge.close(); },
  };
}
