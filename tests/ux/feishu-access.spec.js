import { useEnglish } from "./english.js";
import { createServer } from "node:http";
import { writeFile } from "node:fs/promises";
import { join } from "node:path";
import { once } from "node:events";
import { test, expect, capture, pickFrom } from "./fixture.js";
import { group } from "./groups.js";

const feishu = "/api/v1/channels/feishu/";
/** A group answers or not by the switch on its row. How it answers there is behind the row. */
const answers = (row) => row.getByRole("switch", { name: /里回答$|^Answer in/ });
async function inside(page, row) {
  await row.getByRole("button", { name: /^设置「|^Settings of/ }).click();
  return page.getByRole("dialog");
}
async function leave(page) {
  await page.keyboard.press("Escape");
  await expect(page.getByRole("dialog")).toHaveCount(0);
}

for (const width of [390, 1440]) {
  test(width + "px 没打开的群没有回应，从群聊页打开后才回答，关上又不回答", async ({ page, request }) => {
    test.setTimeout(60_000);
    const g = await group(request, { open: ["oc_kept"], judged: false });
    const config = async () => (await request.get(feishu + "config")).json();
    const heard = (words) => g.said.filter((raw) => raw.includes(words)).length;
    const subscribe = Promise.withResolvers();
    try {
      // 没有本机分类器，回答就没法检查，哪个群都不回答，页面写明。
      await g.asks("发布到哪一步了", "oc_kept");
      await g.asks("帮我把发布分支推一下");
      await page.setViewportSize({ width, height: 900 });
      // The first list starts a background lookup. Let the name arrive
      // before the page has subscribed, so it cannot receive that update.
      if (width === 1440) await page.route("**/api/v1/events", async route => {
        await subscribe.promise;
        await route.continue();
      }, { times: 1 });
      await page.goto("/settings?section=groups");
      const section = page.getByRole("region", { name: "在哪些群里回答" });
      await expect(page.locator("main").getByRole("alert")).toContainText("本机的分类器没有开");
      const ops = section.locator("[data-group=oc_ops]"), kept = section.locator("[data-group=oc_kept]");
      if (width === 1440) {
        await expect(ops).toContainText("没取到群名");
        await expect.poll(async () => {
          const list = await (await request.get("/api/v1/groups")).json();
          return list.groups.find(group => group.chat_id === "oc_ops")?.name;
        }).toBe("发布值班");
        subscribe.resolve();
      }
      await expect(ops).toContainText("发布值班");
      await expect(ops).toContainText("关着");
      await expect(kept).toContainText("开着");
      await ops.scrollIntoViewIfNeeded();
      await capture(page, "groups-no-classifier");
      expect(g.said).toHaveLength(0);

      await g.judges();
      await page.reload();
      await expect(page.locator("main").getByRole("alert")).toHaveCount(0);
      await g.asks("在吗");
      await g.asks("发布到哪一步了", "oc_kept");
      await expect.poll(() => heard("发布到哪一步了")).toBe(1);
      expect(heard("在吗")).toBe(0);
      expect((await (await request.get("/api/v1/threads?groups=only")).json()).threads ?? []).toHaveLength(1);

      await expect(answers(ops)).not.toBeChecked();
      await answers(ops).click();
      await expect(ops).toContainText("@ 它就回答");
      await page.reload();
      await expect(ops).toContainText("@ 它就回答");
      await expect(kept).toContainText("今天 1 次");
      await expect(kept).toContainText("近 7 天 1 次");
      await ops.scrollIntoViewIfNeeded();
      await capture(page, "groups-open");
      expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBe(0);
      expect(await config()).toMatchObject({ allowed_chat_ids: ["oc_kept", "oc_ops"], context_window: 16, base_url: g.base_url });
      await g.asks("灰度到第几批");
      await expect.poll(() => heard("灰度到第几批")).toBe(1);

      // 没有 @ 也答：默认关着，打开写明要的权限，刷新还在。
      const joins = page.getByRole("switch", { name: "没有 @ 也答" });
      const pane = await inside(page, ops);
      await expect(joins).not.toBeChecked();
      await expect(pane).not.toContainText("im:message.group_msg");
      await joins.click();
      await expect(joins).toBeChecked();
      await expect(pane).toContainText("im:message.group_msg");
      await page.reload();
      await expect(ops).toContainText("没有 @ 也答");
      await inside(page, kept);
      await expect(joins).not.toBeChecked();
      await leave(page);
      await inside(page, ops);
      await expect(joins).toBeChecked();
      await capture(page, "groups-unasked");
      expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBe(0);
      await joins.click();
      await expect(joins).not.toBeChecked();
      await leave(page);

      await answers(ops).click();
      await expect(ops).toContainText("关着");
      await expect(kept).toContainText("@ 它就回答");
      await g.asks("还在吗");
      await section.getByRole("button", { name: "全部关掉" }).click();
      await page.getByRole("alertdialog").or(page.getByRole("dialog")).getByRole("button", { name: "全部关掉" }).click();
      await expect(kept).toContainText("关着");
      await expect(section.getByRole("button", { name: "全部关掉" })).toHaveCount(0);
      await g.asks("还在不在", "oc_kept");
      await page.waitForTimeout(500);
      expect(heard("还在吗") + heard("还在不在")).toBe(0);
      expect((await config()).allowed_chat_ids ?? []).toHaveLength(0);
    } finally {
      subscribe.resolve();
      g.close();
    }
  });

  test(width + "px 没填本人账号时连接页说清谁都不理，私聊一句就能认领", async ({ page, request }) => {
    // Saved but never started, so nothing here connects to Feishu.
    const saved = await request.put(feishu + "config", {
      data: { mode: "ws", app_id: "cli_sandbox", app_secret: "sandbox", display_name: "回归机器人" },
    });
    expect(saved.ok()).toBeTruthy();
    await page.setViewportSize({ width, height: 900 });
    await page.goto("/settings?section=feishu");
    const warning = page.getByText("没填你的飞书账号，机器人现在谁都不理");
    await expect(warning).toBeVisible();
    const mine = page.getByRole("button", { name: "这是我" });
    await expect(mine).toHaveCount(0);
    await capture(page, "owner-missing");

    const said = await request.post(feishu + "webhook", {
      data: { chat_id: "oc_dm", chat_type: "p2p", sender_id: "ou_0123456789abcdef", msg_type: "text", message_id: "om_me", text: "今天的口令是青柠" },
    });
    expect((await said.json()).thread_id).toBeFalsy();
    await expect(page.getByText(/今天的口令是青柠/)).toBeVisible({ timeout: 9000 });
    await capture(page, "owner-claim");
    await mine.click();
    await expect(warning).toBeHidden();
    await page.reload();
    await expect(page.getByText("ou_01234••••cdef")).toBeVisible();
    await expect(warning).toBeHidden();
    expect(await (await request.get(feishu + "config")).json()).toMatchObject({
      owner_open_id: "ou_0123456789abcdef", app_id: "cli_sandbox", display_name: "回归机器人", has_app_secret: true,
    });

    // Feishu numbers the same person differently in every app, so moving to
    // another app must ask again instead of locking the owner out quietly.
    await page.route("**" + feishu + "config", (route) => {
      const sent = route.request().method() === "PUT" && { ...route.request().postDataJSON(), start_now: false };
      return route.continue(sent ? { postData: JSON.stringify(sent) } : {});
    });
    await page.getByRole("button", { name: "回归机器人，更多操作" }).click();
    await page.getByRole("menuitem", { name: "编辑配置" }).click();
    await page.getByLabel("App ID").fill("cli_another");
    await page.getByRole("button", { name: /保存并启动/ }).click();
    await expect(warning).toBeVisible();
  });

  test(width + "px 换过机器人后本人也被拒，连接页说清并能改成新账号，再换接法会重新问", async ({ page, request }) => {
    const mock = createServer((_, res) => {
      res.setHeader("content-type", "application/json");
      res.end(JSON.stringify({ messages: [] }));
    });
    mock.listen(0, "127.0.0.1");
    await once(mock, "listening");
    try {
      const base_url = "http://127.0.0.1:" + mock.address().port;
      const saved = await request.put(feishu + "config", {
        data: { enabled: true, mode: "http", base_url, default_tier: "workhorse", owner_open_id: "ou_last_app_00000001" },
      });
      expect(saved.ok()).toBeTruthy();
      let asked = 0;
      const iSay = async (text) => {
        const res = await request.post(feishu + "webhook", {
          data: { chat_id: "oc_dm", chat_type: "p2p", sender_id: "ou_0123456789abcdef", msg_type: "text", message_id: "om_" + ++asked, text },
        });
        expect(res.ok()).toBeTruthy();
        return (await res.json()).thread_id;
      };
      await page.setViewportSize({ width, height: 900 });
      await page.goto("/settings?section=feishu");
      const refused = page.getByRole("alert").filter({ hasText: "有人私聊机器人，它没有回答" });
      await expect(page.getByText("ou_last_••••0001")).toBeVisible();
      await expect(refused).toHaveCount(0);

      expect(await iSay("今天的口令是青柠")).toBeFalsy();
      await expect(refused).toContainText("今天的口令是青柠", { timeout: 12000 });
      await expect(refused).toContainText("不是你说的别点");
      await capture(page, "owner-changed");
      await refused.getByRole("button", { name: "这是我" }).click();
      await expect(refused).toBeHidden();
      expect(await (await request.get(feishu + "config")).json()).toMatchObject({ owner_open_id: "ou_0123456789abcdef", mode: "http", base_url });
      expect(await iSay("列一下仓库")).toBeTruthy();

      // lark-cli brings its own app, where the same person has another number.
      await page.route("**" + feishu + "config", (route) => {
        const sent = route.request().method() === "PUT" && { ...route.request().postDataJSON(), start_now: false };
        return route.continue(sent ? { postData: JSON.stringify(sent) } : {});
      });
      await page.getByRole("button", { name: "Alex 飞书机器人，更多操作" }).click();
      await page.getByRole("menuitem", { name: "编辑配置" }).click();
      // It is not the usual way in, so that part is open already.
      await page.getByRole("combobox", { name: "运行模式" }).click();
      await page.getByRole("option", { name: /lark-cli/ }).click();
      await page.getByRole("button", { name: /保存并启动/ }).click();
      await expect(page.getByText("没填你的飞书账号，机器人现在谁都不理")).toBeVisible();
      expect((await (await request.get(feishu + "config")).json()).owner_open_id ?? "").toBe("");
    } finally {
      mock.close();
    }
  });
}

test("个人档案和群发言身份分开，静默选择刷新后仍生效", async ({ page, request }) => {
  const g = await group(request);
  try {
    for (const width of [390, 1440]) {
      await page.setViewportSize({ width, height: 880 });
      await page.goto("/settings?section=mine");
      await expect(page.getByText("和机器人的群聊权限分开", { exact: false })).toBeVisible();
      await page.getByRole("button", { name: "加一个来源" }).click();
      await expect(page.getByLabel("采集设备")).toBeVisible();
      await expect(page.getByRole("button", { name: "核对授权范围" })).toBeDisabled();
      await page.goto("/settings?section=groups");
      const row = page.locator("[data-group=oc_ops]"), voice = page.getByRole("combobox", { name: "本群发言身份" });
      await inside(page, row);
      await pickFrom(page, "本群发言身份", "所有机器人静默");
      await expect(row).toContainText("全群静默");
      await page.reload();
      await inside(page, row);
      await expect(voice).toHaveText("所有机器人静默");
      await g.asks("不要在这里说话");
      await pickFrom(page, "本群发言身份", "仅此机器人");
      await expect(voice).toHaveText("仅此机器人");
      await expect(row).not.toContainText("全群静默");
      await capture(page, "feishu-voice-" + width);
    }
    expect(g.said.join()).not.toContain("不要在这里说话");
  } finally {
    g.close();
  }
});

test("英文群聊页开启免提及后仅当前群生效，刷新后可关闭", async ({ page, request }) => {
  await useEnglish(request);
  const g = await group(request, { open: ["oc_kept", "oc_ops"] });
  try {
    await page.goto("/settings?section=groups");
    const area = page.getByRole("region", { name: "Groups it answers in" });
    const row = (id) => area.locator("[data-group=" + id + "]"), toggle = page.getByRole("switch", { name: "Answer without a mention" });
    await inside(page, row("oc_ops"));
    await toggle.click();
    await expect(toggle).toBeChecked();
    await page.reload();
    await inside(page, row("oc_kept"));
    await expect(toggle).not.toBeChecked();
    await leave(page);
    await inside(page, row("oc_ops"));
    await expect(toggle).toBeChecked();
    await expect(page.getByRole("dialog")).toContainText("im:message.group_msg");
    await capture(page, "unasked-en");
    await toggle.click();
    await expect(toggle).not.toBeChecked();
  } finally {
    g.close();
  }
});

test("OpenLark 来源选择只显示本机登记的名称，未授权不归档", async ({ page, hubHome }) => {
  const calls = [];
  page.on("request", req => {
    if (req.url().endsWith(feishu + "personal")) calls.push(req.postDataJSON().Action);
  });
  await page.goto("/settings?section=mine");
  await page.getByRole("button", { name: "加一个来源" }).click();
  await pickFrom(page, "采集设备", "local");
  await expect(page.getByText("这台设备还没有只读来源", { exact: false })).toBeVisible();
  await expect(page.getByText(/登记 LarkAgentX 只读插件/)).toBeVisible();
  const dir = join(hubHome, "nodes", "local");
  await writeFile(join(dir, "feishu-sources.json"), JSON.stringify([
    { Name: "LarkAgentX", Provider: "larkagentx", Socket: "missing-reader.sock" },
    { Name: "OpenLark 试点", Provider: "openlark", TokenFile: "missing-reader.token", URL: "ws://127.0.0.1:1/v0/agent" },
  ]), { mode: 0o600 });
  await page.getByRole("button", { name: "重新查找" }).click();
  const source = page.getByRole("combobox", { name: "来源名称" });
  await expect(source).toBeEnabled();
  await pickFrom(page, "来源名称", "OpenLark 试点");
  expect(calls).not.toContain("preview");
  await page.getByRole("button", { name: "核对授权范围" }).click();
  await expect(page.getByText("设备离线、来源未授权或账号已变化", { exact: false })).toBeVisible();
  await expect(page.getByText("确认并开启归档")).toHaveCount(0);
  await expect(page.locator("body")).not.toContainText("missing-reader.token");
  await pickFrom(page, "来源名称", "LarkAgentX");
  await expect(page.getByText("设备离线、来源未授权或账号已变化", { exact: false })).toHaveCount(0);
  await page.getByRole("button", { name: "核对授权范围" }).click();
  await expect(page.getByText("设备离线、来源未授权或账号已变化", { exact: false })).toBeVisible();
  await expect(page.getByText("确认并开启归档")).toHaveCount(0);
  await expect(page.locator("body")).not.toContainText("missing-reader.sock");
  expect(calls).not.toContain("bind");
});

test("OpenLark 分开显示实时进度和历史核对，明确缺口后仍暂停", async ({ page }) => {
  const fixture = {
    ID: "example", Binding: { Name: "个人试点", Provider: "openlark", HistoryDays: 7, Tenant: "demo", Account: "test" },
    Enabled: true, Days: 30, Agent: false, Rule: {}, Gap: true, Updated: Date.now(),
    Coverage: {
      Sequence: "9007199254740995", Head: "9007199254740999",
      GapCount: 1, GapFrom: "9007199254740993", GapTo: "9007199254740994",
      HistoryPending: true, HistoryPages: 3, LastCheck: Date.now(), CheckedRecords: 17,
    },
  };
  await page.route("**/api/v1/channels/feishu/personal", route => route.fulfill({ json: { Sources: [fixture], Devices: [] } }));
  for (const width of [390, 1440]) {
    await page.setViewportSize({ width, height: 860 });
    await page.goto("/settings?section=mine");
    await page.getByRole("button", { name: "打开 个人试点" }).click();
    await expect(page.getByText("来源记录有缺口，自动处理已暂停。")).toBeVisible();
    await page.getByRole("button", { name: "同步与缺口核对" }).click();
    await expect(page.getByText("9007199254740993 至 9007199254740994", { exact: false })).toBeVisible();
    await expect(page.getByText("正在补历史，已保存 3 页。")).toBeVisible();
    await expect(page.getByText("读取 17 条记录", { exact: false })).toBeVisible();
    await expect(page.getByText("自动处理将保持暂停", { exact: false })).toBeVisible();
    expect(await page.getByRole("dialog").evaluate(el => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(1);
    await capture(page, "openlark-recovery-" + width);
  }
});

test("在线查询和本地档案分开，私有知识须经本人核对且可以取消", async ({ page }) => {
  const s = {
    ID: "s", Binding: { Name: "OpenLark 试点", Provider: "openlark", Account: "demo", Tenant: "test", HistoryDays: 3 },
    Days: 7, Enabled: true, Agent: true, Rule: {}, Updated: Date.now(),
  };
  const local = {
    ID: "m", Key: "record", At: Date.now(), Chat: "123", Sender: "456", Text: "原文：下周二演练",
    Task: "draft", Draft: "周二有一次演练", Review: "v1", NoteID: "",
  };
  const actions = [];
  await page.route("**/api/v1/channels/feishu/personal", async route => {
    const q = route.request().postDataJSON();
    actions.push(q.Action);
    let result = {};
    switch (q.Action) {
      case "list": result = { Sources: [s], Devices: [] }; break;
      case "search": result = { Records: [local] }; break;
      case "online":
        expect(q.Chat).toBe("123");
        expect(q.Query).toBe("演练");
        result = { Live: [{ ID: "other", At: Date.now(), Chat: q.Chat, Sender: "456", Text: "本次在线核实结果" }] };
        break;
      case "keep-note":
        expect(q.Review).toBe("v1");
        expect(q.Key).toBe(local.Key);
        local.NoteID = "fsnote_1";
        break;
      case "library":
        result = { Notes: local.NoteID ? [{ Name: s.Binding.Name, NoteID: local.NoteID, Key: local.Key, Source: "s", Content: local.Draft, At: local.At, Excerpt: local.Text, Chat: local.Chat, Object: local.ID }] : [] };
        break;
      case "remove-note":
        expect(q.NoteID).toBe(local.NoteID);
        local.NoteID = "";
        break;
      default: throw new Error("unexpected personal action " + q.Action);
    }
    await route.fulfill({ json: result });
  });
  for (const width of [390, 1440]) {
    actions.length = 0;
    await page.setViewportSize({ width, height: 870 });
    await page.goto("/settings?section=mine");
    await page.getByRole("button", { name: "打开 OpenLark 试点" }).click();
    await page.getByRole("button", { name: "查档案", exact: true }).click();
    await expect(page.getByText(local.Text, { exact: true })).toBeVisible();
    expect(actions).not.toContain("online");
    await page.getByRole("button", { name: "在线搜索 · OpenLark MCP" }).click();
    await page.getByLabel("会话编号", { exact: true }).fill("123");
    await page.getByLabel("在线关键词").fill("演练");
    await page.getByRole("button", { name: "在线查询", exact: true }).click();
    await expect(page.getByText("本次在线核实结果")).toBeVisible();
    expect(actions).not.toContain("keep-note");
    await page.getByRole("button", { name: "已核对，收录为飞书私有知识" }).click();
    await expect(page.getByRole("button", { name: "取消收录，保留原文" })).toBeVisible();
    await page.goto("/knowledge?view=from&sec=feishu");
    await expect(page.getByText(local.Draft, { exact: true })).toBeVisible();
    await page.getByText("核对原文片段", { exact: true }).click();
    await expect(page.getByText(local.Text, { exact: true })).toBeVisible();
    await expect(page.getByText("本次在线核实结果")).toHaveCount(0);
    expect(await page.locator("main").evaluate(el => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(1);
    await capture(page, "feishu-note-" + width);
    await page.locator("[data-feishu-note]").getByRole("button", { name: /更多操作/ }).click();
    await page.getByRole("menuitem", { name: "取消收录，保留原文" }).click();
    await expect(page.getByText(local.Draft, { exact: true })).toHaveCount(0);
  }
});

/** Alex with a source bound to a pretended Feishu, and a way to have somebody say something there.
 *  team adds the example source beside it, as a second app that numbers everything alike. */
async function bindFixture(page, hubHome, { team = false } = {}) {
  const { spawn } = await import("node:child_process");
  const { stat, chmod, appendFile } = await import("node:fs/promises");
  const { fileURLToPath } = await import("node:url");
  const dir = join(hubHome, "nodes", "local");
  await chmod(dir, 0o700);
  await writeFile(join(dir, "feishu-sources.json"), JSON.stringify([{ Name: "LarkAgentX", Provider: "larkagentx", Socket: "lx.sock", Chats: ["room", "pair"] }, ...(team ? [{ Name: "team", Provider: "messages", Socket: "team.sock" }] : [])]), { mode: 0o600 });
  // What Feishu hands over on connecting calls him as well. On a slow machine that came after he had pressed 开始整理.
  await writeFile(join(dir, "lark-says.jsonl"), "");
  const base = new URL(".", import.meta.url);
  const fixture = fileURLToPath(new URL(base.pathname.endsWith("/tests/ux/") ? "../../plugins/larkagentx/test_source.py" : "./larkagentx/test_source.py", base));
  const proc = spawn("python3", ["-B", fixture, "--fixture", dir], { stdio: "inherit" });
  await Promise.race([
    expect.poll(() => stat(join(dir, "lx.sock")).then(s => s.isSocket(), () => false)).toBe(true),
    once(proc, "exit").then(([code]) => { throw new Error(`LarkAgentX fixture exited before startup (${code})`); }),
  ]);
  let second;
  if (team) {
    await writeFile(join(dir, "team.example.json"), JSON.stringify({ App: { ID: "slack", Name: "Slack", Open: "https://slack.test/c/{chat}", Marks: ["to_me", "private"] }, Chats: { room: "release" }, People: { user: "Mia" } }));
    await writeFile(join(dir, "team.jsonl"), "");
    const example = fileURLToPath(new URL(base.pathname.endsWith("/tests/ux/") ? "../../plugins/messages-example/source.py" : "./messages-example/source.py", base));
    second = spawn("python3", ["-B", example, "--node-dir", dir, "--name", "team"], { stdio: "inherit" });
    await expect.poll(() => stat(join(dir, "team.sock")).then(s => s.isSocket(), () => false)).toBe(true);
  }
  const ask = (data) => page.evaluate(async (body) => {
    const r = await fetch("/api/v1/channels/feishu/personal", { method: "POST", headers: { "Content-Type": "application/json", "X-Alex-Web": "1" }, body: JSON.stringify(body) });
    if (!r.ok) throw new Error(await r.text());
    return r.json();
  }, data);
  for (const Name of ["LarkAgentX", ...(team ? ["team"] : [])]) {
    const Node = (await ask({ Action: "list" })).Devices[0].ID, { Preview } = await ask({ Action: "preview", Node, Name });
    await ask({ Action: "bind", Node, Name, Pin: Preview.Pin, Days: 30 });
  }
  let n = 100;
  return {
    says: async (...list) => {
      const made = list.map((it) => ({ msg_id: String(++n), from_id: "user", chat_id: "room", ...it }));
      await appendFile(join(dir, "lark-says.jsonl"), made.map((it) => JSON.stringify(it) + "\n").join(""));
      return made.map((it) => it.msg_id);
    },
    saysInTeam: (it) => appendFile(join(dir, "team.jsonl"), JSON.stringify({ ID: String(++n), Chat: "room", Sender: "user", ...it }) + "\n"),
    stopFeishu: async () => { if (proc.exitCode === null && proc.kill()) await once(proc, "exit"); },
    stop: async () => { for (const it of [proc, second]) if (it && it.exitCode === null && it.kill()) await once(it, "exit"); },
  };
}

test.describe("从域名进来", () => {
  test.use({ entry: "domain" });
  test("接上消息来源才有「消息」，@我的和私聊整理成等你回的事，能挑答法、收起、放回；在飞书里回了就自己消失，重点群只留要紧的", async ({ page, hubHome, request }) => {
    test.setTimeout(150_000);
    expect((await request.put("/api/v1/tiers/fast", { data: { candidates: [{ harness: "fake" }] } })).ok()).toBe(true);
    await page.goto("/");
    // Nothing is attached: no page for it in the menu, nor in the search.
    const entry = page.locator(".hm-nav").getByRole("link", { name: "消息", exact: true });
    await expect(page.locator(".hm-nav").getByRole("link", { name: "项目", exact: true })).toBeVisible();
    await expect(entry).toHaveCount(0);
    await page.goto("/messages");
    await expect(page.getByText("还没接上消息来源")).toBeVisible();
    await expect(page.getByRole("link", { name: "去接上" })).toHaveAttribute("href", "/settings?section=mine");
    const feishu = await bindFixture(page, hubHome);
    try {
      // It comes by itself, where the page is open already.
      await expect(entry).toBeVisible();
      await entry.click();
      await expect(page).toHaveURL(/\/messages$/);
      // Nothing goes to a model before he starts it, and he is told to which.
      await expect(page.getByText(/从现在起的消息会交给模型/)).toBeVisible();
      await expect(page.getByText("让 Alex 替你看飞书")).toBeVisible();
      await capture(page, "messages-start");
      await page.getByRole("button", { name: "开始整理" }).click();
      await expect(page.getByText("没有要你看的")).toBeVisible();

      const [asked] = await feishu.says({ content: "今晚能切流吗？", at_me: true }, { content: "大家中午吃什么" }, { chat_id: "pair", content: "在吗" }, { chat_id: "pair", content: "帮我批一下扩容单" }, { from_id: "bot", content: "巡检一切正常" });
      const cards = page.locator("[data-matter]"), switchover = page.locator("[data-matter=at]"), approve = page.locator("[data-matter=dm]");
      const waits = page.getByRole("region", { name: "等你回", exact: true }), know = page.getByRole("region", { name: "知道就行", exact: true });
      await expect(cards).toHaveCount(2, { timeout: 60_000 });
      await expect(waits.locator("[data-matter]")).toHaveCount(2);
      await expect(switchover).toContainText("今晚能切流吗？");
      await expect(switchover).toContainText("小周 · 彩排群 · @你");
      await expect(switchover.getByTitle("飞书")).toBeVisible();
      await expect(page.getByRole("radiogroup", { name: "来自" }), "只有一个来源，不用挑").toHaveCount(0);

      // Several messages in a row are one matter. What he could answer is there without opening anything.
      await expect(approve).toContainText("小周 · 私聊");
      await expect(approve).toContainText("「在吗」「帮我批一下扩容单」");
      await expect(approve.getByText("收到，我看一下。")).toBeVisible();
      await expect(approve).not.toContainText("大家中午吃什么");

      // What is his to decide comes with the ways to decide it.
      await expect(switchover.getByText("可以，就这么办。")).toBeVisible();
      await switchover.getByRole("radio", { name: "先不" }).click();
      await expect(switchover.getByText("先等等，明天给你准信。")).toBeVisible();
      await switchover.getByRole("button", { name: "改一改" }).click();
      await switchover.getByLabel("回复内容").fill("后天再切");
      await page.context().grantPermissions(["clipboard-read", "clipboard-write"]);
      await page.evaluate(() => { window.open = (to) => { window.went = to; return null; }; });
      await switchover.getByRole("button", { name: "复制，去飞书回" }).click();
      await expect.poll(() => page.evaluate(() => window.went)).toBe("https://applink.feishu.cn/client/chat/open?openChatId=oc_room");
      expect(await page.evaluate(() => navigator.clipboard.readText())).toBe("后天再切");

      // Put away by mistake, it comes back.
      await approve.getByRole("button", { name: "不用回" }).click();
      await expect(approve).toHaveCount(0);
      await page.getByRole("button", { name: "放回去" }).click();
      await expect(approve).toHaveCount(1);

      // He answers in Feishu, and it is no longer among what waits for him.
      await feishu.says({ from_id: "me", parent_id: asked, content: "可以" });
      await expect(switchover).toHaveCount(0, { timeout: 20_000 });
      await feishu.says({ from_id: "me", chat_id: "pair", content: "批了" });
      await expect(cards).toHaveCount(0, { timeout: 20_000 });

      // A group is picked by its name, with what to look for in it.
      await page.getByRole("button", { name: "关注什么" }).click();
      const drawer = page.getByRole("dialog", { name: "关注什么" });
      await drawer.getByRole("button", { name: "添加群" }).click();
      const room = page.getByRole("dialog", { name: "添加重点群" });
      await room.getByRole("combobox", { name: "哪个群" }).click();
      await page.getByPlaceholder("搜群名或编号").fill("彩排");
      await expect(page.getByRole("option")).toHaveCount(1); // and no direct chat
      await page.getByRole("option", { name: /彩排群/ }).click();
      await room.getByLabel("留意什么").fill("只看割接");
      await room.getByRole("button", { name: "关注这个群" }).click();
      await expect(room).toHaveCount(0);
      await expect(drawer.getByText("彩排群")).toBeVisible();
      await expect(drawer.getByText("只看割接")).toBeVisible();
      await expect(drawer.getByText(/今天问了 \d+ 次/)).toBeVisible();
      await drawer.getByRole("switch", { name: "私聊我的" }).click();
      await expect(drawer.getByRole("switch", { name: "私聊我的" })).not.toBeChecked();
      await page.reload();
      await page.getByRole("button", { name: "关注什么" }).click();
      await expect(drawer.getByRole("switch", { name: "私聊我的" })).not.toBeChecked();
      await expect(drawer.getByRole("switch", { name: "@我的" })).toBeChecked();
      await expect(drawer.getByText("彩排群")).toBeVisible();
      await page.keyboard.press("Escape");

      // Who calls him in a group he watches, and next to it what else went on there: one does not
      // take the place of the other. Somebody else being called there is not him.
      await feishu.says({ content: "复盘文档你看了吗？", at_me: true });
      await expect(waits.locator("[data-matter=at]")).toHaveCount(1, { timeout: 60_000 });
      await feishu.says(...Array.from({ length: 29 }, (_, i) => ({ content: `闲聊 ${i}` })), { content: "要紧：@小王 割接单得补一个" });
      const other = know.locator("[data-matter=room]");
      await expect(other).toHaveCount(1, { timeout: 60_000 });
      await expect(waits.locator("[data-matter]")).toHaveCount(1);
      await expect(know.getByRole("region", { name: "彩排群" })).toBeVisible();
      await expect(other.getByText("小周", { exact: true }), "原话先收着").toHaveCount(0);
      await other.getByRole("button", { expanded: false }).click();
      await expect(other.getByText("小周", { exact: true })).toBeVisible();

      // An old link of a notice opens the same matter, and the phone has all of it in one column.
      const { Matters } = await page.evaluate(async () => (await fetch("/api/v1/channels/feishu/personal", { method: "POST", headers: { "Content-Type": "application/json", "X-Alex-Web": "1" }, body: JSON.stringify({ Action: "matters" }) })).json());
      const called = Matters.find((m) => m.Kind === "at").ID;
      await page.setViewportSize({ width: 390, height: 844 });
      await page.goto("/feishu?at=" + called);
      await expect(page).toHaveURL("/messages?at=" + called);
      await expect(waits.locator("[data-matter=at]")).toBeInViewport();
      await expect(page.getByRole("navigation", { name: "页面", exact: true }).getByRole("link", { name: "消息" })).toHaveAttribute("aria-current", "page");
      expect(await page.locator("main").evaluate(el => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(1);
      await know.getByRole("button", { name: "知道了" }).first().click();
      await expect(know).toHaveCount(0);
      await waits.getByRole("button", { name: "不用回" }).click();
      await expect(page.getByText(/链接里的那件事不在这里了/)).toBeVisible();
    } finally {
      await feishu.stop();
    }
  });
});

test("照接入说明写的第二个来源和飞书同时收：编号一样也不串，飞书断了另一个照收", async ({ page, hubHome, request }) => {
  test.setTimeout(120_000);
  expect((await request.put("/api/v1/tiers/fast", { data: { candidates: [{ harness: "fake" }] } })).ok()).toBe(true);
  await page.goto("/messages");
  const both = await bindFixture(page, hubHome, { team: true });
  try {
    await page.getByRole("button", { name: "关注什么" }).click();
    const drawer = page.getByRole("dialog", { name: "关注什么" });
    for (const app of ["飞书", "Slack"]) {
      await drawer.getByRole("radio", { name: app }).click();
      await drawer.getByRole("switch", { name: "@我的" }).click();
      await expect(drawer.getByRole("switch", { name: "@我的" })).toBeChecked();
    }
    await page.keyboard.press("Escape");
    await both.says({ content: "飞书里的问题？", at_me: true });
    await both.saysInTeam({ Text: "Slack 里的问题？", ToMe: true });
    const cards = page.getByRole("region", { name: "等你回", exact: true }).locator("[data-matter]");
    await expect(cards).toHaveCount(2, { timeout: 60_000 });
    const one = cards.filter({ hasText: "飞书里的问题？" }), two = cards.filter({ hasText: "Slack 里的问题？" });
    await expect(one).toContainText("小周 · 彩排群 · @你");
    await expect(one).not.toContainText("Slack 里的问题");
    await expect(two).toContainText("Mia · release · @你");
    await expect(two.getByRole("button", { name: "复制，去 Slack 回" }).or(two.getByRole("button", { name: "复制，去Slack回" }))).toBeVisible();
    await capture(page, "messages-two-sources");
    await both.stopFeishu();
    await both.saysInTeam({ Text: "Slack 又来一条", Chat: "other", ToMe: true });
    await expect(cards).toHaveCount(3, { timeout: 60_000 });
    await expect(page.getByText(/飞书那边断开了，正在重连/)).toBeVisible();
    await expect(page.getByText(/Slack那边断开了/)).toHaveCount(0);
    await expect(one).toBeVisible();
  } finally { await both.stop(); }
});

test("几个应用的消息放在一页，各自标明来自哪里，能只看一个，收起时各归各", async ({ page }) => {
  const at = Date.now(), msg = (Key, Sender, SenderName, Text, more = {}) => ({ Key, ID: Key, Kind: "message", Chat: "c1", ChatName: "缓存迁移推进群", Sender, SenderName, SenderIs: "user", At: at - 60_000, Text, Shown: Text, Transfer: {}, ...more });
  const source = (ID, App) => ({ ID, App, Binding: { Name: ID, Provider: App.ID, LiveOnly: true, Account: "me", Tenant: "t" }, Enabled: true, Days: 30, Watch: { At: true, Direct: true }, Called: {} });
  const feishu = { ID: "feishu", Name: "飞书", Marks: ["to_me", "private"] }, slack = { ID: "slack", Name: "Slack", Marks: ["to_me"] };
  let Matters = [
    { ID: "a", Source: "one", App: feishu, Link: "https://applink.feishu.cn/x", Kind: "at", Title: "今晚 22 点能不能切流？", Need: true, At: at, Replies: [{ When: "可以", Text: "可以，22 点开始。切之前在群里说一声，我盯着。" }, { When: "先不", Text: "先等等，我看完压测再定。" }], Messages: [msg("m1", "zhou", "小周", "压测过了，今晚能切流吗？窗口是 22:00 到 23:00")] },
    { ID: "b", Source: "two", App: slack, Kind: "dm", Title: "评审时间要你确认", Need: true, At: at - 1000, Replies: [{ When: "", Text: "可以，周三下午我有空。" }], Messages: [msg("m2", "mia", "Mia", "在吗", { Chat: "c2", ChatName: "", Private: true }), msg("m3", "mia", "Mia", "评审挪到周三下午行不行？", { Chat: "c2", ChatName: "", Private: true })] },
    { ID: "c", Source: "one", App: feishu, Link: "https://applink.feishu.cn/y", Kind: "room", Title: "华东集群内存涨到 82%，还没自动恢复", Need: false, At: at, Messages: [msg("m4", "bot", "巡检", "内存 82%", { Chat: "c3", ChatName: "巡检告警群", SenderIs: "bot" })] },
    { ID: "d", Source: "one", App: feishu, Link: "https://applink.feishu.cn/y", Kind: "room", Title: "备份任务延迟 40 分钟，已补跑完", Need: false, At: at - 9000, Messages: [msg("m5", "li", "小李", "补跑完了", { Chat: "c3", ChatName: "巡检告警群" })] },
    { ID: "e", Source: "two", App: slack, Kind: "room", Title: "新旧套餐额度算法不同，要看购买时间", Need: false, At: at - 20_000, Messages: ["新版的额度好像合并了，旧的还是分开的", "搞不懂这个会员体系", "估计看什么时候买的", "老套餐还在", "新买的按新的算", "那我明天问问", "好"].map((words, i) => msg("n" + i, ["chen", "yong", "shen"][i % 3], ["小陈", "阿勇", "沈同学"][i % 3], words, { Chat: "c1", ChatName: "工具交流群" })) },
  ];
  const settled = [];
  await page.route("**/api/v1/settings/layout", async (route) => { const r = await route.fetch(); await route.fulfill({ response: r, json: { ...(await r.json()), messages: true } }); });
  await page.route("**/api/v1/channels/feishu/personal", (route) => {
    const q = route.request().postDataJSON();
    if (q.Action === "matter-done") { settled.push([q.ID, q.MatterID]); Matters = Matters.filter((m) => m.ID !== q.MatterID); }
    return route.fulfill({ json: { Sources: [source("one", feishu), source("two", slack)], Devices: [], Writer: { Node: "n", Harness: "fake", Model: "m" }, Matters } });
  });
  const waits = page.getByRole("region", { name: "等你回", exact: true }), know = page.getByRole("region", { name: "知道就行", exact: true }), from = page.getByRole("radiogroup", { name: "来自" });
  for (const width of [1440, 390]) {
    await page.setViewportSize({ width, height: 900 });
    await page.goto("/messages");
    await expect(waits.locator("[data-matter]")).toHaveCount(2);
    await expect(waits.getByText("复制，去飞书回")).toBeVisible();
    await expect(waits.getByTitle("Slack")).toBeVisible();
    await expect(know.getByRole("region")).toHaveCount(2); // one for each group, though both apps number theirs alike
    const talk = know.locator("[data-matter]").filter({ hasText: "新旧套餐" });
    await talk.getByRole("button", { expanded: false }).click();
    await expect(talk.getByText("老套餐还在")).toBeVisible();
    await expect(talk.getByText("那我明天问问")).toHaveCount(0);
    for (const scheme of ["light", "dark"]) {
      await page.emulateMedia({ colorScheme: scheme });
      await page.waitForTimeout(400); // the colours go over into each other
      await page.evaluate(() => document.querySelector(".k-scroll-pane").scrollTo(0, 0));
      await capture(page, `messages-${width}-${scheme}`);
    }
    await talk.getByRole("button", { name: "看全部 7 条" }).click();
    await expect(talk.getByText("那我明天问问")).toBeVisible();
    expect(await page.locator("main").evaluate((el) => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(1);
    if (width > 768) {
      const [left, right] = [await waits.boundingBox(), await know.boundingBox()];
      expect(right.x, "并排").toBeGreaterThan(left.x + left.width);
    } else expect((await know.boundingBox()).y, "先看等他回的").toBeGreaterThan((await waits.boundingBox()).y);
  }
  await from.getByRole("radio", { name: "Slack" }).click();
  await expect(page.locator("[data-matter]")).toHaveCount(2);
  await from.getByRole("radio", { name: "全部" }).click();
  await know.getByRole("region", { name: "巡检告警群" }).getByRole("button", { name: "都知道了" }).click();
  await expect(know.getByRole("region", { name: "巡检告警群" })).toHaveCount(0);
  expect(settled.sort()).toEqual([["one", "c"], ["one", "d"]]);
  await expect(page.getByText("已收起 2 件")).toBeVisible();
  // Each app has what is looked at in it.
  await page.getByRole("button", { name: "关注什么" }).click();
  const drawer = page.getByRole("dialog", { name: "关注什么" });
  await expect(drawer.getByRole("switch", { name: "私聊我的" })).toBeVisible();
  await drawer.getByRole("radio", { name: "Slack" }).click();
  await expect(drawer.getByRole("switch", { name: "@我的" })).toBeVisible();
  await expect(drawer.getByRole("switch", { name: "私聊我的" }), "它分不出私聊，就不给选").toHaveCount(0);
});

test("LarkAgentX 核对后才归档，重复消息只保留一条，未授权不开启 Agent", async ({ page, hubHome }) => {
  const { spawn } = await import("node:child_process");
  const { stat, chmod } = await import("node:fs/promises");
  const { fileURLToPath } = await import("node:url");
  const dir = join(hubHome, "nodes", "local");
  await chmod(dir, 0o700);
  await writeFile(join(dir, "feishu-sources.json"), JSON.stringify([
    { Name: "LarkAgentX", Provider: "larkagentx", Socket: "lx.sock", Chats: ["room"] },
  ]), { mode: 0o600 });
  const base = new URL(".", import.meta.url);
  const fixture = fileURLToPath(new URL(base.pathname.endsWith("/tests/ux/")
    ? "../../plugins/larkagentx/test_source.py" : "./larkagentx/test_source.py", base));
  const proc = spawn("python3", ["-B", fixture, "--fixture", dir], { stdio: "inherit" });
  try {
    await Promise.race([
      expect.poll(() => stat(join(dir, "lx.sock")).then(s => s.isSocket(), () => false)).toBe(true),
      once(proc, "exit").then(([code]) => { throw new Error(`LarkAgentX fixture exited before startup (${code})`); }),
    ]);
    await page.goto("/settings?section=mine");
    await page.getByRole("button", { name: "加一个来源" }).click();
    await pickFrom(page, "采集设备", "local");
    await pickFrom(page, "来源名称", "LarkAgentX");
    await page.getByRole("button", { name: "核对授权范围" }).click();
    await expect(page.getByText(/这个来源只接收开启后的消息/)).toBeVisible();
    await expect(page.getByRole("dialog")).toContainText("tenant / me");
    await expect(page.getByRole("dialog")).toContainText("room");
    await expect(page.getByLabel("搜索个人档案")).toHaveCount(0);
    await page.getByRole("button", { name: "确认并开启归档" }).click();
    await page.getByRole("button", { name: "打开 LarkAgentX" }).click();
    await expect(page.getByText(/实时消息 · 已存至序号/)).toBeVisible();
    await expect(page.getByText(/在线搜索 · OpenLark/)).toHaveCount(0);
    await expect(async () => {
      await page.getByRole("button", { name: "查档案", exact: true }).click();
      await expect(page.getByText("fixture-user", { exact: true })).toHaveCount(1, { timeout: 500 });
    }).toPass({ timeout: 15000 });
    await expect(page.getByText("fixture-excluded")).toHaveCount(0);
    // Feishu hands over the week before too. He agreed only to what comes after he turned it on.
    await expect(page.getByText("fixture-me", { exact: true })).toHaveCount(1);
    await expect(page.getByText("fixture-old")).toHaveCount(0);

    // He knows conversations and people by what Feishu shows him, never by its inner numbers.
    const find = async (words) => {
      await page.getByLabel("搜索个人档案").fill(words);
      await page.getByRole("button", { name: "查档案", exact: true }).click();
    };
    await expect(async () => {
      await find("小周");
      await expect(page.getByText("小周", { exact: true })).toHaveCount(1, { timeout: 500 });
      await expect(page.getByText(/^彩排群 · /)).toHaveCount(1, { timeout: 500 });
      await expect(page.getByText("fixture-me", { exact: true })).toHaveCount(0, { timeout: 500 });
    }).toPass({ timeout: 15000 });
    // Who it is, and that an app spoke for him, stand beside the name as in Feishu.
    await expect(async () => {
      await find("zhouyi");
      await expect(page.getByText("zhouyi.x", { exact: true })).toHaveCount(1, { timeout: 500 });
      await expect(page.getByText("发自 日报助手", { exact: true })).toHaveCount(1, { timeout: 500 });
    }).toPass({ timeout: 15000 });
    const archive = page.getByRole("dialog"); // the settings behind it have a part of that name
    await expect(archive.getByText("群聊", { exact: true })).toHaveCount(1);
    await expect(archive.getByText("机器人", { exact: true })).toHaveCount(0);
    await capture(page, "lark-names");
    await page.getByRole("button", { name: "编号", exact: true }).click();
    await expect(page.getByText("oc_room", { exact: true })).toBeVisible();
    await find("oc_room");
    await expect(page.getByText("fixture-me", { exact: true })).toHaveCount(1);
    await expect(page.getByText("值班助手", { exact: true })).toHaveCount(1);
    await expect(page.getByText("机器人", { exact: true })).toHaveCount(1);
    await expect(page.getByText("benren", { exact: true })).toHaveCount(1);
    await expect(page.getByText("我", { exact: true })).toHaveCount(1);
    await expect(page.getByText(/^未知发送人（尾号/)).toHaveCount(1);

    // A card is read like in Feishu, to its end, and never as how it is built.
    await expect(page.getByText("还差 2 项", { exact: true })).toHaveCount(1);
    await expect(page.getByRole("link", { name: "清单" })).toHaveAttribute("href", "https://example.com/list");
    await expect(page.getByText("「我知道了」")).toHaveCount(1);
    await expect(page.getByRole("dialog")).not.toContainText('"tag"');
    for (const width of [1440, 390]) {
      if (width === 390) { // A phone has a page of its own, where nothing is open yet.
        await page.setViewportSize({ width, height: 860 });
        await page.goto("/settings?section=mine");
        await page.getByRole("button", { name: "打开 LarkAgentX" }).click();
        await find("oc_room");
      }
      await page.getByText("还差 2 项", { exact: true }).scrollIntoViewIfNeeded();
      await capture(page, "lark-readable-" + width);
      expect(await page.getByRole("dialog").evaluate(el => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(1);
    }
    await expect(page.getByText("提炼这条记录")).toHaveCount(0);
    await page.getByRole("switch", { name: "收新消息" }).click();
    await expect(page.getByText(/采集已暂停/)).toBeVisible();
  } finally {
    if (proc.exitCode === null && proc.kill()) await once(proc, "exit");
  }
});
