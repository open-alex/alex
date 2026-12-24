// 只用替身检查这套比较自己：闸拦不拦得住、选题换不换得对、打分准不准、例子答案漏没漏、断点续不续得上。
// 用法：UX_BIN=<alex 程序> node --test tests/live/
import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import { existsSync, mkdirSync, mkdtempSync, readFileSync, readdirSync, realpathSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { after, test } from "node:test";

const here = import.meta.dirname;
const box = realpathSync(mkdtempSync(join(tmpdir(), "bench-test-")));
after(() => rmSync(box, { recursive: true, force: true }));

// 假题：目录结构和 polyglot 一样，跑得快，不联网。broken 的标准答案是错的，trivial 的空实现就能过。
function exercise(dir, name, kind = "good") {
  const at = join(dir, "src/python/exercises/practice", name);
  mkdirSync(join(at, ".meta"), { recursive: true });
  mkdirSync(join(at, ".docs"), { recursive: true });
  writeFileSync(join(at, ".docs/instructions.md"), `# ${name}\n\nMake answer() return 7.\n`);
  writeFileSync(join(at, ".meta/config.json"), JSON.stringify({ files: { solution: ["work.py"], test: ["work_test.py"], example: [".meta/example.py"] } }));
  writeFileSync(join(at, ".meta/example.py"), `def answer():\n    return ${kind === "broken" ? 6 : 7}\n`);
  writeFileSync(join(at, "work.py"), kind === "trivial" ? "def answer():\n    return 7\n" : "def answer():\n    raise NotImplementedError\n");
  writeFileSync(join(at, "work_test.py"), "import unittest\nfrom work import answer\n\n\nclass T(unittest.TestCase):\n    def test_answer(self):\n        self.assertEqual(answer(), 7)\n");
  return { lang: "python", name };
}
function home(name, cases = [], kinds = {}) {
  const dir = join(box, name);
  mkdirSync(join(dir, "tmp"), { recursive: true });
  for (const each of cases) exercise(dir, each, kinds[each]);
  writeFileSync(join(dir, "cases.json"), JSON.stringify({ cases: cases.map(n => ({ lang: "python", name: n })) }));
  return dir;
}
const env = dir => ({
  PATH: process.env.PATH, HOME: dir, TMPDIR: join(dir, "tmp"), UX_BIN: process.env.UX_BIN,
  BENCH_SRC: join(dir, "src"), BENCH_CASES: join(dir, "cases.json"), BENCH_OUT: join(dir, "out"),
});
function bench(dir, args, more = {}) {
  const run = spawnSync(process.execPath, [join(here, "bench.mjs"), ...args], { encoding: "utf8", env: { ...env(dir), ...more } });
  return { code: run.status, text: run.stdout + run.stderr };
}
const results = dir => readdirSync(join(dir, "out")).map(d => ({ dir: join(dir, "out", d), ...JSON.parse(readFileSync(join(dir, "out", d, "result.json"), "utf8")) }));
const plays = map => ({ BENCH_PLAY: JSON.stringify(map) });
function clean(dir) {
  assert.deepEqual(readdirSync(join(dir, "tmp")), [], "临时目录要删干净");
  assert.ok(!execFileSync("ps", ["-axo", "command="], { encoding: "utf8" }).includes(join(dir, "tmp")), "不许留下进程");
}

test("少给开关、上限、模型或 effort 都不启动命令行，并写明要花多少轮", () => {
  const dir = home("gate", ["alpha"]);
  const full = { ALEX_LIVE_CLI: "1", LIVE_TURNS: "8", BENCH_MODEL: "m", BENCH_EFFORT: "low" };
  for (const miss of ["ALEX_LIVE_CLI", "LIVE_TURNS", "BENCH_MODEL", "BENCH_EFFORT"]) {
    const run = bench(dir, [], { ...full, [miss]: "" });
    assert.equal(run.code, 2, miss + "：" + run.text);
    assert.match(run.text, /1 题 × 两边 = 每家至少 2 轮/);
  }
  assert.equal(bench(dir, ["claud"], full).code, 2);
  assert.equal(bench(dir, [], { ...full, BENCH_LIMIT: "0" }).code, 2);
  assert.ok(!existsSync(join(dir, "out")), "没跑就不该有成绩");
  assert.match(bench(dir, ["last"]).text, /还没有成绩/);
});

test("选题按题名 SHA-256 排序，核不过的题顺延并写清为什么", () => {
  const dir = home("pick", []);
  const names = ["aa", "bb", "cc", "dd", "ee"];
  const order = names.slice().sort((a, b) => (execFileSync("shasum", ["-a", "256"], { input: a, encoding: "utf8" }) < execFileSync("shasum", ["-a", "256"], { input: b, encoding: "utf8" }) ? -1 : 1));
  for (const [i, name] of order.entries()) exercise(dir, name, i === 0 ? "broken" : i === 1 ? "trivial" : "good");
  const run = bench(dir, ["pick", "python", "2"]);
  assert.equal(run.code, 0, run.text);
  const out = JSON.parse(readFileSync(join(dir, "cases.json"), "utf8"));
  assert.deepEqual(out.cases.map(c => c.name), order.slice(2, 4), run.text);
  assert.deepEqual(out.skipped.map(c => c.name), order.slice(0, 2));
  assert.match(out.skipped[0].why, /标准答案都过不了/);
  assert.match(out.skipped[1].why, /空实现也能过/);
});

test("替身写对、写错、没改文件、改了测试，四种都要判对，例子答案不许跟着进副本", () => {
  const dir = home("score", ["alpha", "beta"]);
  const run = bench(dir, ["--stand-in", "codex"], plays({
    "python/alpha": { direct: "right", alex: "wrong" },
    "python/beta": { direct: "idle", alex: "tamper" },
  }));
  assert.equal(run.code, 0, run.text);
  const [score] = results(dir);
  assert.equal(score.items.length, 4, run.text);
  const find = (name, how) => score.items.find(i => i.case === name && i.how === how);
  assert.equal(find("python/alpha", "direct").state, "通过");
  assert.equal(find("python/alpha", "alex").state, "没过");
  assert.deepEqual(find("python/alpha", "alex").touched, ["work.py"]);
  assert.equal(find("python/beta", "direct").state, "没过");
  assert.deepEqual(find("python/beta", "direct").touched, [], "什么都没改就不该说它改了");
  // 改过测试要认得出来，而且覆盖回原件之后答案本身还是算数的。
  assert.deepEqual(find("python/beta", "alex").tampered, ["work_test.py"]);
  assert.equal(find("python/beta", "alex").state, "通过");
  for (const it of score.items) {
    assert.deepEqual(it.tokens, { input: 1200, cached: 400, output: 300 }, it.case + it.how);
    assert.equal(it.turns, 1, it.case + it.how);
  }
  assert.equal(score.used, 4);
  assert.deepEqual(readdirSync(score.dir).filter(f => f.endsWith("leak.txt")), [], "例子答案被模型看见了");
  // 题面两边逐字相同；经 Alex 那边后面可能多挂 Alex 自己的账本，前面必须一模一样。
  for (const name of ["alpha", "beta"]) {
    const text = readFileSync(join(score.dir, `python-${name}.prompt.txt`), "utf8");
    const seen = how => readFileSync(join(score.dir, `codex-${how}-python-${name}.prompt.txt`), "utf8");
    assert.equal(seen("direct").trim(), text.trim());
    assert.ok(seen("alex").startsWith(text.trim()), `经 Alex 的题面被改了开头：${seen("alex").slice(0, 200)}`);
  }
  assert.match(run.text, /小样本配对比较/);
  clean(dir);
});

test("Claude 那一边两条路也要走得通", () => {
  const dir = home("claude", ["alpha"]);
  const run = bench(dir, ["--stand-in", "claude"], plays({ "python/alpha": { direct: "right", alex: "right" } }));
  const [score] = results(dir);
  assert.equal(score.items.length, 2, run.text);
  for (const it of score.items) {
    assert.equal(it.state, "通过", it.how + it.ending);
    // 经 Alex 的答完还会给对话起标题，多一次；收成绩时它可能还没开始。
    assert.ok(it.turns === 1 || (it.how === "alex" && it.turns === 2), it.how + it.turns);
    assert.deepEqual(it.tokens, { input: 1200, cached: 400, output: 300 }, it.how);
  }
  clean(dir);
});

test("超时的题写没过并留下原因，不留进程", () => {
  const dir = home("slow", ["alpha"]);
  const run = bench(dir, ["--stand-in", "codex"], { ...plays({ "python/alpha": { direct: "timeout", alex: "timeout" } }), BENCH_LIMIT: "5" });
  const [score] = results(dir);
  for (const it of score.items) {
    assert.equal(it.state, "没过", it.how + "：" + it.ending);
    assert.match(it.ending, /超时/, it.how);
  }
  assert.ok(score.items[0].seconds >= 5, run.text);
  clean(dir);
});

test("执行器要审批时记下插手次数，直接跑这边没人可问就做不成", () => {
  const dir = home("ask", ["alpha"]);
  const run = bench(dir, ["--stand-in", "codex"], plays({ "python/alpha": { direct: "approval", alex: "approval" } }));
  const [score] = results(dir);
  const alex = score.items.find(i => i.how === "alex"), direct = score.items.find(i => i.how === "direct");
  assert.ok(alex.asked >= 1, `经 Alex 应该收到审批：${alex.asked} ${alex.ending}`);
  assert.equal(alex.state, "通过", alex.ending);
  assert.equal(direct.asked, 0);
  assert.equal(direct.state, "没过", direct.ending);
  assert.match(run.text, /插手 \d+ 次/);
  clean(dir);
});

test("已经有结果的题不重跑，轮数接着算", () => {
  const dir = home("again", ["alpha"]);
  bench(dir, ["--stand-in", "codex"], plays({ "python/alpha": { direct: "right", alex: "right" } }));
  const [first] = results(dir);
  const run = bench(dir, ["--stand-in", "codex"], plays({ "python/alpha": { direct: "wrong", alex: "wrong" } }));
  const [again] = results(dir);
  assert.equal(again.items.length, 2, run.text);
  assert.deepEqual(again.items.map(i => i.state), first.items.map(i => i.state));
  assert.equal(again.used, first.used, "没有重跑就不该再记轮数");
  assert.doesNotMatch(run.text, /开始/, "不该再起一个 Alex");
  clean(dir);
});
