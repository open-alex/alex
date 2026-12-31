// Foreground only. Keep all the edits made while a previous selection runs.
import { watch } from "node:fs";
import { spawn } from "node:child_process";
import { fileURLToPath } from "node:url";

const trees = ["cmd", "internal", "web/src", "web/scripts", "tests", ".github/workflows", "scripts"];
const files = ["Makefile", "go.mod", "go.sum", "web/package.json", "web/package-lock.json",
               "web/index.html", "web/vite.config.ts", "web/tsconfig.json", "web/lingui.config.ts", "web/words.mjs",
               "docs/design/prototypes/managed.html"];

export function watchChanges({ full = false, launch = spawn, observe = watch, delay = 1500, log = console.log } = {}) {
  let running, timer, stopping = false, discover = true;
  const pending = new Set();
  function schedule(path) {
    if (stopping || (path && /(^|\/)(node_modules|dist|__pycache__|\.DS_Store)(\/|$)/.test(path))) return;
    if (path) pending.add(path);
    else discover = true;
    clearTimeout(timer);
    timer = setTimeout(run, delay);
  }
  function run() {
    if (running || stopping) return;
    const batch = { discover, paths: [...pending].sort() };
    pending.clear();
    discover = false;
    const label = full ? "完整回归" : "定向检查";
    log("开始" + label, new Date().toLocaleTimeString());
    const child = running = full
      ? launch("bash", ["tests/ux/run.sh", "all"], { stdio: "inherit", detached: true })
      : launch("python3", ["tests/ux/fast.py", "--watch"], { stdio: ["pipe", "inherit", "inherit"], detached: true });
    child.on("error", error => console.error(error.message));
    child.on("close", code => {
      running = undefined;
      log(label + (code === 0 ? "通过" : "失败，请查看本轮日志"));
      if (!stopping && (discover || pending.size)) {
        clearTimeout(timer);
        timer = setTimeout(run, delay);
      }
    });
    if (!full) {
      child.stdin.on("error", error => console.error(error.message));
      child.stdin.end(JSON.stringify(batch));
    }
  }
  // Watch parent directories so atomic saves do not detach individual files.
  const watchers = trees.map(dir => observe(dir, { recursive: true }, (_, path) => schedule(path && dir + "/" + path)));
  for (const dir of [".", "web", "docs/design/prototypes"]) {
    watchers.push(observe(dir, (_, name) => {
      if (!name) return schedule();
      const path = dir === "." ? name : dir + "/" + name;
      if (files.includes(path)) schedule(path);
    }));
  }
  schedule();
  return () => {
    stopping = true;
    clearTimeout(timer);
    watchers.forEach(w => w.close());
    // The running suite owns its fixtures and must be allowed to clean up.
  };
}

if (process.argv[1] === fileURLToPath(import.meta.url)) {
  const full = process.argv.includes("--full");
  const stop = watchChanges({ full });
  process.on("SIGINT", stop);
  process.on("SIGTERM", stop);
  console.log("正在监听 Alex 源码，" + (full ? "每轮完整回归" : "按本轮变化定向检查") + "，按 Ctrl+C 停止");
}
