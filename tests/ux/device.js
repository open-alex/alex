// Speaks the device protocol, so that a test decides what the device says and
// when it is gone. It answers requests through answers[method](params).
export async function connect(hub, name, token, { answers = {}, seq = 0, ...program } = {}) {
  const socket = new WebSocket(hub.replace("http", "ws") + "/ws/node", {
    headers: { Authorization: "Bearer " + token, "X-Alex-Node-Name": name },
  });
  const send = (message) => socket.send(JSON.stringify({ jsonrpc: "2.0", ...message }));
  const waiting = [], turns = [];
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
      if (message.id === "reg") return resolve();
      if (message.method === "hub.dispatch_command") return (waiting.shift() ?? ((p) => turns.push(p)))(message.params);
      if (!message.method || !message.id) return;
      const answer = await answers[message.method]?.(message.params); // which may take its time
      send(answer ? { id: message.id, result: answer } : { id: message.id, error: { code: -32601, message: "这台设备的版本不支持" } });
    };
  });
  return {
    turn: () => (turns.length ? Promise.resolve(turns.shift()) : new Promise((resolve) => waiting.push(resolve))),
    report: (turn, event_type, payload) =>
      send({ method: "node.event", params: { seq: ++seq, session_id: turn.session_id, event_type, payload: { command_id: turn.command_id, ...payload } } }),
    tell: (method, params) => send({ method, params }),
    seq: () => seq,
    leave: () => socket.close(),
  };
}

export const pair = async (request, name) => (await (await request.post("/api/v1/nodes/pair", { data: { name } })).json()).token;
