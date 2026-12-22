// 同一个模型、同一批题：直接用命令行跑一遍，再经 Alex 跑一遍，并排看。用法见 README.md。
import { execFileSync, spawn, spawnSync } from "node:child_process";
import { createHash } from "node:crypto";
import { once } from "node:events";
import { cpSync, existsSync, mkdirSync, mkdtempSync, readFileSync, readdirSync, realpathSync, rmSync, statSync, writeFileSync } from "node:fs";
import { homedir, tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { running } from "./cases.mjs";
import { open, until } from "./instance.mjs";

const here = import.meta.dirname, root = resolve(here, "../..");
const REPO = "https://github.com/Aider-AI/polyglot-benchmark";
const COMMIT = "7e0611e77b54e2dea774cdc0aa00cf9f7ed6144f";
const names = { codex: "Codex", claude: "Claude" };
const TESTS = { go: ["go", "test", "./..."], python: ["python3", "-s", "-E", "-m", "unittest", "discover", "-p", "*_test.py"] };
// 打分时断网：题是别人写的代码，只许它算，不许它连外面。
const JAIL = ["sandbox-exec", "-p", "(version 1)(allow default)(deny network*)"];
const parse = text => text.split("\n").flatMap(line => { try { return [JSON.parse(line)]; } catch { return []; } });

// 题库是不可信数据：固定提交号下载到缓存目录（不进 Git），只读它的文本和测试。
function source() {
  if (process.env.BENCH_SRC) return resolve(process.env.BENCH_SRC);
  const dir = join(homedir(), ".cache/alex-bench/polyglot-" + COMMIT.slice(0, 12));
  const git = (...argv) => execFileSync("git", ["-C", dir, "-c", "core.hooksPath=/dev/null", ...argv], { encoding: "utf8" });
  if (!existsSync(join(dir, ".git"))) {
    mkdirSync(dir, { recursive: true });
    git("init", "-q", ".");
    git("fetch", "-q", "--depth", "1", REPO, COMMIT);
    git("checkout", "-q", "FETCH_HEAD");
  }
  const head = git("rev-parse", "HEAD").trim();
  if (head !== COMMIT) throw Error(`题库提交号对不上：拿到 ${head}，要的是 ${COMMIT}`);
  return dir;
}

const dirOf = (src, c) => join(src, c.lang, "exercises/practice", c.name);
const config = (src, c) => JSON.parse(readFileSync(join(dirOf(src, c), ".meta/config.json"), "utf8")).files;
const guarded = f => [...(f.test ?? []), ...(f.editor ?? [])];

// 题面照 aider 官方的拼法：introduction + instructions + append + 收尾那段，再加一句不许改测试。
function brief(src, c) {
  const f = config(src, c);
  const read = name => (existsSync(join(dirOf(src, c), ".docs", name)) ? readFileSync(join(dirOf(src, c), ".docs", name), "utf8") : "");
  return read("introduction.md") + read("instructions.md") + read("instructions.append.md") +
    `\n####\n\nUse the above instructions to modify the supplied files: ${f.solution.join(" ")}\n` +
    "Don't change the names of existing functions or classes, as they may be referenced from other code like unit tests, etc.\n" +
    "Only use standard libraries, don't suggest installing any packages.\n" +
    `Do not modify the test files (${guarded(f).join(" ")}): they are restored from the original before the tests are run.\n`;
}

// 全新副本，例子答案先删掉。测试文件照 aider 的做法留在原地，打分前再用原件覆盖。
function fresh(src, c, dir) {
  rmSync(dir, { recursive: true, force: true });
  cpSync(dirOf(src, c), dir, { recursive: true });
  rmSync(join(dir, ".meta"), { recursive: true, force: true });
  return dir;
}
const files = dir => Object.fromEntries(readdirSync(dir, { recursive: true, withFileTypes: true }).filter(e => e.isFile())
  .map(e => join(e.parentPath, e.name).slice(dir.length + 1))
  .map(rel => [rel, createHash("sha256").update(readFileSync(join(dir, rel))).digest("hex").slice(0, 12)]));

function runTests(src, c, dir) {
  for (const name of guarded(config(src, c))) cpSync(join(dirOf(src, c), name), join(dir, name));
  const r = spawnSync(JAIL[0], [...JAIL.slice(1), ...TESTS[c.lang]], { cwd: dir, encoding: "utf8", timeout: 300000 });
  return { pass: r.status === 0, out: (r.stdout + r.stderr).trim().split("\n").slice(-8).join(" / ").slice(0, 600) };
}

// 选题规则写死：题名 SHA-256 排序取前 4。标准答案过不了、或空实现也能过的，顺着往后换。
function picked(src, langs = ["go", "python"], want = 4) {
  const out = { repo: REPO, commit: COMMIT, rule: "按题名 SHA-256 升序取前 4；标准答案过不了或空实现也能过就顺延", cases: [], skipped: [] };
  const box = mkdtempSync(join(tmpdir(), "alex-bench-pick-"));
  for (const lang of langs) {
    const all = readdirSync(join(src, lang, "exercises/practice")).map(name => ({ lang, name, sha: createHash("sha256").update(name).digest("hex").slice(0, 16) })).sort((a, b) => (a.sha < b.sha ? -1 : 1));
    let taken = 0;
    for (const c of all) {
      if (taken >= want) break;
      const f = config(src, c), oracle = fresh(src, c, join(box, "oracle"));
      f.solution.forEach((sol, i) => cpSync(join(dirOf(src, c), f.example[i]), join(oracle, sol)));
      const good = runTests(src, c, oracle), blank = runTests(src, c, fresh(src, c, join(box, "blank")));
      if (good.pass && !blank.pass) [taken, out.cases] = [taken + 1, [...out.cases, c]];
      else out.skipped.push({ ...c, why: good.pass ? "空实现也能过" : "标准答案都过不了：" + good.out });
    }
    if (taken < want) throw Error(`${lang} 只核得过 ${taken} 题`);
  }
  rmSync(box, { recursive: true, force: true });
  return out;
}

// 用量两边都从命令行自己打的报文里取。codex 的 total 是累计值，claude 的 result 是一轮一条，口径都是输入/缓存/输出。
function usage(lines) {
  let total, sum;
  const take = b => ({ input: b.input_tokens ?? b.inputTokens ?? 0, cached: b.cache_read_input_tokens ?? b.cached_input_tokens ?? b.cachedInputTokens ?? 0, output: b.output_tokens ?? b.outputTokens ?? 0 });
  for (const m of lines) {
    const cum = m.params?.tokenUsage?.total ?? m.info?.total_token_usage ?? m.total_token_usage;
    const one = m.usage ?? m.params?.tokenUsage?.last ?? m.token_usage;
    if (cum) total = take(cum);
    else if (one) {
      const g = take(one);
      sum = sum ? { input: sum.input + g.input, cached: sum.cached + g.cached, output: sum.output + g.output } : g;
    }
  }
  return total ?? sum ?? null;
}
const marks = records => Object.fromEntries(readdirSync(records).map(f => [f, statSync(join(records, f)).size]));
const since = (records, mark, cli) => readdirSync(records).filter(f => f.startsWith(cli) && f.endsWith(".out"))
  .flatMap(f => parse(readFileSync(join(records, f)).subarray(mark[f] ?? 0).toString()));

// 直接跑：模型、effort 和 Alex 翻译出来的原生参数对齐，权限只放开这道题的目录。
const argv = (t, dir, text) => t.cli === "claude"
  ? ["-p", "--output-format=stream-json", "--verbose", "--include-partial-messages", "--model", t.model, "--effort", t.effort, "--permission-mode", "acceptEdits", "--", text]
  : ["exec", "--json", "--skip-git-repo-check", "-C", dir, "-s", "workspace-write", "-m", t.model, "-c", `model_reasoning_effort="${t.effort}"`];
async function direct(t, dir, text, limit) {
  // claude 的那层包装自己会记一轮，codex exec 的输入不是协议报文，得自己记。
  if (t.cli === "codex" && spawnSync(process.execPath, [join(here, "guard.mjs"), t.ledger, String(t.cap)]).status !== 0) return { ending: "到轮数上限，没有启动", skipped: true };
  const child = spawn(join(t.home, "bin", t.cli), argv(t, dir, text), { cwd: dir, env: t.env, stdio: ["pipe", "pipe", "pipe"] });
  let out = "", err = "";
  child.stdout.on("data", chunk => (out += chunk));
  child.stderr.on("data", chunk => (err += chunk));
  child.stdin.end(t.cli === "codex" ? text : "");
  let late = false;
  const timer = setTimeout(() => ((late = true), child.kill("SIGKILL")), limit * 1000);
  const [code, signal] = await once(child, "close");
  clearTimeout(timer);
  const lines = parse(out), last = lines.at(-1);
  return {
    lines, // 用量只认自己收到的这一份，包装那边留的是同一股报文，再数一遍会翻倍
    ending: late ? `超时 ${limit} 秒，强行停了` : `${last?.type ?? last?.method ?? "没有报文"}，${signal ?? "退出码 " + code}${err.trim() ? "，" + err.trim().slice(-200) : ""}`,
  };
}

// 经 Alex：网页同一个发送接口，指定工作目录、同一个模型和 effort。
async function viaAlex(t, dir, text, limit) {
  const mark = marks(t.records);
  const sent = await t.api("chat/send", {
    tier: "workhorse", harness: t.cli === "claude" ? "cc" : "codex", model: t.model, effort: t.effort,
    permission_mode: "accept_edits", cwd: dir, scope_roots: [dir], prompt: text,
  });
  const id = sent.thread_id;
  if (!id) return { ending: "Alex 没有把它交给执行器：" + (sent.status_text ?? "").slice(0, 200), asked: 0 };
  let asked = 0;
  const done = await until("这一轮结束", limit, async () => {
    for (const a of (await t.api("approvals?status=pending")).approvals ?? []) {
      asked++;
      await t.api(`approvals/${a.ID ?? a.id}/resolve`, { approved: true, resolver: "bench" });
    }
    const d = await t.api("threads/" + id);
    return !running(d) && d;
  }).catch(() => null);
  if (!done) {
    const d = await t.api("threads/" + id);
    if (d.session?.ID) await t.api(`threads/${id}/interrupt`, { session_id: d.session.ID, reason: "bench 超时" });
  }
  const end = done ?? (await t.api("threads/" + id));
  const said = end.messages?.findLast(m => m.SenderType === "system" || m.SenderType === "assistant")?.Content ?? "";
  return {
    lines: since(t.records, mark, t.cli), asked, thread: id,
    ending: (done ? `会话 ${end.session?.Status ?? end.thread?.Status}` : `超时 ${limit} 秒，已按停止`) + "，" + said.replace(/\s+/g, " ").slice(0, 200),
  };
}

const wide = text => [...text].reduce((n, ch) => n + (ch > "\u2e7f" ? 2 : 1), 0);
const pad = (text, n) => text + " ".repeat(Math.max(1, n - wide(text)));
const cell = i => i.state !== "通过" && i.state !== "没过" ? i.state
  : `${i.state} ${i.seconds}s ${i.turns}轮 ${i.tokens ? Math.round((i.tokens.input + i.tokens.output) / 100) / 10 + "k" : "用量没拿到"}`;
function show(score) {
  console.log(`\n${score.version}-${score.commit.replace(/^(\w{8})\w*/, "$1")}，${score.standin ? "替身，只证明流程走得通，不是成绩" : "真实命令行"}，题库 ${score.commit_bench.slice(0, 12)}，用了 ${score.used} 轮，上限 ${score.cap}`);
  console.log("小样本配对比较：只够发现「套壳把它跑坏了」，不是官方成绩。没跑成的写没跑，不算没过。\n");
  for (const cli of Object.keys(names).filter(k => score.items.some(i => i.cli === k))) {
    console.log(`${names[cli]}，模型 ${score.model[cli] ?? "?"}，effort ${score.effort}`);
    console.log(pad("", 22) + pad("直接", 26) + pad("经 Alex", 26));
    for (const name of new Set(score.items.filter(i => i.cli === cli).map(i => i.case))) {
      const find = how => score.items.find(i => i.cli === cli && i.case === name && i.how === how);
      console.log(pad(name, 22) + [find("direct"), find("alex")].map(i => pad(i ? cell(i) : "没跑", 26)).join(""));
    }
    console.log();
  }
  for (const i of score.items) {
    const notes = [i.tampered?.length && "改过测试 " + i.tampered.join(" "), !i.touched?.length && i.state !== "没跑" && "没改任何文件", i.asked && `插手 ${i.asked} 次`].filter(Boolean);
    console.log(`${names[i.cli]} ${i.case} ${i.how === "alex" ? "经 Alex" : "直接"}：${i.state}。${[...notes, i.ending].join("；")}`);
  }
}

const args = process.argv.slice(2).map(a => a.toLowerCase());
const store = resolve(process.env.BENCH_OUT || join(root, ".alex-test/bench"));
if (args[0] === "pick") {
  const langs = args.slice(1).filter(a => !(Number(a) > 0));
  const out = picked(source(), langs.length ? langs : undefined, Number(args.slice(1).find(a => Number(a) > 0)) || 4);
  writeFileSync(process.env.BENCH_CASES || join(here, "bench-cases.json"), JSON.stringify(out, null, 1) + "\n");
  console.log(`选了 ${out.cases.map(c => c.lang + "/" + c.name).join("、")}${out.skipped.length ? "；换掉 " + out.skipped.map(c => `${c.lang}/${c.name}（${c.why}）`).join("、") : ""}`);
  process.exit(0);
}
if (args[0] === "last") {
  const all = (existsSync(store) ? readdirSync(store) : []).map(name => join(store, name, "result.json")).filter(existsSync)
    .map(f => JSON.parse(readFileSync(f, "utf8"))).sort((a, b) => (a.at < b.at ? -1 : 1));
  const now = all.filter(s => !s.standin).at(-1) ?? all.at(-1);
  if (!now) console.log("还没有成绩");
  else show(now);
  process.exit(0);
}
const plan = JSON.parse(readFileSync(process.env.BENCH_CASES || join(here, "bench-cases.json"), "utf8"));
const standin = args.includes("--stand-in");
const only = args.filter(a => plan.cases.some(c => `${c.lang}/${c.name}`.includes(a) && a.length > 2));
const cases = only.length ? plan.cases.filter(c => only.some(a => `${c.lang}/${c.name}`.includes(a))) : plan.cases;
const unknown = args.filter(a => !["pick", "last", "--stand-in", ...Object.keys(names), ...only].includes(a));
if (unknown.length) {
  console.log(`不认识 ${unknown.join(" ")}，什么都没有启动。能写的只有 codex、claude、题名、--stand-in、pick 和 last，用法见 tests/live/README.md`);
  process.exit(2);
}
const clis = Object.keys(names).filter(cli => args.includes(cli)).length ? Object.keys(names).filter(cli => args.includes(cli)) : Object.keys(names);
// BENCH_MODEL 写一个值就两家都用，写 codex=...,claude=... 就各用各的。
const pairs = (process.env.BENCH_MODEL ?? "").split(",").filter(Boolean).map(s => s.split("="));
const model = Object.fromEntries(clis.map(cli => [cli, standin ? "stand-in" : pairs.find(p => p[0] === cli)?.[1] ?? (pairs.length === 1 && pairs[0].length === 1 ? pairs[0][0] : "")]));
const effort = standin ? "low" : (process.env.BENCH_EFFORT ?? "");
const limit = Number(process.env.BENCH_LIMIT || (standin ? 120 : 900));
let cap = standin ? 99 : Number(process.env.LIVE_TURNS);
if (!standin && (process.env.ALEX_LIVE_CLI !== "1" || !(cap > 0) || !effort || clis.some(cli => !model[cli]))) {
  console.log(`没有启动任何命令行。跑一遍会花你本人的订阅额度：${cases.length} 题 × 两边 = 每家至少 ${cases.length * 2} 轮，Alex 自己多开的也算在内。
按每题每边最多 ${limit} 秒算，一家最久 ${Math.round((cases.length * 2 * limit) / 360) / 10} 小时。确认要花，就写明开关、轮数上限、模型和 effort：
  ALEX_LIVE_CLI=1 LIVE_TURNS=${cases.length * 2 * clis.length + 8} BENCH_MODEL=${clis.map(cli => cli + "=<模型>").join(",")} BENCH_EFFORT=low node tests/live/bench.mjs${clis.length === 1 ? " " + clis[0] : ""}
先用替身走一遍，不花额度：
  node tests/live/bench.mjs --stand-in`);
  process.exit(2);
}
if (!(limit > 0 && limit <= 7200)) {
  console.log(`BENCH_LIMIT=${process.env.BENCH_LIMIT} 用不了，什么都没有启动。写秒数，不带单位，最多 7200`);
  process.exit(2);
}

const src = source();
const scratch = realpathSync(mkdtempSync(join(tmpdir(), "alex-bench-")));
process.on("exit", () => rmSync(scratch, { recursive: true, force: true }));
let live;
for (const signal of ["SIGINT", "SIGTERM"]) process.on(signal, () => { cap = -1; live?.close(); });
let binary = process.env.UX_BIN && resolve(process.env.UX_BIN);
if (!binary) {
  execFileSync("bash", ["tests/ux/build.sh", join(scratch, "build")], { cwd: root, stdio: ["ignore", "ignore", "inherit"] });
  binary = join(scratch, "build/bin/alex");
}
const [, version, commit] = execFileSync(binary, ["version"], { encoding: "utf8" }).match(/^alex (\S+) .*commit=(\w+(?:-dirty)?)/);
const dir = join(store, `${version}-${commit.slice(0, 8)}${standin ? "-stand-in" : ""}`);
const records = join(dir, "raw"), ledger = join(scratch, "turns");
for (const each of [records, ledger, join(scratch, "work")]) mkdirSync(each, { recursive: true });
// 断点续跑：同一个版本的成绩攒在一起，已经有结果的题不再花额度。
const file = join(dir, "result.json");
const score = existsSync(file) ? JSON.parse(readFileSync(file, "utf8")) : { version, commit, commit_bench: COMMIT, standin, cap, used: 0, model, effort, items: [] };
const carried = score.used ?? 0; // 续跑时，之前那几轮也算在账上
Object.assign(score, { at: new Date().toISOString(), cap, model: { ...score.model, ...model }, effort });
const save = () => {
  score.used = carried + readdirSync(ledger).filter(name => name !== "over").length;
  writeFileSync(file, JSON.stringify(score, null, 1));
};

for (const cli of clis) {
  const real = standin ? "" : process.env.PATH.split(":").map(p => join(p, cli)).find(p => existsSync(p) && statSync(p).isFile());
  const todo = cases.filter(c => !score.items.some(i => i.cli === cli && i.case === `${c.lang}/${c.name}` && i.how === "alex") || !score.items.some(i => i.cli === cli && i.case === `${c.lang}/${c.name}` && i.how === "direct"));
  if (!todo.length) continue;
  const skip = cap < 0 ? "手动停了" : !standin && !real && "这台设备没有安装";
  if (skip) {
    for (const c of todo) for (const how of ["direct", "alex"]) score.items.push({ cli, case: `${c.lang}/${c.name}`, how, state: "没跑", ending: skip });
    save();
    continue;
  }
  console.log(`${names[cli]} 开始，${todo.length} 题`);
  const t = live = Object.assign(await open({
    binary, cli, ledger, records, cap,
    target: standin ? `'${process.execPath}' '${here}/bench-standin.mjs' ${cli}` : `'${real}'`,
    login: standin ? "" : process.env.HOME,
  }), { model: model[cli], effort, cap, ledger });
  let dead;
  try {
    await t.start().catch(e => (dead = `Alex 没起来：${e.message}。日志最后写着：${t.tail()}`));
    for (const [n, c] of todo.entries()) {
      const name = `${c.lang}/${c.name}`, text = brief(src, c);
      writeFileSync(join(dir, `${c.lang}-${c.name}.prompt.txt`), text);
      // 两边先后顺序交替，免得一边总吃到热缓存。
      for (const how of n % 2 ? ["alex", "direct"] : ["direct", "alex"]) {
        if (score.items.some(i => i.cli === cli && i.case === name && i.how === how)) continue;
        const item = { cli, case: name, how, state: "没跑", seconds: 0, turns: 0, tokens: null, asked: 0 };
        const work = fresh(src, c, join(scratch, "work", `${cli}-${how}-${c.lang}-${c.name}`));
        // 替身按剧本演：哪道题哪一边演什么，由用例写在 BENCH_PLAY 里。
        if (standin) writeFileSync(join(scratch, "work", "bench-play.json"), JSON.stringify({
          play: JSON.parse(process.env.BENCH_PLAY ?? "{}")[name]?.[how] ?? "right",
          answer: join(dirOf(src, c), config(src, c).example[0]), solution: config(src, c).solution[0],
          test: guarded(config(src, c))[0] ?? "", note: join(dir, `${cli}-${how}-${c.lang}-${c.name}`),
        }));
        const before = files(work), at = Date.now(), from = t.used();
        if (cap < 0 || dead || cap - from < 1) {
          item.ending = cap < 0 ? "手动停了" : dead || "到轮数上限";
        } else {
          const got = await (how === "direct" ? direct(t, work, text, limit) : viaAlex(t, work, text, limit)).catch(e => ({ ending: "中途断了：" + e.message }));
          const after = files(work), changed = [...new Set([...Object.keys(before), ...Object.keys(after)])].filter(f => before[f] !== after[f]);
          const keep = guarded(config(src, c));
          const tests = got.skipped ? { pass: false, out: "" } : runTests(src, c, work);
          Object.assign(item, {
            state: got.skipped ? "没跑" : tests.pass ? "通过" : "没过",
            seconds: Math.round((Date.now() - at) / 1000), turns: t.used() - from,
            tokens: usage(got.lines ?? []), asked: got.asked ?? 0, ending: got.ending,
            touched: changed.filter(f => !keep.includes(f)), tampered: changed.filter(f => keep.includes(f)), tests: tests.out,
          });
          for (const f of item.touched) if (statSync(join(work, f)).size < 65536) writeFileSync(join(dir, `${cli}-${how}-${c.lang}-${c.name}-${f.replaceAll("/", "_")}`), readFileSync(join(work, f)));
        }
        console.log(`  ${name} ${how === "alex" ? "经 Alex" : "直接"}：${item.state}`);
        score.items.push(item);
        save();
      }
    }
  } finally {
    await t.close();
    live = undefined;
  }
}
save();
show(score);
console.log(`\n成绩、题面和改出来的文件在 ${dir}`);
process.exit(cap < 0 ? 130 : 0);
