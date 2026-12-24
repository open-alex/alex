// 用法见 README.md。真实命令行要显式给开关和轮数上限，否则只说明要花多少轮。
import { execFileSync } from "node:child_process";
import { existsSync, mkdirSync, mkdtempSync, readdirSync, readFileSync, realpathSync, rmSync, statSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import * as cases from "./cases.mjs";
import { open } from "./instance.mjs";
import * as samples from "./samples.mjs";

const here = import.meta.dirname, root = resolve(here, "../..");
const store = resolve(process.env.UX_RESULTS || join(root, ".alex-test/live"));
const names = { codex: "Codex", claude: "Claude" };

// 轮数按最坏情况算：“停一下”没被认出来时，会多花一轮。
const whole = [
  { run: cases.weekly, turns: 1, items: { weekly: "写一份本周项目进展周报" } },
  { run: cases.stop, turns: 4, items: { now: "现在在做什么", stop: "停一下", residue: "停后子进程不残留", continue: "停止后继续" } },
  { run: cases.crash, turns: 3, items: { crash: "报错后继续" } },
  { run: cases.approval, turns: 2, items: { allow: "要批准的命令，同意后执行", deny: "拒绝后没有执行" } },
  { run: samples.resume, turns: 2, sample: true, needs: ["stopped", "crashed"], items: { resume: "停止或报错后能否续接" } },
  { run: samples.tools, turns: 1, sample: true, needs: ["stopped"], items: { tools: "工具清单变了能否续接" } },
  { run: samples.approval, turns: 1, sample: true, items: { approval: "不经过 Alex，权限询问能挂多久" } },
  { run: samples.steer, turns: 0, sample: true, only: "codex", items: { steer: "插话被拒返回什么" } },
  { run: samples.missing, turns: 1, sample: true, items: { missing: "会话打不开时报什么错" } },
  { run: samples.usage, turns: 0, sample: true, items: { usage: "用量报文长什么样" } },
];
// 只留结构和报错原文，去掉本机路径、会话编号和邮箱。
function scrub(lines, home) {
  const ids = [];
  return lines.map(line => JSON.stringify(line).replaceAll(home, "/live").replaceAll(process.env.HOME, "/home/me")
    .replace(/[0-9a-f]{8}-[0-9a-f-]{27}/g, id => "id-" + ((ids.includes(id) ? ids : (ids.push(id), ids)).indexOf(id) + 1))
    .replace(/[\w.+-]+@[\w-]+\.[\w.]+/g, "me@example.com") + "\n").join("");
}

async function exam(cli, options, done) {
  const t = live = Object.assign(await open({ ...options, cli, cap }), { hold: options.hold });
  t.cwd = t.work; // 说明在哪个目录干活。不说的话，每条对话各在自己的空目录里，看不到 notes.md
  const seen = {};
  let dead;
  try {
    await t.start().catch(e => (dead = `Alex 没起来：${e.message}。日志最后写着：${t.tail()}`));
    for (const { run, turns, items, sample, only, needs = [] } of plan) {
      if (sample) await t.stop();
      const left = cap - t.used(), had = t.over(), out = {};
      let state = "没跑", why;
      if (only && only !== cli) [state, why] = ["不适用", "一轮一个进程，这种用法没有插话的口子"];
      else if (cap < 0) why = "手动停了";
      else if (dead) [state, why] = [sample ? "没跑" : "没过", dead];
      else if (needs.some(key => !seen[key])) why = "前面的场景没跑完，没有会话可以接";
      else if (turns > left) why = `要 ${turns} 轮，只剩 ${left} 轮`;
      else {
        try {
          const got = await run(t, seen, out);
          if (sample) {
            const [id] = Object.keys(items), detail = got.detail.replace(/\s+/g, " "); // 一项占一行
            writeFileSync(join(options.dir, `${cli}-${id}.ndjson`), scrub(got.lines, t.home));
            out[id] = options.standin
              ? { state: "没拿到", detail: (got.ok ? "替身走通了：" : "替身也没走通：") + detail }
              : { state: got.ok ? "拿到" : "没拿到", detail };
          }
        } catch (e) { [state, why] = [sample ? "没拿到" : "没跑", "中途断了：" + e.message]; }
        const cut = cap < 0 ? "手动停了" : t.over() && !had && "到轮数上限，中途停了";
        if (cut) {
          [state, why] = ["没跑", cut];
          for (const id in out) if (out[id].state !== "通过") delete out[id];
        }
      }
      for (const [id, title] of Object.entries(items)) done({ cli, id, title, sample: !!sample, state, detail: why, ...out[id] });
    }
  } finally {
    await t.close();
  }
}

const wide = text => [...text].reduce((n, c) => n + (c > "\u2e7f" ? 2 : 1), 0);
const pad = (text, n) => text + " ".repeat(Math.max(1, n - wide(text)));
const label = s => s.version + "-" + s.commit.replace(/^(\w{8})\w*/, "$1");
function show(now, all) {
  const last = all.filter(s => s.standin === now.standin && s.at < now.at).at(-1);
  console.log(`\n${label(now)}，${now.standin ? "替身，只证明流程走得通" : "真实命令行"}，用了 ${now.used} 轮，上限 ${now.cap}`);
  console.log(last ? `和上一次比：${label(last)}，${last.at.slice(0, 16).replace("T", " ")}\n` : "这是第一次，没有可比的\n");
  const clis = Object.keys(names).filter(cli => now.items.some(i => i.cli === cli));
  console.log(pad("", 36) + clis.map(cli => pad(names[cli], 20)).join(""));
  const find = (score, cli, id) => score?.items.find(i => i.cli === cli && i.id === id)?.state;
  for (const [id, title] of new Map(now.items.map(i => [i.id, i.title]))) {
    console.log(pad(title, 36) + clis.map(cli => {
      const before = find(last, cli, id), state = find(now, cli, id) ?? "";
      return pad(before && before !== state ? `${before} → ${state}` : state, 20);
    }).join(""));
  }
  console.log();
  for (const i of now.items) if (i.detail) console.log(`${names[i.cli]} ${i.title}：${i.state}。${i.detail}`);
}
const history = () => (existsSync(store) ? readdirSync(store) : []).map(name => join(store, name, "result.json")).filter(existsSync)
  .map(file => JSON.parse(readFileSync(file, "utf8"))).sort((a, b) => (a.at < b.at ? -1 : 1));

const args = process.argv.slice(2).map(arg => arg.toLowerCase());
const ids = whole.flatMap(step => Object.keys(step.items));
const unknown = args.filter(arg => !["last", "--stand-in", ...Object.keys(names), ...ids].includes(arg));
if (unknown.length) {
  console.log(`不认识 ${unknown.join(" ")}，什么都没有启动。能写的只有 codex、claude、--stand-in、last，和要单跑的 ${ids.join("、")}，用法见 tests/live/README.md`);
  process.exit(2);
}
const plan = args.some(arg => ids.includes(arg)) ? whole.filter(step => Object.keys(step.items).some(id => args.includes(id))) : whole;
const cost = plan.reduce((sum, step) => sum + step.turns, 0);
if (args.includes("last")) {
  const all = history(), now = all.filter(s => !s.standin).at(-1) ?? all.at(-1);
  if (!now) console.log("还没有成绩");
  else show(now, all);
  process.exit(0);
}
const standin = args.includes("--stand-in");
const hold = standin ? 1 : Number(process.env.LIVE_HOLD || 120);
if (!(hold > 0 && hold <= 86400)) {
  console.log(`LIVE_HOLD=${process.env.LIVE_HOLD} 用不了，什么都没有启动。写秒数，不带单位，最多 86400，比如 LIVE_HOLD=120`);
  process.exit(2);
}
const picked = Object.keys(names).filter(cli => args.includes(cli));
const clis = picked.length ? picked : Object.keys(names);
let cap = standin ? 99 : Number(process.env.LIVE_TURNS);
if (!standin && (process.env.ALEX_LIVE_CLI !== "1" || !(cap > 0))) {
  console.log(`没有启动任何命令行。跑一遍会花你本人的订阅额度：
${clis.map(cli => `  ${names[cli]} 最多 ${cost} 轮`).join("\n")}
确认要花，就写明开关和两家合计的轮数上限：
  ALEX_LIVE_CLI=1 LIVE_TURNS=${cost * clis.length} node tests/live/run.mjs
先用替身走一遍，不花额度：
  node tests/live/run.mjs --stand-in`);
  process.exit(2);
}

const scratch = realpathSync(mkdtempSync(join(tmpdir(), "alex-live-run-")));
process.on("exit", () => rmSync(scratch, { recursive: true, force: true }));
let live;
// 手动停：后面的不再开始，正在跑的随实例一起收掉，已有的成绩照样存。
for (const signal of ["SIGINT", "SIGTERM"]) process.on(signal, () => { cap = -1; live?.close(); });
let binary = process.env.UX_BIN && resolve(process.env.UX_BIN);
if (!binary) {
  execFileSync("bash", ["tests/ux/build.sh", join(scratch, "build")], { cwd: root, stdio: ["ignore", "ignore", "inherit"] });
  binary = join(scratch, "build/bin/alex");
}
const [, version, commit] = execFileSync(binary, ["version"], { encoding: "utf8" }).match(/^alex (\S+) .*commit=(\w+(?:-dirty)?)/);
const at = new Date().toISOString();
const score = { version, commit, at, standin, cap, used: 0, items: [] };
const dir = join(store, `${label(score)}-${at.replace(/\D/g, "").slice(0, 14)}${standin ? "-stand-in" : ""}`);
const records = join(dir, "raw"), ledger = join(scratch, "turns");
for (const each of [records, ledger]) mkdirSync(each, { recursive: true });
const save = () => {
  score.used = readdirSync(ledger).filter(name => name !== "over").length;
  writeFileSync(join(dir, "result.json"), JSON.stringify(score, null, 1));
};
for (const cli of clis) {
  const real = standin ? "" : process.env.PATH.split(":").map(p => join(p, cli)).find(p => existsSync(p) && statSync(p).isFile());
  const skip = cap < 0 ? "手动停了" : !standin && !real && "这台设备没有安装";
  if (skip) {
    for (const { items, sample } of plan) for (const [id, title] of Object.entries(items)) score.items.push({ cli, id, title, sample: !!sample, state: "没跑", detail: skip });
    continue;
  }
  console.log(`${names[cli]} 开始`);
  await exam(cli, {
    binary, ledger, records, dir, standin,
    target: standin ? `'${process.execPath}' '${here}/standin.mjs' ${cli}` : `'${real}'`,
    login: standin ? "" : process.env.HOME, hold,
  }, item => {
    console.log(`  ${item.title}：${item.state}`);
    score.items.push(item);
    save();
  });
}
save();
show(score, history());
console.log(`\n成绩和报文在 ${dir}`);
process.exit(cap < 0 ? 130 : score.items.every(i => i.sample || i.state === "通过") ? 0 : 1);
