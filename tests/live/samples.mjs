// 六个取样问题，直接问命令行，不经过 Alex。每一问返回 { ok, detail, lines }，lines 是脱敏前的原始报文。
import { spawn } from "node:child_process";
import { existsSync, readdirSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { createInterface } from "node:readline";
import { sleep } from "./instance.mjs";

const MISSING = "00000000-0000-4000-8000-000000000000";
const parse = text => text.split("\n").flatMap(line => { try { return [JSON.parse(line)]; } catch { return []; } });
const recorded = t => readdirSync(t.records).filter(name => name.startsWith(t.cli) && name.endsWith(".out")).flatMap(name => parse(readFileSync(join(t.records, name), "utf8")));
// 两家都接同一个工具服务，见 mcp.mjs。
function server(t) {
  const live = { command: process.execPath, args: [join(import.meta.dirname, "mcp.mjs"), t.home + "/asked", String(t.hold)] };
  if (t.cli === "codex") return ["-c", "mcp_servers.live.command=" + JSON.stringify(live.command), "-c", "mcp_servers.live.args=" + JSON.stringify(live.args)];
  writeFileSync(t.home + "/mcp.json", JSON.stringify({ mcpServers: { live } }));
  return ["--strict-mcp-config", "--mcp-config", t.home + "/mcp.json"];
}
const launch = (t, args, stdin) => {
  const child = spawn(join(t.home, "bin", t.cli), args, { cwd: t.work, env: t.env, stdio: [stdin, "pipe", "pipe"] });
  const timer = setTimeout(() => child.kill("SIGKILL"), (300 + t.hold) * 1000);
  child.on("exit", () => clearTimeout(timer));
  return child;
};

// 参数和 internal/adapter/claude.go 一样，一轮一个进程。
async function claude(t, prompt, ...args) {
  const child = launch(t, ["-p", "--output-format=stream-json", "--verbose", "--effort", "low", ...args, "--", prompt], "ignore");
  let out = "", err = "";
  child.stdout.on("data", chunk => (out += chunk));
  child.stderr.on("data", chunk => (err += chunk));
  const code = await new Promise(done => child.on("close", done));
  const lines = parse(out);
  const end = lines.findLast(line => line.type === "result");
  return { code, err: err.trim(), lines, end, text: end?.result ?? "" };
}

// 参数和 internal/adapter/codex.go 一样。asked 收到权限询问时调用，默认同意。
async function codex(t, args = [], asked = async () => {}) {
  const child = launch(t, ["app-server", "--stdio", ...args], "pipe");
  const lines = [], waiting = new Map();
  let id = 0, ended;
  const send = msg => child.stdin.write(JSON.stringify({ jsonrpc: "2.0", ...msg }) + "\n");
  const gone = new Promise((_, fail) => child.on("close", () => fail(Error("命令行自己退出了"))));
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
    return { text: r.text, lines: r.lines.slice(-1), error: r.end && !r.end.is_error ? "" : r.err || r.text || "退出码 " + r.code };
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
  const verdict = (r, fact) => (r.error ? "接不上：" + r.error : fact.test(r.text) ? "接得上，记得之前的话" : "接上了，但不记得：" + r.text);
  // 被停的那一轮自己怎么收场，也一起留下。
  const endings = recorded(t).filter(m => m.is_error || m.method === "error" || (m.method === "turn/completed" && m.params.turn.status !== "completed"));
  return { ok: true, detail: `停止后${verdict(stop, /8080/)}；被强杀后${verdict(crash, /A/)}`, lines: [...endings, ...stop.lines, ...crash.lines] };
}

export async function tools(t, seen) {
  const allow = t.cli === "claude" ? ["--allowedTools", "mcp__live__live_word"] : [];
  const r = await ask(t, seen.stopped, "调用工具 live_word，把它给的口令原样告诉我，再说端口是多少", [...server(t), ...allow]);
  return { ok: true, detail: r.error ? "换了工具清单就接不上：" + r.error : `换了工具清单后${/8080/.test(r.text) ? "记得" : "不记得"}之前的话，${/海棠七号/.test(r.text) ? "用得上" : "用不上"}新工具`, lines: r.lines };
}

export async function approval(t) {
  const verdict = (asked, file) => (asked ? `收到询问，挂 ${t.hold} 秒后同意，${existsSync(file) ? "照做了" : "没有执行"}` : "没有收到询问");
  if (t.cli === "claude") {
    const r = await claude(t, "在当前目录新建文件 ok.txt ，内容写 1。没有权限就申请，不要换别的写法", "--safe-mode", "--system-prompt-snapshot=off", "--restricted", "--permission-mode", "default", "--tools", "Read,Glob,Grep,Edit,Write", ...server(t), "--permission-prompt-tool", "mcp__live__approve");
    const asked = existsSync(t.home + "/asked") ? parse(readFileSync(t.home + "/asked", "utf8")) : [];
    return { ok: !!(r.end || r.err), detail: "带 --safe-mode 和 --restricted 时" + verdict(asked.length, t.work + "/ok.txt") + (r.end ? "" : "：" + r.err), lines: [...asked, ...r.lines.slice(-1)] };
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
    if (open.error) return { ok: true, detail: "带目录隔离就打不开会话：" + open.error.message, lines: [open] };
    await c.turn(open.result.thread.id, `在前台运行 touch ${file} 。没有权限就申请，不要换别的写法`);
    return { ok: true, detail: "带目录隔离时" + verdict(asked, file), lines: [asked, c.lines.at(-1)].filter(Boolean) };
  } finally { c.close(); }
}

export async function steer(t) {
  const c = await codex(t);
  try {
    const open = await c.call("thread/start", { cwd: t.work, approvalPolicy: "never", sandbox: "read-only" });
    const answer = await c.call("turn/steer", { threadId: open.result.thread.id, expectedTurnId: MISSING, input: [{ type: "text", text: "补一句" }] });
    return { ok: true, detail: answer.error ? "拒绝时返回：" + answer.error.message : "没有在跑的一轮也收下了", lines: [answer] };
  } finally { c.close(); }
}

export async function missing(t) {
  const r = await ask(t, MISSING, "你好");
  return { ok: !!r.error, detail: r.error ? "报错：" + r.error : "没有报错，直接答了：" + r.text, lines: r.lines };
}

// 不另花轮数，从前面留下的报文里挑。
export async function usage(t) {
  const lines = recorded(t).filter(m => m.type === "result" || m.method === "thread/tokenUsage/updated");
  const last = lines.at(-1);
  const body = last?.usage ?? last?.params?.tokenUsage;
  return { ok: !!body, detail: body ? `${lines.length} 条，最后一条：${JSON.stringify(body)}` : "没有看到用量报文", lines };
}
