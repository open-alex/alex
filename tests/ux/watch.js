// Foreground only. Coalesce edits during a run, including changes made by another agent.
import { watch } from "node:fs";
import { spawn } from "node:child_process";

let running, timer, dirty = false, stopping = false;
function schedule() {
  if (stopping) return;
  dirty = true;
  clearTimeout(timer);
  timer = setTimeout(run, 1500);
}

function run() {
  if (running || stopping || !dirty) return;
  dirty = false;
  console.log("源码有变化，开始回归", new Date().toLocaleTimeString());
  running = spawn("bash", ["tests/ux/run.sh", "all"], { stdio: "inherit", detached: true });
  running.on("exit", code => {
    running = undefined;
    if (stopping) return;
    console.log(code === 0 ? "回归通过" : "回归失败，请查看本轮日志");
    if (dirty) schedule();
  });
}

const watchers = ["cmd", "internal", "web/src", "tests"].map(dir =>
  watch(dir, { recursive: true }, (_, path) => {
    if (path && /(^|\/)(node_modules|dist|\.DS_Store)(\/|$)/.test(path)) return;
    schedule();
  }),
);
for (const file of ["Makefile", "go.mod", "go.sum", "web/package.json", "web/package-lock.json",
                    "web/index.html", "web/vite.config.ts", "web/tsconfig.json"]) {
  watchers.push(watch(file, schedule));
}
function stop() {
  stopping = true;
  clearTimeout(timer);
  watchers.forEach(w => w.close());
  // Let the active suite finish its fixture cleanup even after Ctrl+C.
}
process.on("SIGINT", stop);
process.on("SIGTERM", stop);
console.log("正在监听 Alex 源码，按 Ctrl+C 停止");
schedule();
