// Real Hub + separate Node processes, native Claude adapter with a deterministic
// stdio peer. Only the disposable Hub is killed. No provider or production data.
import { test, expect } from "@playwright/test";
import { execFileSync, spawn } from "node:child_process";
import { once } from "node:events";
import { mkdtemp, readFile, writeFile, rm } from "node:fs/promises";
import { resolve, join } from "node:path";
import { tmpdir } from "node:os";
import { DatabaseSync } from "node:sqlite";
import { openedItem, part } from "./items.js";
import { openFixtureDatabase } from "./fixture-db.js";

const peer = `#!${process.execPath}
const fs = require('node:fs');
if (process.argv.includes('--version')) process.exit(0);
const path = process.env.HOME + '/';
const turn=process.argv.at(-1).includes('alpha')?'alpha':'beta';
fs.appendFileSync(path+'invocations',turn+'\\n');
console.log(JSON.stringify({type:'system',subtype:'init',session_id:'same-native-cli'}));
function finish(){
 if (turn==='alpha'&&!fs.existsSync(path+'release')) return setTimeout(finish,35);
 const result='output-'+turn;
 console.log(JSON.stringify({type:'assistant',message:{content:[{type:'text',text:result}]}}));
 console.log(JSON.stringify({type:'result',is_error:false,result,usage:{input_tokens:10,output_tokens:2}}));
}
finish();
`;

test("G08 事项执行中断开 Hub，离线结果补传且下一条只执行一次", async ({
  page,
}, info) => {
  test.setTimeout(55000);
  const exe = resolve(process.env.UX_BIN || "./bin/alex");
  const home = await mkdtemp(join(tmpdir(), "alex-queue-"));
  const options = {
    cwd: home,
    env: { HOME: home, PATH: home + ":/usr/bin:/bin", TMPDIR: tmpdir(), ALEX_HOME: home },
  };
  let hub, node, base;
  const logs = [];
  const calls = async () =>
    (await readFile(join(home, "invocations"), "utf8").catch(() => ""))
      .trim()
      .split("\n");
  async function stop(child, signal = "SIGTERM") {
    if (!child || child.exitCode !== null || child.signalCode !== null) return;
    const exit = once(child, "exit");
    child.kill(signal);
    const timer = setTimeout(() => child.kill("SIGKILL"), 5000);
    try {
      await exit;
    } finally {
      clearTimeout(timer);
    }
  }
  async function api(path, data, code = 200) {
    const r = await fetch(base + "/api/v1/" + path, {
      method: data ? "POST" : "GET",
      headers: {
        "Content-Type": "application/json",
        Origin: base,
        "X-Alex-Web": "1",
      },
      body: data ? JSON.stringify(data) : undefined,
    });
    expect(r.status, path).toBe(code);
    return r.json();
  }
  async function start() {
    let log = "";
    hub = spawn(
      exe,
      [
        "hub",
        "serve",
        "--local-node=false",
        "--addr",
        base ? new URL(base).host : "127.0.0.1:0",
      ],
      options,
    );
    hub.stderr.on("data", (b) => {
      log += b;
      logs.push(b.toString());
    });
    await expect.poll(() => log.includes("hub listening on")).toBe(true);
    base = log.match(/listening on (http:\/\/127\.0\.0\.1:\d+)/)[1];
  }
  const online = async () =>
    expect
      .poll(async () => (await api("status")).nodes_online, { timeout: 13000 })
      .toBe(1);
  try {
    execFileSync(exe, ["hub", "init"], options);
    await writeFile(join(home, "claude"), peer, { mode: 0o700 });
    await start();
    const pair = await api(
      "nodes/pair/tokens",
      { node_name: "Runner", node_id: "runner" },
      201,
    );
    node = spawn(
      exe,
      [
        "node",
        "up",
        "--node-id",
        "runner",
        "--name",
        "Runner",
        "--hub-url",
        base,
        "--harnesses",
        "cc",
      ],
      {
        ...options,
        env: { ...options.env, ALEX_PAIR_TOKEN: pair.pairing_token },
        stdio: "ignore",
      },
    );
    await online();
    const { mission } = await api("missions", {
      title: "重启核验",
      goal: "复用会话，严格按队列执行",
    });
    const route = "missions/" + mission.ID;
    const first = {
      instruction: "alpha",
      request_id: "qa-first",
      harness: "cc",
      node: "Runner",
    };
    const replies = await Promise.all(
      Array.from({ length: 5 }, () => api(route + "/instruct", first)),
    );
    expect(new Set(replies.map((r) => r.item.id)).size).toBe(1);
    expect(replies.filter((r) => r.dispatched)).toHaveLength(1);
    const one = replies.find((r) => r.dispatched).send_result;
    await expect.poll(calls).toEqual(["alpha"]);
    const second = await api(route + "/instruct", {
      instruction: "beta",
      thread_id: one.thread_id,
      request_id: "qa-second",
      harness: "cc",
      node: "Runner",
    });
    expect(second.dispatched).toBe(false);
    const url = base + "/" + route;
    await page.goto(url);
    await expect(openedItem(page)).toHaveAttribute("data-state", "doing");
    await expect(await part(page, "进展")).toContainText("正在推进");
    await page.goto("about:blank");
    await stop(hub, "SIGKILL");
    await writeFile(join(home, "release"), "go");
    const journal = new DatabaseSync(join(home, "nodes/runner/journal.db"), {
      readOnly: true,
    });
    try {
      await expect
        .poll(
          () =>
            journal
              .prepare(
                "SELECT count(*) n FROM outbound_events WHERE event_type='session.completed' and hub_acked=0",
              )
              .get().n,
        )
        .toBe(1);
      await start();
      await online();
      await expect
        .poll(async () => (await api(route)).mailbox.map((it) => it.status), {
          timeout: 13000,
        })
        .toEqual(["done", "done"]);
      await expect
        .poll(
          () =>
            journal
              .prepare(
                "SELECT count(*) n FROM outbound_events WHERE hub_acked=0",
              )
              .get().n,
        )
        .toBe(0);
      const items = (await api(route)).mailbox;
      expect(items.map((x) => x.session_id)).toEqual([
        one.session_id,
        one.session_id,
      ]);
      expect(items.map((x) => x.result)).toEqual([
        "output-alpha",
        "output-beta",
      ]);
      expect(new Set(items.map((x) => x.reply_message_id)).size).toBe(2);
      const ids = journal
        .prepare(
          "SELECT command_id FROM inbound_commands WHERE kind='hub.dispatch_command' ORDER BY rowid",
        )
        .all()
        .map((x) => x.command_id);
      expect(ids).toEqual(items.map((it) => it.id));
      expect(await calls()).toEqual(["alpha", "beta"]);
      await stop(hub);
      await start();
      await online();
      const repeat = await api(route + "/instruct", first);
      expect(repeat.item.id).toBe(items[0].id);
      expect(repeat.dispatched).toBe(false);
      const conflict = await fetch(base + "/api/v1/" + route + "/instruct", {
        method: "POST",
        body: JSON.stringify({ ...first, instruction: "changed" }),
      });
      expect(conflict.status).toBe(409);
      await page.goto(url);
      const mails = (await part(page, "进展")).locator("[data-mail]");
      await expect(mails).toHaveCount(2);
      for (const one of await mails.all()) await one.getByRole("button", { name: "执行详情" }).click();
      await expect(
        page.getByText("output-alpha", { exact: true }),
      ).toBeVisible();
      await expect(
        page.getByText("output-beta", { exact: true }).first(),
      ).toBeVisible();
      await expect(mails.first()).toContainText("有结果");
      await info.attach("receipts.json", {
        body: JSON.stringify({
          invocations: await calls(),
          ids,
          items: items.map(
            ({ id, thread_id, session_id, reply_message_id, status }) => ({
              id,
              thread_id,
              session_id,
              reply_message_id,
              status,
            }),
          ),
        }),
        contentType: "application/json",
      });
      expect(await calls()).toEqual(["alpha", "beta"]);
      await page.getByRole("link", { name: "定位回复" }).last().click();
      await expect(
        page.locator("#reply-" + items[0].reply_message_id),
      ).toContainText("output-alpha");
      await page.getByRole("button", { name: "返回最新对话" }).click();
      await expect(
        page.getByText("output-beta", { exact: true }),
      ).toBeVisible();
    } finally {
      journal.close();
    }
  } finally {
    await stop(node);
    await stop(hub);
    await info.attach("hub.log", {
      body: logs.join(""),
      contentType: "text/plain",
    });
    await rm(home, { recursive: true, force: true });
  }
});

const goesOn = {
  async 事项页核对(page, { base, route, item, count }) {
    await page.goto(base + "/missions/" + item.mission_id);
    await expect(
      page.getByText("执行结果待核对", { exact: true }),
    ).toBeVisible();
    await part(page, "验收");
    await expect(
      page.getByRole("button", { name: "验收并完成" }),
    ).toBeDisabled();
    await part(page, "进展");
    const no = await fetch(base + route + "/review/" + item.id, {
      method: "POST",
    });
    expect(no.status).toBe(403);
    await page.getByRole("button", { name: "已核对，不重发" }).click();
    await expect(page.locator("[data-mail]").first()).toContainText("已核对");
    await page.reload();
    await expect(page.locator("[data-mail]").first()).toContainText("已核对");
    expect(count()).toBe(1);
  },
  // The conversation says that it broke off. Whoever goes on there has seen that.
  async 对话里按继续(page, { base, thread, count }) {
    await page.goto(base + "/c/" + thread);
    await expect(page.getByText("这一轮没做完就断了")).toBeVisible();
    await page.getByRole("button", { name: "继续", exact: true }).click();
    await expect.poll(count).toBe(2);
    await expect(page.getByText("请先核对结果")).toHaveCount(0);
    await expect(page.getByText("这一轮没做完就断了")).toHaveCount(0);
  },
};
for (const [how, then] of Object.entries(goesOn))
test(`G08 设备与 Hub 同时退出，无回执的指令不重发，${how}后接着用`, async ({
  page,
}) => {
  const exe = resolve(process.env.UX_BIN || "./bin/alex");
  const home = await mkdtemp(join(tmpdir(), "alex-unknown-"));
  const options = {
    cwd: home,
    env: { HOME: home, PATH: "/usr/bin:/bin", TMPDIR: tmpdir(), ALEX_HOME: home },
  };
  let hub, base;
  const start = async () => {
    hub = spawn(
      exe,
      ["hub", "serve", "--addr", "127.0.0.1:0", "--local-harnesses", "fake"],
      options,
    );
    let log = "";
    hub.stderr.on("data", (b) => (log += b));
    await expect.poll(() => log.includes("hub listening on")).toBe(true);
    base = log.match(/listening on (http:\/\/127\.0\.0\.1:\d+)/)[1];
    await expect
      .poll(
        async () =>
          (await (await fetch(base + "/api/v1/status")).json()).nodes_online,
      )
      .toBe(1);
  };
  const stop = async (signal) => {
    if (hub && hub.exitCode === null && hub.signalCode === null) {
      const e = once(hub, "exit");
      hub.kill(signal);
      await e;
    }
  };
  try {
    execFileSync(exe, ["hub", "init"], options);
    await start();
    const { mission } = await (
      await fetch(base + "/api/v1/missions", {
        method: "POST",
        body: JSON.stringify({ title: "待核对回归", goal: "不要重复执行" }),
      })
    ).json();
    const route = "/api/v1/missions/" + mission.ID;
    const result = await (
      await fetch(base + route + "/instruct", {
        method: "POST",
        body: JSON.stringify({
          instruction: "[FAKE:SLOW] unknown",
          request_id: "qa-unknown",
          harness: "fake",
        }),
      })
    ).json();
    const journal = new DatabaseSync(join(home, "nodes/local/journal.db"), {
      readOnly: true,
    });
    const count = () =>
      journal
        .prepare(
          "SELECT count(*) n FROM inbound_commands WHERE kind='hub.dispatch_command'",
        )
        .get().n;
    try {
      await expect.poll(count).toBe(1);
      await stop("SIGKILL");
      // 机器慢时，执行器在这之前已经报到，Alex 就会自己接着做。这里要的是一句回音都没来得及有。
      for (const [file, gone] of [["alex.db", "UPDATE sessions SET cli_session_ref=''"], ["nodes/local/journal.db", "DELETE FROM outbound_events"]]) {
        const db = openFixtureDatabase(join(home, file));
        try { db.exec(gone); } finally { db.close(); }
      }
      await start();
      await then(page, { base, route, item: result.item, thread: result.send_result.thread_id, count });
      const recovered = await (await fetch(base + route)).json();
      expect(recovered.mailbox[0].status).toBe("reviewed");
    } finally {
      journal.close();
    }
  } finally {
    await stop("SIGTERM");
    await rm(home, { recursive: true, force: true });
  }
});
