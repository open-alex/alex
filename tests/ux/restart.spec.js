import {settingsSection} from "./fixture.js";
import { test, expect } from "@playwright/test";
import { execFileSync, spawn } from "node:child_process";
import { once } from "node:events";
import { mkdtemp, readFile, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { createServer } from "node:http";
import { runBy } from "./home.js";

// Use the actual Codex adapter. The local stdio peer only records method names and
// synthetic IDs. A fresh thread/start always produces a different native identity.
const peer = `#!${process.execPath}
const fs = require('node:fs');
const log = process.env.HOME + "/calls";
const send = msg => console.log(JSON.stringify({jsonrpc:"2.0",...msg}));
require("node:readline").createInterface({input: process.stdin}).on("line", line => {
  const {id,method,params}=JSON.parse(line);
  if (method==="initialize") send({id,result:{}});
  if (method==="model/list") send({id,result:{data:[{model:"qa",isDefault:true}]}});
  if (method==="thread/start" || method==="thread/resume") {
    if (!params.developerInstructions?.includes("工程参谋")) process.exit(2);
    const native=method==="thread/start" ? "qa-"+process.pid : params.threadId;
    fs.appendFileSync(log, JSON.stringify({method,native})+"\\n");
    send({id,result:{thread:{id:native}}});
  }
  if (method==="turn/start") {
    send({method:"item/completed",params:{item:{type:"agentMessage",text:"回归任务完成"}}});
    send({method:"turn/completed",params:{turn:{status:"completed"}}});
  }
});
`;

test("飞书私聊跨三次冷启动仍复用同一线程、会话和原生 Codex 引用", async ({ page }, info) => {
  const binary = resolve(process.env.UX_BIN || "./bin/alex");
  const home = await mkdtemp(join(tmpdir(), "alex-resume-"));
  const opts = { cwd: home, env: { PATH: home + ":/usr/bin:/bin", HOME: home, TMPDIR: tmpdir(), ALEX_HOME: home } };
  const mock = createServer((req, res) => {
    res.setHeader("Content-Type", "application/json");
    res.end(JSON.stringify({ messages: [] }));
  });
  mock.listen(0, "127.0.0.1");
  await once(mock, "listening");
  let url;
  const asOwner = () => ({ Origin: url, "X-Alex-Web": "1" });
  const api = async (path, body, method = "POST") => {
    const r = await fetch(url + "/api/v1/" + path, body ? { method, headers: asOwner(), body: JSON.stringify(body) } : {});
    if (!r.ok) throw Error(path + " " + r.status + " " + (await r.text()));
    return r.json();
  };
  const rounds = ["hi", "你好", "接着说", "继续"];
  const ids = [];
  try {
    await writeFile(join(home, "codex"), peer, { mode: 0o700 });
    execFileSync(binary, ["hub", "init"], opts);
    for (const text of rounds) {
      let log = "";
      const hub = spawn(binary, ["hub", "serve", "--addr", "127.0.0.1:0", "--local-harnesses", "codex"], opts);
      const exit = once(hub, "exit");
      hub.stderr.on("data", (b) => (log += b));
      try {
        const address = () => log.match(/hub listening on (http:\/\/127\.0\.0\.1:\d+)/)?.[1];
        await expect.poll(address).toBeTruthy();
        url = address();
        await expect.poll(async () => (await api("status")).nodes_online).toBe(1);
        if (ids.length === 0) {
          await api(
            "channels/feishu/config",
            { mode: "http", base_url: "http://127.0.0.1:" + mock.address().port, default_tier: "workhorse" },
            "PUT",
          );
        }
        const result = await api("channels/feishu/webhook", {
          chat_id: "oc_resume",
          chat_type: "p2p",
          sender_id: "ou_qa",
          message_id: "om_" + ids.length,
          msg_type: "text",
          text,
        });
        const detail = () => api("threads/" + result.thread_id);
        await expect.poll(async () => (await detail()).session.Status).toBe("completed");
        const session = (await detail()).session;
        ids.push({
          thread: result.thread_id,
          session: session.ID,
          ref: session.CLISessionRef,
          route: result.route_action,
        });
        if (ids.length === rounds.length) {
          await page.goto(url + "/c/" + result.thread_id);
          await expect(page.getByText("回归任务完成", { exact: true }).first()).toBeVisible();
          await info.attach("conversation", { body: await page.screenshot(), contentType: "image/png" });
          expect.soft((await api("threads")).threads).toHaveLength(1);
          expect
            .soft((await detail()).messages.filter((m) => m.SenderType === "user").map((m) => m.Content))
            .toEqual(rounds);
          await page.goto("about:blank");
        }
      } finally {
        hub.kill("SIGTERM");
        const timer = setTimeout(() => hub.kill("SIGKILL"), 6500);
        try {
          await exit;
        } finally {
          clearTimeout(timer);
        }
      }
    }
    const calls = (await readFile(join(home, "calls"), "utf8"))
      .trim()
      .split("\n")
      .map((s) => JSON.parse(s));
    await info.attach("resume.json", {
      body: JSON.stringify({ ids, calls }, null, 2),
      contentType: "application/json",
    });
    expect(ids[0].ref).toMatch(/^qa-/);
    expect.soft(ids).toEqual(rounds.map((_, i) => ({ ...ids[0], route: i ? "append_warm" : "new_session" })));
    expect(calls).toEqual(
      rounds.map((_, i) => ({ method: i ? "thread/resume" : "thread/start", native: ids[0].ref })),
    );
  } finally {
    mock.close();
    await rm(home, { recursive: true, force: true });
  }
});

// Inspect the last argument received by the real Claude adapter's offline peer.
// Only synthetic data is used. Do not log prompts or use a live subscription.
test("从设置启用本机档案，重启后切换到 Claude Code 追问，关闭后不再传入", async ({ page }) => {
  test.setTimeout(60_000); // begins the program twice, with several turns each time
  const binary = resolve(process.env.UX_BIN || "./bin/alex");
  const home = await mkdtemp(join(tmpdir(), "alex-web-profile-"));
  const opts = { cwd: home, env: { PATH: home + ":/usr/bin:/bin", HOME: home, TMPDIR: tmpdir(), ALEX_HOME: home } };
  const claude = `#!${process.execPath}
 const body=process.argv.at(-1);
 const systemFlag=process.argv.indexOf("--append-system-prompt");
 if(systemFlag<0 || !process.argv[systemFlag+1].includes("交付时附核验记录") || body.includes("交付时附核验记录")) process.exit(5);
 if(body.includes("alex_delta")||body.includes("林舟")||body.includes("独立判断"))process.exit(3);
 const flag=process.argv.indexOf("--settings");
 let prompt="";
 if(flag>=0){
   const hook=JSON.parse(process.argv[flag+1]).hooks.UserPromptSubmit[0].hooks[0];
   if(!hook.command.startsWith("/bin/cat '")||!hook.command.endsWith("'"))process.exit(4);
   const path=hook.command.slice(10,-1);
   prompt=JSON.parse(require("node:fs").readFileSync(path,"utf8")).hookSpecificOutput.additionalContext;
 }
 const result=["林舟","独立判断","下周二交付","表格列出风险"].every(value=>prompt.includes(value))
   ? (prompt.includes("回归任务完成") ? "档案和记忆齐全，已收到上一轮回答" : "交接丢失上轮回答")
   : prompt.includes("档案和记忆齐全") ? "错误继承已关闭的个人上下文"
   :["林舟","独立判断","下周二交付","表格列出风险"].some(value=>prompt.includes(value))?"只收到部分档案":"未携带档案";
 console.log(JSON.stringify({type:"system",subtype:"init",session_id:"qa-"+process.pid}));
 console.log(JSON.stringify({type:"assistant",message:{content:[{type:"text",text:result}]}}));
 console.log(JSON.stringify({type:"result",is_error:false,result,usage:{input_tokens:10,output_tokens:2}}));
 `;
  let thread;
  try {
    await writeFile(join(home, "codex"), peer, { mode: 0o700 });
    await writeFile(join(home, "claude"), claude, { mode: 0o700 });
    execFileSync(binary, ["hub", "init"], opts);
    for (const round of [0, 1]) {
      let log = "";
      const hub = spawn(binary, ["hub", "serve", "--addr", "127.0.0.1:0", "--local-harnesses", "codex,cc"], opts);
      const exit = once(hub, "exit");
      hub.stderr.on("data", (b) => (log += b));
      try {
        const address = () => log.match(/hub listening on (http:\/\/127\.0\.0\.1:\d+)/)?.[1];
        await expect.poll(address).toBeTruthy();
        const url = address();
        await expect.poll(async () => (await (await fetch(url + "/api/v1/status")).json()).nodes_online).toBe(1);
        const button = (name) => page.getByRole("button", { name, exact: true });
        const send = async (text) => {
          await page.locator("main textarea").fill(text);
          await button("发送消息").click();
        };
        if (!round) {
          const tier = await fetch(url + "/api/v1/tiers/workhorse", {
            method: "PUT", headers: { Origin: url, "X-Alex-Web": "1" }, body: JSON.stringify({ is_default: true, candidates: [
              { harness: "codex", effort: "high" }, { harness: "cc", effort: "medium" },
            ] }),
          });
          expect(tier.ok).toBeTruthy();
          await page.goto(url + "/settings?section=instructions");
          await page.getByRole("textbox",{name:"Markdown 指令"}).fill("交付时附核验记录");
          await button("预览变更").click();
          await button("发布新版本").click();
          await expect(page.getByText("当前版本 1 · 对我生效")).toBeVisible();
          await page.goto(url + "/knowledge");
          await button("新建页面").click();
          await page.getByRole("textbox",{name:"标题"}).fill("回答风格");
          await page.getByRole("textbox",{name:"知识内容"}).fill("表格列出风险");
          await button("保存记忆").click();
          await expect(page.getByRole("dialog")).toHaveCount(0);
          await button("放进我的画像").click();
          await expect(button("移出我的画像")).toBeVisible();
          await page.goto(url + "/c");
          await send("整理今天的工作记录");
          await expect(page.getByText("回归任务完成", { exact: true })).toBeVisible();
          thread = new URL(page.url()).pathname;
        }
        await page.goto(url + "/settings?section=profile");
        if (!round) {
          await page.getByLabel("我的称呼").fill("林舟");
          await page.getByLabel("助理风格",{exact:true}).fill("独立判断");
          await button("保存并启用").click()
          await expect(page.getByRole("status")).toContainText("已保存，下轮生效")
          await settingsSection(page,"scope","使用范围")
          await page.getByRole("link",{name:"去知识库"}).click()
          await button("新建页面").click()
          await page.getByRole("textbox",{name:"标题"}).fill("蓝鸟项目")
          await page.getByLabel("知识内容").fill("蓝鸟项目下周二交付")
          await button("保存记忆").click()
          await expect(page.getByRole("dialog")).toHaveCount(0)
        } else {
          await expect(page.getByLabel("我的称呼")).toHaveValue("林舟")
          await settingsSection(page,"scope","使用范围")
          await expect(page.getByRole("switch", { name: "对我生效" })).toBeChecked()
          await settingsSection(page,"instructions","全局指令")
          await expect(page.getByRole("textbox",{name:"Markdown 指令"})).toHaveValue("交付时附核验记录")
          await page.goto(url+"/knowledge")
          await expect(page.getByRole("button",{name:/蓝鸟项目/})).toBeVisible()
          await page.getByRole("button",{name:/回答风格/}).click()
          await expect(button("移出我的画像")).toBeVisible()
        }
        if(round){
          await page.goto(url + thread);
          await runBy(page, { by: "Claude Code" });
          await expect(page.locator("[data-model-node-trigger]")).toContainText("Claude Code");
          const preview = page.locator("[data-tier-trigger]");
          await expect(preview).toContainText("中");
          await send("你知道我是谁吗？蓝鸟项目何时交付？");
          await expect(page.getByText("档案和记忆齐全，已收到上一轮回答", { exact: true })).toBeVisible();
          await expect(preview).toContainText("中");
          await page.goto(url + "/settings?section=scope");
          await page.getByText("对我生效", { exact: true }).click();
          await button("保存设置").click();
          await expect(page.getByRole("status")).toContainText("已保存");
          await page.goto(url + thread);
          // Only hold the refresh of an already loaded thread. Holding the
          // initial detail would block the send itself on a cold page.
          await expect(page.locator('[id^="reply-"] [data-turn-answer]')).toHaveText([
            "回归任务完成", "档案和记忆齐全，已收到上一轮回答",
          ]);
          // The new Claude session may finish over SSE while the detail
          // query still points to the previous session. Force that ordering.
          const detail = url + "/api/v1/threads/" + thread.split("/").at(-1);
          const previous = await (await page.request.get(detail)).json();
          const { promise, resolve: release } = Promise.withResolvers();
          await page.route(detail + "?*", async route => {
            if (route.request().method() === "GET") await promise;
            await route.continue();
          });
          try {
            await send("再确认一次蓝鸟项目");
            await expect.poll(async () => {
              const current = await (await page.request.get(detail)).json();
              return current.session.ID !== previous.session.ID && current.session.Status === "completed";
            }).toBe(true);
          } finally {
            release();
          }
          await expect(page.locator('[id^="reply-"] [data-turn-answer]')).toHaveText([
            "回归任务完成", "档案和记忆齐全，已收到上一轮回答", "未携带档案",
          ]);
          await expect(page.getByText("未携带档案", { exact: true })).toBeVisible();
          await expect(page.locator("main")).not.toContainText(/林舟|下周二交付/);
        }
        await page.goto("about:blank");
      } finally {
        hub.kill("SIGTERM");
        const timer = setTimeout(() => hub.kill("SIGKILL"), 6500);
        try {
          await exit;
        } finally {
          clearTimeout(timer);
        }
      }
    }
  } finally {
    await rm(home, { recursive: true, force: true });
  }
});

// Keeps each conversation on disk and tells what it heard there. It never gets
// done with the work, so only the restart ends that turn.
const remembers = `#!${process.execPath}
const fs = require("node:fs");
const send = msg => console.log(JSON.stringify({jsonrpc:"2.0",...msg}));
let ref;
require("node:readline").createInterface({input: process.stdin}).on("line", line => {
  const {id,method,params}=JSON.parse(line);
  if (method==="initialize") send({id,result:{}});
  if (method==="model/list") send({id,result:{data:[{model:"qa",isDefault:true}]}});
  if (method==="thread/start" || method==="thread/resume") {
    ref=params.threadId || "qa-"+process.pid;
    fs.appendFileSync(process.env.HOME+"/calls", method+" "+ref+"\\n");
    send({id,result:{thread:{id:ref}}});
  }
  if (method==="turn/start") {
    const text=params.input[0].text.split("\\n")[0];
    fs.appendFileSync(process.env.HOME+"/"+ref, text+"；");
    send({method:"turn/started",params:{turn:{id:"tu"}}});
    if (text==="开始改配置") return;
    send({method:"item/completed",params:{item:{type:"agentMessage",text:"听到过："+fs.readFileSync(process.env.HOME+"/"+ref,"utf8")}}});
    send({method:"turn/completed",params:{turn:{id:"tu",status:"completed"}}});
  }
});
`;

test("干到一半 Alex 重启，自己在原来那段对话里接着做；在开着的页面上再说“继续”，接的还是它", async ({ page }, info) => {
  const binary = resolve(process.env.UX_BIN || "./bin/alex");
  const home = await mkdtemp(join(tmpdir(), "alex-continue-"));
  const opts = { cwd: home, env: { PATH: home + ":/usr/bin:/bin", HOME: home, TMPDIR: tmpdir(), ALEX_HOME: home } };
  const calls = async () => (await readFile(join(home, "calls"), "utf8")).trim().split("\n");
  let hub, port = 0;
  const start = async () => {
    let log = "";
    hub = spawn(binary, ["hub", "serve", "--addr", "127.0.0.1:" + port, "--local-harnesses", "codex"], opts);
    hub.stderr.on("data", (b) => (log += b));
    const address = () => log.match(/hub listening on http:\/\/127\.0\.0\.1:(\d+)/)?.[1];
    await expect.poll(address).toBeTruthy();
    port = address();
  };
  const stop = async () => {
    const exit = once(hub, "exit");
    hub.kill("SIGTERM");
    const timer = setTimeout(() => hub.kill("SIGKILL"), 6500);
    await exit;
    clearTimeout(timer);
  };
  const say = async (text) => {
    await page.locator("main textarea").fill(text);
    await page.getByRole("button", { name: "发送消息", exact: true }).click();
  };
  try {
    await writeFile(join(home, "codex"), remembers, { mode: 0o700 });
    execFileSync(binary, ["hub", "init"], opts);
    await start();
    await expect.poll(async () => (await (await page.request.get(`http://127.0.0.1:${port}/api/v1/status`)).json()).nodes_online).toBe(1);
    await page.goto(`http://127.0.0.1:${port}/c`);
    await say("先定下端口用 8080");
    await expect(page.getByText("听到过：先定下端口用 8080；")).toBeVisible();
    const thread = page.url();
    await say("开始改配置");
    await expect(page.getByRole("button", { name: "停止执行", exact: true })).toBeVisible();
    // 按钮比执行器先知道这一轮开始了。要断在干到一半，得等它听到这句。
    const heard = (await calls())[0].split(" ")[1];
    await expect.poll(() => readFile(join(home, heard), "utf8")).toContain("开始改配置；");
    await stop();
    await start();
    // 不用他开口：重启以后自己接着做，前面说过的都还记得。
    await expect(page.getByText("设备重启过，已接着做。")).toHaveCount(1);
    const resumed = /^听到过：先定下端口用 8080；开始改配置；这台设备上的 Alex 程序重启过，[^；]*；/;
    await expect(page.getByText(new RegExp(resumed.source + "$"))).toBeVisible();
    await say("继续");
    await expect(page.getByText(new RegExp(resumed.source + "继续；$"))).toBeVisible();
    await info.attach("conversation", { body: await page.screenshot(), contentType: "image/png" });
    expect(page.url()).toBe(thread);
    const [first, second, ...more] = await calls();
    expect([second, ...more]).toEqual([first.replace("thread/start", "thread/resume")]);
    await page.goto("about:blank");
  } finally {
    await stop();
    await rm(home, { recursive: true, force: true });
  }
});

// Writes down how it was told to work, as the real one would do so.
const obeys = `#!${process.execPath}
const send = msg => console.log(JSON.stringify({jsonrpc:"2.0",...msg}));
require("node:readline").createInterface({input: process.stdin}).on("line", line => {
  const {id,method,params}=JSON.parse(line);
  if (method==="initialize") send({id,result:{}});
  if (method==="model/list") send({id,result:{data:[{model:"qa",isDefault:true}]}});
  if (method==="thread/start" || method==="thread/resume") {
    const {sandbox,approvalPolicy,approvalsReviewer}=params;
    require("node:fs").appendFileSync(process.env.HOME+"/calls", [sandbox,approvalPolicy,approvalsReviewer].join(" ")+"\\n");
    const type={"read-only":"readOnly","workspace-write":"workspaceWrite","danger-full-access":"dangerFullAccess"}[sandbox];
    send({id,result:{thread:{id:params.threadId||"qa-"+process.pid},sandbox:{type},approvalPolicy,approvalsReviewer}});
  }
  if (method==="turn/start") {
    require("node:fs").appendFileSync(process.env.HOME+"/turn-policies", JSON.stringify([params.sandboxPolicy?.type,params.approvalPolicy])+"\\n");
    send({method:"item/completed",params:{item:{type:"agentMessage",text:"回归任务完成"}}});
    send({method:"turn/completed",params:{turn:{status:"completed"}}});
  }
});
`;

test("在设置里选的权限重启后还在，网页和飞书私聊新开的对话都按它启动 Codex", async ({ page }) => {
  test.slow(); // four starts
  const binary = resolve(process.env.UX_BIN || "./bin/alex");
  const home = await mkdtemp(join(tmpdir(), "alex-tier-"));
  const opts = { cwd: home, env: { PATH: home + ":/usr/bin:/bin", HOME: home, TMPDIR: tmpdir(), ALEX_HOME: home } };
  const calls = async () => (await readFile(join(home, "calls"), "utf8")).trim().split("\n");
  const mock = createServer((_, res) => res.setHeader("Content-Type", "application/json").end('{"messages":[]}'));
  await once(mock.listen(0, "127.0.0.1"), "listening");
  const native = { "询问": "read-only on-request user", "自动": "workspace-write on-request auto_review", "完全放开": "danger-full-access never user" };
  const told = [];
  let at = 0;
  try {
    await writeFile(join(home, "codex"), obeys, { mode: 0o700 });
    execFileSync(binary, ["hub", "init"], opts);
    for (const next of ["询问", "完全放开", "自动", ""]) {
      const now = ["完全放开", "询问", "完全放开", "自动"][at];
      let log = "";
      const hub = spawn(binary, ["hub", "serve", "--addr", "127.0.0.1:0", "--local-harnesses", "codex"], opts);
      const exit = once(hub, "exit");
      hub.stderr.on("data", (b) => (log += b));
      try {
        const address = () => log.match(/hub listening on (http:\/\/127\.0\.0\.1:\d+)/)?.[1];
        await expect.poll(address).toBeTruthy();
        const url = address();
        await expect.poll(async () => (await (await page.request.get(url + "/api/v1/status")).json()).nodes_online).toBe(1);
        const feishu = url + "/api/v1/channels/feishu/";
        const headers = { "X-Alex-Web": "1", Origin: url };
        await page.request.put(feishu + "config", { headers, data: { mode: "http", base_url: "http://127.0.0.1:" + mock.address().port, default_tier: "workhorse" } });
        const permission = page.getByRole("radio", { name: new RegExp("^" + now) });
        await page.goto(url + "/settings?section=permission");
        await expect(permission).toBeChecked();

        await page.goto(url + "/c");
        await page.locator("main textarea").fill("整理值班手册");
        await page.getByRole("button", { name: "发送消息", exact: true }).click();
        await expect(page.getByText("回归任务完成", { exact: true })).toBeVisible();
        const said = await page.request.post(feishu + "webhook", { headers, data: { chat_id: "oc_" + at, chat_type: "p2p", sender_id: "ou_qa", message_id: "om_" + at, msg_type: "text", text: "看下今天我能做什么" } });
        await page.goto(url + "/c/" + (await said.json()).thread_id);
        await expect(page.getByText("回归任务完成", { exact: true })).toBeVisible();
        // This HTTP fixture has no signed owner binding. Its first message
        // cannot inherit the implicit owner grant. feishu-day covers the
        // authenticated private chat over the bot connection.
        const hook = at === 0 ? "自动" : now;
        told.push(native[now], native[hook]);
        expect(await calls()).toEqual(told);
        const policies = (await readFile(join(home, "turn-policies"), "utf8")).trim().split("\n").map(line => JSON.parse(line));
        const actual = { "询问": ["readOnly", "on-request"], "自动": ["workspaceWrite", "on-request"], "完全放开": ["dangerFullAccess", "never"] };
        expect(policies.slice(-2)).toEqual([actual[now], actual[hook]]);
        expect(policies).toHaveLength(told.length);

        if (next) {
          await page.goto(url + "/settings?section=permission");
          await page.getByRole("radio", { name: new RegExp("^" + next) }).click();
          if (next === "完全放开") await page.getByRole("alertdialog").getByRole("button", { name: "换到「完全放开」" }).click();
          // The dot moves before Alex has answered; this is the level that it has saved.
          await expect(page.locator(`[data-permission="${{ 询问: "default", 自动: "auto", 完全放开: "bypass" }[next]}"]`)).toBeVisible();
        }
        await page.goto("about:blank");
      } finally {
        hub.kill("SIGTERM");
        const timer = setTimeout(() => hub.kill("SIGKILL"), 6500);
        try {
          await exit;
        } finally {
          clearTimeout(timer);
        }
      }
      at++;
    }
  } finally {
    mock.close();
    await rm(home, { recursive: true, force: true });
  }
});
