import { join } from "node:path";
import { DatabaseSync } from "node:sqlite";
import { test, expect, capture, visit } from "./fixture.js";
import { asks, looks } from "./tools.js";
import { inGroup, part, view } from "./items.js";

const headers = { "X-Alex-Web": "1" };
async function post(request, baseURL, path, data) {
  const r = await request.post("/api/v1/" + path, {
    headers: { ...headers, Origin: baseURL },
    data,
  });
  expect(r.ok(), await r.text()).toBeTruthy();
  return r.json();
}
async function ask(page, text) {
  const input = page.locator("textarea:visible");
  await input.fill(text);
  await page.getByRole("button", { name: "发送消息" }).click();
  await expect(input).toHaveValue("");
  await expect(page).toHaveURL(/\/c\/thr_/);
  return page.locator("[data-turn-answer]").last();
}

for (const width of [1440, 390]) {
  test(
    width + "px 睡前交接保留本次范围，次日回读区分回复、待验收与完成",
    async ({ page, request, baseURL }) => {
      await page.setViewportSize({ width, height: 875 });
      const create = async (name) =>
        (await post(request, baseURL, "missions", { title: name, goal: name }))
          .mission.ID;
      const a = await create("等发布完成");
      const b = await create("核对附件");
      await post(request, baseURL, "missions/" + a + "/wait", {
        kind: "time",
        at: new Date(Date.now() + 3600000).toISOString(),
        instruction: "核对版本",
      });
      await page.goto("/c");
      await ask(page, asks("帮我 cover 现在所有没完成的任务吧，我要睡觉了", "take_over"));
      // Nobody has begun it, so Alex takes it on. What waits is left to wait.
      const taken = page.locator("[data-owner-receipt]").first();
      await expect(taken).toContainText("没完成的有 2 件");
      await expect(taken).toContainText(/接着做 · 1.*核对附件.*先不动 · 1.*等发布完成.*等条件/s);
      const card = page.locator("[data-handover]");
      await expect(card.locator("[data-handover-group=left]")).toContainText("等条件");
      const over = page.locator("[data-owner-receipt]").filter({ hasText: "交给我的 2 件过了一遍，接着做了 1 件" });
      await expect(over).toContainText("核对附件", { timeout: 20_000 });
      await expect(card).toHaveCount(0); // what came of it is written there
      const saved = page.url();
      await capture(page, "handover");
      await create("次日新增");
      await post(request, baseURL, "missions/" + b + "/workspace", {
        action: "complete",
        checked: [],
        revision: 1,
      });
      await page.reload();
      await expect(over).toBeVisible();
      expect(
        await page
          .locator("main")
          .evaluate((el) => el.scrollWidth - el.clientWidth),
      ).toBeLessThanOrEqual(1);
      const now = await ask(page, looks("现在在做什么，哪些做了，哪些还没做"));
      await expect(now).toContainText("核对附件");
      await expect(now).toContainText("等发布完成");
      await expect(now).toContainText("已标记完成，未核实独立交付");
      await expect(now).not.toContainText("次日新增");
      await expect(now).not.toContainText("已核验完结");
      await expect(page).toHaveURL(saved);
      const detail = await (
        await request.get("/api/v1/threads/" + saved.split("/").at(-1), {
          headers,
        })
      ).json();
      expect(detail.messages.map((m) => m.SenderType)).toEqual([
        "user",
        "system", // what Alex takes on
        "assistant",
        "system", // what came of it
        "user",
        "assistant",
      ]);
      await capture(page, "readback");
      await visit(page, "事项");
      await view(page, "完成");
      const done = inGroup(page, "done").filter({ hasText: "核对附件" });
      await expect(done).toHaveAttribute("data-state", "done");
      await done.getByRole("button").click();
      await expect(page).toHaveURL("/missions/" + b + "?view=done");
      await part(page, "验收");
      const delivery = page.getByRole("region", { name: "交付核验" });
      await expect(delivery).toContainText("已标记完成，未核实独立交付");
      await expect(delivery).toContainText("没有独立检查记录");
      await expect(delivery).not.toContainText("已核验完结");
      // 清单的底色有意向两边各伸出 12px，落在这一栏的留白里。要看的是字有没有出这一行，这一栏能不能横着滚。
      expect(
        await delivery.evaluate((el) => {
          const over = [...el.querySelectorAll("*")].filter((x) => x.clientWidth && getComputedStyle(x).overflowX === "visible" && x.closest(".k-rows") && !x.matches(".k-rows")).map((x) => x.scrollWidth - x.clientWidth);
          for (let up = el.parentElement; up; up = up.parentElement) if (getComputedStyle(up).overflowX !== "visible" || up === document.documentElement) over.push(up.scrollWidth - up.clientWidth);
          return Math.max(...over);
        }),
      ).toBeLessThanOrEqual(1);
      await capture(page, "manual-completion");
    },
  );
}

test("原会话查询修改原因和完成清单，仍在原来的执行器会话里，不解除等待", async ({
  page,
  request,
  baseURL,
}) => {
  await page.goto("/c");
  const receipt = page.locator("[data-owner-receipt]").last();
  await ask(page, asks("继续帮我把这个项目做好", "goal", { goal: "把这个项目做好" }));
  await expect(receipt).toContainText("已接手目标");
  const url = page.url(),
    tid = url.split("/").at(-1);
  const thread = async () =>
    (await request.get("/api/v1/threads/" + tid, { headers })).json();
  const info = await thread(),
    mid = info.thread.MissionID;
  await post(request, baseURL, "missions/" + mid + "/revise", {
    goal: "同时验证桌面和窄屏",
    milestones: ["手机上能打开", "桌面上能收起"],
    reason: "手机端遮挡了提交按钮",
  });
  await post(request, baseURL, "missions/" + mid + "/workspace", {
    revision: 2,
    checked: [0],
  });
  await page.reload();
  await ask(page, asks("等 2 小时后再核对全部结果", "wait", { until: "time", seconds: 7200, then: "核对全部结果" }));
  await expect(receipt).toHaveText(/\d\d:\d\d 接着做：核对全部结果/);
  const why = await ask(page, looks("上次为什么改、现在卡哪、下一步呢"));
  await expect(why).toContainText("手机端遮挡了提交按钮");
  await expect(why).toContainText("第 2 版");
  await expect(why).toContainText("下次检查");
  const result = await ask(page, looks("这个事项是完结了吗"));
  await expect(result).toContainText("尚未完结");
  await expect(result).toContainText("手机上能打开 · 已勾选");
  await expect(result).toContainText("桌面上能收起 · 待核对");
  expect((await thread()).session.ID).toBe(info.session.ID);
  const p = await (await request.get("/api/v1/progress", { headers })).json();
  expect(p.waiting.map((x) => x.mission_id)).toEqual([mid]);
  expect(p.done).toHaveLength(0);
  await capture(page, "revision-evidence");
});

test("等待自动恢复时显示系统回执，用户原话只出现一次", async ({
  page,
  request,
}) => {
  test.setTimeout(40000);
  await page.goto("/c");
  const input = asks("等 1 秒后再核对结果", "wait", { until: "time", seconds: 1, then: "核对结果" });
  await ask(page, input);
  await expect(page.locator("[data-owner-receipt]")).toHaveText(/\d\d:\d\d 接着做：核对结果/);
  const tid = page.url().split("/").at(-1);
  const read = async () =>
    (await request.get("/api/v1/threads/" + tid, { headers })).json();
  await expect
    .poll(
      async () =>
        (await read()).messages.filter((m) => m.SenderType === "assistant")
          .length,
      { timeout: 25000 },
    )
    .toBe(2);
  await page.reload();
  const msgs = (await read()).messages;
  expect(msgs.map((m) => m.SenderID === "hub-receipt" ? "receipt" : m.SenderType)).toEqual([
    "user",
    "receipt",
    "assistant",
    "system",
    "assistant",
  ]);
  expect(msgs[0].Content).toBe(input);
  expect(msgs[3].SenderID).toBe("hub-control");
  await expect(page.getByText(/^到点了。/)).toBeVisible();
  await expect(page.locator("[data-user-message]")).toHaveText([input]);
});

test("查进度的事项到点接着做只读汇报，不获得托管写权限", async ({
  page,
  request,
  baseURL,
  hubHome,
}) => {
  test.setTimeout(40000);
  await page.goto("/c");
  const question = looks("现在在做什么，哪些做了，哪些还没做", { all: true });
  await expect(await ask(page, question)).toContainText("现在没有在做的事");
  const tid = page.url().split("/").at(-1);
  const m = await post(request, baseURL, "missions", {
    title: "查看任务进度",
    goal: question,
    thread_id: tid,
  });
  const wait = asks("等 1 秒后再看一次", "wait", { until: "time", seconds: 1, then: "再看一次进度", answer_only: true });
  await ask(page, wait);
  await expect(page.locator("[data-owner-receipt]")).toHaveText(/\d\d:\d\d 提醒你：再看一次进度/);
  const read = async () =>
    (await request.get("/api/v1/threads/" + tid, { headers })).json();
  await expect
    .poll(
      async () => {
        const { session, messages } = await read();
        return messages.some((m) => m.SenderID === "hub-control") && session?.Status;
      },
      { timeout: 25000 },
    )
    .toBe("completed");
  const tr = await read();
  expect(tr.thread.MissionID).toBe(m.mission.ID);
  // That turn may only read. The conversation is still as the owner left it.
  const db = new DatabaseSync(join(hubHome, "alex.db"), { readOnly: true });
  const ran = db.prepare("SELECT permission_mode FROM sessions WHERE thread_id=? ORDER BY rowid DESC LIMIT 1").get(tid);
  db.close();
  expect([ran.permission_mode, tr.session.PermissionMode]).toEqual(["plan", "bypass"]);
  expect(
    tr.messages.filter((x) => x.SenderType === "user").map((x) => x.Content),
  ).toEqual([question, wait]);
  await page.reload();
  await expect(page.getByText(/^到点了。/)).toBeVisible();
  await expect(page.locator("[data-turn-answer]").last()).toContainText("只读");
  await capture(page, "read-only-continuation");
});
