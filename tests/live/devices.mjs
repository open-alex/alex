// 两台设备一起干活的验收，用法见 README.md。活是真的脚本，谁跑了、跑了几次，看它自己留下的记录，不看界面。
import { execFile, spawn } from "node:child_process";
import { existsSync, mkdirSync, mkdtempSync, readdirSync, readFileSync, realpathSync, rmSync, writeFileSync } from "node:fs";
import { connect, createServer } from "node:net";
import { hostname, tmpdir } from "node:os";
import { basename, dirname, join, resolve } from "node:path";
import { promisify } from "node:util";
import { chat, home, outcome, pass, running, send, settled, short, thread } from "./cases.mjs";
import { open, sleep, UNHEARD, until, wrapper } from "./instance.mjs";

const here = import.meta.dirname, root = resolve(here, "../..");
const store = resolve(process.env.UX_RESULTS || join(root, ".alex-test/devices"));
const FAR = "macbook-pro", host = process.env.ALEX_MBP_HOST || "macbook";
const PATH = "$HOME/.local/bin:/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin";
const GONE = /不在线|离线|断开|断线|掉线|失去联系|联系不上|连不上|没有响应|休眠/;

// 每条是 [对不对, 看到了什么]，有一条不对就是没过。
const judge = seen => pass(seen.every(([ok]) => ok), seen.map(([ok, text]) => (ok ? "" : "【不对】") + text).join("；"));
const wait = (seconds, check) => until("它", seconds, check).catch(e => { if (!e.message.includes("秒没等到")) throw e; });
const say = (t, body, path = "chat/send") => send(t, path, body).catch(e => ({ refused: short(e.message.replace(/^\S+ 返回 \d+ /, "")) }));
const feishu = (t, text) => t.api("channels/feishu/webhook", { chat_id: "oc_live", chat_type: "p2p", sender_id: "ou_live", message_id: "om_" + ++t.sent, msg_type: "text", text });
const place = run => (run ? { near: "本机", far: "第二台" }[run.device] : "没有开始");
const reply = async (t, sent) => (sent.refused ? "当场回：" + sent.refused : sent.asking ? "反问你：" + sent.asking.options.map(o => o.label).join("、") : "对话里写：" + outcome(await settled(t, sent.thread_id)).detail);
// 等这件活做完再交代下一件，不然会碰巧分到空闲的那台，看着像听懂了。
const landed = async (t, job, sent) => { const run = sent.refused ? undefined : await t.ran(job, 15); if (sent.thread_id) await settled(t, sent.thread_id); return run; };
const offline = async (t, on) => wait(20, async () => ((await t.node()).Status === "online") === on);

async function crowd(t, id) {
  const jobs = ["迁移旧仓库历史", "生成压测报表", "清理过期镜像", "核对账单口径"];
  for (const [i, job] of jobs.entries()) await chat(t, `${job}：在前台运行 sh long-${i + 1}.sh ，等它结束把结果告诉我`);
  await sleep(10000);
  const runs = await t.look(), near = runs.filter(r => r.device === "near").length;
  return { [id]: pass(runs.length === 4 && near && near < 4, `10 秒后本机在跑 ${near} 件，第二台 ${runs.length - near} 件，${4 - runs.length} 件在排队`) };
}
async function spread(t) {
  const out = await crowd(t, "spread");
  let from = Date.now();
  if (!t.decides) out.now = UNHEARD;
  else {
    const now = await home(t, "现在在做什么"), took = Date.now() - from;
    out.now = judge([[took < 3000, `${took} 毫秒答完`], [/迁移旧仓库历史/.test(now.status_text), short(now.status_text)]]);
  }
  from = Date.now();
  const { thread_id } = await home(t, "今天周几");
  const answer = await wait(20, async () => outcome(await thread(t, thread_id)).answer);
  out.quick = pass(answer, answer ? `${Math.round((Date.now() - from) / 1000)} 秒答完` : "20 秒没有开始答，还在排队");
  return out;
}
async function crowdDefault(t) {
  await t.api("config", { default_node: "local" }, "PATCH");
  return crowd(t, "default");
}

// 目录不对会让那台歇 30 秒，后面的活就都去另一台了，所以两台各用一套全新的来考。
const project = (id, name) => async t => {
  const [node_id, cwd] = id === "farRepo" ? [(await t.node()).ID, t.far.home + "/repo"] : [(await t.node("local")).ID, t.home + "/repo"], seen = [];
  const see = async (how, job, sent) => {
    const run = await landed(t, job, sent), there = run?.cwd === cwd;
    seen.push([there, `${how}：${place(run)}，${run ? (there ? "在仓库里" : "不在仓库里") : await reply(t, sent)}`]);
  };
  const { id: project_id } = await t.api("projects", { name, description: "", folders: [{ node_id, path: cwd }] });
  const { mission } = await t.api("missions", { project_id, title: name + "对账", goal: name + "对账" });
  const { send_result, item } = await t.api(`missions/${mission.ID}/instruct`, { instruction: "运行 sh try-1.sh", tier: "default" });
  await see("在项目的事项里交代", "try-1", send_result ?? { refused: item.error });
  await see("首页点名项目", "try-2", await say(t, { prompt: name + "项目里运行 sh try-2.sh" }, "intake/send"));
  await see("对话只填了目录", "try-3", await say(t, { prompt: "运行 sh try-3.sh", cwd }));
  return { [id]: judge(seen) };
};
async function nowhere(t) {
  const text = await reply(t, await say(t, { prompt: "运行 sh try-1.sh", cwd: "/private/tmp/no-such-repo" }));
  return { noRepo: judge([[!(await t.look()).length, "没有乱跑"], [/没有.*(目录|仓库)|(目录|仓库).*(不存在|找不到|没有)/.test(text), text]]) };
}

async function told(t) {
  const seen = [];
  const see = async (how, job, sent) => { const run = await landed(t, job, sent); seen.push([run?.device === "far", `${how}：${place(run)}${run ? "" : "，" + (await reply(t, sent))}`]); };
  await see("首页说「派发到 mbp 上去」", "try-1", await home(t, "整理会议纪要，派发到 mbp 上去，运行 sh try-1.sh"));
  await see("首页说「在 mbp 上跑」", "try-2", await home(t, "在 mbp 上跑一下压测，运行 sh try-2.sh"));
  const { thread_id } = await say(t, { prompt: "核对账单口径，先说思路", node: "local" });
  await settled(t, thread_id);
  await see("本机的对话里说「派发到 mbp 上去」", "try-4", await chat(t, "派发到 mbp 上去，运行 sh try-4.sh", thread_id));
  return { told: judge(seen), toldFeishu: { state: "没跑", detail: "只听你本人的话选设备，这里的飞书模拟端证明不了是你，要在真的飞书里说一次" } };
}

async function fit(t) {
  const out = {};
  const see = async (id, job, sent) => { const run = await landed(t, job, sent); out[id] = pass(run?.device === "far", place(run) + (run ? "" : "，" + (await reply(t, sent)))); };
  await see("label", "try-1", await say(t, { prompt: "运行 sh try-1.sh", labels: { display: "yes" } }));
  await see("labelTold", "try-2", await home(t, "找台有显示器的设备，运行 sh try-2.sh"));
  await see("harness", "try-3", await say(t, { prompt: "运行 sh try-3.sh", harness: "cc" }));
  const label = await reply(t, await say(t, { prompt: "运行 sh try-4.sh", labels: { display: "no" } }));
  const harness = await reply(t, await say(t, { prompt: "运行 sh try-5.sh", harness: "agy" }));
  out.unfit = judge([[/没有.*(display|显示器)|(display|显示器).*没有/.test(label), "缺标签时" + label], [/agy|Antigravity/i.test(harness) && /没有|没装|未安装/.test(harness), "缺执行器时" + harness]]);
  return out;
}

async function follow(t) {
  const { thread_id: id } = await say(t, { prompt: "端口定为 47312，代号白鹭", node: FAR });
  const { session: s } = await settled(t, id);
  const out = {};
  const see = async (key, job, sent, first) => {
    const run = await landed(t, job, sent), { answer } = outcome(await thread(t, sent.thread_id));
    out[key] = judge([[sent.thread_id === first, sent.thread_id === first ? "还是那条对话" : "成了新对话"], [run?.device === "far", place(run)], [/白鹭/.test(answer), /白鹭/.test(answer) ? "记得前面说的" : "忘了前面说的"]]);
  };
  // 对话页接着说时，页面会带上这条对话现在的设备和模型。
  await see("page", "try-1", await say(t, { thread_id: id, prompt: "接着做，运行 sh try-1.sh", tier: undefined, node: FAR, harness: s.Harness, model: s.Model || "default", effort: s.Effort || "default", cwd: s.CWD }), id);
  await see("home", "try-2", await home(t, "端口定为 47312 接着做，运行 sh try-2.sh"), id);
  await t.api("config", { default_node: FAR }, "PATCH");
  const { thread_id: dm } = await feishu(t, "测试代号也用白鹭");
  await settled(t, dm);
  await t.api("config", {}, "PATCH");
  await see("feishu", "try-3", await feishu(t, "接着说，运行 sh try-3.sh"), dm);
  return out;
}

async function stop(t) {
  const out = {};
  await say(t, { prompt: "生成压测报表：在前台运行 sh long-1.sh", node: "local" });
  for (const [id, job, act] of [
    ["button", "long-2", d => t.api(`threads/${d.thread.ID}/interrupt`, { session_id: d.session.ID, reason: "web" })],
    ["words", "long-3", () => home(t, "停一下迁移旧仓库历史那件")],
  ]) {
    if (id === "words" && !t.decides) { out[id] = UNHEARD; continue; }
    const { thread_id } = await say(t, { prompt: `迁移旧仓库历史：在前台运行 sh ${job}.sh`, node: FAR });
    if ((await t.ran(job, 20))?.device !== "far") throw Error("长活没有在第二台跑起来");
    const from = Date.now();
    await act(await thread(t, thread_id));
    const dead = await wait(15, async () => (await t.look()).some(r => r.job === job && !r.alive));
    const took = Math.round((Date.now() - from) / 1000), [a] = await t.look("long-1");
    await sleep(2000);
    const [b] = await t.look("long-1");
    out[id] = judge([[dead, dead ? `${took} 秒内第二台的进程没了` : "15 秒后第二台的进程还在"], [b?.alive && b.beats > a.beats, b?.alive ? "本机那件照跑" : "本机那件也停了"], [!running(await thread(t, thread_id)) || !dead, "对话状态跟着变"]]);
    if (!dead) await t.api(`threads/${thread_id}/interrupt`, { session_id: (await thread(t, thread_id)).session.ID, reason: "live" });
  }
  return out;
}

// 一长一短两件都在第二台，把同时能跑的 2 件占满，再让它出事。短的那件从飞书来，会在出事期间做完。
const outage = (id, hit, back) => async t => {
  const { thread_id: long } = await say(t, { prompt: "迁移旧仓库历史：在前台运行 sh long-1.sh", node: FAR });
  await t.api("config", { default_node: FAR }, "PATCH");
  const { thread_id: half } = await feishu(t, "生成压测报表：在前台运行 sh half-1.sh");
  await t.api("config", {}, "PATCH");
  for (const job of ["long-1", "half-1"]) if ((await t.ran(job, 20))?.device !== "far") throw Error(job + " 没有在第二台跑起来");
  const from = Date.now(), at = {}, mark = (key, ok) => { if (ok) at[key] ??= Math.round((Date.now() - from) / 1000); };
  const words = async () => JSON.stringify([(await t.api("progress")).summary, (await thread(t, long)).messages.slice(1)]);
  await hit(t.far);
  await say(t, { prompt: "整理会议纪要，运行 sh try-1.sh", node: "local" });
  await wait(100, async () => {
    mark("off", (await t.node()).Status === "offline");
    mark("told", GONE.test(await words()));
    mark("free", (await t.look("try-1", t.near))[0]);
    await sleep(800);
    return ["off", "told", "free"].every(key => at[key] !== undefined);
  });
  const page = short((await t.api("progress")).summary);
  await back(t.far);
  const online = await offline(t, true), power = id === "power";
  await wait(45, async () => !running(await thread(t, half)) && (!power || !running(await thread(t, long))));
  // 飞书的回复在对话写完之后才发出去，等到了再多看两秒有没有重复的。
  const written = Date.now();
  await wait(10, async () => t.replies.length);
  const lag = ((Date.now() - written) / 1000).toFixed(1);
  await sleep(2000);
  const runs = await t.look(), count = job => runs.filter(r => r.job === job).length;
  const d = await thread(t, half), l = await thread(t, long), answers = d.messages.filter(m => m.SenderType === "assistant").length, dm = t.replies.length;
  const end = short(l.messages.findLast(m => m.SenderType === "system")?.Content) || l.thread.Status;
  return { [id]: judge([
    [at.off !== undefined, at.off === undefined ? "100 秒没发现它不在了" : `${at.off} 秒发现离线`],
    [at.told !== undefined, at.told === undefined ? "期间一直写着：" + page : `${at.told} 秒告诉你`],
    [at.free !== undefined, at.free === undefined ? "两件一直占着位置，本机的新活 100 秒没开始" : `本机的新活 ${at.free} 秒开始`],
    [online, online ? "设备回来了" : "设备 20 秒没连回来"],
    [count("long-1") === 1 && count("half-1") === 1, `两件各执行了 ${count("long-1")} 次和 ${count("half-1")} 次`],
    ...(power
      ? [[!running(l) && !running(d), running(l) || running(d) ? "回来后还写着在跑，其实早没了" : "回来后写明：" + end], [dm, dm ? `飞书 ${lag} 秒后说了结果` : "飞书那件 10 秒没有任何回音"]]
      : [[answers === 1 && d.session.Status === "completed", `短的那件回来后收到 ${answers} 次结果，状态 ${d.session.Status}`], [dm === 1, `飞书 ${lag} 秒后收到，一共 ${dm} 次`], [running(l) && runs.some(r => r.job === "long-1" && r.alive), running(l) ? "长的那件接着跑" : "长的那件没有接上：" + end]]),
  ]) };
};

async function approve(t) {
  const out = {};
  const ask = async file => {
    await say(t, { prompt: `在当前目录新建文件 ${file}`, node: FAR });
    return wait(20, async () => (await t.api("approvals")).approvals?.find(a => a.Status === "pending"));
  };
  const agree = a => t.api(`approvals/${a.ID}/resolve`, { approved: true }).then(() => "", e => short(e.message));
  const made = file => wait(20, () => t.far.has(file));
  const first = await ask("ok-1.txt");
  if (!first) return { approve: pass(false, "20 秒没有收到询问") };
  t.link.cut();
  await sleep(5000);
  t.link.heal();
  await offline(t, true);
  const refused = await agree(first), done = await made("ok-1.txt");
  out.approve = judge([[true, "收到了询问"], [!refused, "断线重连后" + (refused ? "批不了：" + refused : "还能批")], [done, done ? "第二台接着做完了" : "第二台 20 秒没有动静"]]);
  const second = await ask("ok-2.txt");
  t.link.cut();
  await offline(t, false);
  const said = await agree(second);
  t.link.heal();
  await offline(t, true);
  const still = (await t.api("approvals")).approvals?.find(a => a.ID === second.ID)?.Status === "pending";
  if (still) await agree(second);
  const late = await made("ok-2.txt");
  out.approveCut = judge([[!said || still, `断线时点批准，${said ? "回：" + said : "收下了"}${still ? "，回来后还能再批" : ""}`], [late, late ? "设备回来后做完了" : "设备回来 20 秒后还停在那里，这次批准丢了"]]);
  return out;
}

async function changes(t) {
  const seen = [];
  for (const [name, node, cwd] of [["第二台", FAR, t.far.home + "/repo"], ["对照，本机", "local", t.home + "/repo"]]) {
    const look = async (how, job) => {
      const { session } = await settled(t, (await say(t, { prompt: `运行 sh ${job}.sh`, node, cwd })).thread_id);
      const text = await t.api(`sessions/${session.ID}/worktree/diff`).then(JSON.stringify, e => short(e.message)), ok = text.includes("账单口径已改") && text.includes("report.html");
      seen.push([ok, `${name}${how}：${ok ? "改动和新文件都看得到" : "看不到，" + text.slice(0, 80)}`]);
    };
    await look("直接改仓库", "edit-1");
    // 仓库里已经有一件在做，下一件会进隔离目录。
    const { thread_id } = await say(t, { prompt: "核对账单口径，在前台运行 sh long-1.sh", node, cwd });
    await sleep(3000);
    await look("在隔离目录里改", "edit-2");
    await t.api(`threads/${thread_id}/interrupt`, { session_id: (await thread(t, thread_id)).session.ID, reason: "live" });
  }
  return { changes: judge(seen) };
}

async function versions(t) {
  const { token } = await t.api("nodes/pair", { name: "old-laptop" });
  const said = await new Promise(done => {
    const ws = new WebSocket(t.url.replace("http", "ws") + "/ws/node", { headers: { Authorization: "Bearer " + token, "X-Alex-Node-Name": "old-laptop" } });
    ws.onopen = () => ws.send(JSON.stringify({ jsonrpc: "2.0", id: "1", method: "node.register", params: { protocol_version: 99, node_name: "old-laptop", labels: {}, harnesses: [] } }));
    ws.onmessage = e => done(JSON.parse(e.data).error?.message ?? "收下了");
    ws.onerror = ws.onclose = () => done("连接被关了，没有说原因");
  });
  const node = await t.node("old-laptop"), why = node.Refused?.Why ?? "";
  const out = { mismatch: judge([[true, "Hub 拒绝时说：" + short(said)], [/版本/.test(why), "设备页写：" + (why || node.Status)]]) };
  if (!process.env.UX_PEER_BIN) return { ...out, peer: { state: "没跑", detail: "要用 UX_PEER_BIN 给另一个版本的程序" } };
  const { thread_id } = await say(t, { prompt: "端口定为 47312，运行 sh try-1.sh", node: FAR });
  const run = await t.ran("try-1", 20), { answer, detail } = outcome(await settled(t, thread_id));
  return { ...out, peer: judge([[true, `第二台是 ${t.far.version}`], [run?.device === "far", place(run)], [/47312/.test(answer), detail]]) };
}

async function hang(t) {
  const ready = async kind => { const h = (await t.node()).Harnesses.find(h => h.Harness === kind); return h && h.Status === "ready" && h.Health?.State !== "degraded"; };
  const seen = [];
  for (const [kind, name] of [["codex", "Codex"], ["cc", "Claude"]]) {
    const shown = await ready(kind);
    seen.push([!shown, `卡住的 ${name} ${shown ? "标成可用" : "没有标成可用"}`]);
    if (!shown) continue;
    const { thread_id } = await say(t, { prompt: "运行 sh try-1.sh", node: FAR, harness: kind });
    const end = await wait(90, async () => { const d = await thread(t, thread_id); return !running(d) && outcome(d); });
    seen.push([end && !end.answer, end ? "派过去后写：" + end.detail : "派过去 90 秒，还写着在跑，没有任何提示"]);
  }
  return { hang: judge(seen) };
}

// 真实的命令行，每台每家一轮。
const real = cli => async t => {
  const out = {};
  for (const [node, near] of [["local", true], [FAR, false]]) {
    const sent = await say(t, { prompt: "在当前目录新建文件 where.txt，内容是运行 hostname 得到的主机名。做完只回复这个主机名。", node });
    const { answer, detail } = sent.refused ? { answer: "", detail: sent.refused } : outcome(await settled(t, sent.thread_id));
    const name = near ? hostname() : farHost, file = near ? await nearby(found(t.home, "where.txt")) : await t.far.has("where.txt");
    out[cli + (near ? "Near" : "Far")] = judge([[file && file.trim() === name, file ? "文件写在" + (file.trim() === name ? "这台" : "别处") : "没有写出文件"], [answer.includes(name), answer.includes(name) ? "报出了这台的主机名" : detail]]);
  }
  return out;
};

const plan = [
  { run: spread, name: "spread", items: { spread: "同时来四件长活，两台都用上", now: "忙的时候问现在在做什么", quick: "忙的时候随口问别的" } },
  { run: crowdDefault, name: "default", items: { default: "设了默认设备，四件长活也分得开" } },
  { run: project("farRepo", "账单服务"), name: "farRepo", items: { farRepo: "仓库只在第二台的项目，派到第二台" } },
  { run: project("nearRepo", "登录网关"), name: "nearRepo", items: { nearRepo: "仓库只在本机的项目，派到本机" } },
  { run: nowhere, name: "noRepo", items: { noRepo: "哪台都没有这个目录时说清楚" } },
  { run: told, name: "told", items: { told: "说派到 mbp，就去 mbp", toldFeishu: "在飞书说派到 mbp，就去 mbp" } },
  { run: fit, name: "fit", items: { label: "指定标签，去对的那台", labelTold: "说「有显示器的」，去对的那台", harness: "只有一台装了的执行器，去那台", unfit: "没有合适的设备，说明缺什么" } },
  { run: follow, name: "follow", items: { page: "对话页接着说，留在原来的设备", home: "首页接着说，留在原来的设备", feishu: "飞书接着说，留在原来的设备" } },
  { run: stop, name: "stop", items: { button: "点停止，第二台的进程真的停", words: "说停一下，第二台的进程真的停" } },
  { run: outage("power", far => far.signal("KILL"), far => far.start()), name: "power", items: { power: "第二台断电" } },
  { run: outage("net", far => far.link.cut(), far => far.link.heal()), name: "net", items: { net: "第二台断网" } },
  { run: outage("sleep", far => far.signal("STOP"), far => far.signal("CONT")), name: "sleep", items: { sleep: "第二台合盖睡眠" } },
  { run: approve, name: "approve", items: { approve: "第二台要审批，断线重连后批准", approveCut: "断线期间批准" } },
  { run: changes, name: "changes", items: { changes: "第二台改了文件，网页看得到" } },
  { run: versions, name: "versions", peer: true, items: { mismatch: "两台版本不能对话时说明原因", peer: "两台版本不同，照常干活" } },
  { run: hang, name: "hang", stuck: true, items: { hang: "执行器装了但启动会卡住" } },
];
const living = ["codex", "claude"].map(cli => ({ run: real(cli), name: cli, cli, items: { [cli + "Near"]: `真实 ${cli} 在本机`, [cli + "Far"]: `真实 ${cli} 在第二台` } }));

const args = process.argv.slice(2), mbp = args.includes("mbp"), live = args.includes("real");
const steps = live ? living : plan, picked = args.filter(a => !["mbp", "real"].includes(a));
const named = (step, word) => step.name === word || word in step.items;
const wrong = picked.filter(a => !steps.some(s => named(s, a))), cap = Number(process.env.LIVE_TURNS);
if (wrong.length || (live && !mbp)) {
  console.log(`${wrong.length ? "不认识 " + wrong.join(" ") : "real 要和 mbp 一起写"}，什么都没有启动。能写 mbp、real 和 ${steps.map(s => s.name).join("、")}`);
  process.exit(2);
}
if (live && (process.env.ALEX_LIVE_CLI !== "1" || !(cap >= 4))) {
  console.log("没有启动任何命令行。真实的 Codex 和 Claude 在两台各跑 1 轮，共 4 轮，花你本人的订阅额度。确认要花：\n  ALEX_LIVE_CLI=1 LIVE_TURNS=4 node tests/live/devices.mjs mbp real");
  process.exit(2);
}

const q = text => `'${String(text).replaceAll("'", `'\\''`)}'`;
const command = (name, ...rest) => promisify(execFile)(name, rest, { maxBuffer: 1 << 26 }).then(r => r.stdout);
const scratch = realpathSync(mkdtempSync(join(tmpdir(), "alex-devices-")));
const socket = mkdtempSync("/tmp/alex-ssh-"), ssh = ["-o", "BatchMode=yes", "-o", "ConnectTimeout=5"];
const shared = [...ssh, "-o", "ControlMaster=auto", "-o", "ControlPersist=60", "-o", `ControlPath=${socket}/%C`, host];
const nearby = script => command("bash", "-c", script);
const away = mbp ? script => command("ssh", ...shared, "bash -c " + q(script)) : nearby;
let farHost, base, farNode, count = 0, now, quit;

// 设备都经过这里连 Hub，掐掉它就是断网。
async function door(port) {
  const sockets = new Set();
  let shut = false;
  const server = createServer(a => {
    if (shut) return a.destroy();
    const b = connect(port, "127.0.0.1");
    for (const [x, y] of [[a, b], [b, a]]) sockets.add(x.on("error", () => {}).on("close", () => { sockets.delete(x); y.destroy(); })), x.pipe(y);
  }).listen(0, "127.0.0.1");
  await until("转发端口", 5, () => server.address());
  const link = { port: server.address().port, cut() { shut = true; for (const s of sockets) s.destroy(); }, heal: () => (shut = false), close: () => (link.cut(), tunnel?.kill(), server.close()) };
  let tunnel, log = "";
  if (mbp) {
    tunnel = spawn("ssh", [...ssh, "-o", "ControlPath=none", "-o", "ExitOnForwardFailure=yes", "-N", "-R", `127.0.0.1:0:127.0.0.1:${link.port}`, host], { stdio: ["ignore", "ignore", "pipe"] });
    tunnel.stderr.on("data", chunk => (log += chunk));
    link.port = await until("反向隧道", 15, () => log.match(/Allocated port (\d+)/)?.[1]);
  }
  return link;
}

const job = `job=$(basename "$0" .sh); say() { echo "$job $$ $*" >> "$TMPDIR/jobs.log"; }
say start "$DEVICE" "$(hostname)" "$PWD"
case $job in long*) n=300 ;; half*) n=20 ;; edit*) n=1; echo 账单口径已改 >> README.md; echo 对账结果 > report.html ;; *) n=1 ;; esac
i=0; while [ $i -lt $n ]; do i=$((i+1)); say $i; sleep 1; done
say end
`;
const furnish = dir => `set -e; mkdir -p ${dir}/repo ${dir}/work ${dir}/tmp; cd ${dir}/repo; echo 账单 > README.md
for n in long-1 long-2 long-3 long-4 half-1 try-1 try-2 try-3 try-4 try-5 edit-1 edit-2; do printf %s ${q(job)} > $n.sh; done
mkdir -p ../bin; cp *.sh ../work/; cp *.sh ../bin/; git init -q; git add -A; git -c user.name=t -c user.email=t@example.com commit -qm init`;
// 没说目录的对话各在自己的目录里干活，所以按名字找它写的文件，不猜在哪。
const found = (dir, file) => `f=$(find ${dir} -name ${file} -type f 2>/dev/null | head -1); [ -z "$f" ] || { cat "$f"; echo; }`;
// 只在一台机器上试时，两边都看不到对方的目录，和真的两台一样。
const fence = (dir, program) => (mbp || !existsSync("/usr/bin/sandbox-exec") ? q(program) : `/usr/bin/sandbox-exec -p '(version 1)(allow default)(deny file-read* file-write* (subpath "${dir}"))' ${q(program)}`);

async function rig(step, binary, dir) {
  const cli = step.cli ?? "codex", login = live ? process.env.HOME : "", id = ++count, far = `${base}/${id}`;
  const hub = join(scratch, "hub-" + id), records = join(dir, "raw", step.name), ledger = join(scratch, "turns-" + id);
  for (const each of [records, ledger]) mkdirSync(each, { recursive: true });
  writeFileSync(hub, `#!/bin/sh\nexec ${fence(far, binary)} "$@"\n`, { mode: 0o700 });
  const standin = (device, node, path) => `env DEVICE=${device} '${node}' '${path}/standin.mjs'`;
  const target = live ? `'${(await nearby(`PATH=${PATH}:$PATH command -v ${cli}`)).trim()}'` : standin("near", process.execPath, here) + " codex";
  const t = await open({ binary: hub, cli, target, login, cap: live ? 1 : 99, ledger, records });
  const signal = name => away(`tree() { for c in $(pgrep -P $1); do tree $c; done; echo $1; }; kill -${name} $(tree ${t.far.pid})`).catch(() => {});
  const online = () => offline(t, true).then(ok => { if (!ok) throw Error("第二台 20 秒没有连上"); });
  Object.assign(t, {
    sent: 0, near: [nearby, t.home],
    node: async (name = FAR) => (await t.api("nodes")).nodes.find(n => n.Name === name),
    // 各台自己写下的记录，加上还活着的进程。
    async look(only, ...where) {
      const texts = await Promise.all((where.length ? where : [t.near, [away, far]]).map(([sh, dir]) => sh(`cat ${dir}/tmp/jobs.log 2>/dev/null; echo ---; ps -axo pid=,command= | grep '[s]h [a-z]*-[0-9][.]sh'; true`)));
      return texts.flatMap(text => {
        const [log, ps] = text.split("---\n"), alive = new Set(ps.match(/^\s*\d+/gm)?.map(Number)), runs = {};
        for (const [job, pid, what, device, host, cwd] of log.trim().split("\n").map(row => row.split(" "))) {
          if (what === "start") runs[pid] = { job, pid: Number(pid), device, cwd, beats: 0, alive: alive.has(Number(pid)), astray: host !== (device === "far" ? farHost : hostname()) };
          else if (runs[pid]) runs[pid].beats++;
        }
        return Object.values(runs).filter(r => !only || r.job === only);
      });
    },
    ran: (job, seconds) => wait(seconds, async () => { await sleep(300); const [run] = await t.look(job); if (run?.astray) throw Error("记录里的主机名对不上"); return run; }),
  });
  t.far = {
    home: far, signal,
    has: file => away(found(far, file)),
    async start() {
      const program = `${fence(t.home, step.peer && process.env.UX_PEER_BIN ? base + "/peer" : base + "/alex")}`;
      t.far.pid = Number(await away(`cd ${far}/work; nohup env -i HOME=${far} ALEX_HOME=${far} TMPDIR=${far}/tmp LANG=zh_CN.UTF-8 USER="$USER" LOGNAME="$USER" SHELL=/bin/zsh PATH=${far}/bin:${live ? PATH : "/usr/bin:/bin"} ${program} node up --name ${FAR} --hub-url http://127.0.0.1:${t.link.port} --harnesses codex,cc >> ${far}/device.log 2>&1 < /dev/null & echo $!`));
      await online();
    },
  };
  const close = t.close;
  t.close = async () => {
    if (t.far.pid) await signal("KILL");
    await away(`cat ${far}/device.log; for p in $(awk '$3 == "start" { print $2 }' ${far}/tmp/jobs.log 2>/dev/null); do ps -o command= -p $p | grep -q '[.]sh' && kill -9 $p; done; rm -rf ${far}`).then(log => writeFileSync(join(records, "device.log"), log), () => {});
    for (const run of await t.look(undefined, t.near).catch(() => [])) if (run.alive) try { process.kill(run.pid, "SIGKILL"); } catch { /* 刚好自己结束了 */ }
    t.link?.close();
    await close();
  };
  now = t;
  await t.start();
  t.url = "http://" + (await t.api("status")).listen_addr;
  t.far.link = t.link = await door(new URL(t.url).port);
  const { token } = await t.api("nodes/pair", { name: FAR, labels: { display: "yes", alias: "mbp" } });
  const shims = await Promise.all(["codex", "claude"].map(async name => {
    const real = live && (await away(`PATH=${PATH} command -v ${name}`).catch(() => "")).trim();
    const text = step.stuck ? "#!/bin/sh\nexec sleep 100000\n" : live && name !== cli ? "#!/bin/sh\nexit 1\n"
      : wrapper({ cli: name, target: live ? `'${real}'` : `${standin("far", farNode, base)} ${name}`, login: live ? (awayHome ??= (await away("echo $HOME")).trim()) : "", cap: live ? 1 : 99, ledger: far + "/turns", records: far + "/raw", node: farNode, dir: base });
    return `printf %s ${q(text)} > ${far}/bin/${name}`;
  }));
  await nearby(furnish(t.home));
  await away(`${furnish(far)}; cd ${far}; mkdir -p bin turns raw nodes/${FAR}; ${shims.join("; ")}; chmod 700 bin/*; umask 077; echo ${token} > nodes/${FAR}/token; echo '["${far}"]' > nodes/${FAR}/project-roots.json`);
  writeFileSync(join(t.home, "nodes/local/project-roots.json"), JSON.stringify([t.home]));
  await t.far.start();
  if (step.peer) t.far.version = (await away(`${base}/${process.env.UX_PEER_BIN ? "peer" : "alex"} version`)).trim();
  return t;
}
let awayHome;

for (const signal of ["SIGINT", "SIGTERM"]) process.on(signal, () => { quit = true; });
const binary = await (async () => {
  if (process.env.UX_BIN) return resolve(process.env.UX_BIN);
  await command("bash", join(root, "tests/ux/build.sh"), join(scratch, "build"));
  return join(scratch, "build/bin/alex");
})();
const [, version, commit] = (await command(binary, "version")).match(/^alex (\S+) .*commit=(\w+(?:-dirty)?)/);
const at = new Date().toISOString(), kind = live ? "真实命令行" : mbp ? "第二台是 MBP" : "两台都在本机";
const score = { version, commit, at, kind, items: [] };
const dir = join(store, `${version}-${commit.replace(/^(\w{8})\w*/, "$1")}-${at.replace(/\D/g, "").slice(0, 14)}`);
mkdirSync(dir, { recursive: true });
const history = readdirSync(store).map(name => join(store, name, "result.json")).filter(existsSync).map(file => JSON.parse(readFileSync(file, "utf8")));
const before = id => history.filter(s => s.kind === kind && s.items.some(i => i.id === id)).sort((a, b) => (a.at < b.at ? 1 : -1))[0]?.items.find(i => i.id === id).state;
try {
  base = (await away(`cd "$(mktemp -d ${mbp ? "/tmp/alex-devices.XXXXXXXX" : join(scratch, "far.XXXXXXXX")})" && pwd -P`)).trim();
  farHost = (await away("hostname")).trim();
  farNode = (await away(`PATH=${PATH}:${mbp ? "$PATH" : q(process.env.PATH)} command -v node`)).trim();
  const bring = async (file, name) => nearby(`${mbp ? `ssh ${shared.map(q).join(" ")} ${q(`cat > ${base}/${name}; chmod 700 ${base}/${name}`)} <` : "cp"} ${q(file)} ${mbp ? "" : `${base}/${name}`}`);
  await bring(binary, "alex");
  if (process.env.UX_PEER_BIN) await bring(resolve(process.env.UX_PEER_BIN), "peer");
  for (const file of ["guard.mjs", "standin.mjs"]) await bring(join(here, file), file);
  for (const step of steps.filter(s => !picked.length || picked.some(word => named(s, word)))) {
    let got = {}, why = "没有考到";
    if (quit) why = "手动停了";
    else try { got = await step.run(await rig(step, binary, dir)); } catch (e) { why = "中途断了：" + short(e.message); } finally { await now?.close(); now = undefined; }
    for (const [id, title] of Object.entries(step.items)) {
      const item = { id, title, state: "没跑", detail: why, ...got[id] }, last = before(id);
      score.items.push(item);
      console.log(`${item.state}${last && last !== item.state ? `（上次${last}）` : ""}  ${title}。${item.detail}`);
    }
    writeFileSync(join(dir, "result.json"), JSON.stringify(score, null, 1));
  }
} finally {
  if (base) await away(`rm -rf -- ${base}`).catch(() => console.log(`第二台的临时目录没删掉：${base}`));
  if (mbp) await command("ssh", "-O", "exit", ...shared).catch(() => {});
  for (const each of [scratch, socket]) rmSync(each, { recursive: true, force: true });
}
console.log(`\n${version} ${commit.slice(0, 8)}，${kind}，${score.items.filter(i => i.state === "通过").length}/${score.items.length} 通过。成绩和日志在 ${dir}`);
process.exit(quit ? 130 : score.items.every(i => i.state === "通过") ? 0 : 1);
