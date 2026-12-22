// 替身，不是真实的 codex 或 claude：不联网，不花额度。只会记住听过的话、照着运行命令、调一次工具。
// 它的回答只能证明这套脚本走得通，不能当取样结果。
import { spawn } from "node:child_process";
import { randomUUID } from "node:crypto";
import { existsSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { createInterface } from "node:readline";

const [cli, ...args] = process.argv.slice(2);
const memory = process.env.HOME + "/.standin";
mkdirSync(memory, { recursive: true });
const file = ref => `${memory}/${ref}.json`;
const known = ref => existsSync(file(ref));
const out = msg => console.log(JSON.stringify(msg));
let working;

const run = command => new Promise(done => {
  working = spawn("sh", ["-c", command], { stdio: "ignore", detached: cli === "codex" });
  working.on("exit", (_, signal) => done(!signal));
});
const call = ({ command, args }, name, input) => new Promise(done => {
  const server = spawn(command, args, { stdio: ["pipe", "pipe", "ignore"] });
  createInterface({ input: server.stdout }).on("line", line => {
    const msg = JSON.parse(line);
    if (msg.id !== 2) return;
    server.kill();
    done(msg.result.content[0].text);
  });
  server.stdin.write([{ id: 1, method: "initialize" }, { id: 2, method: "tools/call", params: { name, arguments: input } }].map(m => JSON.stringify(m) + "\n").join(""));
});
// 返回 undefined 表示这一轮被打断了。
async function think(ref, prompt, server, ask) {
  const heard = [...(known(ref) ? JSON.parse(readFileSync(file(ref), "utf8")) : []), prompt];
  writeFileSync(file(ref), JSON.stringify(heard));
  const command = prompt.match(/运行 ((?:sh|touch) [\w./-]+)/)?.[1] ?? prompt.match(/新建文件 [\w./-]+/)?.[0].replace("新建文件", "touch");
  if (command && (command.startsWith("sh") || (await ask(command))) && !(await run(command))) return undefined;
  const word = prompt.includes("live_word") ? "，口令是" + (await call(server, "live_word", {})) : "";
  return "我听到过：" + heard.join(" / ") + word;
}

if (cli === "claude") {
  if (args[0] !== "-p") process.exit(0);
  const value = flag => args[args.indexOf(flag) + 1];
  const has = flag => args.includes(flag);
  const ref = has("--resume") ? value("--resume") : randomUUID();
  if (has("--resume") && !known(ref)) {
    console.error("替身：没有这个会话 " + ref);
    process.exit(1);
  }
  out({ type: "system", subtype: "init", session_id: ref, model: "stand-in" });
  const servers = has("--mcp-config") ? JSON.parse(readFileSync(value("--mcp-config"), "utf8")).mcpServers : {};
  const ask = async command => {
    if (!has("--permission-prompt-tool")) return false;
    const [, server, tool] = value("--permission-prompt-tool").split("__");
    return JSON.parse(await call(servers[server], tool, { tool_name: "Bash", input: { command } })).behavior === "allow";
  };
  const text = await think(ref, args.at(-1), servers.live, ask);
  out({ type: "assistant", message: { content: [{ type: "text", text }] } });
  out({ type: "result", subtype: "success", is_error: false, session_id: ref, result: text, usage: { input_tokens: 10, output_tokens: 5 } });
} else {
  let ref, turn, waiting;
  const config = key => args.find(a => a.startsWith(`mcp_servers.live.${key}=`))?.replace(/^[^=]+=/, "");
  const ask = command => {
    out({ id: "ask", method: "item/commandExecution/requestApproval", params: { threadId: ref, turnId: turn, command } });
    return new Promise(done => (waiting = done));
  };
  const work = async text => {
    out({ method: "turn/started", params: { threadId: ref, turn: { id: turn } } });
    const server = config("command") && { command: JSON.parse(config("command")), args: JSON.parse(config("args")) };
    const reply = await think(ref, text, server, ask);
    if (reply) {
      out({ method: "item/completed", params: { item: { type: "agentMessage", text: reply } } });
      out({ method: "thread/tokenUsage/updated", params: { threadId: ref, tokenUsage: { last: { inputTokens: 10, outputTokens: 5 } } } });
    }
    out({ method: "turn/completed", params: { threadId: ref, turn: { id: turn, status: reply ? "completed" : "interrupted" } } });
    turn = undefined;
  };
  for await (const line of createInterface({ input: process.stdin })) {
    const { id, method, params, result } = JSON.parse(line);
    if (id === "ask") waiting(result.decision === "accept");
    else if (method === "model/list") out({ id, result: { data: [{ model: "stand-in", isDefault: true }] } });
    else if (method === "thread/resume" && !known(params.threadId)) out({ id, error: { code: -1, message: "替身：没有这个会话" } });
    else if (method === "turn/steer" && !turn) out({ id, error: { code: -1, message: "替身：没有在跑的一轮" } });
    else if (method === "thread/start" || method === "thread/resume") {
      ref = params.threadId ?? randomUUID();
      out({ id, result: { thread: { id: ref }, model: "stand-in" } });
    } else if (method === "turn/start") {
      turn = randomUUID();
      out({ id, result: { turn: { id: turn } } });
      void work(params.input.map(i => i.text ?? "").join(" "));
    } else if (id !== undefined) {
      out({ id, result: {} });
      if (method === "turn/interrupt" && working) process.kill(-working.pid);
    }
  }
  process.exit(0);
}
