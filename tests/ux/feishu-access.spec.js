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

test("OpenLark 多委托先预演，再启用，接手一条不影响另一条", async ({ page }) => {
  test.setTimeout(60_000);
  const seed = { Task: "", ID: "m2", Key: "k2", Chat: "room", Sender: "peer", Thread: "topic", Kind: "message", Text: "本周变更跟进", Incoming: true, At: Date.now() };
  const activation = [];
  const source = {
    ID: "work", Binding: { Name: "工作", Provider: "openlark", Account: "me", Tenant: "org", HistoryDays: 0 },
    Days: 7, Enabled: true, Agent: true, Updated: Date.now(),
    Rules: [{ ID: "first", Label: "周报", Instruction: "仅提取进度", Chat: "another", Sender: "other", Executor: "local", Tier: "fast", Once: true }],
  };
  let trial, pinned;
  await page.route("**/api/v1/channels/feishu/personal", async route => {
    const q = route.request().postDataJSON();
    let result;
    switch (q.Action) {
      case "list": result = { Sources: [source], Profiles: [{ ID: "profile", Name: "值班助理" }], Devices: [{ ID: "local", Name: "测试设备" }], Writer: { Node: "local", Harness: "cc", Model: "haiku" } }; break;
      case "search": result = { Records: [seed] }; break;
      case "work":
        expect(q.RuleID).toBe("second");
        result = { Records: [{ ...seed, Key: "new", Task: "draft", Draft: "仅供本人核对的建议" }] }; break;
      case "preview-rule":
        expect(q.Key).toBe(seed.Key);
        expect(q.Scope).toBe("thread");
        expect(q.Rule.Profile).toBe("profile");
        expect(q.Rule.Hourly).toBe(2);
        // Nothing has to be picked. What is picked is for this one only.
        expect([q.Rule.Tier, q.Rule.Executor]).toEqual(pinned ? ["review", "local"] : ["fast", ""]);
        trial = { Pin: "bound", At: Date.now(), Matches: 2, Sample: 10, Writer: { Node: "local", Harness: "cc", Model: "haiku" }, Rule: {
          ...q.Rule, Chat: seed.Chat, Sender: seed.Sender, Thread: seed.Thread,
          ProfileName: "值班助理", Until: Date.now() + 86400000,
        } };
        result = { Trial: trial }; break;
      case "rule":
        expect(q.Pin).toBe(trial.Pin);
        expect(q.PreviewAt).toBe(trial.At);
        activation.push(q.Key);
        source.Rules.push({ ...trial.Rule, ID: "second" });
        result = {}; break;
      case "stop":
        expect(q.RuleID).toBe("second");
        source.Rules = source.Rules.filter(r => r.ID !== q.RuleID);
        result = {}; break;
      default: throw Error("unexpected action " + q.Action);
    }
    await route.fulfill({ json: result });
  });
  for (const width of [390, 1440]) {
    activation.length = 0;
    await page.setViewportSize({ width, height: 900 });
    await page.goto("/settings?section=mine");
    await page.getByRole("button", { name: "打开 工作" }).click();
    pinned = false;
    await expect(page.getByRole("link", { name: "换谁来提炼和拟稿" })).toHaveAttribute("href", "/settings?section=tiers");
    await expect(page.getByText(/现在是 测试设备 上的 Claude Code · haiku/)).toBeVisible();
    await expect(page.getByRole("combobox", { name: "执行设备" })).toHaveCount(0);
    await capture(page, "personal-by-" + width);
    await page.getByRole("button", { name: "查档案", exact: true }).click();
    await page.getByRole("button", { name: "跟进这个人在本会话的新消息" }).click();
    await page.getByLabel("事项名称").fill("变更窗口");
    await pickFrom(page, "执行档案", "值班助理");
    await page.getByLabel("拟稿要求").fill("检查变更风险");
    await pickFrom(page, "跟进范围", "仅当前话题");
    await page.getByRole("radio", { name: "持续跟进" }).click();
    await page.getByLabel("每小时上限").fill("2");
    const preview = page.getByRole("button", { name: "预演匹配" });
    const enable = page.getByRole("button", { name: "确认委托拟稿" });
    await preview.click();
    await expect(page.getByText("最近 10 条里有 2 条符合范围。", { exact: false })).toBeVisible();
    await page.getByRole("button", { name: /^单独指定谁来写/ }).click();
    await pickFrom(page, "档位", "独立把关");
    await pickFrom(page, "设备", "测试设备");
    pinned = true;
    await page.getByLabel("拟稿要求").fill("检查变更风险和恢复条件");
    await expect(enable).toBeDisabled();
    await expect(page.getByText("条符合范围。", { exact: false })).toHaveCount(0);
    expect(activation).toEqual([]);
    await preview.click();
    await expect(page.getByRole("dialog", { name: "新建场景委托" })).toContainText("值班助理 · 独立把关 · 只用 测试设备");
    await capture(page, "personal-writer-" + width);
    await enable.click();
    const list = page.getByRole("region", { name: "场景委托" });
    await expect(list.getByRole("listitem")).toHaveCount(2);
    expect(activation).toEqual(["k2"]);
    await page.reload();
    await page.getByRole("button", { name: "打开 工作" }).click();
    await expect(list.getByRole("listitem")).toHaveCount(2);
    expect(await page.getByRole("dialog").evaluate(el => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(1);
    await list.getByRole("listitem").filter({ hasText: "变更窗口" }).getByRole("button", { name: "看「变更窗口」的处理记录" }).click();
    const done = page.getByRole("dialog", { name: "变更窗口", exact: true });
    await expect(done.getByText("仅供本人核对的建议", { exact: false })).toBeVisible();
    await capture(page, "openlark-delegation-" + width);
    await page.keyboard.press("Escape");
    await expect(done).toHaveCount(0);
    await list.getByRole("listitem").filter({ hasText: "变更窗口" }).getByRole("button", { name: "接手并停止" }).click();
    await expect(list.getByRole("listitem")).toHaveCount(1);
    await expect(list).toContainText("周报");
  }
});

test.describe("从域名进来", () => {
  test.use({ entry: "domain" });
  test("委托不用从消息起步：选会话和人，写明什么情况才处理，机器人的也能算", async ({ page }) => {
    const source = { ID: "work", Binding: { Name: "LarkAgentX", Provider: "larkagentx", LiveOnly: true, Account: "me", Tenant: "org", HistoryDays: 0 }, Days: 7, Enabled: true, Agent: true, Updated: Date.now(), Rules: [], Called: { c1: "资源池巡检", p1: "小周" },
      Breaks: [{ From: 0, To: Date.parse("2027-01-02T09:00:00") }, { From: Date.parse("2027-01-02T16:16:50"), To: Date.parse("2027-01-02T16:17:05") }] };
    const tried = [];
    await page.route("**/api/v1/channels/feishu/personal", async route => {
      const q = route.request().postDataJSON();
      let result = {};
      if (q.Action === "list") result = { Sources: [source], Devices: [{ ID: "local", Name: "测试设备" }], Writer: { Node: "local", Harness: "cc", Model: "haiku" } };
      if (q.Action === "known") result = { Known: [{ Kind: "chat", ID: "c1", Name: "资源池巡检", Open: "oc_0500ceb60e13" }, { Kind: "chat", ID: "c2", Name: "小周", Direct: true }, { Kind: "person", ID: "p1", Name: "小周", Is: "user", Mail: "zhouyi.x" }, { Kind: "person", ID: "b1", Name: "巡检", Is: "agent" }] };
      if (q.Action === "preview-rule") { tried.push(q); result = { Trial: { Pin: "bound", At: 1, Matches: 4, Sample: 9, Rule: { ...q.Rule, Until: 0 } } }; }
      if (q.Action === "rule") { expect(q.Pin).toBe("bound"); source.Rules = [{ ...q.Rule, ID: "r1", Until: 0 }]; source.Progress = { r1: { Waiting: 0, Running: 0, Drafts: 1, Review: 0, Calls: 5, Passed: 4, Capped: 0, Next: 0, Last: 1 } }; }
      await route.fulfill({ json: result });
    });
    for (const width of [1440, 390]) {
      source.Rules = [];
      await page.setViewportSize({ width, height: 900 });
      await page.goto("/settings?section=mine");
      await page.getByRole("button", { name: "打开 LarkAgentX" }).click();
      // A cut line is told with its time and stops nothing.
      await page.getByRole("button", { name: /^断过的时间/ }).click();
      await expect(page.getByText(/16:16:50 至 .*16:17:05/)).toHaveCount(2);
      await expect(page.getByText(/9:00:00 之前$/)).toBeVisible();
      await expect(page.getByText("恢复后已经自动接着跑", { exact: false })).toBeVisible();
      await capture(page, "scene-breaks-" + width);
      await page.getByRole("button", { name: "新建委托", exact: true }).click();
      const form = page.getByRole("dialog", { name: "新建场景委托" }), preview = form.getByRole("button", { name: "预演匹配" });
      await form.getByLabel("拟稿要求").fill("写清影响面");
      await expect(preview).toBeDisabled();

      // Everybody everywhere is never one of the choices.
      await pickFrom(page, "盯哪个会话", /^所有会话/, form);
      await expect(form.getByText("盯所有会话时，要选定一个人。")).toBeVisible();
      await expect(preview).toBeDisabled();
      await form.getByRole("combobox", { name: "谁发的" }).click();
      await page.getByPlaceholder("搜人名或邮箱前缀").fill("zhouyi");
      await expect(page.getByRole("option")).toHaveCount(1);
      await page.getByRole("option", { name: /小周/ }).click();
      await expect(preview).toBeEnabled();
      await expect(form.getByText("机器人和数字员工发的也算")).toHaveCount(0);

      await form.getByRole("combobox", { name: "盯哪个会话" }).click();
      await page.getByPlaceholder("搜群名、人名或 oc_ 编号").fill("oc_0500");
      await page.getByRole("option", { name: /资源池巡检/ }).click();
      await pickFrom(page, "谁发的", "任何人", form);
      await form.getByRole("checkbox", { name: "机器人和数字员工发的也算" }).click();
      await form.getByLabel("什么情况才处理").fill("资源池突增告警");
      await pickFrom(page, "有效期", "一直有效", form);
      await capture(page, "scene-new-" + width);
      await preview.click();
      await expect(form.getByText(/最近 9 条里有 4 条符合范围/)).toBeVisible();
      await expect(form).toContainText("资源池巡检 · 任何人");
      const q = tried.at(-1);
      expect(q.Key).toBeUndefined();
      expect(q.Hours).toBe(-1);
      expect(q.Rule).toMatchObject({ Chat: "c1", Sender: "", Bots: true, When: "资源池突增告警", Once: false });
      await form.getByRole("button", { name: "确认委托拟稿" }).click();
      await expect(form).toHaveCount(0);
      const list = page.getByRole("region", { name: "场景委托" });
      await expect(list.getByRole("listitem")).toContainText("4 条不是这类事");
      await expect(list.getByRole("listitem")).toContainText("资源池巡检");
      expect(await page.getByRole("dialog").evaluate(el => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(1);
      await capture(page, "scene-list-" + width);
    }
  });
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
    await expect(page.getByText(/LarkAgentX 只接收开启后的消息/)).toBeVisible();
    await expect(page.getByRole("dialog")).toContainText("tenant / me");
    await expect(page.getByRole("dialog")).toContainText("room");
    await expect(page.getByLabel("搜索个人档案")).toHaveCount(0);
    await page.getByRole("button", { name: "确认并开启归档" }).click();
    await page.getByRole("button", { name: "打开 LarkAgentX" }).click();
    await expect(page.getByText(/LarkAgentX 实时消息/)).toBeVisible();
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
