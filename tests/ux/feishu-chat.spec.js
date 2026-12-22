import { createServer } from "node:http";
import { once } from "node:events";
import { test, expect, capture } from "./fixture.js";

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
        await page.getByPlaceholder(/搜索历史消息/).fill("什么情况");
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
    await page.getByPlaceholder(/继续对话/).fill("网页新回执：白鹭96");
    await page.getByRole("button", { name: "发送消息" }).click();
    await expect(page.getByText(/ack: 网页新回执/)).toBeVisible();
    await expect.poll(async () => (await detail()).session.Status).toBe("completed");
    const follow = "接着说，刚才网页给的最新回执是什么？只答回执，不调工具，也不要保存长期记忆。";
    const last = await inbound("om_last", follow);
    expect(last).toMatchObject({ route_action: "append_warm", thread_id: first.thread_id, session_id: first.session_id });
    await expect(page.getByText(follow, { exact: true })).toBeVisible();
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

test("飞书里问完进度再说“继续”，回到原来那件事，问答在网页找得到", async ({ page, request }) => {
  const sent = [];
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
    expect((await request.put(config, { data: { mode: "http", base_url, default_tier: "workhorse" } })).ok()).toBeTruthy();
    expect((await request.post("/api/v1/channels/feishu/start")).ok()).toBeTruthy();
    const inbound = async (message_id, text) => {
      const res = await request.post(webhook, {
        data: { chat_id: "oc_ask", chat_type: "p2p", sender_id: "ou_qa", msg_type: "text", message_id, text },
      });
      expect(res.ok()).toBeTruthy();
      return res.json();
    };
    const work = await inbound("om_work", "统计支付服务的慢查询");
    const status = async () => (await (await request.get("/api/v1/threads/" + work.thread_id)).json()).session.Status;
    await expect.poll(status).toBe("completed");
    const asked = await inbound("om_ask", "现在在做什么");
    expect(asked.thread_id).not.toBe(work.thread_id);
    await expect.poll(() => sent.find((m) => m.reply_to_msg_id === "om_ask")?.text).toContain("现在没有在跑的对话");
    expect(await inbound("om_go", "继续")).toMatchObject({ thread_id: work.thread_id, session_id: work.session_id });
    await expect.poll(status).toBe("completed");
    await page.goto("/c/" + asked.thread_id);
    await expect(page.locator("main").getByText("现在在做什么", { exact: true })).toBeVisible();
    await expect(page.getByText("统计支付服务的慢查询 · 已结束")).toBeVisible();
    await capture(page, "asked-in-feishu");
  } finally {
    mock.close();
  }
});

test("飞书里派不出去时，原消息下写明原因和下一步，弄好再发一次就做", async ({ page, request }) => {
  const sent = [];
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
      "没发出去：现在没有在线的设备能做这件事。请到网页看看设备上的助手装好、登录了没有，弄好后再发一次。",
    ]);
    await inbound("om_group", "发布到哪一步了", true);
    expect(replies("om_group")).toEqual(["这条没有处理成功，请稍后再试。"]);

    await assistant("fake");
    await inbound("om_lost", task); // Feishu brings the same message again
    const done = await inbound("om_again", task);
    expect(done.thread_id).toBeTruthy();
    await expect.poll(() => replies("om_again").join()).toContain(task);
    expect(replies("om_lost")).toHaveLength(1);
    expect((await (await request.get("/api/v1/threads")).json()).threads).toHaveLength(1);
    await page.goto("/c/" + done.thread_id);
    await expect(page.locator("main").getByText(task, { exact: true })).toBeVisible();
  } finally {
    mock.close();
  }
});
