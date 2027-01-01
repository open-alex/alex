import { test, expect } from "@playwright/test";
import { spawn, execFileSync } from "node:child_process";
import { once } from "node:events";
import { mkdtemp, writeFile, rm } from "node:fs/promises";
import { resolve, join } from "node:path";
import { tmpdir } from "node:os";
import { instruct, inGroup, more, openedItem, part } from "./items.js";

// The native Claude adapter talks to a local protocol peer. What it answers depends on
// what the owner asked for.
const peer = `#!${process.execPath}
const fs = require('node:fs');
const prompt = process.argv.at(-1);
if (!prompt.includes('验证 Alex 的版本显示')) throw Error('missing objective');
const exe=fs.readFileSync(process.env.HOME+'/binary','utf8');
const actual=require('node:child_process').execFileSync(exe,['version'],{encoding:'utf8'}).split(' ')[1];
const text = prompt.includes('人工补查') ? '人工补查执行完毕' : '版本核对过，是 '+actual;
console.log(JSON.stringify({type:'system',subtype:'init',session_id:'test-'+process.pid}));
console.log(JSON.stringify({type:'assistant',message:{content:[{type:'text',text}]}}));
console.log(JSON.stringify({type:'result',is_error:false,result:text,usage:{input_tokens:10,output_tokens:2}}));
`;

test("命令行建的事项在网页上交代、验收、重开和改目标，两边说的进度一致", async ({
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
    const show = () => JSON.parse(cli("mission", "show", mission.ID));
    const sent = await page.request.post(base + "/api/v1/missions/" + mission.ID + "/instruct", {
      headers: { "X-Alex-Web": "1", Origin: base },
      data: { instruction: "检查版本，验证 Alex 的版本显示", node: "local", harness: "cc", cwd: home },
    });
    expect(sent.ok(), await sent.text()).toBeTruthy();
    const answer = "版本核对过，是 " + cli("version").split(" ")[1];
    await expect.poll(() => show().mailbox.at(-1)?.status, { timeout: 35000 }).toBe("done");
    const d = show();
    expect(d.mission.Status).toBe("active");
    expect(d.workspace.checked).toEqual([]);
    expect(d.mailbox).toHaveLength(1);
    expect(d.mailbox.every((x) => x.reply_message_id && x.command_id === x.id)).toBe(true);
    expect(cli("mission", "progress", mission.ID)).toContain(answer);
    const first = progress();
    expect(first).toMatchObject({ state: "idle", status: "active" });
    expect(first.summary).toContain("检查版本");
    expect(first.next_action).toContain("本人查看最新结果");
    await page.goto(base + "/missions/" + mission.ID);
    const run = await part(page, "进展");
    await run.locator("[data-mail]").getByRole("button", { name: "执行详情" }).click();
    await expect(run.locator("[data-execution-result]")).toContainText(answer);
    await part(page, "验收");
    const complete = page.getByRole("button", {
      name: "验收并完成",
      exact: true,
    });
    await complete.click();
    await expect(openedItem(page)).toHaveAttribute("data-state", "done");
    const delivery = page.getByRole("region", { name: "交付核验" });
    await expect(delivery).toContainText("已标记完成，未核实独立交付");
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
          last.status === "done" &&
          last.result.includes("人工补查执行完毕")
        );
      })
      .toBe(true);
    const manual = progress();
    expect(manual.summary).toContain("人工补查");
    expect(manual.summary).not.toContain("检查版本");
    expect(cli("mission", "progress", mission.ID)).toContain(answer);
    cli("mission", "revise", "--goal", "核对下一版的输出", mission.ID);
    const revised = progress();
    expect(revised).toMatchObject({
      state: "idle",
      revision: 2,
      status: "active",
    });
    expect(revised.summary).not.toMatch(/人工补查|检查版本/);
    expect(show().mailbox).toHaveLength(2);
    await page.goto(base + "/progress?show=idle");
    const card = inGroup(page, "todo").filter({ hasText: "版本核对" });
    await expect(card).toContainText("第 2 版暂无执行指令");
    await expect(card).not.toContainText(/人工补查|版本核对过/);
    await expect(page.getByRole("button",{name:"飞书摘要"})).toHaveCount(0);
    const digest=(await (await page.request.get(base+"/api/v1/progress",{headers:{"X-Alex-Web":"1"}})).json()).summary;
    expect(digest).toContain("待开始 · 1　版本核对");
    expect(digest).not.toMatch(/人工补查|版本核对过/);
    await card.getByRole("button").click();
    await part(page, "进展");
    await expect(
      page.getByText("核对下一版的输出", { exact: true }).first(),
    ).toBeVisible();
    await page.locator("[data-mail]").first().getByRole("button", { name: "执行详情" }).click();
    await expect(page.getByText(/人工补查执行完毕/).filter({visible:true}).first()).toBeVisible();
    await info.attach("progress.json", {
      body: JSON.stringify({ first, manual, revised }),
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
