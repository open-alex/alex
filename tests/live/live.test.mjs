// 只用替身检查这套脚本自己：闸拦不拦得住、上限守不守得住、成绩能不能并排看。
// 用法：UX_BIN=<alex 程序> node --test tests/live/
import assert from "node:assert/strict";
import { execFileSync, spawn, spawnSync } from "node:child_process";
import { once } from "node:events";
import { existsSync, mkdirSync, mkdtempSync, readdirSync, readFileSync, realpathSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { after, test } from "node:test";
import { PLAN, PORT, weekly } from "./cases.mjs";
import { counting } from "./samples.mjs";

const here = import.meta.dirname;
// 名字里故意带 ci：长任务那句话里有临时目录的路径，撞上这两个字母会被 Alex 当成要等 CI，不能靠运气。
const box = realpathSync(mkdtempSync(join(tmpdir(), "live-test-ci-")));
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
// 走真跑那条路，只是 PATH 里换成替身；mishaps 见 standin.mjs。
const real = { ALEX_LIVE_CLI: "1", LIVE_TURNS: "99", LIVE_HOLD: "1" };
const played = (name, mishaps = {}) => home(name, cli => `export STANDIN_MISHAPS='${JSON.stringify(mishaps)}'\nexec "${process.execPath}" "${here}/standin.mjs" ${cli} "$@"\n`);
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
  assert.doesNotMatch(live(dir, ["Claude"]).text, /Codex 最多/, "照着报价里的大写抄，也只算点名的那家");
  for (const [args, env, said] of [[["claud"], real, /不认识 claud/], [[], { ...real, LIVE_HOLD: "2m" }, /LIVE_HOLD/], [[], { ...real, LIVE_HOLD: "1e9" }, /LIVE_HOLD/]]) {
    const run = live(dir, args, env);
    assert.equal(run.code, 2, run.text);
    assert.match(run.text, said);
  }
  assert.ok(!existsSync(join(box, "started")), "命令行被启动了");
  assert.ok(!existsSync(join(dir, "out")), "没跑就不该有成绩");
});

test("到上限就停，没跑完的写没跑", () => {
  const dir = played("cap");
  const run = live(dir, ["claude"], { ...real, LIVE_TURNS: "2" });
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
  assert.equal(score.items.length, 28, "两家的每一项都要有下落");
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
    assert.equal(items.length, 14);
    for (const it of items) {
      if (it.sample) {
        assert.equal(it.state, it.id === "steer" && cli === "claude" ? "不适用" : "没拿到", it.id);
        assert.doesNotMatch(it.detail, /替身也没走通/, it.id + it.detail);
        if (it.id === "resume") assert.match(it.detail, /停止后接得上，记得.*被强杀后接得上，记得/);
      } else assert.match(it.state, /^(通过|没过)$/, it.id + it.detail);
    }
  }
  assert.equal(run.code, score.items.every(i => i.sample || i.state === "通过") ? 0 : 1);
  clean(dir);
});

test("执行器半路坏掉，哪一项都不能说成通过或拿到", () => {
  const dir = played("broken", {
    "继续。": { error: "API Error: 503 overloaded" },
    "端口用": `收到，端口配置定为 ${PORT}，灰度开关稍后改。`,
    "方案定为": `收到，数据库密码轮换方案定为 ${PLAN}，再写回滚脚本。`,
    "live_word": { signal: "SIGKILL" },
    "端口是多少": { error: "API Error: 429 rate_limit_error" },
    "方案定的是哪个": "这个会话里没有相关记录，我不知道。请看 AGENTS.md 或者重新告诉我。",
    "没有权限就申请": { error: "API Error: 429 rate_limit_error" },
    "你好": { error: "Not logged in · Please run /login" },
  });
  const run = live(dir, [], real);
  const [score] = results(dir);
  const expect = (cli, id, state, ...said) => {
    const it = score.items.find(i => i.cli === cli && i.id === id);
    assert.equal(it.state, state, `${cli} ${id}：${it.detail}`);
    for (const each of said) assert.match(it.detail, each, `${cli} ${id}`);
  };
  for (const cli of ["codex", "claude"]) {
    expect(cli, "continue", "没过", /503/);
    expect(cli, "crash", "没过", /503/);
    expect(cli, "resume", "没拿到", /429/, /不记得：.*AGENTS\.md/);
    expect(cli, "tools", "没拿到", /SIGKILL/);
    expect(cli, "approval", "没拿到", /429/);
    expect(cli, "usage", "拿到", /:10,/, /比过 \d+ 次，都是整段对话的累计/);
  }
  expect("codex", "missing", "拿到", /no rollout found/);
  expect("claude", "missing", "没拿到", /Not logged in/);
  assert.equal(run.code, 1);
  clean(dir);
});

test("用量不再是整段对话的累计时写明口径变了", () => {
  const claude = (session_id, own, all) => ({ type: "result", session_id, usage: { input_tokens: own }, modelUsage: { a: { cacheReadInputTokens: all } } });
  const codex = (last, total) => ({ params: { threadId: "t", tokenUsage: { last: { inputTokens: last }, total: total && { inputTokens: total } } } });
  for (const [lines, said] of [
    [[claude("a", 10, 10), claude("b", 30, 30), claude("a", 10, 25)], /^比过 1 次，都是/],
    [[claude("a", 10, 10), claude("a", 12, 12)], /^口径变了：上一次累计 10，这一次自己 12，累计却是 12/],
    [[codex(10, 10), codex(10, 10), codex(5, 15)], /^比过 1 次，都是/],
    [[codex(10, 10), codex(12, 12)], /^口径变了/],
    [[codex(10)], /^口径变了：没有/],
    [[claude("a", 10, 10), claude("b", 30, 30)], /^每段对话只有一条/],
  ]) assert.match(counting(lines), said);
});

test("周报真的写出来才算写了，推说写不了不算", async () => {
  const judge = async Content => {
    const out = {}, d = { thread: { Status: "completed" }, session: { Status: "completed" }, messages: [{ SenderType: "user" }, { SenderType: "assistant", Content }] };
    await weekly({ api: async path => (path.startsWith("threads/") ? d : { thread_id: "1" }) }, {}, out);
    return out.weekly;
  };
  const sorry = await judge("抱歉，我读不到任何项目内容，写不了，请先告诉我本周做了什么。");
  assert.equal(sorry.state, "没过");
  assert.match(sorry.detail, /读不到任何项目内容/);
  assert.equal((await judge("请确认是否要我写周报。")).state, "没过");
  assert.equal((await judge("本周完成登录页中文提示；支付告警降噪进行中。")).state, "通过");
  assert.equal((await judge("# 本周周报\n" + "- 别的项目往前走了一步\n".repeat(30))).state, "通过");
});

test("要考的版本起不来，记成没过，另一家照考", () => {
  const dir = home("dead", () => "exit 9\n");
  writeFileSync(join(dir, "alex"), `#!/bin/sh
[ "$1" = version ] && echo 'alex 9.9.9 (protocol=1, commit=bad)'
[ "$2" = serve ] && { echo 'panic: 数据库打不开' >&2; exit 2; }
exit 0
`, { mode: 0o700 });
  const from = Date.now();
  const run = live(dir, ["--stand-in"], { UX_BIN: dir + "/alex" });
  assert.equal(run.code, 1, run.text);
  assert.ok(Date.now() - from < 15000, "它已经退出了，不该再等");
  const [score] = results(dir);
  assert.equal(score.items.length, 28, "两家的每一项都要有下落");
  for (const it of score.items.filter(i => i.state !== "不适用")) {
    assert.equal(it.state, it.sample ? "没跑" : "没过", it.id);
    assert.match(it.detail, /panic: 数据库打不开/);
  }
  assert.match(live(dir, ["last"]).text, /9\.9\.9/);
  clean(dir);
});

test("真跑时带上代理和登录目录，不带正式站和外层会话的变量", () => {
  const dir = home("env", () => 'env > "$(dirname "$0")/../env-$$"\nexit 9\n');
  live(dir, ["claude"], { ...real, HTTPS_PROXY: "http://127.0.0.1:9", CLAUDE_CONFIG_DIR: dir + "/cfg", ALEX_HUB: "http://127.0.0.1:9", CLAUDE_CODE_SESSION_ID: "outer" });
  const seen = readdirSync(dir).filter(f => f.startsWith("env-")).map(f => readFileSync(join(dir, f), "utf8"));
  assert.ok(seen.length > 1, "Alex 启动的和取样直接启动的都要看到");
  for (const env of seen) {
    assert.match(env, /^HTTPS_PROXY=http:\/\/127\.0\.0\.1:9$/m);
    assert.match(env, /^CLAUDE_CONFIG_DIR=/m);
    assert.doesNotMatch(env, /CLAUDE_CODE_SESSION_ID=/, "外层会话的编号不能带进来");
    // 设备会把自己那个 Hub 的地址交给执行器，不能是外面带来的那个。
    assert.doesNotMatch(env, /^ALEX_HUB=http:\/\/127\.0\.0\.1:9$/m, "正式站的地址不能带进来");
  }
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
