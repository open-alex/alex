import { createServer } from "node:http";
import { once } from "node:events";
import { decider, useDecider } from "./decider.js";
import { feishuTown, ownerInFeishu } from "./feishu-town.js";
import { test, expect, capture, searchBox, settingsSection } from "./fixture.js";

const config = "/api/v1/channels/feishu/config";
const webhook = "/api/v1/channels/feishu/webhook";
const marker = "hiddenHistoryOnly";
const history = [
  { message_id: "om_current", msg_type: "text", content: "什么情况" },
  { message_id: "om_toggle", msg_type: "text", content: "/process off" },
  {
    message_id: "om_card",
    msg_type: "interactive",
    content: '{"title":null,"elements":[[{"tag":"text","text":"请升级至最新版本客户端，以查看内容"}]]}',
  },
  // The fake adapter asks for approval only if it actually received this context.
  { message_id: "om_prev", msg_type: "text", content: marker + " [FAKE:APPROVAL]" },
];
const forbidden = /external_data|trust_origin|hiddenHistoryOnly|om_prev|请升级至最新版本客户端|\/process off/;

for (const width of [390,1440]) {
  test(
    width+"px 飞书指令生效，后续对话与搜索只展示本轮正文",
    async ({ page, request }) => {
      const mock = createServer((req, res) => {
        res.setHeader("content-type", "application/json");
        res.end(JSON.stringify({ coverage: "live_ws:4_messages", messages: history }));
      });
      mock.listen(0, "127.0.0.1");
      await once(mock, "listening");
      try {
        const base_url = "http://127.0.0.1:" + mock.address().port;
        expect(
          (
            await request.put(config, {
              data: { mode: "http", base_url, default_tier: "workhorse", show_process: true },
            })
          ).ok(),
        ).toBeTruthy();
        const inbound = { chat_id: "oc_sandbox", chat_type: "p2p", sender_id: "ou_test", msg_type: "text" };
        await page.setViewportSize({width,height:880});
        {
          const toggle = await request.post(webhook, {
            data: { ...inbound, message_id: "om_toggle", text: "/process off" },
          });
          expect((await toggle.json()).thread_id).toBeFalsy();
          expect((await (await request.get(config)).json()).show_process).toBe(false);
        }
        const response = await request.post(webhook, { data: { ...inbound, message_id: "om_current", text: "什么情况" } });
        expect(response.ok()).toBeTruthy();
        const { thread_id } = await response.json();
        await page.goto("/c/" + thread_id);
        const card = page.locator("[data-approval-card]");
        await card.getByRole("button", { name: "拒绝" }).click();
        await expect(page.getByText("Action denied by operator.")).toBeVisible();
        await page.reload();
        await expect(page.getByText("Action denied by operator.")).toBeVisible();
        await expect(page.locator("main")).not.toContainText(forbidden, { timeout: 1500 });
        const detail = await (await request.get("/api/v1/threads/" + thread_id)).json();
        expect(detail.messages.filter((m) => m.SenderType === "user").map((m) => m.Content)).toEqual(["什么情况"]);
        expect(detail.thread.Title).toBe("什么情况");
        expect(JSON.stringify(detail.session.Ledger)).not.toMatch(forbidden);
        await capture(page, "feishu-chat");
        await page.keyboard.press("Control+k");
        await searchBox(page).fill("什么情况");
        await expect(page.getByRole("option", { name: /什么情况/ })).toBeVisible();
        await expect(page.locator("[cmdk-list]")).not.toContainText(forbidden);
        const hidden = await (await request.get("/api/v1/search?q=" + marker)).json();
        expect(hidden.hits ?? []).toHaveLength(0);
      } finally {
        mock.close();
      }
    },
  );
}

test("飞书转网页再回飞书，明确追问不被另一条同名旧对话抢走", async ({ page, request }) => {
  const mock = createServer((req, res) => {
    res.setHeader("content-type", "application/json");
    res.end(JSON.stringify({ messages: [] }));
  });
  mock.listen(0, "127.0.0.1");
  await once(mock, "listening");
  try {
    const base_url = "http://127.0.0.1:" + mock.address().port;
    expect((await request.put(config, { data: { mode: "http", base_url, default_tier: "workhorse" } })).ok()).toBeTruthy();
    const inbound = async (message_id, text) => {
      const res = await request.post(webhook, {
        data: { chat_id: "oc_cross", chat_type: "p2p", sender_id: "ou_qa", msg_type: "text", message_id, text },
      });
      expect(res.ok()).toBeTruthy();
      return res.json();
    };
    // A stale thread titled like the follow-up used to outrank the latest
    // conversation, even after a Web-only turn in the latter.
    const stale = await inbound("om_older", "接着说，刚才网页给的新回执是什么？只答回执，不调工具。");
    const older = async () => (await request.get("/api/v1/threads/" + stale.thread_id)).json();
    await expect.poll(async () => (await older()).session.Status).toBe("completed");
    const before = (await older()).messages.map((m) => m.ID);
    const first = await inbound("om_first", "/new 网页发布清单");
    expect(first.thread_id).not.toBe(stale.thread_id);
    const detail = async () => (await request.get("/api/v1/threads/" + first.thread_id)).json();
    await expect.poll(async () => (await detail()).session.Status).toBe("completed");
    const ref = (await detail()).session.CLISessionRef;
    expect(ref).toBeTruthy();
    await page.goto("/c/" + first.thread_id);
    await page.locator("main .composer-editor [role=textbox]:visible").fill("网页新回执：白鹭96");
    await page.getByRole("button", { name: "发送消息" }).click();
    await expect(page.getByText(/ack: 网页新回执/)).toBeVisible();
    await expect.poll(async () => (await detail()).session.Status).toBe("completed");
    const follow = "接着说，刚才网页给的最新回执是什么？只答回执，不调工具，也不要保存长期记忆。";
    const last = await inbound("om_last", follow);
    expect(last).toMatchObject({ route_action: "append_warm", thread_id: first.thread_id, session_id: first.session_id });
    await expect(page.locator("[data-user-message]").getByText(follow, { exact: true })).toBeVisible();
    await expect.poll(async () => (await detail()).session.Status).toBe("completed");
    expect((await detail()).session.CLISessionRef).toBe(ref);
    expect((await older()).messages.map((m) => m.ID)).toEqual(before);
    expect((await (await request.get("/api/v1/threads")).json()).threads).toHaveLength(2);
    const explicit = await inbound("om_explicit", "接着说 #" + stale.thread_id);
    expect(explicit).toMatchObject({ thread_id: stale.thread_id, session_id: stale.session_id });
    await expect.poll(async () => (await older()).session.Status).toBe("completed");
  } finally {
    mock.close();
  }
});

test("在飞书引用一条旧回答追问，话进到那条对话，助手也拿到被引用的内容", async ({ page, request }) => {
  const mock = createServer((req, res) => {
    res.setHeader("content-type", "application/json");
    res.end(JSON.stringify({ messages: [] }));
  });
  mock.listen(0, "127.0.0.1");
  await once(mock, "listening");
  try {
    const base_url = "http://127.0.0.1:" + mock.address().port;
    expect((await request.put(config, { data: { mode: "http", base_url, default_tier: "workhorse" } })).ok()).toBeTruthy();
    const detail = async (id) => (await request.get("/api/v1/threads/" + id)).json();
    const inbound = async (message_id, text, quoted) => {
      const res = await request.post(webhook, {
        data: { chat_id: "oc_quote", chat_type: "p2p", sender_id: "ou_qa", msg_type: "text", message_id, text, ...quoted },
      });
      expect(res.ok()).toBeTruthy();
      const sent = await res.json();
      await expect.poll(async () => (await detail(sent.thread_id)).session.Status).toBe("completed");
      return sent;
    };
    const first = await inbound("om_plan", "列出发布前的三步");
    const later = await inbound("om_trip", "/new 查下周的行程");
    expect(later.thread_id).not.toBe(first.thread_id);

    // Alex answered under om_plan, so Feishu names that message as the root.
    const words = "第二步改到下午";
    const quoting = await inbound("om_quoting", words, { parent_id: "om_answer_card", root_id: "om_plan" });
    expect(quoting.thread_id).toBe(first.thread_id);
    expect((await detail(later.thread_id)).messages.filter((m) => m.SenderType === "user")).toHaveLength(1);

    const { messages } = await detail(first.thread_id);
    expect(messages.filter((m) => m.SenderType === "user").map((m) => m.Content)).toEqual(["列出发布前的三步", words]);
    // The fake assistant says back everything it was given.
    expect(messages.at(-1).Content).toContain("[quoted assistant]: [fake turn=1");
    await page.goto("/c/" + first.thread_id);
    await expect(page.locator("[data-user-message]").last()).toHaveText(words);
    await capture(page, "feishu-quote");
  } finally {
    mock.close();
  }
});

test("飞书里派不出去时，原消息下写明原因和下一步，弄好再发一次就做", async ({ page, request }) => {
  const sent = [];
  const judge = await decider();
  const mock = createServer(async (req, res) => {
    let body = "";
    for await (const chunk of req) body += chunk;
    if (req.url.endsWith("/messages/reply")) sent.push(JSON.parse(body));
    res.setHeader("content-type", "application/json");
    res.end(JSON.stringify({ messages: [] }));
  });
  mock.listen(0, "127.0.0.1");
  await once(mock, "listening");
  try {
    const base_url = "http://127.0.0.1:" + mock.address().port;
    const saved = await request.put(config, {
      data: { mode: "http", base_url, default_tier: "workhorse", allowed_chat_ids: ["oc_ops"] },
    });
    expect(saved.ok()).toBeTruthy();
    expect((await request.post("/api/v1/channels/feishu/start")).ok()).toBeTruthy();
    const assistant = async (harness) => {
      const res = await request.put("/api/v1/tiers/workhorse", { data: { candidates: [{ harness }], is_default: true } });
      expect(res.ok()).toBeTruthy();
    };
    const inbound = async (message_id, text, group) => {
      const from = group ? { chat_id: "oc_ops", chat_type: "group", is_mention: true } : { chat_id: "oc_dm", chat_type: "p2p" };
      const res = await request.post(webhook, { data: { ...from, sender_id: "ou_qa", msg_type: "text", message_id, text } });
      expect(res.ok()).toBeTruthy();
      return res.json();
    };
    const replies = (id) => sent.filter((m) => m.reply_to_msg_id === id).map((m) => m.text);

    await assistant("codex"); // the only device has no Codex
    const task = "帮我看下线上告警";
    expect((await inbound("om_lost", task)).thread_id).toBeFalsy();
    expect(replies("om_lost")).toEqual([
      "没发出去：local 上没有装 Codex。装好后再发一次，或者换一个执行器。",
    ]);
    await useDecider(request, judge);
    await inbound("om_group", "发布到哪一步了", true);
    await expect.poll(() => replies("om_group")).toEqual(["现在答不了，请稍后再问。"]);

    await assistant("fake");
    await inbound("om_lost", task); // Feishu brings the same message again
    const done = await inbound("om_again", task);
    expect(done.thread_id).toBeTruthy();
    await expect.poll(() => replies("om_again").join()).toContain(task);
    expect(replies("om_lost")).toHaveLength(1);
    const threads = async (which) => (await (await request.get("/api/v1/threads" + which)).json()).threads;
    expect(await threads("")).toHaveLength(1);
    expect(await threads("?groups=only")).toHaveLength(1);
    await page.goto("/c/" + done.thread_id);
    await expect(page.locator("[data-user-message]").last()).toHaveText(task);
  } finally {
    mock.close();
    judge.close();
  }
});

test.describe("从域名进来", () => {
  test.use({ entry: "domain", sealed: true });
  test("设一次「对我生效」，同一件事在域名、本机、飞书私聊来回说，助手一直接着同一个会话", async ({ page, request, site, hubHome, browser }) => {
    test.setTimeout(60_000);
    const town = await feishuTown();
    const button = (name) => page.getByRole("button", { name, exact: true });
    try {
      const feishu = await ownerInFeishu(request, hubHome, town);
      await page.goto("/settings?section=profile");
      await page.getByLabel("我的称呼").fill("小舟");
      await settingsSection(page, "scope", "使用范围");
      await expect(page.getByRole("switch"), "网页和飞书不用各开一次").toHaveCount(1);
      await page.getByText("对我生效", { exact: true }).click();
      await button("保存设置").click();
      await expect(page.getByRole("status")).toContainText("已保存，下轮生效");
      await capture(page, "one-switch");
      await settingsSection(page, "instructions", "全局指令");
      await expect(page.getByRole("switch", { name: "对我生效" })).toBeChecked();
      await page.getByRole("textbox", { name: "Markdown 指令" }).fill("回答一律用中文");
      await button("预览变更").click();
      await button("发布新版本").click();
      await expect(page.getByText("当前版本 1 · 对我生效")).toBeVisible();
      await expect(page.getByRole("dialog")).toHaveCount(0);
      await capture(page, "one-switch-instructions");

      await page.goto("/c");
      const say = async (at, words) => {
        await at.locator("main .composer-editor [role=textbox]").fill(words);
        await at.getByRole("button", { name: "发送消息", exact: true }).click();
        await expect(at.getByText("ack: " + words)).toBeVisible();
      };
      await say(page, "整理本月交付");
      await expect(page).toHaveURL(/\/c\/thr_/);
      const id = page.url().split("/").at(-1);
      const session = async () => {
        const { session } = await (await request.get("/api/v1/threads/" + id)).json();
        return [session.ID, session.CLISessionRef];
      };
      await expect.poll(async () => (await session())[1]).toBeTruthy();
      const began = await session();
      const hears = async (words) => {
        feishu.says(words);
        await expect(page.getByText("ack: " + words)).toBeVisible({ timeout: 15_000 });
        expect(await session(), "在飞书说的「" + words + "」").toEqual(began);
      };
      await hears("飞书里接着说");
      const desk = await browser.newPage();
      await desk.goto(site.hub + "/c/" + id);
      await say(desk, "坐在电脑前接着说");
      await desk.close();
      expect(await session(), "在本机说的").toEqual(began);
      await say(page, "回到域名接着说");
      expect(await session(), "在域名说的").toEqual(began);
      await hears("再回飞书说一句");
      await page.reload();
      await expect(page.getByText("ack: 再回飞书说一句")).toBeVisible();
      await expect(page.locator("main")).not.toContainText("已换新会话");
      await capture(page, "one-conversation");
    } finally { town.close(); }
  });
});
