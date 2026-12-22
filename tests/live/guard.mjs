// 每一轮占一个目录名，占满就拒绝，两个命令行同时跑也不会多算。
// Claude 一个进程就是一轮，只问一次；Codex 一个进程能开很多轮，要盯着输入数。
import { appendFileSync, mkdirSync, writeFileSync } from "node:fs";
import { createInterface } from "node:readline";

const [ledger, cap, copy] = process.argv.slice(2);
function spend() {
  for (let i = 1; i <= Number(cap); i++) {
    try {
      mkdirSync(ledger + "/" + i);
      return true;
    } catch (e) {
      if (e.code !== "EEXIST") throw e;
    }
  }
  writeFileSync(ledger + "/over", "");
  return false;
}
if (!copy) process.exit(spend() ? 0 : 75);
// 停止时整棵进程树都会收到信号，记录要等命令行自己退出才停。
for (const signal of ["SIGINT", "SIGTERM"]) process.on(signal, () => {});
for await (const line of createInterface({ input: process.stdin })) {
  if (line.includes("turn/start") && JSON.parse(line).method === "turn/start" && !spend()) process.exit(75);
  appendFileSync(copy, line + "\n");
  process.stdout.write(line + "\n");
}
