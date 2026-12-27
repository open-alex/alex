import { createHash } from "node:crypto";
import { once } from "node:events";
import { createServer } from "node:http";
import { join } from "node:path";
import { DatabaseSync } from "node:sqlite";
import { expect } from "@playwright/test";

// Stands in for Feishu: it makes an application for every scan and keeps the
// line of each bot open, as the real one does.
export async function feishuTown() {
  let ids = 0;
  const town = { waiting: new Set(), lines: new Map(), refused: new Set(), told: "", posts: [], said: [], files: [] };
  const server = createServer(async (req, res) => {
    const parts = [];
    for await (const part of req) parts.push(part);
    const raw = Buffer.concat(parts), body = raw.toString();
    const at = new URL(req.url, "http://town");
    const answer = (value, code = 200) => { res.writeHead(code, { "content-type": "application/json" }); res.end(JSON.stringify(value)); };
    if (at.pathname === "/oauth/v1/app/registration") {
      const form = new URLSearchParams(body);
      if (form.get("action") === "begin") {
        const code = "dev" + (town.scans = (town.scans ?? 0) + 1);
        town.waiting.add(code);
        return answer({ device_code: code, verification_uri_complete: "https://open.feishu.cn/page/launcher?user_code=" + code, interval: 1, expires_in: 600 });
      }
      const code = form.get("device_code");
      if (town.waiting.has(code)) return answer({ error: "authorization_pending" }, 400);
      return answer({ client_id: "cli_" + code + "0000000000", client_secret: "made-up-" + code, user_info: { open_id: "ou_me_" + code, tenant_brand: "feishu" } });
    }
    if (at.pathname === "/callback/ws/endpoint") {
      const app = JSON.parse(body).AppID;
      if (town.refused.has(app)) return answer({ code: 514, msg: "app disabled" });
      return answer({ code: 0, data: { URL: `ws://127.0.0.1:${server.address().port}/line?service_id=1&app=${app}`, ClientConfig: { ReconnectCount: -1, ReconnectInterval: 1, PingInterval: 60 } } });
    }
    if (at.pathname.endsWith("/tenant_access_token/internal")) return answer({ code: 0, tenant_access_token: "made-up", expire: 7200 });
    if (at.pathname.endsWith("/bot/v3/info")) return answer({ code: 0, bot: { open_id: "ou_bot" } });
    if (req.method === "GET") return answer({ code: 0, data: { items: at.pathname.endsWith("/im/v1/messages") ? town.said : town.messages?.get(at.pathname.split("/").at(-1)) ?? [] } });
    if (/\/im\/v1\/(images|files)$/.test(at.pathname)) { // a picture for a card, or a file to send
      const form = await new Response(raw, { headers: { "content-type": req.headers["content-type"] } }).formData();
      const kind = at.pathname.endsWith("images") ? "image" : "file", key = (kind === "image" ? "img" : "file") + "_v3_" + ++ids;
      town.files.push({ kind, key, name: form.get("file_name"), data: Buffer.from(await form.get(kind).arrayBuffer()) });
      return answer({ code: 0, data: { [kind + "_key"]: key } });
    }
    town.told += body + "\n";
    if (at.pathname.includes("/messages")) town.posts.push({ path: at.pathname, body });
    const id = "new_" + ++ids;
    answer({ code: 0, data: { card_id: id, message_id: id, reaction_id: id } });
  });
  server.on("upgrade", (req, socket) => {
    const app = new URL(req.url, "http://town").searchParams.get("app");
    const key = createHash("sha1").update(req.headers["sec-websocket-key"] + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11").digest("base64");
    socket.write(`HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: ${key}\r\n\r\n`);
    town.lines.set(app, socket);
    const gone = () => { if (town.lines.get(app) === socket) town.lines.delete(app); };
    socket.on("close", gone).on("error", gone).on("end", () => socket.end()).resume();
  });
  server.listen(0, "127.0.0.1");
  await once(server, "listening");
  town.url = "http://127.0.0.1:" + server.address().port;
  town.scan = () => town.waiting.delete("dev" + town.scans);
  town.says = (app, sender, text) => {
    const message_id = "om_" + ++ids;
    town.happens(app, "im.message.receive_v1", {
      sender: { sender_type: "user", sender_id: { open_id: sender } },
      message: { message_id, chat_id: "oc_" + app, chat_type: "p2p", message_type: "text", content: JSON.stringify({ text }) },
    });
  };
  // Somebody mentions the bot in the group. It answers the number of the message.
  // Without the mention it is just something said there.
  town.asks = (app, text, mentions = true) => {
    const message_id = "om_" + ++ids, create_time = String(Date.now());
    town.said.unshift({ message_id, create_time, chat_id: "oc_ops", msg_type: "text", sender: { id: "ou_colleague", id_type: "open_id", sender_type: "user" }, body: { content: JSON.stringify({ text }) } });
    town.happens(app, "im.message.receive_v1", {
      sender: { sender_type: "user", sender_id: { open_id: "ou_colleague" } },
      message: { message_id, create_time, chat_id: "oc_ops", chat_type: "group", message_type: "text", content: JSON.stringify({ text: (mentions ? "@_user_1 " : "") + text }),
        mentions: mentions ? [{ key: "@_user_1", name: "bot", id: { open_id: "ou_bot" } }] : [] },
    });
    return message_id;
  };
  // Somebody puts the mention into the message he sent last. Feishu tells nobody.
  town.edits = (text) => Object.assign(town.said[0], { updated: true, body: { content: JSON.stringify({ text: "@_user_1 " + text }) }, mentions: [{ key: "@_user_1", name: "bot", id: "ou_bot", id_type: "open_id" }] });
  // He presses a button of a card that the bot sent.
  town.taps = (app, who, value) => town.happens(app, "card.action.trigger", {
    operator: { open_id: who }, action: { tag: "button", value }, context: { open_message_id: "om_card", open_chat_id: "oc_" + app },
  });
  // Puts an event on the line of one bot: a protobuf frame around it, in one websocket frame.
  town.happens = (app, event_type, what) => {
    const id = "ev_" + ++ids;
    const varint = (n) => (n < 128 ? [n] : [(n % 128) + 128, ...varint(Math.floor(n / 128))]);
    const field = (tag, value) => { const raw = Buffer.from(value); return Buffer.concat([Buffer.from([...varint(tag * 8 + 2), ...varint(raw.length)]), raw]); };
    const header = ([key, value]) => field(5, Buffer.concat([field(1, key), field(2, value)]));
    const event = { schema: "2.0", header: { event_id: id, event_type, app_id: app }, event: what };
    const frame = Buffer.concat([Buffer.from([1, 2, 3, 4].flatMap((tag) => [tag * 8, 1])), ...Object.entries({ type: "event", message_id: id, sum: "1", seq: "0" }).map(header), field(8, JSON.stringify(event))]);
    town.lines.get(app).write(Buffer.concat([Buffer.from([0x82, 126, frame.length >> 8, frame.length & 255]), frame]));
  };
  town.close = () => { town.lines.forEach((s) => s.destroy()); server.closeAllConnections(); server.close(); };
  return town;
}

/**
 * 本人的机器人连在替身上，返回他私聊它的一句、同事在群里问它的一句。Hub 只在主机器人是真连着飞书的那种时才认得出他，
 * 所以先把另一份 profile 的机器人连到替身，再把主机器人的设置改过去，它本身不重连。
 * 说话方式也换成他自己的 Alex：别的口气的机器人不接着网页上的对话说。
 * 用的用例要 sealed: true。
 */
export async function ownerInFeishu(request, home, town) {
  const headers = { "X-Alex-Web": "1" };
  const call = async (method, path, data) => {
    const res = await request.fetch("/api/v1/" + path, { method, data, headers });
    expect(res.ok(), path + " " + (res.ok() ? "" : await res.text())).toBeTruthy();
    return res.json();
  };
  await call("PUT", "channels/feishu/config", { enabled: true, mode: "http", base_url: town.url, default_tier: "workhorse", owner_open_id: "ou_me", private_notices: false });
  await call("POST", "channels/feishu/start");
  const { id } = await call("POST", "profiles", { name: "随身", solves: "随手问", not_for: "", style: "先说结论", skills: [], tools: [], repos: [], docs: [], code_details: false, wait_minutes: 3, devices: [], models: [] });
  const scan = await call("POST", `profiles/${id}/bot`);
  town.scan();
  await expect.poll(async () => (await call("POST", `profiles/${id}/bot/${scan.session_id}`)).status, { timeout: 15000 }).toBe("completed");
  await expect.poll(() => town.lines.size, { timeout: 15000 }).toBe(1);
  const db = new DatabaseSync(join(home, "alex.db"));
  try {
    db.exec("PRAGMA busy_timeout=5000");
    db.exec("UPDATE profiles SET persona_id=(SELECT default_persona_id FROM agents WHERE name='alex')");
    db.exec("UPDATE system_state SET value=json_set(value,'$.mode','ws','$.app_id','cli_main') WHERE key='feishu_config'");
  } finally { db.close(); }
  const [app] = town.lines.keys(), him = "ou_me_" + app.slice(4).replace(/0{10}$/, "");
  return {
    says: (text, who = him) => town.says(app, who, text),
    /** 点它发的卡片上的一个按钮，值就是卡片里写的。 */
    taps: (value) => town.taps(app, him, value),
    /** 同事在群里 @ 它说一句。 */
    asks: (text) => town.asks(app, text),
  };
}
