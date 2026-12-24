// Shaped like the real one: a command outside its rules is put to the tool it
// was given, and does not run when there is none or the answer is no. [LONG] writes
// a page of text first, [WAIT] takes a moment over it, [EXIT1] ends in exit code 1.
// Words without a command are just answered.
export const asking = `#!${process.execPath}
const { randomUUID } = require("node:crypto");
const { spawn, execSync } = require("node:child_process");
const id = "toolu_" + randomUUID();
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
function ask() {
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
(async () => {
  line({ type: "system", subtype: "init", session_id: randomUUID() });
  if (!spelled && !command) return end("办好了");
  if (words.includes("[LONG]")) {
    const text = Array.from({ length: 60 }, (_, i) => "先说第 " + (i + 1) + " 点。").join("\\n\\n");
    line({ type: "stream_event", event: { type: "content_block_delta", delta: { type: "text_delta", text } } });
    line({ type: "assistant", message: { content: [{ type: "text", text }] } });
  }
  if (words.includes("[WAIT]")) await new Promise((r) => setTimeout(r, 3000));
  line({ type: "assistant", message: { content: [{ type: "tool_use", id, name: wanted.tool_name, input: wanted.input }] } });
  const { behavior, message = "没有人能批准" } = await ask();
  if (behavior === "allow" && command) execSync(command);
  const nothing = words.includes("[EXIT1]");
  line({ type: "user", message: { content: [{ type: "tool_result", tool_use_id: id, is_error: nothing || behavior !== "allow", content: nothing ? "Exit code 1" : message } ] } });
  end(behavior === "allow" ? "标记打好了" : "没有执行：" + message);
})();
`;
