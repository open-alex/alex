// Shaped like the real one: a command outside its rules is put to the tool it
// was given, and does not run when there is none or the answer is no. [LONG] writes
// a page of text first, [WAIT] takes a moment over it, [EXIT1] ends in exit code 1.
// Words without a command are just answered. "几步一起 <base64>" takes several steps
// at once, each { name, input, ask, at, run, until, fails }: whether it asks first, when it
// begins, how long it takes or which file it waits for, and how it ends. One marked unseen
// is asked about without being shown, one marked quits takes the whole program down.
export const asking = `#!${process.execPath}
const { randomUUID } = require("node:crypto");
const { spawn, execSync } = require("node:child_process");
const newId = () => "toolu_" + randomUUID();
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const args = process.argv.slice(2);
if (args[0] !== "-p") process.exit(0);
const value = (flag) => (args.includes(flag) ? args[args.indexOf(flag) + 1] : "");
const line = (v) => console.log(JSON.stringify(v));
const words = args.at(-1);
const spelled = words.match(/工具请求 ([\\w+/=]+)/);
const wanted = spelled ? JSON.parse(Buffer.from(spelled[1], "base64")) : { tool_name: "Bash", input: { command: words.match(/touch \\S+/)?.[0], description: "打一个标记" } };
const { command } = wanted.input;
const end = (text) => {
  line({ type: "assistant", message: { content: [{ type: "text", text }] } });
  line({ type: "result", is_error: false, result: text, usage: { input_tokens: 1, output_tokens: 1 } });
};
function ask(id, wanted) {
  const [, server, tool] = value("--permission-prompt-tool").split("__");
  if (!tool) return { behavior: "deny" };
  const { command: program, args: rest } = JSON.parse(require("node:fs").readFileSync(value("--mcp-config"), "utf8")).mcpServers[server];
  const child = spawn(program, rest, { stdio: ["pipe", "pipe", "inherit"] });
  const input = { ...wanted, tool_use_id: id };
  child.stdin.write([{ id: 1, method: "initialize" }, { id: 2, method: "tools/call", params: { name: tool, arguments: input } }].map((m) => JSON.stringify(m) + "\\n").join(""));
  return new Promise((done) => require("node:readline").createInterface({ input: child.stdout }).on("line", (l) => {
    const msg = JSON.parse(l);
    if (msg.id !== 2) return;
    child.stdin.end();
    done(JSON.parse(msg.result.content[0].text));
  }));
}
async function together(steps) {
  for (const s of steps) s.id = newId();
  line({ type: "assistant", message: { content: steps.filter((s) => !s.unseen).map(({ id, name, input }) => ({ type: "tool_use", id, name, input })) } });
  await Promise.all(steps.map(async (s) => {
    await sleep(s.at ?? 0);
    const { behavior, message = "ok" } = s.ask ? await ask(s.id, { tool_name: s.name, input: s.input }) : {};
    if (behavior !== "deny") await sleep(s.run ?? 0);
    // Left behind by a test that was killed, it ends all the same.
    const { existsSync: there } = require("node:fs");
    for (let n = 0; s.until && n < 6000 && !there(s.until) && there(require("node:path").dirname(s.until)); n++) await sleep(50);
    if (s.quits) process.exit(1);
    if (!s.unseen) line({ type: "user", message: { content: [{ type: "tool_result", tool_use_id: s.id, is_error: behavior === "deny" || !!s.fails, content: message }] } });
  }));
  end("都结束了");
}
(async () => {
  line({ type: "system", subtype: "init", session_id: randomUUID() });
  const steps = words.match(/几步一起 ([\\w+/=]+)/);
  if (steps) return together(JSON.parse(Buffer.from(steps[1], "base64")));
  if (!spelled && !command) return end("办好了");
  if (words.includes("[LONG]")) {
    const text = Array.from({ length: 60 }, (_, i) => "先说第 " + (i + 1) + " 点。").join("\\n\\n");
    line({ type: "stream_event", event: { type: "content_block_delta", delta: { type: "text_delta", text } } });
    line({ type: "assistant", message: { content: [{ type: "text", text }] } });
  }
  if (words.includes("[WAIT]")) await sleep(3000);
  const id = newId();
  line({ type: "assistant", message: { content: [{ type: "tool_use", id, name: wanted.tool_name, input: wanted.input }] } });
  const { behavior, message = "没有人能批准" } = await ask(id, wanted);
  if (behavior === "allow" && command) execSync(command);
  const nothing = words.includes("[EXIT1]");
  line({ type: "user", message: { content: [{ type: "tool_result", tool_use_id: id, is_error: nothing || behavior !== "allow", content: nothing ? "Exit code 1" : message } ] } });
  const [, instead] = message.split("刚说的做：\\n");
  end(behavior === "allow" ? "标记打好了" : instead ? "听到了：" + instead : "没有执行：" + message);
})();
`;
