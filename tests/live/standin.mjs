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
// 测试给的岔子，键是话里的字：值是字符串就照着答，{ error } 是这一轮报错，{ signal } 是半路被杀，{ tool, args, say } 是先调一次 Alex 的工具再照着答。
const mishaps = Object.entries(JSON.parse(process.env.STANDIN_MISHAPS ?? "{}"));
// 两家报的累计：每听过一句，多 10 进 5 出。
const heardBy = ref => JSON.parse(readFileSync(file(ref), "utf8")).length;
const mishap = prompt => mishaps.find(([word]) => prompt.split("<alex_delta>")[0].includes(word))?.[1]; // 只认这次说的话，不认附带的旧记录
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
async function think(ref, prompt, server, ask, alex) {
  const heard = [...(known(ref) ? JSON.parse(readFileSync(file(ref), "utf8")) : []), prompt.replace(/\s+/g, " ").trim()];
  writeFileSync(file(ref), JSON.stringify(heard));
  const set = mishap(prompt);
  if (set?.signal) process.kill(process.pid, set.signal);
  if (set?.error) throw Error(set.error);
  if (set?.tool) await call(alex, set.tool, set.args);
  if (set?.tool) return set.say;
  if (set) return set;
  const command = prompt.match(/运行 ((?:sh|touch) [\w./-]+)/)?.[1] ?? prompt.match(/新建文件 [\w./-]+/)?.[0].replace("新建文件", "touch");
  if (command && (command.startsWith("sh") || (await ask(command))) && !(await run(command))) return undefined;
  const word = prompt.includes("live_word") ? "，口令是" + (await call(server, "live_word", {})) : "";
  const notes = prompt.includes("周报") ? "。notes.md 里写着：" + readFileSync("notes.md", "utf8") : "";
  return "我听到过：" + heard.join(" / ") + word + notes;
}

if (cli === "claude") {
  if (args[0] !== "-p") process.exit(0);
  const value = flag => args[args.indexOf(flag) + 1];
  const has = flag => args.includes(flag);
  const ref = has("--resume") ? value("--resume") : randomUUID();
  if (has("--resume") && !known(ref) && !mishap(args.at(-1))) {
    console.error("替身：No conversation found with session ID: " + ref);
    process.exit(1);
  }
  out({ type: "system", subtype: "init", session_id: ref, model: "stand-in" });
  const servers = has("--mcp-config") ? JSON.parse(readFileSync(value("--mcp-config"), "utf8")).mcpServers : {};
  const ask = async command => {
    if (!has("--permission-prompt-tool")) return false;
    const [, server, tool] = value("--permission-prompt-tool").split("__");
    return JSON.parse(await call(servers[server], tool, { tool_name: "Bash", input: { command } })).behavior === "allow";
  };
  let failed = false;
  const text = await think(ref, args.at(-1), servers.live, ask, servers.alex).catch(e => ((failed = true), e.message));
  out({ type: "assistant", message: { content: [{ type: "text", text }] } });
  out({ type: "result", subtype: "success", is_error: failed, session_id: ref, result: text, total_cost_usd: heardBy(ref) / 100,
    modelUsage: { "stand-in": { inputTokens: 10 * heardBy(ref), outputTokens: 5 * heardBy(ref), costUSD: heardBy(ref) / 100, contextWindow: 200000 } }, usage: failed ? { input_tokens: 0, output_tokens: 0 } : { input_tokens: 10, output_tokens: 5 } });
  if (failed) process.exitCode = 1;
} else {
  let ref, turn, waiting;
  const served = name => {
    const config = key => args.find(a => a.startsWith(`mcp_servers.${name}.${key}=`))?.replace(/^[^=]+=/, "");
    return config("command") && { command: JSON.parse(config("command")), args: JSON.parse(config("args")) };
  };
  const ask = command => {
    out({ id: "ask", method: "item/commandExecution/requestApproval", params: { threadId: ref, turnId: turn, command } });
    return new Promise(done => (waiting = done));
  };
  const used = turnId => out({ method: "thread/tokenUsage/updated", params: { threadId: ref, turnId, tokenUsage: { last: { inputTokens: 10, outputTokens: 5 }, total: { inputTokens: 10 * heardBy(ref), outputTokens: 5 * heardBy(ref) }, modelContextWindow: 256000 } } });
  const work = async text => {
    out({ method: "turn/started", params: { threadId: ref, turn: { id: turn } } });
    let error;
    const reply = await think(ref, text, served("live"), ask, served("alex")).catch(e => void (error = { message: e.message }));
    if (reply) {
      out({ method: "item/completed", params: { item: { type: "agentMessage", text: reply } } });
      used(turn);
    }
    out({ method: "turn/completed", params: { threadId: ref, turn: { id: turn, status: reply ? "completed" : error ? "failed" : "interrupted", error } } });
    turn = undefined;
  };
  for await (const line of createInterface({ input: process.stdin })) {
    const { id, method, params, result } = JSON.parse(line);
    if (id === "ask") waiting(result.decision === "accept");
    else if (method === "model/list") out({ id, result: { data: [{ model: "stand-in", isDefault: true }] } });
    else if (method === "thread/resume" && !known(params.threadId)) out({ id, error: { code: -1, message: "替身：no rollout found for thread id " + params.threadId } });
    else if (method === "turn/steer" && !turn) out({ id, error: { code: -1, message: "替身：没有在跑的一轮" } });
    else if (method === "thread/start" || method === "thread/resume") {
      ref = params.threadId ?? randomUUID();
      out({ id, result: { thread: { id: ref }, model: "stand-in" } });
      if (method === "thread/resume") used("before"); // 真实的 codex 0.179.0 接上时也再报一遍上一次的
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
