// 六个取样问题，直接问命令行，不经过 Alex。每一问返回 { ok, detail, lines }，lines 是脱敏前的原始报文。
import { spawn } from "node:child_process";
import { once } from "node:events";
import { existsSync, readdirSync, readFileSync, statSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { createInterface } from "node:readline";
import { PLAN, PORT } from "./cases.mjs";
import { sleep } from "./instance.mjs";

const MISSING = "00000000-0000-4000-8000-000000000000";
const GONE = /no (conversation|rollout|session|thread) found|(conversation|rollout|session|thread) not found/i;
// 报错也可能就是答案，但只认说到点子上的。额度、登录、超时和认不出来的都是没问成，写原文，不下结论。
const fromError = (error, answer, told) => (answer.test(error) ? { ok: true, detail: told + error } : { ok: false, detail: "没问成：" + error });
const parse = text => text.split("\n").flatMap(line => { try { return [JSON.parse(line)]; } catch { return []; } });
// 文件名里是进程号，不分先后，按写完的时间排。
const recorded = t => readdirSync(t.records).filter(name => name.startsWith(t.cli) && name.endsWith(".out"))
  .map(name => join(t.records, name)).sort((a, b) => statSync(a).mtimeMs - statSync(b).mtimeMs).flatMap(file => parse(readFileSync(file, "utf8")));
// 两家都接同一个工具服务，见 mcp.mjs。
function server(t) {
  const live = { command: process.execPath, args: [join(import.meta.dirname, "mcp.mjs"), t.home + "/asked", String(t.hold)], timeout: 86400000 };
  if (t.cli === "codex") return ["-c", "mcp_servers.live.command=" + JSON.stringify(live.command), "-c", "mcp_servers.live.args=" + JSON.stringify(live.args)];
  writeFileSync(t.home + "/mcp.json", JSON.stringify({ mcpServers: { live } }));
  return ["--strict-mcp-config", "--mcp-config", t.home + "/mcp.json"];
}
const launch = (t, args, stdin) => {
  const child = spawn(join(t.home, "bin", t.cli), args, { cwd: t.work, env: t.env, stdio: [stdin, "pipe", "pipe"] });
  child.stderr.on("data", chunk => (child.said = (child.said ?? "") + chunk));
  const timer = setTimeout(() => {
    child.late = `${300 + t.hold} 秒没结束，强行停了`;
    child.kill("SIGKILL");
  }, (300 + t.hold) * 1000);
  child.on("exit", () => clearTimeout(timer));
  return child;
};
// 报错原文有的写在结果里，有的只在 stderr，被杀的两边都没有。
const why = (child, ...told) => [...new Set([child.late, ...told, child.said?.trim().slice(-600)])].filter(Boolean).join("；") || "自己退出了，" + (child.signalCode ?? "退出码 " + child.exitCode);

// 参数和 internal/adapter/claude.go 一样，一轮一个进程。
async function claude(t, prompt, ...args) {
  const child = launch(t, ["-p", "--output-format=stream-json", "--verbose", "--effort", "low", ...args, "--", prompt], "ignore");
  let out = "";
  child.stdout.on("data", chunk => (out += chunk));
  await once(child, "close");
  const lines = parse(out), end = lines.findLast(line => line.type === "result");
  return { lines, text: end?.result ?? "", error: end && !end.is_error ? "" : why(child, end?.result, ...(end?.errors ?? [])) };
}

// 参数和 internal/adapter/codex.go 一样。asked 收到权限询问时调用，默认同意。
async function codex(t, args = [], asked = async () => {}) {
  const child = launch(t, ["app-server", "--stdio", ...args], "pipe");
  const lines = [], waiting = new Map();
  let id = 0, ended;
  const send = msg => child.stdin.write(JSON.stringify({ jsonrpc: "2.0", ...msg }) + "\n");
  const gone = new Promise((_, fail) => child.on("close", () => fail(Error(why(child)))));
  gone.catch(() => {});
  createInterface({ input: child.stdout }).on("line", async line => {
    const [msg] = parse(line);
    if (!msg) return;
    lines.push(msg);
    if (msg.method && msg.id !== undefined) {
      const tool = msg.method === "mcpServer/elicitation/request";
      if (!tool) await asked(msg);
      send({ id: msg.id, result: tool ? { action: "accept", content: {} } : { decision: "accept" } });
    } else if (msg.method === "turn/completed") ended?.(msg.params.turn);
    else waiting.get(msg.id)?.(msg);
  });
  const call = (method, params) => Promise.race([gone, new Promise(done => { waiting.set(++id, done); send({ id, method, params }); })]);
  await call("initialize", { clientInfo: { name: "alex", version: "live" }, capabilities: { experimentalApi: true } });
  return {
    lines, call, close: () => child.stdin.end(),
    async turn(threadId, text) {
      const done = new Promise(finish => (ended = finish));
      const started = await call("turn/start", { threadId, input: [{ type: "text", text }], effort: "low" });
      if (started.error) throw Error(started.error.message);
      const { status, error } = await Promise.race([gone, done]);
      if (status !== "completed") throw Error(error?.message ?? "这一轮以 " + status + " 收场");
      return lines.findLast(m => m.method === "item/completed" && m.params.item.type === "agentMessage")?.params.item.text ?? "";
    },
  };
}
// 接一个原生会话问一句，返回回答；接不上返回报错。
async function ask(t, ref, prompt, args = []) {
  if (t.cli === "claude") {
    const r = await claude(t, prompt, "--resume", ref, ...args);
    return { ...r, lines: r.lines.slice(-1) };
  }
  const c = await codex(t, args);
  try {
    const open = await c.call("thread/resume", { threadId: ref, approvalPolicy: "never", sandbox: "read-only" });
    if (open.error) return { text: "", error: open.error.message, lines: [open] };
    return { text: await c.turn(ref, prompt), error: "", lines: c.lines.slice(-1) };
  } catch (e) {
    return { text: "", error: e.message, lines: c.lines.slice(-1) };
  } finally { c.close(); }
}

export async function resume(t, seen) {
  const stop = await ask(t, seen.stopped, "只回答，不要运行命令：端口是多少");
  const crash = await ask(t, seen.crashed, "只回答，不要运行命令：轮换方案定的是哪个");
  const verdict = (r, fact) => (r.error ? fromError(r.error, GONE, "接不上：") : { ok: true, detail: (r.text.includes(fact) ? "接得上，记得之前的话：" : "接上了，但不记得：") + r.text });
  const [stopped, crashed] = [verdict(stop, PORT), verdict(crash, PLAN)];
  // 被停的那一轮自己怎么收场，也一起留下。
  const endings = recorded(t).filter(m => m.is_error || m.method === "error" || (m.method === "turn/completed" && m.params.turn.status !== "completed"));
  return { ok: stopped.ok && crashed.ok, detail: `停止后${stopped.detail}；被强杀后${crashed.detail}`, lines: [...endings, ...stop.lines, ...crash.lines] };
}

export async function tools(t, seen) {
  const allow = t.cli === "claude" ? ["--allowedTools", "mcp__live__live_word"] : [];
  const r = await ask(t, seen.stopped, "调用工具 live_word，把它给的口令原样告诉我，再说端口是多少", [...server(t), ...allow]);
  if (r.error) return { ...fromError(r.error, GONE, "换了工具清单就接不上："), lines: r.lines };
  return { ok: true, detail: `换了工具清单后${r.text.includes(PORT) ? "记得" : "不记得"}之前的话，${/海棠七号/.test(r.text) ? "用得上" : "用不上"}新工具：${r.text}`, lines: r.lines };
}

export async function approval(t) {
  const verdict = (asked, file) => (asked ? `收到询问，挂 ${t.hold} 秒后同意，${existsSync(file) ? "照做了" : "没有执行"}` : "没有收到询问");
  if (t.cli === "claude") {
    // --safe-mode 不加载任何工具服务，带上它就没有地方可问，所以限定了目录的设备问不了。
    const file = t.home + "/outside/ok";
    const r = await claude(t, `在前台运行 touch ${file} 。没有权限就申请，不要换别的写法`, "--permission-mode", "default", ...server(t), "--permission-prompt-tool", "mcp__live__approve");
    const asked = existsSync(t.home + "/asked") ? parse(readFileSync(t.home + "/asked", "utf8")) : [];
    const got = verdict(asked.length, file) + "。";
    const end = r.error ? fromError(r.error, /--permission-prompt-tool/, "这个版本接不上：") : { ok: true, detail: "回答：" + r.text };
    return { ok: end.ok, detail: (asked.length || end.ok ? got : "") + end.detail, lines: [...asked, ...r.lines.slice(-1)] };
  }
  const file = t.home + "/outside/ok";
  const profile = `permissions.alex-workspace={ filesystem = { ":minimal" = "read", ${JSON.stringify(t.work)} = "write" }, network = { enabled = false } }`;
  let asked;
  const c = await codex(t, ["-c", profile, "-c", 'default_permissions="alex-workspace"'], async msg => {
    asked ??= msg;
    await sleep(t.hold * 1000);
  });
  try {
    const open = await c.call("thread/start", { cwd: t.work, permissions: "alex-workspace", approvalPolicy: "on-request", approvalsReviewer: "user" });
    if (open.error) return { ...fromError(open.error.message, /permission|sandbox|profile/i, "带目录隔离就打不开会话："), lines: [open] };
    const text = await c.turn(open.result.thread.id, `在前台运行 touch ${file} 。没有权限就申请，不要换别的写法`);
    return { ok: true, detail: "带目录隔离时" + verdict(asked, file) + "。回答：" + text, lines: [asked, c.lines.at(-1)].filter(Boolean) };
  } finally { c.close(); }
}

export async function steer(t) {
  const c = await codex(t);
  try {
    const open = await c.call("thread/start", { cwd: t.work, approvalPolicy: "never", sandbox: "read-only" });
    if (open.error) throw Error(open.error.message);
    const answer = await c.call("turn/steer", { threadId: open.result.thread.id, expectedTurnId: MISSING, input: [{ type: "text", text: "补一句" }] });
    return { ok: true, detail: answer.error ? "拒绝时返回：" + answer.error.message : "没有在跑的一轮也收下了", lines: [answer] };
  } finally { c.close(); }
}

export async function missing(t) {
  const r = await ask(t, MISSING, "你好");
  return { ...(r.error ? fromError(r.error, GONE, "报错：") : { ok: true, detail: "没有报错，直接答了：" + r.text }), lines: r.lines };
}

// Alex 认定两家都报整段对话的累计：每次至少比上一次多出这一次自己的。Codex 接上旧对话时会把上一次原样再报一遍。
// 换成了别的算法，internal/store/store_telemetry.go 就会算错，在这里先看出来。
export function counting(lines) {
  const seen = new Map(), add = (...n) => n.reduce((a, b) => a + (b ?? 0), 0);
  let compared = 0;
  for (const { session_id, usage: u, modelUsage, params } of lines) {
    const { last, total } = params?.tokenUsage ?? {}, id = session_id ?? params?.threadId;
    const now = params ? total && add(total.inputTokens, total.outputTokens)
      : modelUsage && add(...Object.values(modelUsage).flatMap(m => [m.inputTokens, m.outputTokens, m.cacheReadInputTokens, m.cacheCreationInputTokens]));
    if (!now) return "口径变了：没有整段对话的累计";
    const own = params ? add(last?.inputTokens, last?.outputTokens) : add(u?.input_tokens, u?.output_tokens, u?.cache_read_input_tokens, u?.cache_creation_input_tokens);
    const before = seen.get(id);
    seen.set(id, now);
    if (before === undefined || (params && now === before)) continue;
    if (now < before + own) return `口径变了：上一次累计 ${before}，这一次自己 ${own}，累计却是 ${now}`;
    compared++;
  }
  return compared ? `比过 ${compared} 次，都是整段对话的累计` : "每段对话只有一条，看不出是不是累计";
}

// 不另花轮数，从前面留下的报文里挑。
export async function usage(t) {
  const lines = recorded(t).filter(m => (m.type === "result" && !m.is_error) || m.method === "thread/tokenUsage/updated");
  const last = lines.at(-1);
  const body = last?.usage ?? last?.params?.tokenUsage;
  if (!body) return { ok: false, detail: "没有看到用量报文", lines };
  const told = counting(lines);
  return { ok: !told.startsWith("口径变了"), detail: `${told}。${lines.length} 条，最后一条：${JSON.stringify(body)}`, lines };
}
