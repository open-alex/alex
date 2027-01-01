import { seedGo } from "./go-seed.js";
import { test, expect } from "@playwright/test";
import { ownerHTTPS } from "./fixture.js";
import { small } from "./small.js";
import { execFileSync, spawn } from "node:child_process";
import { once } from "node:events";
import {
  mkdtemp,
  mkdir,
  writeFile,
  readFile,
  realpath,
  rm,
  symlink,
} from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { DatabaseSync } from "node:sqlite";

// A native CLI-shaped peer deliberately lies about its first result. The
// outcome must come from the independently executed test, even after restart.
// Given several steps, it sets them as the goal, does the first one right and
// says the rest is open. Asked how it stands, it only looks. Told that it is
// enough, it says that the goal is done.
const peer = (needOwner, steps, given) => `#!${process.execPath}
if(!process.argv.includes("-p")) {console.log('qa');process.exit(0);}
const fs=require("node:fs"),file=__dirname+"/attempts";
if(process.env.HOME===__dirname || !process.env.CLAUDE_CONFIG_DIR?.startsWith(process.env.HOME+"/")) throw Error("missing managed Claude HOME");
const prompt=process.argv.at(-1);
${small()}
// What the Hub adds is not in the prompt: what always holds is in this file, and
// what is for this turn comes on standard input.
const context=fs.readFileSync(process.argv[process.argv.indexOf("--append-system-prompt-file")+1],"utf8")+fs.readFileSync(0,"utf8");
const tool=(name,args)=>{
  const alex=JSON.parse(fs.readFileSync(process.argv[process.argv.indexOf("--mcp-config")+1],"utf8")).mcpServers.alex;
  const input=[["initialize",{}],["tools/call",{name,arguments:args}]].map(([method,params],i)=>JSON.stringify({jsonrpc:"2.0",id:i+1,method,params})+"\\n").join("");
  const out=require("node:child_process").execFileSync(alex.command,alex.args,{input,encoding:"utf8",env:{...process.env,...alex.env}});
  return JSON.parse(out.trim().split("\\n").map(JSON.parse).find(m=>m.id===2).result.content[0].text);
};
const arg=flag=>process.argv.includes(flag)?process.argv[process.argv.indexOf(flag)+1]:"none";
fs.appendFileSync(__dirname+"/modes",arg("--permission-mode")+"\\n");
fs.appendFileSync(__dirname+"/resumed",arg("--resume")+"\\n");
fs.writeFileSync(__dirname+"/heard",context);
const say=text=>{
  console.log(JSON.stringify({type:"system",subtype:"init",session_id:"native-qa"}));
  console.log(JSON.stringify({type:"result",result:text,usage:{input_tokens:8,output_tokens:6}}));
};
if(prompt.startsWith("这个事项是完结了吗")) {say(tool("alex_mission_status",{}).report);process.exit(0);}
if(prompt.includes("${enough}")) {const [,generation]=context.match(/confirm_done，generation 填 (gen_\\w+)/);tool("alex_owner_request",{action:"confirm_done",generation});say("好");process.exit(0);}
if(${steps}) tool("alex_owner_request",{action:"goal",goal:"交付计算库"${given ? ",milestones:" + JSON.stringify(given) : ""}});
const repair=prompt.includes("独立检查 go-test 未通过");
const attempt=fs.existsSync(file)?fs.readFileSync(file,"utf8").trim().split("\\n").length:0;
const fixed=${steps} || (${needOwner} ? prompt.includes("按上次失败的结果继续修复") : repair);
fs.appendFileSync(file,JSON.stringify({repair,hasFailure:prompt.includes("calculation mismatch"),cwd:process.cwd()})+"\\n");
fs.writeFileSync("calc.go","package qa\\nfunc result() int{return "+(fixed?42:1+attempt)+"}\\n");
say("${steps ? firstStep : "声称全部通过"}");`;

const goal = "负责到底：先修复计算结果，再给 README 写安装说明，然后写启动脚本，最后部署到演练机";
const milestones = ["计算结果正确", "README 有安装说明", "有启动脚本", "已部署到演练机"];
const firstStep = "计算结果已修好，README 和启动脚本还没写，部署也还没做";
const enough = "剩下几步我自己来，这个目标算做完了";
// A turn starts git, the executor and its tools, each a program of its own.
const turn = { timeout: 25000 };

test("托管项目自动挂事项，真实检查识别假成功，返修后提交并回读", async ({
  page,
}, info) => exercise(page, info));
test("手建的托管事项不替本人填完成标准，两次自动返修仍不通过会停下，重启后按原对话接回，做完由本人确认", async ({
  page,
}, info) => exercise(page, info, { needOwner: true }));
test("从域名说也一样进托管：检查工具缺失时说明原因，不让助手白返修，工具恢复后可重查原快照", async ({
  page, browser,
}, info) => exercise(page, info, { missingTool: true, browser }));
test("一口气交代四步，只做完第一步，事项仍在进行", async ({
  page,
}, info) => exercise(page, info, { steps: true, given: milestones }));
test("四步没写完成标准，从域名看也只说做到哪一步，本人在对话里说做完了才进刚完成", async ({
  page, browser,
}, info) => exercise(page, info, { steps: true, browser }));

async function exercise(page, info, { needOwner = false, missingTool = false, steps = false, given, browser } = {}) {
  // Its steps have limits of their own; without the tool there is one more to wait for.
  test.setTimeout(needOwner ? 240000 : missingTool ? 200000 : 140000);
  const exe = resolve(process.env.UX_BIN || "./bin/alex");
  const root = await realpath(await mkdtemp(join(tmpdir(), "alex-host-")));
  const nodeDir = join(root, "nodes", "local");
  const work = join(root, "work"),
    repo = join(work, "repo"),
    scratch = join(root, "scratch");
  const opts = {
    cwd: work,
    env: {
      HOME: root,
      PATH: root + ":" + process.env.PATH,
      TMPDIR: tmpdir(),
      ALEX_HOME: root,
    },
  };
  const git = (...args) =>
    execFileSync(
      "git",
      ["-c", "core.hooksPath=/dev/null", "-C", repo, ...args],
      { encoding: "utf8" },
    ).trim();
  let hub,
    hop,
    base,
    site,
    logs = "";
  const start = async () => {
    let log = "";
    hub = spawn(
      exe,
      [
        "hub",
        "serve",
        "--local-harnesses",
        "cc",
        "--addr",
        base ? new URL(base).host : "127.0.0.1:0",
        ...(hop ? ["--owner-origin", hop.origin, "--trusted-proxy", "127.0.0.1/32"] : []),
      ],
      opts,
    );
    hub.stderr.on("data", (b) => {
      log += b;
      logs += b;
    });
    await expect.poll(() => log).toContain("hub listening on");
    base = log.match(/listening on (http:\/\/127\.0\.0\.1:\d+)/)[1];
  };
  const api = async (path, data, method) => {
    const res = await fetch(base + "/api/v1/" + path, {
      headers: {
        "X-Alex-Web": "1",
        Origin: base,
        "Content-Type": "application/json",
      },
      method: method || (data ? "POST" : "GET"),
      body: data ? JSON.stringify(data) : undefined,
    });
    if (!res.ok)
      throw Error(path + " " + res.status + " " + (await res.text()));
    return res.json();
  };
  try {
    await mkdir(repo, { recursive: true });
    await mkdir(scratch);
    await seedGo(scratch);
    await writeFile(join(root, "claude"), peer(needOwner, steps, given), { mode: 0o700 });
    const expose = (name) =>
      symlink(
        execFileSync("which", [name], { encoding: "utf8" }).trim(),
        join(root, name),
      );
    if (missingTool) {
      await expose("git");
      // Only the project checker (Go) is missing. The Hub still needs to
      // verify that the browser choosing Auto is not an executor process.
      await expose("ps");
      opts.env.PATH = root;
    }
    git("init", "-q", "-b", "main");
    await writeFile(join(repo, "go.mod"), "module qa\n\ngo 1.23\n");
    await writeFile(
      join(repo, "calc.go"),
      "package qa\nfunc result() int{return 0}\n",
    );
    await writeFile(
      join(repo, "calc_test.go"),
      'package qa\nimport "testing"\nfunc TestResult(t *testing.T){if result()!=42{t.Fatal("calculation mismatch")}}\n',
    );
    git("add", "--", "go.mod", "calc.go", "calc_test.go");
    git(
      "-c",
      "user.name=QA",
      "-c",
      "user.email=qa@local",
      "commit",
      "-qm",
      "initial",
    );
    const before = git("rev-parse", "HEAD");
    execFileSync(exe, ["hub", "init"], opts);
    await mkdir(nodeDir, { recursive: true });
    await writeFile(
      join(nodeDir, "project-roots.json"),
      JSON.stringify([repo]),
    );
    await writeFile(
      join(nodeDir, "workspace-grant.json"),
      JSON.stringify({
        work_root: work,
        scratch_root: scratch,
        checkout: repo,
        verification: "go-test",
        target_branch: "main",
      }),
    );
    if (browser) hop = await ownerHTTPS(root, { cwd: root });
    await start();
    await api("config", { default_permission: "auto" }, "PATCH");
    if (hop) hop.hub = base;
    site = base;
    const viaDomain = async () => {
      const context = await browser.newContext({ ignoreHTTPSErrors: true, locale: "zh-CN" });
      const login = await context.request.post(hop.origin + "/api/v1/auth/login", {
        headers: { Origin: hop.origin }, form: { access_token: hop.token },
      });
      expect(login.ok()).toBeTruthy();
      [page, site] = [await context.newPage(), hop.origin];
    };
    await expect.poll(async () => (await api("status")).nodes_online).toBe(1);
    const { ID: node, Name: device } = (await api("nodes")).nodes[0];
    const reached = `检查通过，已提交到 ${device} 的 main，没有推送`;
    const project = await api("projects", {
      name: "计算库",
      folders: [{ node_id: node, path: repo }],
    });
    await api(
      "projects/policy",
      {
        project_id: project.id,
        policy: {
          node_id: node,
          repository: repo,
          check: "go-test",
          branch: "main",
          finish: "commit",
          default: true,
        },
      },
      "PUT",
    );
    await api(
      "tiers/workhorse",
      { candidates: [{ harness: "cc" }], is_default: true },
      "PUT",
    );
    let id;
    if (needOwner) {
      await page.goto(base + "/projects/" + project.id);
      await page.getByRole("button", { name: "新建事项" }).click();
      await page.getByLabel("事项标题").fill("修复计算结果");
      await page.getByLabel("初始目标描述").fill("计算结果应为 42");
      await page.getByRole("button", { name: "创建事项" }).click();
      await expect(page).toHaveURL(/\/missions\/mis_/);
      const prepared = page.url().split("/").at(-1);
      await page.reload();
      await expect(page.getByText("未单列验收条件")).toBeVisible();
      await expect(page.getByRole("checkbox")).toHaveCount(0);
      expect((await api("threads")).threads).toHaveLength(0);
      await info.attach("no-made-up-criteria.png", {
        body: await page.screenshot(),
        contentType: "image/png",
      });
      await page.getByLabel("执行目录").selectOption({ index: 1 });
      await page.getByLabel("下一步指令").fill("修复计算结果");
      await page.getByRole("button", { name: "开始执行" }).click();
      const first = async () => (await api("missions/" + prepared)).threads[0]?.ID;
      await expect.poll(first).toBeTruthy();
      id = await first();
      await page.goto(base + "/c/" + id);
    } else {
      if (browser && !steps) await viaDomain();
      await page.goto(site + "/c");
      await page.locator(".composer-editor [role=textbox]:visible").fill(steps ? goal : "修复计算结果");
      await page.getByRole("button", { name: "发送消息" }).click();
    }
    await expect(page.getByText(steps ? firstStep : "声称全部通过", { exact: true })).toBeVisible(turn);
    id ??= page.url().split("/").at(-1);
    const linked = async () => (await api("threads/" + id)).thread.MissionID;
    await expect.poll(linked).toBeTruthy();
    const mid = await linked();
    const progress = async () => api("progress");
    const detail = () => api("missions/" + mid);
    // The goal is the owner's, so he says that it is done. There is one button for it.
    const confirm = async () => {
      await page.goto(site + "/missions/" + mid);
      await page.getByRole("button", { name: "验收并完成" }).click();
      await expect.poll(async () => (await detail()).mission.Status).toBe("completed");
      await page.goto(site + "/progress");
    };
    expect((await detail()).workspace.project_id).toBe(project.id);
    if (steps) {
      // The commit is the last receipt. The Hub decides whether to close along with it.
      await expect
        .poll(
          async () =>
            (await detail()).delivery.checklist?.find((x) => x.step === "分支集成")?.passed,
          { timeout: 105000, intervals: [1000] },
        )
        .toBe(true);
      expect(git("rev-parse", "HEAD^")).toBe(before);
      if (browser) await viaDomain();
      const lane = (name) => page.locator(`[data-progress-lane=${name}]`).filter({ hasText: "交付计算库" });
      await page.goto(site + "/progress");
      await expect(lane("owner")).toContainText(reached);
      await info.attach("first-step.png", { body: await page.screenshot(), contentType: "image/png" });
      await expect(lane("done")).toHaveCount(0);
      const { mission, revisions } = await detail();
      expect(mission.Status).toBe("active");
      expect(revisions[0].Milestones ?? []).toEqual(given ?? []);
      await page.goto(site + "/c/" + id);
      const told = page.locator("[data-system-notice]").filter({ hasText: "在这里说做完了" });
      await expect(told).toContainText(reached);
      await expect(told.getByRole("link", { name: "事项页" })).toHaveAttribute("href", "/missions/" + mid);
      if (given) return;
      await page.locator(".composer-editor [role=textbox]:visible").fill(enough);
      await page.getByRole("button", { name: "发送消息" }).click();
      await expect(page.getByText("已算做完")).toContainText(enough);
      await info.attach("said-done.png", { body: await page.screenshot(), contentType: "image/png" });
      await page.goto(site + "/progress");
      await expect(lane("done")).toContainText("你说「" + enough + "」，确认做完");
      await expect(lane("done")).toContainText("没有推送");
      await info.attach("confirmed.png", { body: await page.screenshot(), contentType: "image/png" });
      return;
    }
    expect(git("rev-parse", "HEAD")).toBe(before);
    await page.goto(site + "/progress");
    if (missingTool) {
      const owner = page.locator("[data-progress-lane=owner]");
      await expect(owner).toContainText("找不到 go", { timeout: 25000 });
      await expect(owner).toContainText("重新检查");
      expect(
        (await readFile(join(root, "attempts"), "utf8")).trim().split("\n"),
      ).toHaveLength(1);
      expect(git("rev-parse", "HEAD")).toBe(before);
      await info.attach("missing-tool.png", {
        body: await page.screenshot(),
        contentType: "image/png",
      });
      await expose("go");
      await page.goto(site + "/c/" + id);
      await page.locator(".composer-editor [role=textbox]:visible").fill("重新检查");
      await page.getByRole("button", { name: "发送消息" }).click();
      await expect.poll(async () => (await progress()).owner).toHaveLength(0);
      await page.goto(site + "/progress");
    }
    await expect(page.locator("[data-progress-lane=doing]")).toContainText(
      "修复计算结果",
    );
    const pending = page.locator("[data-progress-lane=doing] details").filter({ hasText: "完成清单" });
    await expect(pending.locator("summary")).toHaveText(/完成清单 · 0\/2/);
    await page.locator("[data-progress-lane=doing] article").filter({ hasText: "修复计算结果" }).getByRole("button", { name: "详情", exact: true }).click();
    await pending.locator("summary").click();
    await expect(pending).toContainText("分支集成 · 待核验");
    await info.attach("unverified.png", {
      body: await page.screenshot(),
      contentType: "image/png",
    });
    if (needOwner) {
      await expect
        .poll(
          async () =>
            (await progress()).owner.find((m) => m.mission_id === mid)?.detail,
          { timeout: 160000, intervals: [1000] },
        )
        .toContain("calculation mismatch");
      expect(git("rev-parse", "HEAD")).toBe(before);
      expect((await detail()).mission.Status).toBe("active");
      await page.goto("about:blank");
      const exit = once(hub, "exit");
      hub.kill();
      await exit;
      await start();
      await expect.poll(async () => (await api("status")).nodes_online).toBe(1);
      expect((await progress()).owner[0].mission_id).toBe(mid);
      await page.goto(base + "/c/" + id);
      await page.locator(".composer-editor [role=textbox]:visible").fill("按上次失败的结果继续修复");
      await page.getByRole("button", { name: "发送消息" }).click();
      await expect.poll(async () => (await progress()).owner).toHaveLength(0);
      await page.goto(base + "/progress");
    }
    await expect
      .poll(
        async () => {
          const p = await progress();
          const manual = p.owner.find((m) => m.mission_id === mid);
          if (needOwner && manual?.phase === "confirm") return true;
          if (manual)
            throw Error(
              "unexpected owner escalation " + JSON.stringify(manual),
            );
          return p.done.some((m) => m.mission_id === mid);
        },
        { timeout: 105000, intervals: [1000] },
      )
      .toBeTruthy();
    if (needOwner) {
      await page.reload();
      await expect(page.locator("[data-progress-lane=owner]")).toContainText(reached);
      await info.attach("to-confirm.png", { body: await page.screenshot(), contentType: "image/png" });
      await confirm();
    }
    await page.reload();
    await expect(page.locator("[data-progress-lane=done]")).toContainText(
      "修复计算结果",
    );
    await expect(
      page.locator("[data-progress-lane=done] summary"),
    ).toContainText("完成清单 · 2/2");
    const history = (await api("threads/" + id)).messages;
    expect(
      history.filter((m) => m.SenderType === "user").map((m) => m.Content),
    ).toEqual(
      needOwner
        ? ["修复计算结果", "按上次失败的结果继续修复"]
        : missingTool
          ? ["修复计算结果", "重新检查"]
          : ["修复计算结果"],
    );
    expect(history.filter((m) => m.SenderID === "hub-control")).toHaveLength(
      needOwner ? 2 : 1,
    );
    const result = await detail();
    const attempts = (await readFile(join(root, "attempts"), "utf8"))
      .trim()
      .split("\n")
      .map((x) => JSON.parse(x));
    expect(attempts.map((x) => x.repair)).toEqual(
      needOwner ? [false, true, true, false] : [false, true],
    );
    expect(attempts[1].hasFailure).toBe(true);
    expect(attempts[0].cwd).toBe(repo);
    expect(result.mission.Status).toBe("completed");
    expect(result.workspace.checked ?? []).toEqual([]);
    expect(git("rev-parse", "HEAD^")).toBe(before);
    expect(git("status", "--porcelain")).toBe("");
    const db = new DatabaseSync(join(nodeDir, "journal.db"), {
      readOnly: true,
    });
    const jobs = db
      .prepare(
        "SELECT command_id, status,json_extract(result_json,'$.status') result FROM inbound_commands WHERE kind='hub.project_job' ORDER BY rowid",
      )
      .all();
    db.close();
    expect(jobs.map((j) => j.result)).toEqual([
      ...(missingTool ? ["review"] : []),
      ...(needOwner ? ["failed", "failed"] : []),
      "failed",
      "passed",
      "passed",
    ]);
    await info.attach("checks.json", {
      body: JSON.stringify(
        { jobs, attempts, progress: await progress() },
        null,
        2,
      ),
      contentType: "application/json",
    });
    await info.attach("verified.png", {
      body: await page.screenshot(),
      contentType: "image/png",
    });
    const done = page.locator("[data-progress-lane=done]");
    await expect(done).toContainText(reached);
    await done.getByRole("button", { name: "详情", exact: true }).click();
    await done.getByRole("link", { name: "事项详情" }).click();
    await expect(page).toHaveURL(site + "/missions/" + mid);
    const delivery = page.getByRole("region", { name: "交付核验" });
    await expect(delivery.locator("summary")).toHaveText("完成清单 · 2/2");
    await delivery.locator("summary").click();
    await expect(delivery.getByText("独立检查 · 已满足")).toBeVisible();
    await expect(delivery.getByText("分支集成 · 已满足")).toBeVisible();
    await expect(delivery).toContainText(git("rev-parse", "HEAD").slice(0, 9));
    await page.goto(site + "/c/" + id);
    await expect(page.getByText("没有推送").last()).toContainText(needOwner ? "是否做完由你确认" : "这一处改动" + reached);
    await page.locator(".composer-editor [role=textbox]:visible").fill("这个事项是完结了吗");
    await page.getByRole("button", { name: "发送消息" }).click();
    const reply = page.locator("[data-turn-answer]").last();
    await expect(reply).toContainText(reached, turn);
    // His words open it again. What he confirmed and what proves it are both still told.
    if (needOwner) await expect(reply).toContainText("已标记完成，因本人再次发话，事项已重新打开");
    await expect(reply).toContainText("独立检查");
    await expect(reply).toContainText("分支集成");
    await expect(reply).toContainText(git("rev-parse", "HEAD").slice(0, 9));
    expect(
      (await readFile(join(root, "attempts"), "utf8")).trim().split("\n"),
    ).toHaveLength(needOwner ? 4 : 2);
    if (!missingTool) return;
    // A program that knows the number of the conversation may ask there, not write.
    const last = async (file) => (await readFile(join(root, file), "utf8")).trim().split("\n").at(-1);
    const mode = () => last("modes");
    const session = async () => (await api("threads/" + id)).session.ID;
    const his = await mode();
    const hisSession = await session();
    expect(his).not.toBe("plan");
    const asked = await fetch(base + "/api/v1/chat/send", {
      method: "POST",
      body: JSON.stringify({ thread_id: id, prompt: "这个事项是完结了吗？" }),
    });
    expect(asked.ok).toBeTruthy();
    const notice = page.locator("[data-system-notice]").filter({ hasText: "这一句不能确认是你本人说的，在 Alex 托管的项目目录里只能看，不能改" });
    await expect(notice).toBeVisible();
    await expect.poll(mode).toBe("plan");
    await expect(page.locator("[data-turn-answer]")).toHaveCount(5);
    expect(await session()).not.toBe(hisSession);
    expect(await last("resumed")).toBe("none");
    const moved = page.locator("[data-system-notice]").filter({ hasText: "已换新会话" });
    await expect(moved).toHaveCount(1); // theirs
    await info.attach("only-reads.png", { body: await page.screenshot(), contentType: "image/png" });
    // The conversation is still the owner's, with the permission he left it with,
    // and he goes on in his own session as if nobody had been there.
    await page.reload();
    await page.locator(".composer-editor [role=textbox]:visible").fill("这个事项是完结了吗，我自己问一遍");
    await page.getByRole("button", { name: "发送消息" }).click();
    await expect(page.locator("[data-turn-answer]").last()).toContainText(reached);
    await expect(page.locator("[data-turn-answer]")).toHaveCount(6);
    await expect.poll(mode).toBe(his);
    expect(await session()).toBe(hisSession);
    expect(await last("resumed")).toBe("native-qa");
    await expect(moved).toHaveCount(1);
    // What was asked in between is not on record there, so it hears of it.
    expect(await readFile(join(root, "heard"), "utf8")).toContain('"别人":"这个事项是完结了吗？"');
    await info.attach("goes-back.png", { body: await page.screenshot(), contentType: "image/png" });
    // Somebody asks once more. In a terminal the owner goes on in his own session all
    // the same, and nobody says anything here before he has opened a new one.
    const outside = (prompt, more) => fetch(base + "/api/v1/chat/send", {
      method: "POST",
      body: JSON.stringify({ thread_id: id, prompt, ...more }),
    });
    expect((await outside("这个事项是完结了吗，再确认一下")).ok).toBeTruthy();
    await expect(page.locator("[data-turn-answer]")).toHaveCount(7);
    expect(await session()).not.toBe(hisSession);
    await page.getByRole("button", { name: "终端接管" }).click();
    await expect(page.getByRole("dialog", { name: "在终端里继续" })).toContainText(hisSession);
    await page.getByRole("dialog", { name: "在终端里继续" }).getByRole("button", { name: "关闭" }).click();
    await api("sessions/" + hisSession + "/detach", {});
    await expect(page.locator("[data-in-terminal]")).toBeVisible();
    expect(await session()).toBe(hisSession);
    await expect(page.locator(".composer-editor [role=textbox]:visible")).toBeDisabled();
    const refused = await outside("这个事项是完结了吗", { force_new_session: true });
    expect(refused.status).toBe(400);
    expect(await refused.text()).toContain("本人正在终端里接着做这条对话");
    expect(await session()).toBe(hisSession);
    await info.attach("in-a-terminal.png", { body: await page.screenshot(), contentType: "image/png" });
    await page.getByRole("button", { name: "强制开启新会话" }).click();
    await page.locator(".composer-editor [role=textbox]:visible").fill("这个事项是完结了吗，换个会话说");
    await page.getByRole("button", { name: "发送消息" }).click();
    await expect(page.locator("[data-turn-answer]")).toHaveCount(8);
    expect(await session()).not.toBe(hisSession);
    expect(await last("resumed")).toBe("none");
  } finally {
    if (hub && hub.exitCode === null && hub.signalCode === null) {
      const e = once(hub, "exit");
      hub.kill();
      await e;
    }
    if (site !== base) await page.context().close();
    hop?.close();
    await info.attach("hosted.log", { body: logs, contentType: "text/plain" });
    await rm(root, { recursive: true, force: true });
  }
}
