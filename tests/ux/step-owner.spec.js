import { connect, pair } from "./device.js";
import { test, expect, capture } from "./fixture.js";

// 一轮做到中途，对话里会插进别的消息：回执、压缩提示、他补的话、出错说明。
// 哪一种都不改变步骤是为哪一问做的，后来再问别的也一样。
test.use({ entry: "domain", here: false });

const headers = { "X-Alex-Web": "1" };
const first = "核对值班手册的目录", second = "另外查一下磁盘还剩多少";

async function setUp(request, site, desk = false) {
  const active = [];
  const device = await connect(site.hub, "laptop", await pair(request, "laptop"), { desk, active_session_ids: active, answers: { "hub.steer_turn": () => ({}) } });
  let thread;
  const send = async (prompt) => {
    const sent = desk ? await request.post("/api/v1/intake/send", { headers, data: { prompt } })
      : await request.post("/api/v1/chat/send", { headers, data: { prompt, harness: "fake", thread_id: thread } });
    expect(sent.ok(), await sent.text()).toBeTruthy();
    return (thread = (await sent.json()).thread_id);
  };
  const detail = async () => (await request.get("/api/v1/threads/" + thread, { headers })).json();
  return {
    send, detail,
    leave: () => device.leave(),
    turn: async () => {
      const it = await device.turn();
      active.push(it.session_id);
      device.report(it, "session.started", { cli_session_ref: "native-" + it.session_id });
      const over = () => active.splice(active.indexOf(it.session_id), 1);
      return {
        does: async (id) => {
          const step = { id, kind: "command", tool: "shell", target: "echo " + id };
          device.report(it, "tool.started", { ...step, status: "running" });
          device.report(it, "tool.completed", { ...step, status: "ok" });
          await expect.poll(async () => (await detail()).tool_runs?.some((run) => run.id === id && run.status === "ok")).toBe(true);
        },
        asks: async (args) => {
          const reply = await device.call("node.mcp_proxy", { session_id: it.session_id, tool_name: "alex_owner_request", arguments: args });
          expect(reply, JSON.stringify(reply)).toMatchObject({ allowed: true });
          expect(reply.result.error, JSON.stringify(reply)).toBeUndefined();
        },
        tells: (type, payload) => device.report(it, type, payload),
        ends: (text) => { over(); device.report(it, "assistant.message", { text }); device.report(it, "session.completed", {}); },
        breaks: (message) => { over(); device.report(it, "session.error", { error_class: "protocol_error", message }); },
      };
    },
  };
}

const notice = async (detail, sender) => expect.poll(async () => (await detail()).messages.some((m) => m.SenderID === sender)).toBe(true);
const midway = {
  "定下目标的回执": async ({ turn, detail }) => {
    await turn.asks({ action: "goal", goal: "值班手册的目录核对完", milestones: ["目录逐条对过"], hold: true });
    await notice(detail, "hub-receipt");
  },
  "登记等待的回执": async ({ turn, detail }) => {
    await turn.asks({ action: "wait", until: "time", seconds: 3600, then: "再核对一次目录" });
    await notice(detail, "hub-receipt");
  },
  "压缩提示": async ({ turn, detail }) => {
    turn.tells("context.compacted", { trigger: "auto", pre_tokens: 124423, post_tokens: 1916 });
    await notice(detail, "hub-compacted");
  },
  "他补的一句": async ({ send, detail }) => {
    await send("目录里的附录也算");
    await expect.poll(async () => JSON.stringify(await detail())).toContain("目录里的附录也算");
  },
  "没有插进来的": async () => {},
};

for (const [name, comes] of Object.entries(midway))
  test(`中途有${name}，前后的步骤都在自己那一问下面，后来再问别的也不串`, async ({ page, request, site }) => {
    const talk = await setUp(request, site);
    try {
      const id = await talk.send(first);
      const one = await talk.turn();
      await one.does("look-1");
      await comes({ ...talk, turn: one });
      await one.does("look-2");
      one.ends("目录核对好了。");
      if (name === "他补的一句") (await talk.turn()).ends("附录也算上了。"); // 排着的那句自己是一问
      await expect.poll(async () => (await talk.detail()).thread.Status).toBe("completed");
      await talk.send(second);
      const two = await talk.turn();
      await two.does("disk-1");
      await check(page, id, talk, "doing-" + name);
      two.ends("磁盘还剩一半。");
      await expect.poll(async () => (await talk.detail()).thread.Status).toBe("completed");
      await check(page, id, talk, "done-" + name);
    } finally { talk.leave(); }
  });

test("没做成的那一轮，步骤还在自己那一问下面，后来再问别的也不串", async ({ page, request, site }) => {
  const talk = await setUp(request, site);
  try {
    const id = await talk.send(first);
    const one = await talk.turn();
    await one.does("look-1");
    await one.does("look-2");
    one.breaks("执行器退出了");
    await expect.poll(async () => (await talk.detail()).thread.Status).not.toBe("running");
    await talk.send(second);
    const two = await talk.turn();
    await two.does("disk-1");
    await check(page, id, talk, "doing-broken");
    two.ends("磁盘还剩一半。");
    await expect.poll(async () => (await talk.detail()).thread.Status).toBe("completed");
    await check(page, id, talk, "done-broken");
  } finally { talk.leave(); }
});

test("总台首页也一样：自己压缩过，前后的步骤还在自己那一问下面", async ({ page, request, site }) => {
  expect((await request.put("/api/v1/desk", { headers, data: { on: true } })).ok()).toBeTruthy();
  const talk = await setUp(request, site, true);
  try {
    await talk.send(first);
    const one = await talk.turn();
    await one.does("look-1");
    await midway["压缩提示"]({ ...talk, turn: one });
    await one.does("look-2");
    one.ends("目录核对好了。");
    await expect.poll(async () => (await talk.detail()).thread.Status).toBe("completed");
    await talk.send(second);
    const two = await talk.turn();
    await two.does("disk-1");
    await check(page, "", talk, "desk");
    two.ends("磁盘还剩一半。");
  } finally { talk.leave(); }
});

/** 每一步写在哪一问名下，又排在哪一问的后面。 */
async function check(page, id, talk, shot) {
  const { messages } = await talk.detail(), number = (text) => messages.find((m) => m.SenderType === "user" && m.Content.includes(text)).ID;
  await page.goto(id ? "/c/" + id : "/");
  const pane = page.locator(id ? "[data-talk]" : "[data-timeline]");
  await expect(pane).toContainText(second);
  // 收起来的过程和并成一行的几步都摊开看。
  await expect(async () => {
    const shut = pane.locator("[data-trace-disclosure][data-open=false] > .hm-foot > button, [data-trace-disclosure][data-open=true] [data-trace-group][aria-expanded=false]");
    if (await shut.count()) await shut.first().click();
    await expect(shut).toHaveCount(0, { timeout: 300 });
  }).toPass();
  await capture(page, shot);
  const steps = { "look-1": first, "look-2": first, "disk-1": second };
  for (const [step, question] of Object.entries(steps)) {
    const row = pane.locator("[data-line]").filter({ hasText: "echo " + step });
    await expect(row, step + " 只出现一次").toHaveCount(1);
    await expect(row, step).toHaveAttribute("data-part", number(question));
    const wrong = question === first ? second : first;
    await expect(row.locator("[data-in-reply-to]").filter({ hasText: wrong }), step + " 写成了在回另一问").toHaveCount(0);
  }
}
