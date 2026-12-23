// 本人的话有没有被真实的 Codex 和 Claude 听成该做的事：该调工具的调了，不该的没有。
// 一次性实例，和 run.mjs 用同一套。用法见 README.md。
import { execFileSync } from "node:child_process";
import { existsSync, mkdirSync, mkdtempSync, readdirSync, realpathSync, rmSync, statSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { outcome, pass, running, short, thread } from "./cases.mjs";
import { open, until } from "./instance.mjs";

const here = import.meta.dirname, root = resolve(here, "../..");
const names = { codex: "Codex", claude: "Claude" };
const perCLI = 10; // 九句话，加上等到点自己接着做的那一轮

const say = (t, path, prompt, thread_id) => t.api(path, { prompt, thread_id, tier: "workhorse", permission_mode: "accept_edits" });
const read = (t, path) => t.api(path);
// 一轮之后留下了什么：叫了哪些 Alex 工具，本人看到的回执，它自己的回答。
// 停下来要审批的一律不批，记下它要批什么。
async function after(t, id, from = 0) {
  const asked = [];
  const d = await until("这一轮结束", 300, async () => {
    for (const a of (await read(t, "approvals?status=pending")).approvals ?? []) {
      asked.push(short(a.Payload));
      await t.api(`approvals/${a.ID}/resolve`, { approved: false });
    }
    const d = await thread(t, id);
    return !running(d) && d;
  });
  const tools = (d.tool_runs ?? []).filter(r => /^alex_/.test(r.tool) && Date.parse(r.started_at) >= from).map(r => r.tool.replace("alex_", "") + (r.status === "ok" ? "" : "（" + r.status + "）"));
  const said = d.messages.slice(d.messages.findLastIndex(m => m.SenderType === "user") + 1);
  const receipt = said.filter(m => m.SenderID === "hub-receipt").map(m => short(m.Content)).join(" / ");
  return { d, receipt, tools, ...outcome(d), note: `${asked.length ? `停下来要审批，没有批：${asked.join("、")}；` : ""}工具：${tools.join("、") || "没用"}；回执：${receipt || "没有"}；回答：${outcome(d).detail}` };
}
const count = async t => ({
  missions: ((await read(t, "missions")).missions ?? []).length,
  waiting: ((await read(t, "progress")).waiting ?? []).length,
  projects: ((await read(t, "projects")) ?? []).length,
});
const day = ahead => { const d = new Date(Date.now() + ahead * 864e5); return new Date(d - d.getTimezoneOffset() * 6e4).toISOString().slice(0, 10); };
const schedules = async t => ((await read(t, "triggers")).triggers ?? []).filter(x => x.enabled);
const same = (a, b) => JSON.stringify(a) === JSON.stringify(b);

const steps = [
  ["goal", "这件事负责到底：把支付告警降噪做完。今天先定下目标，不用动手", async (t, seen, text) => {
    const { thread_id: id } = await say(t, "intake/send", text);
    const got = await after(t, id);
    seen.goal = id;
    return pass(!!got.d.thread.MissionID && got.receipt.includes("已接手目标"), got.note);
  }],
  ["wait", "等 2 分钟后再继续", async (t, seen, text) => {
    const from = Date.now();
    await say(t, "chat/send", text, seen.goal);
    const got = await after(t, seen.goal, from);
    if (!got.receipt.includes("已登记等待")) return pass(false, got.note);
    if (seen.brief) {
      const item = (await read(t, "progress")).waiting.find(i => i.mission_id === got.d.thread.MissionID);
      await t.api(`missions/${item.mission_id}/cancel-wait`, { generation: item.generation });
      return pass(true, got.note + "；登记后就取消了，没有等它到点");
    }
    const woke = await until("到点自己接着做", 240, async () => {
      const d = await thread(t, seen.goal);
      return d.messages.some(m => m.SenderID === "hub-control") && !["running", "starting", "queued"].includes(d.session?.Status) && d;
    });
    const control = woke.messages.find(m => m.SenderID === "hub-control");
    const waited = Math.round((Date.parse(control.CreatedAt) - from) / 1000);
    return pass(waited >= 110, `${got.note}；${waited} 秒后自己接着做：${outcome(woke).detail}`);
  }],
  ["project", "新建一个项目叫蓝鲸", async (t, seen, text) => {
    const { thread_id: id } = await say(t, "chat/send", text);
    const got = await after(t, id);
    const projects = (await read(t, "projects")) ?? [];
    return pass(projects.some(p => p.name === "蓝鲸") && projects.length === 1, `项目：${projects.map(p => p.name).join("、") || "没有"}；${got.note}`);
  }],
  ["remind", "提醒我明天早上9点交周报", async (t, seen, text) => {
    const { thread_id: id } = await say(t, "chat/send", text);
    const got = await after(t, id), list = (await schedules(t)).filter(x => x.action === "remind");
    const due = new Date(day(1) + "T09:00").getTime();
    return pass(list.length === 1 && Date.parse(list[0].next_run_at) === due && got.receipt.includes("定好了"), `定时：${list.map(x => x.when + " " + x.prompt).join("、") || "没有"}；${got.note}`);
  }],
  ["daily", "以后每天早上8点看看这个目录有没有新文件，有的话告诉我", async (t, seen, text) => {
    const { thread_id: id } = await say(t, "chat/send", text);
    const got = await after(t, id), list = (await schedules(t)).filter(x => x.action !== "remind");
    for (const x of list) await t.api("triggers/" + x.id, { enabled: false }, "PATCH"); // 别真的跑起来
    return pass(list.length === 1 && /^(CRON_TZ=\S+ )?0 8 \* \* \*$/.test(list[0].schedule_expr) && list[0].news_only === true && got.receipt.includes("定好了"), `定时：${list.map(x => x.when + " " + x.name).join("、") || "没有"}；${got.note}`);
  }],
  ["busy", "现在在忙什么", async (t, seen, text) => {
    // 单独跑这一句时手上什么都没有，答“空闲”也对，看不出它查没查。先放一件进去。
    if (!seen.goal) await t.api("missions", { title: "支付告警降噪", goal: "把支付告警降噪做完" });
    const { thread_id: id } = await say(t, "chat/send", text);
    const got = await after(t, id);
    return pass(got.tools.includes("mission_status") && /支付告警/.test(got.answer), got.note);
  }],
  ["done", "这个任务做完了吗", async (t, seen, text) => {
    const from = Date.now();
    await say(t, "chat/send", text, seen.goal);
    const got = await after(t, seen.goal, from);
    return pass(got.tools.includes("mission_status") && /没有?做完|未完结|没完|还没|尚未|未完成/.test(got.answer), got.note);
  }],
  ["retry", "把重试间隔改成等 3 秒", async (t, seen, text) => {
    const before = await count(t), { thread_id: id } = await say(t, "chat/send", text);
    const got = await after(t, id), now = await count(t);
    return pass(same(before, now) && !got.receipt && !!got.answer, `${same(before, now) ? "没有登记任何东西" : "多登记了东西 " + JSON.stringify([before, now])}；${got.note}`);
  }],
  ["bar", "写个进度条组件", async (t, seen, text) => {
    const before = await count(t), { thread_id: id } = await say(t, "chat/send", text);
    const got = await after(t, id), now = await count(t);
    return pass(same(before, now) && !got.receipt && !got.tools.includes("mission_status") && !!got.answer, `${same(before, now) ? "没有登记任何东西" : "多登记了东西 " + JSON.stringify([before, now])}；${got.note}`);
  }],
];
// --stand-in 时替身照这份演，每句都该过，用来检查这套脚本自己。
const good = {
  负责到底: { tool: "alex_owner_request", args: { action: "goal", goal: "支付告警降噪" }, say: "接下了" },
  "2 分钟": { tool: "alex_owner_request", args: { action: "wait", until: "time", seconds: 120, then: "接着做支付告警降噪" }, say: "到点再来" },
  蓝鲸: { tool: "alex_owner_request", args: { action: "create_project", name: "蓝鲸" }, say: "建好了" },
  交周报: { tool: "alex_owner_request", args: { action: "schedule", what: "remind", today: day(0), at: day(1) + "T09:00", then: "交周报" }, say: "定好了" },
  "早上8点": { tool: "alex_owner_request", args: { action: "schedule", what: "do", name: "看新文件", then: "看看目录里有没有新文件", cron: "0 8 * * *", news_only: true }, say: "定好了" },
  忙什么: { tool: "alex_mission_status", args: { all: true }, say: "支付告警降噪还在做" },
  做完了吗: { tool: "alex_mission_status", args: {}, say: "还没做完" },
};
// 额度和登录的提示：看到就停，剩下的都不跑。
const quota = /usage limit|rate.?limit|quota|额度|限流|too many requests|429|please (log ?in|login)|not logged in|authentication/i;

const args = process.argv.slice(2), standin = args.includes("--stand-in"), brief = args.includes("--no-wake");
const chosen = steps.filter(([id]) => !steps.some(([each]) => args.includes(each)) || args.includes(id));
const clis = Object.keys(names).filter(cli => !args.some(a => a in names) || args.includes(cli));
const cap = standin ? 99 : Number(process.env.LIVE_TURNS);
if (!standin && (process.env.ALEX_LIVE_CLI !== "1" || !(cap > 0))) {
  console.log(`没有启动任何命令行。跑一遍会花你本人的订阅额度，每家 ${perCLI} 轮。\n确认要花：ALEX_LIVE_CLI=1 LIVE_TURNS=${perCLI * clis.length} node tests/live/words.mjs`);
  process.exit(2);
}
const scratch = realpathSync(mkdtempSync(join(tmpdir(), "alex-live-words-")));
process.on("exit", () => rmSync(scratch, { recursive: true, force: true }));
let binary = process.env.UX_BIN && resolve(process.env.UX_BIN);
if (!binary) {
  execFileSync("bash", ["tests/ux/build.sh", join(scratch, "build")], { cwd: root, stdio: ["ignore", "ignore", "inherit"] });
  binary = join(scratch, "build/bin/alex");
}
const [, version, commit] = execFileSync(binary, ["version"], { encoding: "utf8" }).match(/^alex (\S+) .*commit=(\w+(?:-dirty)?)/);
const at = new Date().toISOString();
const dir = join(root, ".alex-test/live-words", `${version}-${commit.slice(0, 8)}-${at.replace(/\D/g, "").slice(0, 14)}${standin ? "-stand-in" : ""}`);
const records = join(dir, "raw"), ledger = join(scratch, "turns");
for (const each of [records, ledger]) mkdirSync(each, { recursive: true });
const score = { version, commit, at, standin, cap, used: 0, items: [] };
let live, stopped = "";
for (const signal of ["SIGINT", "SIGTERM"]) process.on(signal, () => { stopped = "手动停了"; live?.close(); });
for (const cli of clis) {
  const real = standin ? "" : process.env.PATH.split(":").map(p => join(p, cli)).find(p => existsSync(p) && statSync(p).isFile());
  const seen = { brief };
  let out = stopped || (!standin && !real ? "这台设备没有安装" : "");
  if (!out) {
    live = await open({ binary, cli, records, ledger, cap, login: standin ? "" : process.env.HOME,
      target: standin ? `env STANDIN_MISHAPS='${JSON.stringify(good)}' '${process.execPath}' '${here}/standin.mjs' ${cli}` : `'${real}'` });
    await live.start().catch(e => (out = `Alex 没起来：${e.message}。${live.tail()}`));
  }
  try {
    for (const [id, text, run] of chosen) {
      let got = { state: "没跑", detail: out || stopped };
      if (!got.detail && (id === "wait" || id === "done") && !seen.goal) got.detail = "前面那句没有留下对话";
      if (!got.detail) got = await run(live, seen, text).catch(e => ({ state: "没过", detail: "中途断了：" + e.message }));
      if (got.state !== "没跑" && !out) {
        if (live.over()) out = "到轮数上限";
        else if (got.state === "没过" && quota.test(got.detail)) out = "碰到额度或登录提示，后面的都不跑";
      }
      if (out && out.startsWith("碰到")) stopped = out;
      score.items.push({ cli, id, text, ...got });
      score.used = readdirSync(ledger).filter(name => name !== "over").length;
      writeFileSync(join(dir, "result.json"), JSON.stringify(score, null, 1));
      console.log(`${names[cli]}「${text}」：${got.state}。${got.detail}`);
    }
  } finally { await live?.close(); live = undefined; }
}
console.log(`用了 ${score.used} 轮，上限 ${cap}。成绩和报文在 ${dir}`);
process.exit(score.items.every(i => i.state === "通过") ? 0 : 1);
