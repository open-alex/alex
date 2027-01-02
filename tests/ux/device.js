import { expect } from "./fixture.js";

export const nativePairPlatform = `${process.platform}/${process.arch === "x64" ? "amd64" : process.arch}`;
const PLATFORMS = { "darwin/arm64": "macOS · Apple Silicon", "darwin/amd64": "macOS · Intel", "linux/amd64": "Linux · x86_64", "linux/arm64": "Linux · ARM64" };
/** 配对窗口里换一种系统。 */
export async function pairPlatform(page, target) {
  const pick = page.getByRole("dialog").getByRole("combobox", { name: "系统" });
  await pick.click();
  await page.getByRole("option", { name: PLATFORMS[target] }).click();
  await expect(pick).toHaveAttribute("data-pair-platform", target);
}

// Speaks the device protocol, so that a test decides what the device says and
// when it is gone. It answers requests through answers[method](params).
const kept = new Map(); // 每台设备报过的，和真的一样存着，重新连上时把 Alex 还没收到的再报一遍

export async function connect(hub, name, token, { answers = {}, seq = 0, ...program } = {}) {
  const socket = new WebSocket(hub.replace("http", "ws") + "/ws/node", {
    headers: { Authorization: "Bearer " + token, "X-Alex-Node-Name": name },
  });
  const send = (message) => socket.send(JSON.stringify({ jsonrpc: "2.0", ...message }));
  const calls = new Map();
  const waiting = [], turns = [], events = (kept.get(token) ?? []).filter((it) => it.seq <= seq);
  kept.set(token, events);
  const beat = setInterval(() => socket.readyState === 1 && send({ id: "beat", method: "node.heartbeat", params: { active_session_ids: program.active_session_ids ?? [] } }), 10_000);
  socket.onclose = () => clearInterval(beat);
  await new Promise((resolve, reject) => {
    socket.onerror = () => reject(new Error(name + " could not connect"));
    socket.onopen = () =>
      send({
        id: "reg",
        method: "node.register",
        params: { protocol_version: 1, node_name: name, labels: {}, harnesses: [{ Harness: "fake", Status: "ready" }], last_node_event_seq: seq, version: "3.0.1", ...program },
      });
    socket.onmessage = async ({ data }) => {
      const message = JSON.parse(data);
      if (!message.method && calls.has(message.id)) {
        const reply = calls.get(message.id);
        calls.delete(message.id);
        return message.error ? reply.reject(new Error(message.error.message)) : reply.resolve(message.result);
      }
      if (message.result?.node_id) {
        // 连上时，或者 Alex 有一条没存成时，它说收到了哪一条，后面的都再报一遍。
        for (const params of events) if (params.seq > message.result.last_hub_acked_seq) send({ method: "node.event", params });
        return resolve();
      }
      if (message.id === "reg") return resolve();
      if (message.method === "hub.dispatch_command") return (waiting.shift() ?? ((p) => turns.push(p)))(message.params);
      if (!message.method || !message.id) return;
      const answer = await answers[message.method]?.(message.params); // which may take its time
      send(answer ? { id: message.id, result: answer } : { id: message.id, error: { code: -32601, message: "这台设备的版本不支持" } });
    };
  });
  return {
    turn: () => (turns.length ? Promise.resolve(turns.shift()) : new Promise((resolve) => waiting.push(resolve))),
    report: (turn, event_type, payload) => {
      events.push({ seq: ++seq, session_id: turn.session_id, event_type, payload: { command_id: turn.command_id, ...payload } });
      send({ method: "node.event", params: events.at(-1) });
    },
    call: (method, params) => {
      const id = crypto.randomUUID(), reply = Promise.withResolvers();
      calls.set(id, reply);
      send({ id, method, params });
      return reply.promise;
    },
    tell: (method, params) => send({ method, params }),
    seq: () => seq,
    leave: () => socket.close(),
  };
}

export const pair = async (request, name) => (await (await request.post("/api/v1/nodes/pair", { data: { name } })).json()).token;

/** 一台由用例说了算的设备：一轮里用了什么、写到哪儿、什么时候完，都由用例报。 */
export async function laptop(request, site, { answers: more, ...program } = {}) {
  const token = await pair(request, "laptop");
  let at;
  // 每次报平安都写着手上有哪几件。不写的话，一轮超过十秒 Alex 就当它丢了。
  const active_session_ids = [];
  const over = (it) => active_session_ids.splice(0, active_session_ids.length, ...active_session_ids.filter((id) => id !== it.session_id));
  const answers = { ...more, "hub.interrupt_turn": () => { over(at); device.report(at, "session.error", { error_class: "protocol_error", message: "interrupted" }); return {}; } };
  let device = await connect(site.hub, "laptop", token, { answers, active_session_ids, ...program });
  return {
    turn: async () => {
      const it = (at = await device.turn());
      active_session_ids.push(it.session_id);
      device.report(it, "session.started", {});
      return {
        uses: (id, target) => device.report(it, "tool.started", { id, kind: "command", tool: "shell", target, status: "running" }),
        used: (id, target, output_preview) => device.report(it, "tool.completed", { id, kind: "command", tool: "shell", target, output_preview, status: "ok" }),
        /** 看了设备上的一张图。 */
        looks: (id, target, pictures) => {
          device.report(it, "tool.started", { id, kind: "file", tool: "view_image", target, status: "running" });
          device.report(it, "tool.completed", { id, kind: "file", tool: "view_image", target, status: "ok", pictures });
        },
        /** 用了一个工具，带回几张图。 */
        shows: (id, target, pictures) => device.report(it, "tool.completed", { id, kind: "mcp", tool: target.split("/").at(-1), target, status: "ok", pictures }),
        /** 它自己写出来的一段想法，有的执行器会给。text 空着就是只有个记号。 */
        thinks: (id, text) => {
          device.report(it, "tool.started", { id, kind: "thinking", tool: "reasoning", status: "running" });
          device.report(it, "tool.completed", { id, kind: "thinking", tool: "reasoning", output_preview: text, status: "ok" });
        },
        writes: (text) => device.report(it, "assistant.delta", { text }),
        /** 总台这一轮听到的几件，逐件说明办完了。不说的话，Alex 会再叫它起来问一遍。 */
        settles: () => {
          const ids = [...new Set((it.ledger_block ?? "").match(/evt_\w+/g))];
          return ids.length ? device.call("node.mcp_proxy", { session_id: it.session_id, tool_name: "alex_desk_settle", arguments: { items: ids.map((event_id) => ({ event_id, as: "done" })) } }) : undefined;
        },
        /** 听到了他补的话，手里这一段先停在这儿，后面接着写。 */
        pauses: (text) => device.report(it, "assistant.message", { text, goes_on: true, unfinished: true }),
        ends: (text) => { over(it); device.report(it, "assistant.message", { text }); device.report(it, "session.completed", {}); },
        /** 执行器自己出了错，没做完。 */
        breaks: (message) => { over(it); device.report(it, "session.error", { error_class: "protocol_error", message }); },
      };
    },
    leave: () => device.leave(),
    /** 设备重启，回来时手上什么都没有。 */
    restart: async () => { device.leave(); active_session_ids.length = 0; device = await connect(site.hub, "laptop", token, { seq: device.seq(), answers, active_session_ids, ...program }); },
  };
}
