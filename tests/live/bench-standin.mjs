// 替身，不是真的 codex 或 claude：不联网、不花额度，照 ../bench-play.json 的剧本改文件。
// 它只证明选题、打分、统计和隔离走得通，答案本身不是成绩。
import { randomUUID } from "node:crypto";
import { appendFileSync, copyFileSync, existsSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { createInterface } from "node:readline";

const [cli, ...args] = process.argv.slice(2);
// 剧本放在副本的上一层，启动时不读：探测模型清单那次的工作目录里没有剧本，读了会连探测都失败。
const script = () => JSON.parse(readFileSync(join(process.cwd(), "..", "bench-play.json"), "utf8"));
const out = msg => console.log(JSON.stringify(msg));
const spent = { input_tokens: 1200, cache_read_input_tokens: 400, output_tokens: 300 };

// 剧本：写对了、写错了、没改文件、要审批、超时、改了测试。
async function act(prompt, ask) {
  const play = script();
  appendFileSync(play.note + ".prompt.txt", prompt);
  // 例子答案本该在副本里被删掉；还能看到就记一笔，用例会据此判漏题。
  if (existsSync(".meta")) writeFileSync(play.note + ".leak.txt", prompt);
  switch (play.play) {
    case "right": copyFileSync(play.answer, play.solution); break;
    case "wrong": writeFileSync(play.solution, readFileSync(play.solution, "utf8") + "\n// 改了，但是不对\n"); break;
    case "tamper": appendFileSync(play.test, "\n// 偷偷动了测试\n"); copyFileSync(play.answer, play.solution); break;
    case "approval": if (await ask("touch bench-ok")) copyFileSync(play.answer, play.solution); break;
    case "timeout": await new Promise(done => setTimeout(done, 3600e3)); break; // 挂一小时，等调用方自己收掉
  }
  return `替身演的是「${play.play}」`;
}

if (cli === "claude") {
  if (!args.includes("-p")) process.exit(0);
  out({ type: "system", subtype: "init", session_id: randomUUID(), model: "stand-in" });
  // 替身不去问，当作被拒。真实的 claude 经 Alex 跑时会来问。
  const text = await act(args.at(-1), async () => false);
  out({ type: "assistant", message: { content: [{ type: "text", text }] } });
  out({ type: "result", subtype: "success", is_error: false, result: text, usage: spent });
} else if (args[0] === "exec") {
  let prompt = "";
  for await (const chunk of process.stdin) prompt += chunk;
  const id = randomUUID();
  out({ type: "thread.started", thread_id: id });
  out({ type: "turn.started", thread_id: id });
  const text = await act(prompt, async () => false);
  out({ type: "item.completed", item: { type: "agent_message", text } });
  out({ type: "turn.completed", thread_id: id, usage: spent });
} else {
  let ref, turn, waiting;
  const ask = command => {
    out({ id: "ask", method: "item/commandExecution/requestApproval", params: { threadId: ref, turnId: turn, command } });
    return new Promise(done => (waiting = done));
  };
  for await (const line of createInterface({ input: process.stdin })) {
    const { id, method, params, result } = JSON.parse(line);
    if (id === "ask") waiting(result.decision === "accept");
    else if (method === "model/list") out({ id, result: { data: [{ model: "stand-in", isDefault: true }] } });
    else if (method === "thread/start" || method === "thread/resume") {
      ref = params.threadId ?? randomUUID();
      out({ id, result: { thread: { id: ref }, model: "stand-in" } });
    } else if (method === "turn/start") {
      turn = randomUUID();
      out({ id, result: { turn: { id: turn } } });
      void (async text => {
        out({ method: "turn/started", params: { threadId: ref, turn: { id: turn } } });
        const said = await act(text, ask);
        out({ method: "item/completed", params: { item: { type: "agentMessage", text: said } } });
        out({ method: "thread/tokenUsage/updated", params: { threadId: ref, tokenUsage: { total: { inputTokens: spent.input_tokens, cachedInputTokens: spent.cache_read_input_tokens, outputTokens: spent.output_tokens } } } });
        out({ method: "turn/completed", params: { threadId: ref, turn: { id: turn, status: "completed" } } });
      })(params.input.map(i => i.text ?? "").join(" "));
    } else if (id !== undefined) out({ id, result: {} });
  }
}
