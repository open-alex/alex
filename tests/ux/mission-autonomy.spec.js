import { test, expect } from "@playwright/test";
import { spawn, execFileSync } from "node:child_process";
import { once } from "node:events";
import { mkdtemp, writeFile, readFile, rm } from "node:fs/promises";
import { resolve, join } from "node:path";
import { tmpdir } from "node:os";
import { instruct, inGroup, more, openedItem, part } from "./items.js";

// The native Claude adapter talks to a local protocol peer. Only the CLI
// user initiates work. Later decisions depend on evidence from prior turns.
const peer = `#!${process.execPath}
const fs = require('node:fs');
const prompt = process.argv.at(-1);
const plan = process.argv.includes('plan');
let result;
if (!prompt.includes('验证 Alex 的版本显示')) throw Error('missing objective');
if (prompt.includes('人工补查')) {
  result='人工补查执行完毕';
} else if (plan) {
  if (prompt.includes('version-test-passed')) {
    result = {action:'ready',summary:'版本复验通过，等待用户验收'};
  } else {
    result = {action:'work',task:prompt.includes('version-test-failed')?'修正版本再复验':'检查版本',check:'版本显示正确'};
  }
} else {
  if (process.argv.includes('bypassPermissions')) throw Error('unexpected permission');
  const exe=fs.readFileSync(process.env.HOME+'/binary','utf8');
  const actual=require('node:child_process').execFileSync(exe,['version'],{encoding:'utf8'}).split(' ')[1];
  const target='version.txt';
  if (prompt.includes('修正版本再复验')) fs.writeFileSync(target,actual);
  const fixed=fs.readFileSync(target,'utf8')===actual;
  result = {action:fixed?'passed':'failed',summary:fixed?'修复完成':'对照失败',evidence:fixed?'version-test-passed':'version-test-failed'};
}
fs.appendFileSync(process.env.HOME+'/calls',JSON.stringify({plan,result})+'\\n');
const text=JSON.stringify(result);
console.log(JSON.stringify({type:'system',subtype:'init',session_id:'test-'+process.pid}));
console.log(JSON.stringify({type:'assistant',message:{content:[{type:'text',text}]}}));
console.log(JSON.stringify({type:'result',is_error:false,result:text,usage:{input_tokens:10,output_tokens:2}}));
`;

test("事项只交代一次目标，失败后自行纠偏并将两次结果交给用户验收", async ({
  page,
}, info) => {
  test.setTimeout(55000);
  const exe = resolve(process.env.UX_BIN || "./bin/alex");
  const home = await mkdtemp(join(tmpdir(), "alex-autonomy-"));
  const env = { HOME: home, TMPDIR: tmpdir(), ALEX_HOME: home, PATH: home + ":/usr/bin:/bin" };
  const opts = { cwd: home, env };
  const cli = (...args) =>
    execFileSync(exe, args, { ...opts, encoding: "utf8" });
  let hub;
  try {
    cli("hub", "init");
    await writeFile(join(home, "claude"), peer, { mode: 0o700 });
    await writeFile(join(home, "binary"), exe);
    await writeFile(join(home, "version.txt"), "obsolete");
    hub = spawn(
      exe,
      ["hub", "serve", "--addr", "127.0.0.1:0", "--local-harnesses", "cc"],
      opts,
    );
    let log = "";
    hub.stderr.on("data", (b) => (log += b));
    await expect.poll(() => log.includes("hub listening on")).toBe(true);
    const base = log.match(/listening on (http:\/\/127\.0\.0\.1:\d+)/)[1];
    env.ALEX_HUB = base;
    await expect
      .poll(
        async () =>
          (await (await fetch(base + "/api/v1/status")).json()).nodes_online,
      )
      .toBe(1);
    const { mission } = JSON.parse(
      cli(
        "mission",
        "create",
        "--title",
        "版本核对",
        "--goal",
        "验证 Alex 的版本显示",
        "--json",
      ),
    );
    const progress = () =>
      JSON.parse(cli("mission", "progress", mission.ID, "--json"));
    expect(progress()).toMatchObject({
      mission_id: mission.ID,
      revision: 1,
      status: "active",
      state: "idle",
    });
    const start = () =>
      cli(
        "mission",
        "advance",
        "--node",
        "local",
        "--cwd",
        home,
        "--harness",
        "cc",
        "--steps",
        "2",
        "--request-id",
        "same-start",
        mission.ID,
      );
    start();
    const show = () => JSON.parse(cli("mission", "show", mission.ID));
    await expect
      .poll(() => show().mailbox.at(-1)?.advance?.state, { timeout: 35000 })
      .toBe("ready");
    start();
    const d = show();
    expect(cli("mission", "progress", mission.ID)).toContain("版本复验通过");
    expect(d.mission.Status).toBe("active");
    expect(d.workspace.checked).toEqual([]);
    const ready = progress();
    expect(ready).toMatchObject({ state: "ready", status: "active" });
    expect(ready.summary).toContain("版本复验通过");
    expect(ready.next_action).toContain("验收");
    expect(d.mailbox).toHaveLength(5);
    expect(await readFile(join(home, "version.txt"), "utf8")).toBe(
      cli("version").split(" ")[1],
    );
    expect(
      d.mailbox.every((x) => x.reply_message_id && x.command_id === x.id),
    ).toBe(true);
    expect(d.tasks.map((t) => t.Status)).toEqual(["failed", "done"]);
    expect(d.tasks.map((t) => t.Title)).toEqual(["检查版本", "修正版本再复验"]);
    const calls = (await readFile(join(home, "calls"), "utf8"))
      .trim()
      .split("\n")
      .map(JSON.parse);
    expect(calls.map((c) => c.plan)).toEqual([true, false, true, false, true]);
    await info.attach("advance.json", {
      body: JSON.stringify(calls),
      contentType: "application/json",
    });
    await page.goto(base + "/missions/" + mission.ID);
    const run = await part(page, "进展");
    const older = run.getByRole("button", { name: /^更早的/ });
    if (await older.count()) await older.click();
    const shut = run.locator("[data-mail]").getByRole("button", { name: "执行详情" });
    await expect(shut.first()).toBeVisible();
    for (let left = await shut.count(); left > 0; left--) await shut.first().click(); // 打开了的改叫「收起详情」
    await expect(
      page.getByText("version-test-passed", { exact: false }).filter({visible:true}).first(),
    ).toBeVisible();
    await expect(
      page.getByText("version-test-failed", { exact: false }).filter({visible:true}).first(),
    ).toBeVisible();
    await part(page, "验收");
    const complete = page.getByRole("button", {
      name: "验收并完成",
      exact: true,
    });
    await complete.click();
    await expect(openedItem(page)).toHaveAttribute("data-state", "done");
    const delivery = page.getByRole("region", { name: "交付核验" });
    await expect(delivery).toContainText("已标记完成，未核实独立交付");
    await expect(delivery).toContainText("1 个子任务未完成");
    expect(progress()).toMatchObject({
      state: "completed",
      status: "completed",
    });
    await more(page, "重新打开");
    await expect(complete).toBeVisible();
    await expect(delivery).toContainText("有结果，可以看了");
    await expect(delivery).not.toContainText("已标记完成");
    await instruct(page, "人工补查，验证 Alex 的版本显示");
    await expect
      .poll(() => {
        const last = show().mailbox.at(-1);
        return (
          !last.advance &&
          last.status === "done" &&
          last.result.includes("人工补查执行完毕")
        );
      })
      .toBe(true);
    const manual = progress();
    expect(manual.state).not.toBe("ready");
    expect(manual.summary).not.toContain("版本复验通过");
    expect(cli("mission", "progress", mission.ID)).toContain("版本复验通过");
    cli("mission", "revise", "--goal", "核对下一版的输出", mission.ID);
    const revised = progress();
    expect(revised).toMatchObject({
      state: "idle",
      revision: 2,
      status: "active",
    });
    expect(revised.summary).not.toContain("版本复验通过");
    expect(show().mailbox).toHaveLength(6);
    await page.goto(base + "/progress?show=idle");
    const card = inGroup(page, "todo").filter({ hasText: "版本核对" });
    await expect(card).toContainText("第 2 版暂无执行指令");
    await expect(card).not.toContainText(/人工补查|版本复验通过/);
    await expect(page.getByRole("button",{name:"飞书摘要"})).toHaveCount(0);
    const digest=(await (await page.request.get(base+"/api/v1/progress",{headers:{"X-Alex-Web":"1"}})).json()).summary;
    expect(digest).toContain("待开始 · 1　版本核对");
    expect(digest).not.toMatch(/人工补查|版本复验通过/);
    await card.getByRole("button").click();
    await part(page, "进展");
    await expect(
      page.getByText("核对下一版的输出", { exact: true }).first(),
    ).toBeVisible();
    await page.locator("[data-mail]").first().getByRole("button", { name: "执行详情" }).click();
    await expect(page.getByText(/人工补查执行完毕/).filter({visible:true}).first()).toBeVisible();
    await info.attach("progress.json", {
      body: JSON.stringify({ ready, manual, revised }),
      contentType: "application/json",
    });
  } finally {
    if (hub && hub.exitCode === null && hub.signalCode === null) {
      const exit = once(hub, "exit");
      hub.kill();
      const timer = setTimeout(() => hub.kill("SIGKILL"), 5000);
      try {
        await exit;
      } finally {
        clearTimeout(timer);
      }
    }
    await rm(home, { recursive: true, force: true });
  }
});
