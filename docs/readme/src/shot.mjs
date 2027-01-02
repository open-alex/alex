// Takes the screenshots of the README: the real Hub, devices and pages, with made-up work and a
// stand-in for Claude, in a home of their own that is gone afterwards. Needs the packages of tests/ux.
// Run: node docs/readme/src/shot.mjs bin/alex [DIR]   DIR: also the plain windows for screens/desk.mjs, as PNG
import { execFileSync, spawn } from "node:child_process";
import { createHash } from "node:crypto";
import { mkdirSync, mkdtempSync, realpathSync, rmSync, writeFileSync } from "node:fs";
import { createRequire } from "node:module";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { DatabaseSync } from "node:sqlite";

const { chromium } = createRequire(new URL("../../../tests/ux/package.json", import.meta.url))("playwright");
const binary = resolve(process.argv[2] ?? "bin/alex");
const plain = process.argv[3] && resolve(process.argv[3]);
const out = new URL("..", import.meta.url).pathname;
const sleep = (ms) => new Promise((done) => setTimeout(done, ms));

/** What is said, and how the stand-in goes about it. One that holds stays at its last step. */
const script = (say) => [
  { title: say("昨晚的备份没跑", "Last night's backup"), dir: "infra", prompt: say("昨晚的备份为什么没跑？", "Why did last night's backup not run?"),
    steps: [["Bash", { command: "journalctl -u backup.timer --since yesterday", description: say("看定时器的日志", "Read the timer's log") }], ["Read", { file_path: "deploy/backup.timer" }]],
    text: say("**定时器没有触发，备份程序本身没问题。** 机器在 01:40 重启过，定时器没有设成开机自启。已经补跑一次并改好。", "**The timer never fired, the backup itself is fine.** The machine restarted at 01:40 and the timer was not set to start at boot. I ran it once by hand and fixed that.") },
  { title: say("登录页改版", "Login page"), dir: "shop-web", prompt: say("登录页的按钮再大一点，手机上不要换行", "Make the login button bigger, and keep it on one line on phones"),
    steps: [["Read", { file_path: "src/pages/Login.tsx" }], ["Edit", { file_path: "src/pages/login.css", old_string: "height: 40px", new_string: "height: 48px" }], ["Bash", { command: "npm test -- login", description: say("跑登录页的用例", "Run the login tests") }]],
    text: say("按钮从 40 像素加到 48 像素，手机上固定一行。改了 `src/pages/login.css`，登录页 14 条用例全部通过。", "The button went from 40 to 48 pixels and stays on one line on phones. I changed `src/pages/login.css`, and all 14 login tests pass.") },
  { title: say("导出的默认格式", "Default export format"), dir: "billing-api", prompt: say("账单导出默认格式定一个", "Pick a default format for the invoice export"), steps: [],
    text: say("两种都能用，差别在财务那边怎么打开，等你定。", "Both work. It depends on how finance opens them, so this one is yours."),
    ask: { question: say("账单导出默认用哪种格式？", "Which format should the invoice export use by default?"), recommended: "CSV", options: [
      { name: "CSV", result: say("财务现在就在用，打开最快", "Finance uses it today, and it opens fastest") }, { name: "Excel", result: say("带格式和合计，文件大三倍", "Formatted with totals, three times the size") }] } },
  { title: say("账单导出改成流式", "Stream the invoice export"), dir: "billing-api", hold: true, text: "", prompt: say("账单导出改成流式，别再一次读进内存", "Stream the invoice export instead of loading it all into memory"),
    steps: [["Read", { file_path: "internal/export/invoice.go" }], ["Grep", { pattern: "ReadAll", path: "internal" }], ["Edit", { file_path: "internal/export/invoice.go", old_string: "io.ReadAll", new_string: "io.Copy" }],
      ["Bash", { command: "go test ./internal/export -run Stream -count=1", description: say("跑流式导出的用例", "Run the streaming tests") }]] },
  { title: say("依赖升级清单", "Outdated packages"), dir: "shop-web", hold: true, text: "", prompt: say("列一份依赖升级清单，标出有风险的", "List the outdated packages and mark the risky ones"),
    steps: [["Bash", { command: "npm outdated --json", description: say("查过期的依赖", "Look for outdated packages") }], ["WebFetch", { url: "https://react.dev/blog", prompt: "breaking changes" }]] },
];
/** What was done in the days before. */
const earlier = (say) => [
  ["shop-web", "codex", say("搜索结果按库存排序", "Sort search by stock")], ["shop-web", "cc", say("购物车偶尔白屏", "Blank cart page")], ["shop-web", "codex", say("图片上传加进度条", "Upload progress bar")],
  ["billing-api", "cc", say("发票税率对不上", "Tax rate mismatch")], ["billing-api", "codex", say("对账任务提速", "Faster reconciliation")], ["infra", "cc", say("证书续期自动化", "Renew certificates")], ["infra", "codex", say("日志只留 30 天", "Keep logs for 30 days")],
];
const devices = [["nod_studio", "mac-studio"], ["nod_linux", "linux-dev"], ["nod_gpu", "gpu-box"]];

const standIn = (plan) => `#!${process.execPath}
const fs = require("node:fs"), args = process.argv, line = (v) => console.log(JSON.stringify(v));
if (!args.includes("-p")) { console.log("stand-in"); process.exit(0); }
const value = (flag) => (args.includes(flag) ? args[args.indexOf(flag) + 1] : "");
const once = args.includes("--no-session-persistence"), words = args.at(-1) + (once ? fs.readFileSync(0, "utf8") : ""), plan = ${JSON.stringify(plan)};
// What was said elsewhere may be quoted further down. The sentence itself comes first.
const one = plan.map((w) => [words.indexOf(w.prompt), w]).filter(([at]) => at >= 0).sort((a, b) => a[0] - b[0])[0]?.[1] ?? plan[0];
if (once) { line({ type: "result", result: JSON.stringify({ title: one.title }) }); process.exit(0); }
(async () => {
  line({ type: "system", subtype: "init", session_id: require("node:crypto").randomUUID(), permissionMode: value("--permission-mode") });
  for (const [i, [name, input]] of one.steps.entries()) {
    const id = "toolu_" + process.pid + "_" + i;
    line({ type: "assistant", message: { content: [{ type: "tool_use", id, name, input }] } });
    await new Promise((done) => setTimeout(done, one.hold && i === one.steps.length - 1 ? 600000 : 250));
    line({ type: "user", message: { content: [{ type: "tool_result", tool_use_id: id, content: "ok" }] } });
  }
  if (one.ask) {
    const alex = JSON.parse(fs.readFileSync(value("--mcp-config"), "utf8")).mcpServers.alex;
    const input = [["initialize", {}], ["tools/call", { name: "alex_ask_owner", arguments: one.ask }]].map(([method, params], i) => JSON.stringify({ jsonrpc: "2.0", id: i + 1, method, params }) + "\\n").join("");
    require("node:child_process").execFileSync(alex.command, alex.args, { input, env: { ...process.env, ...alex.env } });
  }
  line({ type: "assistant", message: { content: [{ type: "text", text: one.text }] } });
  line({ type: "result", is_error: false, result: one.text, usage: { input_tokens: 5200, cache_read_input_tokens: 41000, output_tokens: 640 } });
})();
`;

async function shoot(lang, browser) {
  const say = (zh, en) => (lang === "zh" ? zh : en);
  const home = realpathSync(mkdtempSync(join(tmpdir(), "alex-shot-")));
  const who = { NAME: "demo", EMAIL: "demo@example.org" };
  const env = { PATH: home + ":" + process.env.PATH, HOME: home, TMPDIR: tmpdir(), ALEX_HOME: home, HTTPS_PROXY: "http://127.0.0.1:9", // nothing leaves this computer
    ...Object.fromEntries(Object.entries(who).flatMap(([k, v]) => [["GIT_AUTHOR_" + k, v], ["GIT_COMMITTER_" + k, v]])) };
  const children = [];
  const start = (args, options) => (children.push(spawn(binary, args, { stdio: ["ignore", "ignore", "pipe"], ...options })), children.at(-1));
  try {
    const plan = script(say), dirs = {};
    writeFileSync(join(home, "claude"), standIn(plan), { mode: 0o700 });
    execFileSync(binary, ["hub", "init"], { cwd: home, env });
    for (const name of ["shop-web", "billing-api", "infra"]) {
      dirs[name] = join(home, "code", name);
      mkdirSync(dirs[name], { recursive: true });
      writeFileSync(join(dirs[name], "README.md"), `# ${name}\n`);
      for (const args of [["init", "-q", "-b", "main"], ["add", "."], ["commit", "-qm", "start"]]) execFileSync("git", ["-C", dirs[name], ...args], { env });
    }
    // Each device finds its own directory and token.
    const token = (id) => "made-up-" + id;
    const place = Object.fromEntries(devices.map(([id, name], i) => [id, i ? join(home, "devices", name, "nodes", id) : join(home, "nodes", name)]));
    for (const [id, dir] of Object.entries(place)) {
      mkdirSync(dir, { recursive: true });
      writeFileSync(join(dir, "token"), token(id), { mode: 0o600 });
      writeFileSync(join(dir, "project-roots.json"), JSON.stringify([home]));
    }
    seed(join(home, "alex.db"), earlier(say), dirs, token, say("做完了，检查通过。", "Done, and the checks pass."));

    const hub = start(["hub", "serve", "--addr", "127.0.0.1:0", "--local-harnesses", "cc", "--local-node-name", devices[0][1]], { cwd: home, env });
    const url = await new Promise((done, fail) => {
      let log = "";
      hub.stderr.on("data", (chunk) => { const at = (log += chunk).match(/hub listening on (http:\/\/127\.0\.0\.1:\d+)\s/); if (at) done(at[1]); });
      hub.once("exit", () => fail(new Error(log)));
    });
    const api = async (method, path, data) => {
      const reply = await fetch(`${url}/api/v1/${path}`, { method, headers: { "X-Alex-Web": "1", "Content-Type": "application/json", Origin: url }, body: data && JSON.stringify(data) });
      const text = await reply.text();
      if (!reply.ok) throw new Error(`${path}: ${reply.status} ${text}`);
      return text && JSON.parse(text);
    };
    for (const [id, name] of devices.slice(1)) {
      const own = join(home, "devices", name);
      start(["node", "up", "--hub-url", url, "--node-id", id, "--name", name, "--harnesses", "cc", "--token", token(id)], { cwd: own, env: { ...env, HOME: own, ALEX_HOME: own } });
    }
    for (let i = 0; (await api("GET", "status")).nodes_online < devices.length; i++) {
      if (i === 100) throw new Error("the devices did not come online");
      await sleep(150);
    }
    await api("PATCH", "config", { ...(await api("GET", "config")), language: lang, default_permission: "auto" });
    await api("PUT", "tiers/workhorse", { candidates: [{ harness: "cc", effort: "medium" }], is_default: true });
    for (const [name, path] of Object.entries(dirs)) await api("POST", "projects", { name, folders: devices.map(([node_id]) => ({ node_id, path })) });
    for (const one of plan) {
      await api("POST", "chat/send", { prompt: one.prompt, cwd: dirs[one.dir], tier: "workhorse" });
      await sleep(2600);
    }
    // A picture for each theme on a wide screen, and one for phones, which has to do for both.
    for (const [file, scheme, phone, desk] of [[`app.${lang}.light`, "light"], [`app.${lang}.dark`, "dark"], [`app-phone.${lang}`, "dark", true], ...(plain ? [[`app.${lang}.light`, "light", false, true], [`app.${lang}.dark`, "dark", false, true]] : [])]) {
      const context = await browser.newContext({ viewport: desk ? { width: 1060, height: 690 } : phone ? { width: 390, height: 760 } : { width: 1440, height: 900 }, deviceScaleFactor: 2, colorScheme: scheme, isMobile: !!phone, hasTouch: !!phone, locale: say("zh-CN", "en-GB") });
      const page = await context.newPage();
      await page.addInitScript((to) => localStorage.setItem("alex-language", to), lang);
      await page.goto(url + "/");
      await page.waitForTimeout(2600);
      if (desk) writeFileSync(join(plain, file + ".png"), await page.screenshot());
      else writeFileSync(join(out, file + ".webp"), await framed(page, await page.screenshot(), phone ? 780 : 2000, phone ? 56 : 24, scheme === "dark" ? "#3d444d" : "#d1d9e0"));
      await context.close();
      console.log(file + ".webp");
    }
  } finally {
    for (const child of children) child.kill("SIGTERM");
    await sleep(600);
    rmSync(home, { recursive: true, force: true });
  }
}

/** Fills the library before the Hub opens it. */
function seed(file, done, dirs, token, reply) {
  const db = new DatabaseSync(file), ago = (hours) => new Date(Date.now() - hours * 3_600_000).toISOString();
  const into = (table, row) => db.prepare(`INSERT INTO ${table}(${Object.keys(row)}) VALUES(${Object.keys(row).map(() => "?")})`).run(...Object.values(row));
  try {
    const agent = db.prepare("SELECT id, default_persona_id AS persona FROM agents").get(), chat = "cht_demo", node = devices[0][0];
    into("chats", { id: chat, channel: "web", external_chat_id: "main", agent_id: agent.id, persona_id: agent.persona, created_at: ago(900) });
    for (const [id, name] of devices) into("nodes", { id, name, auth_token_hash: createHash("sha256").update(token(id)).digest("hex"), last_seen_at: ago(1), created_at: ago(900) });
    done.forEach(([dir, harness, title], i) => {
      const thread = "thr_demo_" + i, session = "ses_demo_" + i, created_at = ago(27 + i * 9), updated_at = ago(26 + i * 9);
      into("threads", { id: thread, chat_id: chat, agent_id: agent.id, persona_id: agent.persona, target_node_id: node, title, status: "completed", slot_state: "released", created_at, updated_at });
      into("sessions", { id: session, thread_id: thread, node_id: node, harness, cwd: dirs[dir], scope_roots_json: JSON.stringify([dirs[dir]]), status: "completed", cli_session_ref: "demo-" + i, ledger_json: "{}", created_at, updated_at });
      into("messages", { id: "msg_demo_said_" + i, chat_id: chat, thread_id: thread, sender_type: "user", sender_id: "web", direction: "inbound", content: title, created_at });
      into("messages", { id: "msg_demo_done_" + i, chat_id: chat, thread_id: thread, session_id: session, sender_type: "assistant", sender_id: harness, direction: "outbound", content: reply, created_at: updated_at });
    });
  } finally { db.close(); }
}

/** Round corners and a hairline, so that it sits well on a page of either colour. */
async function framed(page, png, width, radius, line) {
  const url = await page.evaluate(async ([data, width, radius, line]) => {
    const image = new Image();
    image.src = "data:image/png;base64," + data;
    await image.decode();
    const canvas = Object.assign(document.createElement("canvas"), { width, height: Math.round((image.height * width) / image.width) });
    const pen = canvas.getContext("2d");
    pen.imageSmoothingQuality = "high";
    pen.beginPath();
    pen.roundRect(1, 1, canvas.width - 2, canvas.height - 2, radius);
    pen.save();
    pen.clip();
    pen.drawImage(image, 0, 0, canvas.width, canvas.height);
    pen.restore();
    Object.assign(pen, { strokeStyle: line, lineWidth: 2 }).stroke();
    return canvas.toDataURL("image/webp", 0.9);
  }, [png.toString("base64"), width, radius, line]);
  return Buffer.from(url.split(",")[1], "base64");
}

const browser = await chromium.launch();
try { for (const lang of ["en", "zh"]) await shoot(lang, browser); } finally { await browser.close(); }
