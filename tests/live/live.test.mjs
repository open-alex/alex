// 只用替身检查这套脚本自己：闸拦不拦得住、上限守不守得住、成绩能不能并排看。
// 用法：UX_BIN=<alex 程序> node --test tests/live/
import assert from "node:assert/strict";
import { execFileSync, spawn, spawnSync } from "node:child_process";
import { once } from "node:events";
import { existsSync, mkdirSync, mkdtempSync, readdirSync, readFileSync, realpathSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { after, test } from "node:test";

const here = import.meta.dirname;
const box = realpathSync(mkdtempSync(join(tmpdir(), "live-test-")));
after(() => rmSync(box, { recursive: true, force: true }));

// PATH 里的 codex 和 claude 永远是这里放的脚本，测试碰不到本机真实的命令行。
function home(name, body) {
  const dir = join(box, name);
  mkdirSync(join(dir, "bin"), { recursive: true });
  mkdirSync(join(dir, "tmp"));
  for (const cli of ["codex", "claude"]) writeFileSync(join(dir, "bin", cli), "#!/bin/sh\n" + body(cli), { mode: 0o700 });
  return dir;
}
const env = dir => ({ PATH: dir + "/bin:/usr/bin:/bin:/usr/sbin", HOME: dir, TMPDIR: dir + "/tmp", UX_BIN: process.env.UX_BIN, UX_RESULTS: dir + "/out" });
function live(dir, args, more = {}) {
  const run = spawnSync(process.execPath, [join(here, "run.mjs"), ...args], { encoding: "utf8", env: { ...env(dir), ...more } });
  return { code: run.status, text: run.stdout + run.stderr };
}
const results = dir => readdirSync(join(dir, "out")).map(d => JSON.parse(readFileSync(join(dir, "out", d, "result.json"), "utf8")));
function clean(dir) {
  assert.deepEqual(readdirSync(join(dir, "tmp")), [], "临时目录要删干净");
  assert.ok(!execFileSync("ps", ["-axo", "command="], { encoding: "utf8" }).includes(dir + "/tmp"), "不许留下进程");
}

test("少给开关或上限都不启动命令行，并写明要花多少轮", () => {
  const dir = home("gate", () => `touch "${box}/started"\n`);
  for (const env of [{}, { ALEX_LIVE_CLI: "1" }, { LIVE_TURNS: "40" }, { ALEX_LIVE_CLI: "1", LIVE_TURNS: "0" }]) {
    const run = live(dir, [], env);
    assert.equal(run.code, 2, run.text);
    assert.match(run.text, /Codex 最多 \d+ 轮/);
    assert.match(run.text, /Claude 最多 \d+ 轮/);
  }
  assert.ok(!existsSync(join(box, "started")), "命令行被启动了");
  assert.ok(!existsSync(join(dir, "out")), "没跑就不该有成绩");
});

test("到上限就停，没跑完的写没跑", () => {
  const dir = home("cap", cli => `exec "${process.execPath}" "${here}/standin.mjs" ${cli} "$@"\n`);
  const run = live(dir, ["claude"], { ALEX_LIVE_CLI: "1", LIVE_TURNS: "2", LIVE_HOLD: "1" });
  const [score] = results(dir);
  const heard = readdirSync(join(dir, ".standin")).flatMap(f => JSON.parse(readFileSync(join(dir, ".standin", f), "utf8")));
  assert.ok(heard.length <= score.used && score.used <= 2, `记了 ${score.used} 轮，实际 ${heard.join(" / ")}`);
  assert.notEqual(score.items.find(i => i.id === "weekly").state, "没跑");
  for (const id of ["stop", "resume", "tools"]) assert.equal(score.items.find(i => i.id === id).state, "没跑", id);
  assert.match(run.text, /没跑/);
  clean(dir);
});

test("中途按 Ctrl+C 会收干净，没跑完的写没跑", async () => {
  const dir = home("quit", () => "exit 9\n");
  const run = spawn(process.execPath, [join(here, "run.mjs"), "--stand-in"], { env: env(dir) });
  let text = "";
  run.stdout.on("data", chunk => {
    text += chunk;
    if (/现在在做什么：/.test(chunk)) run.kill("SIGINT");
  });
  const [code] = await once(run, "close");
  assert.equal(code, 130, text);
  const [score] = results(dir);
  assert.equal(score.items.length, 24, "两家的每一项都要有下落");
  assert.match(score.items.find(i => i.id === "now").state, /通过|没过/);
  for (const it of score.items) if (it.cli === "claude" || ["crash", "usage"].includes(it.id)) {
    assert.deepEqual([it.state, it.detail], ["没跑", "手动停了"], it.id);
  }
  clean(dir);
});

test("Alex 自己多开的轮次也冲不过上限", () => {
  const ledger = mkdtempSync(join(box, "ledger-"));
  const guard = (args, input) => spawnSync(process.execPath, [join(here, "guard.mjs"), ledger, "2", ...args], { encoding: "utf8", input });
  assert.equal(guard([]).status, 0);
  const lines = ["thread/start", "turn/start", "turn/steer", "turn/start", "turn/steer"].map(method => JSON.stringify({ method }) + "\n");
  const codex = guard([join(box, "codex.in")], lines.join(""));
  assert.equal(codex.stdout, lines.slice(0, 3).join(""));
  assert.equal(guard([]).status, 75);
  assert.ok(existsSync(join(ledger, "over")));
});

test("替身能把两家的每一项走完，但取样只写没拿到", () => {
  const dir = home("full", () => "exit 9\n");
  const run = live(dir, ["--stand-in"]);
  const [score] = results(dir);
  assert.ok(score.standin && score.version && score.commit, run.text);
  for (const cli of ["codex", "claude"]) {
    const items = score.items.filter(i => i.cli === cli);
    assert.equal(items.length, 12);
    for (const it of items) {
      if (it.sample) {
        assert.equal(it.state, it.id === "steer" && cli === "claude" ? "不适用" : "没拿到", it.id);
        assert.doesNotMatch(it.detail, /替身也没走通/, it.id + it.detail);
      } else assert.match(it.state, /^(通过|没过)$/, it.id + it.detail);
    }
  }
  assert.equal(run.code, score.items.every(i => i.sample || i.state === "通过") ? 0 : 1);
  clean(dir);
});

test("和上一次并排比，替身和真实分开比", () => {
  const dir = home("last", () => "exit 9\n");
  const put = (name, at, standin, state) => {
    mkdirSync(join(dir, "out", name), { recursive: true });
    const items = [{ cli: "codex", id: "stop", title: "停一下", state, detail: "" }];
    writeFileSync(join(dir, "out", name, "result.json"), JSON.stringify({ version: "3.0." + name, commit: "abc", at, standin, cap: 9, used: 9, items }));
  };
  put("1", "2026-01-01T00:00:00Z", false, "没过");
  put("2", "2026-01-02T00:00:00Z", true, "没跑");
  put("3", "2026-01-03T00:00:00Z", false, "通过");
  const run = live(dir, ["last"]);
  assert.equal(run.code, 0, run.text);
  assert.match(run.text, /停一下.*没过 → 通过/);
  assert.match(run.text, /3\.0\.1/);
  assert.doesNotMatch(run.text, /3\.0\.2/);
});
