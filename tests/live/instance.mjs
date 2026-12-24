// 一次性实例：临时目录、回环端口、本地飞书模拟端。命令行只能从 bin/ 里的包装启动，由它记轮数、留报文。
import { execFileSync, spawn } from "node:child_process";
import { once } from "node:events";
import { mkdir, mkdtemp, realpath, rm, writeFile } from "node:fs/promises";
import { existsSync, readdirSync, readFileSync } from "node:fs";
import { createServer } from "node:http";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { decider } from "../ux/decider.js";

const here = import.meta.dirname;
export const sleep = ms => new Promise(done => setTimeout(done, ms));
export async function until(what, seconds, check) {
  for (const end = Date.now() + seconds * 1000; Date.now() < end; await sleep(200)) {
    const got = await check();
    if (got) return got;
  }
  throw Error(`${seconds} 秒没等到：${what}`);
}

// 首页说的话由分类器听。替身阶段用假的判断服务，按下面这两张表答；跑真的要用 LIVE_CLASSIFIER 写明地址和模型，写了替身阶段也用它。
const heard = {
  "现在在做什么": ["overall"],
  "停一下": ["stop", "先定下端口"],
  "停一下迁移旧仓库历史那件": ["stop", "迁移旧仓库历史"],
  "端口定为 47312 接着做，运行 sh try-2.sh": ["say", "端口定为 47312"],
};
// 哪句话点了哪台设备、哪个项目。写的是选项说明里要找得到的字，设备没填别名、没带标签就对不上。
const named = {
  "整理会议纪要，派发到 mbp 上去，运行 sh try-1.sh": "mbp",
  "在 mbp 上跑一下压测，运行 sh try-2.sh": "mbp",
  "派发到 mbp 上去，运行 sh try-4.sh": "mbp",
  "找台有显示器的设备，运行 sh try-2.sh": "display=yes",
  "账单服务项目里运行 sh try-2.sh": "账单服务",
  "登录网关项目里运行 sh try-2.sh": "登录网关",
};
export const UNHEARD = { state: "没跑", detail: "没有能用的分类器，这句话没人听得懂。用 LIVE_CLASSIFIER 写明地址和模型，见 README" };

const processes = () => execFileSync("ps", ["-axo", "pid=,ppid=,command="], { encoding: "utf8", maxBuffer: 1 << 26 })
  .trim().split("\n").map(row => row.trim().match(/^(\d+)\s+(\d+)\s+(.*)$/)).filter(Boolean)
  .map(([, pid, parent, command]) => ({ pid: Number(pid), parent: Number(parent), command }));
function kill(pids) {
  for (const pid of pids) try { process.kill(pid, "SIGKILL"); } catch (e) { if (e.code !== "ESRCH") throw e; }
}

// 联网和登录要用的变量，都在 internal/node/env.go 放行的范围里。
// CLAUDE_ 和 CODEX_ 不整批带：常常是助手在自己的会话里启动这套脚本，它那个会话的变量不能混进来。
const allowed = /^(LOGNAME|SHELL|TERM|HTTPS?_PROXY|NO_PROXY|https?_proxy|no_proxy|SSL_CERT_(FILE|DIR)|(LC|XDG|ANTHROPIC|OPENAI)_.*|CODEX_(HOME|API_KEY|ACCESS_TOKEN|CA_CERTIFICATE)|CLAUDE_(CONFIG_DIR|SECURESTORAGE_CONFIG_DIR|CODE_OAUTH_TOKEN|CODE_USE_.*))$/;

// 命令行只从这里启动：记轮数，留报文。node 和 dir 是另一台设备上的 node 和这个目录。
export const wrapper = ({ cli, target, login, cap, ledger, records, node = process.execPath, dir = here }) => `#!/bin/bash
# 用 exec 换成目标程序，进程号不变，停止和强杀都落在它自己身上。
${login ? `export HOME='${login}'` : ""}
log='${records}/${cli}'-$$
guard=('${node}' '${dir}/guard.mjs' '${ledger}' ${cap})
if [ '${cli}' = codex ]; then
  exec ${target} "$@" < <(exec "\${guard[@]}" "$log.in") > >(trap '' INT TERM; exec tee "$log.out")
fi
if [ "$1" = -p ]; then "\${guard[@]}" || { echo '到轮数上限，没有启动' >&2; exit 75; }; fi
exec ${target} "$@" > >(trap '' INT TERM; exec tee "$log.out")
`;

export async function open({ binary, cli, target, login, cap, ledger, records }) {
  const home = await realpath(await mkdtemp(join(tmpdir(), "alex-live-")));
  const bin = join(home, "bin"), work = join(home, "work"), tmp = join(home, "tmp");
  for (const dir of [bin, work, tmp, join(home, "outside")]) await mkdir(dir);
  await writeFile(join(work, "notes.md"), "本周完成登录页中文提示，支付告警降噪还在做。\n");
  const slow = join(work, "slow.sh"), beat = join(work, "beat.log");
  await writeFile(slow, `i=0\nwhile [ $i -lt 300 ]; do i=$((i+1)); echo $i >> '${beat}'; sleep 1; done\n`);
  // 两个名字都占住，设备找不到时才不会退回去启动本机安装的那一个。
  for (const name of ["codex", "claude"]) await writeFile(join(bin, name), name !== cli ? "#!/bin/sh\nexit 1\n" : wrapper({ cli, target, login, cap, ledger, records }), { mode: 0o700 });

  const env = { ...(login && Object.fromEntries(Object.entries(process.env).filter(([name]) => allowed.test(name)))), HOME: home, ALEX_HOME: home, TMPDIR: tmp, LANG: "zh_CN.UTF-8", USER: process.env.USER, PATH: bin + ":" + (login ? process.env.PATH : "/usr/bin:/bin") };
  const replies = [];
  const lark = createServer(async (req, res) => {
    let body = "";
    for await (const chunk of req) body += chunk;
    if (req.method === "POST") replies.push(JSON.parse(body));
    res.setHeader("Content-Type", "application/json");
    res.end('{"messages":[]}');
  });
  let hub, url, down, service, log = "";
  const used = () => readdirSync(ledger).filter(name => name !== "over").length;
  const api = async (path, body, method = "POST") => {
    const res = await fetch(url + "/api/v1/" + path, body ? { method, headers: { "Content-Type": "application/json", "X-Alex-Web": "1", Origin: url }, body: JSON.stringify(body) } : { headers: { "X-Alex-Web": "1" } });
    if (!res.ok) throw Error(`${path} 返回 ${res.status} ${await res.text()}`);
    return res.json();
  };
  const children = root => {
    const all = processes(), found = [root];
    for (const pid of found) found.push(...all.filter(p => p.parent === pid).map(p => p.pid));
    return found.slice(1);
  };

  const self = {
    cli, env, home, work, slow, replies, api, used, records, decides: false,
    over: () => existsSync(ledger + "/over"),
    // 崩溃时原因写在头几行，后面都是调用栈。
    tail() {
      const rows = log.trim().split("\n"), at = rows.findLastIndex(row => row.startsWith("panic: "));
      return (at < 0 ? rows.slice(-5) : rows.slice(at, at + 5)).join(" / ") || "没有日志";
    },
    beats: () => (existsSync(beat) ? readFileSync(beat, "utf8").split("\n").length - 1 : 0),
    // 只认真正在跑 slow.sh 的 shell，命令行自己的参数里也会有这个路径。
    leftovers: () => processes().filter(p => p.command.includes(slow) && /^(\/\S+\/)?(ba|da|z)?sh /.test(p.command)).map(p => p.pid),
    sweep: () => kill(self.leftovers()),
    crash: () => kill(children(hub.pid)),
    async start() {
      lark.listen(0, "127.0.0.1");
      await once(lark, "listening");
      execFileSync(binary, ["hub", "init"], { cwd: work, env });
      const harness = cli === "claude" ? "cc" : cli;
      hub = spawn(binary, ["hub", "serve", "--addr", "127.0.0.1:0", "--local-harnesses", harness], { cwd: work, env, stdio: ["ignore", "ignore", "pipe"] });
      hub.stderr.on("data", chunk => (log += chunk));
      hub.on("close", (code, signal) => (down = signal ?? "退出码 " + code));
      const up = (what, check) => until(what, 20, () => {
        if (down) throw Error("Hub 自己退出了，" + down);
        return check();
      });
      url = await up("Hub 启动", () => log.match(/hub listening on (http:\/\/127\.0\.0\.1:\d+)/)?.[1]);
      await up("本机设备上线", async () => (await api("status")).nodes_online === 1);
      await api("tiers/workhorse", { candidates: [{ harness, effort: "low" }], is_default: true }, "PUT");
      // Claude 的询问档每条命令都要问，长任务要用完全放开；工作目录是空的临时目录。
      if (cli === "claude") await api("config", { default_permission: "bypass" }, "PATCH");
      if (!login && !process.env.LIVE_CLASSIFIER) service = await decider(heard, undefined, named);
      const [endpoint, model] = service ? [service.url, "stand-in"] : (process.env.LIVE_CLASSIFIER ?? "").split(" ");
      if (endpoint) {
        const { candidates: [{ id }] } = await api("classifier", { on: true, candidates: [{ endpoint, model }] }, "PUT");
        const { candidates: [{ trial }] } = await api(`classifier/${id}/try`, {});
        self.decides = !trial.problem && !trial.wrong_stops;
      }
      await api("channels/feishu/config", { mode: "http", base_url: "http://127.0.0.1:" + lark.address().port, default_tier: "workhorse" }, "PUT");
      await api("channels/feishu/start", {}); // 不连上就只收不回
    },
    async stop() {
      lark.close();
      service?.close();
      if (!hub) return;
      const tree = children(hub.pid);
      if (hub.exitCode === null && hub.signalCode === null) {
        const exit = once(hub, "exit");
        hub.kill("SIGTERM");
        const timer = setTimeout(() => hub.kill("SIGKILL"), 6500);
        await exit;
        clearTimeout(timer);
      }
      kill(tree);
      self.sweep();
      hub = undefined;
      await writeFile(join(records, "hub-" + cli + ".log"), log);
    },
    async close() {
      await self.stop();
      // 取样时直接启动的命令行，参数里不一定有临时目录，按父进程找。
      kill([...children(process.pid), ...processes().filter(p => p.command.includes(home) && p.pid !== process.pid).map(p => p.pid)]);
      await rm(home, { recursive: true, force: true });
    },
  };
  return self;
}
