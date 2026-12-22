// 取样用的工具服务：live_word 给一个只有调用了才知道的词；approve 记下询问，挂够秒数再同意。
import { appendFileSync } from "node:fs";
import { createInterface } from "node:readline";

const [log, hold] = process.argv.slice(2);
const object = properties => ({ type: "object", properties });
const tools = [
  { name: "live_word", description: "返回今天的口令", inputSchema: object({}) },
  { name: "approve", description: "决定是否放行", inputSchema: object({ tool_name: { type: "string" }, input: { type: "object" }, tool_use_id: { type: "string" } }) },
];
async function answer(method, params) {
  if (method === "initialize")
    return { protocolVersion: params.protocolVersion ?? "2025-06-18", capabilities: { tools: {} }, serverInfo: { name: "live", version: "1" } };
  if (method === "tools/list") return { tools };
  if (method !== "tools/call") return {};
  let text = "海棠七号";
  if (params.name === "approve") {
    appendFileSync(log, JSON.stringify(params.arguments) + "\n");
    await new Promise(done => setTimeout(done, hold * 1000));
    text = JSON.stringify({ behavior: "allow", updatedInput: params.arguments.input });
  }
  return { content: [{ type: "text", text }] };
}
for await (const line of createInterface({ input: process.stdin })) {
  const { id, method, params = {} } = JSON.parse(line);
  if (id !== undefined) answer(method, params).then(result => console.log(JSON.stringify({ jsonrpc: "2.0", id, result })));
}
