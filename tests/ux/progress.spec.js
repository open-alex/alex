import { test, expect, capture, bar, openMore, visit } from "./fixture.js";
import { decider, useDecider } from "./decider.js";
import { connect, pair } from "./device.js";
import { asks } from "./tools.js";
import { openFixtureDatabase } from "./fixture-db.js";
import { join } from "node:path";
import { anew, answers, count, openBar, enter, goesTo, halted, lineShut, mine, place, tally, threadOf } from "./home.js";
import { arrange, inGroup, openTree, showAll } from "./sidebar.js";
async function filterMissions(page, name) {
  await page.getByRole("combobox", { name: "筛选事项状态" }).click();
  await page.getByRole("option", { name, exact: true }).click();
}
async function settle(dialog) {
  await dialog.evaluate(async (el) => {
    await new Promise(requestAnimationFrame);
    await Promise.all(
      el
        .getAnimations({ subtree: true })
        .filter((a) => a.effect.getComputedTiming().iterations !== Infinity)
        .map((a) => a.finished),
    );
  });
}
const button = (root, name) => root.getByRole("button", { name, exact: true });
const headers = { "X-Alex-Web": "1" };
const current = async (request) =>
  (await request.get("/api/v1/progress", { headers })).json();
const create = async (request, title) => {
  const r = await request.post("/api/v1/missions", {
    headers,
    data: { title, goal: title },
  });
  expect(r.ok()).toBeTruthy();
  return (await r.json()).mission.ID;
};
const askNow = (home, id) => {
  const db = openFixtureDatabase(join(home, "alex.db"));
  try {
    const r = db
      .prepare(
        `INSERT INTO mission_workspace(mission_id,control_json) VALUES(?1,json_object('revision',1,'ask_at',?2))
 ON CONFLICT(mission_id) DO UPDATE SET control_json=json_set(iif(control_json='','{}',control_json),'$.ask_at',?2)`,
      )
      .run(id, new Date(Date.now() - 2000).toISOString());
    expect(r.changes).toBe(1);
  } finally {
    db.close();
  }
};

// Step past the tick that asked the owner, not into the interval between
// expiry and that tick. Otherwise askOwner can rotate the generation while
// the user is typing. TestOneHourQuestionAfterRestartAndExtension exercises
// the clock, the tick itself and stale replies against the real scheduler.
const markWaitAsked = (home, id) => {
  const db = openFixtureDatabase(join(home, "alex.db"));
  try {
    const result = db.prepare(`UPDATE mission_workspace
      SET control_json=json_set(control_json, '$.ask_at', ?2, '$.asked', json('true'))
      WHERE mission_id=?1 AND json_extract(control_json, '$.wait_id') <> ''
        AND NOT coalesce(json_extract(control_json, '$.asked'), 0)`)
      .run(id, new Date(Date.now() - 2000).toISOString());
    expect(result.changes).toBe(1);
  } finally {
    db.close();
  }
};

for (const mobile of [false, true]) {
  test(
    (mobile ? "手机" : "桌面") +
      "进度入口、登记等待、满一小时后延长和自然语言干预",
    async ({ page, request, hubHome }) => {
      if (mobile) await page.setViewportSize({ width: 390, height: 844 });
      const a = await create(request, "构建通过后发版");
      const b = await create(request, "发版后的检查");
      await page.goto("/missions/" + b);
      await button(page, "等条件再开始").click();
      const d = page.getByRole("dialog", { name: "等条件再开始" });
      await d.getByRole("combobox", { name: "等什么" }).click();
      await page.getByRole("option", { name: "另一个事项做完", exact: true }).click();
      await d.getByRole("combobox", { name: "前置事项" }).click();
      await page.getByRole("option", { name: "构建通过后发版" }).click();
      await d.getByLabel("满足后做什么").fill("验证版本");
      await button(d, "登记等待").click();
      const receipt = page.getByRole("status").filter({ hasText: "在等《构建通过后发版》那条做完，做完就开始这一件，不用等你确认。" });
      await expect(receipt.getByRole("link", { name: "《构建通过后发版》" })).toHaveAttribute("href", "/missions/" + a);
      expect((await current(request)).waiting[0].mission_id).toBe(b);
      await page.goto("/");
      await expect(page.locator("[data-timeline]")).toBeVisible();
      for (const name of ["owner", "doing"]) await expect(count(page, name), "在等条件的不用他管，也没有在做").toHaveCount(0);
      await visit(page, "全部进度");
      await expect(page).toHaveURL(/\/progress/);
      const waiting = page.locator("[data-progress-lane=waiting]");
      await expect(waiting).toContainText("构建通过后发版");
      await expect(waiting).toContainText("发版后的检查");
      await capture(page, "wait");
      markWaitAsked(hubHome, b);
      await page.reload();
      const card = page
        .locator("[data-progress-lane=owner] article")
        .filter({ hasText: "发版后的检查" });
      await expect(card).toContainText("没有新进展");
      await button(card, "再等多久").click();
      const extend = page.getByRole("dialog", { name: "再等多久" });
      await extend.getByLabel("时长").fill("2");
      await settle(extend);
      await capture(page, "extend");
      await button(extend, "确认延长").click();
      await expect(page.getByText(/已延长等待，到/)).toBeVisible();
      const delayed = await current(request);
      expect(
        new Date(delayed.waiting[0].ask_at).getTime() - Date.now(),
      ).toBeGreaterThan(7190000);
      expect(delayed.owner.every((i) => i.mission_id !== b)).toBe(true);
      markWaitAsked(hubHome, b);
      await page.reload();
      await button(card, "直接干预").click();
      const answer = page.getByRole("dialog", { name: "直接干预" });
      await answer.getByLabel("你希望怎么做").fill("先核对本地已发布版本");
      await settle(answer);
      await capture(page, "intervene");
      await button(answer, "交给原事项").click();
      await expect(page.getByText("已把这条指令交给原事项。")).toBeVisible();
      const detail = async () =>
        (await request.get("/api/v1/missions/" + b, { headers })).json();
      await expect
        .poll(async () => (await detail()).mailbox?.[0]?.status, {
          timeout: 14000,
        })
        .toBe("done");
      expect((await detail()).mailbox[0].instruction).toBe(
        "先核对本地已发布版本",
      );
      expect((await detail()).mailbox).toHaveLength(1);
      expect((await current(request)).waiting).toHaveLength(0);
      expect(
        await page
          .locator("main")
          .evaluate((el) => el.scrollWidth - el.clientWidth),
      ).toBeLessThanOrEqual(1);
      const condition = (await current(request)).conditions.find(
        (w) => w.mission_id === b,
      );
      expect(condition).toMatchObject({ state: "intervened", count: 0 });
      expect(condition.next_at).toBeUndefined();
      await page.goto("/automations?view=waits");
      const history = page.locator("[data-mission-waits]");
      await history.getByRole("radio", { name: /^已结束/ }).click();
      await expect(history).toContainText("已人工接管");
      await expect(history).toContainText("原条件没有触发");
      await expect(history).not.toContainText(/已唤醒|下次检查/);
      expect(a).not.toBe(b);
    },
  );
}

// Its time has come.
const due = (home, id) => {
  const db = openFixtureDatabase(join(home, "alex.db"));
  try {
    const at = new Date(Date.now() - 2000).toISOString();
    expect(db.prepare("UPDATE triggers SET next_run_at=?1,schedule_expr=json_set(schedule_expr,'$.at',?1) WHERE mission_id=?2 AND enabled=1").run(at, id).changes).toBe(1);
  } finally {
    db.close();
  }
};

for (const width of [390, 1440])
  test.describe("从域名登记等待 " + width, () => {
    test.use({ entry: "domain", viewport: { width, height: 844 } });
    test(width + "px 勾上「到时只查看和回答，不改文件」，到点那一轮只读；不勾的照旧能改", async ({ page, request, hubHome }) => {
      const began = async (title, only) => {
        const id = await create(request, title);
        await page.goto("/missions/" + id);
        await button(page, "等条件再开始").click();
        const d = page.getByRole("dialog", { name: "等条件再开始" });
        await d.getByLabel("本地时间").fill(await page.evaluate(() => {
          const at = new Date(Date.now() + 36e5);
          return new Date(at - at.getTimezoneOffset() * 6e4).toISOString().slice(0, 16);
        }));
        await d.getByLabel("满足后做什么").fill("看看构建过了没有");
        const box = d.getByRole("checkbox", { name: "到时只查看和回答，不改文件" });
        await expect(box, "不勾就跟以前一样").not.toBeChecked();
        if (only) {
          await d.getByText("到时只查看和回答，不改文件", { exact: true }).click();
          await expect(box).toBeChecked();
          await settle(d);
          await capture(page, "answer-only-" + width);
        }
        await button(d, "登记等待").click();
        await expect(page.getByRole("status").filter({ hasText: "看看构建过了没有" })).toContainText(only ? "提醒你：" : "接着做：");
        due(hubHome, id);
        const woken = async () => (await (await request.get("/api/v1/missions/" + id, { headers })).json()).mailbox?.[0];
        await expect.poll(async () => (await woken())?.status, { timeout: 15000 }).toBe("done");
        return (await (await request.get("/api/v1/threads/" + (await woken()).thread_id)).json()).session;
      };
      expect((await began("等构建结果", true)).PermissionMode).toBe("plan");
      const usual = await began("整理发布说明", false);
      expect(usual.PermissionMode).toBeTruthy();
      expect(usual.PermissionMode).not.toBe("plan");
    });
  });

test("总台一句话建项目并绑定原会话，查全局进度无需模型", async ({
  page,
  request,
}) => {
  await page.goto("/");
  const input = page.locator("main .composer-editor [role=textbox]:visible");
  await input.fill(asks("开始做一个新任务，先帮我创建一个项目", "create_project"));
  await button(page, "发送").click();
  await enter(page, "开始做一个新任务");
  await expect(page).toHaveURL(/\/c\/thr_/);
  await expect(page.getByText(/已创建项目/)).toBeVisible();
  const thread = page.url().split("/").at(-1);
  const project = (
    await (await request.get("/api/v1/projects", { headers })).json()
  )[0];
  const detail = await (await request.get("/api/v1/threads/" + thread)).json();
  expect(detail.thread.MissionID).toBe(project.mission_ids[0]);
  const events = async () =>
    (await (await request.get("/api/v1/status")).json()).telemetry.event_count;
  await expect(page.getByText("已经照办。")).toBeVisible();
  const spent = await events();
  await page.getByRole("link", { name: "查看关联事项" }).click();
  await expect(page).toHaveURL(/\/missions\/mis_/);
  const service = await decider({ "现在在做什么，哪些做了，哪些还没做": ["overall"] });
  await useDecider(request, service);
  await page.goto("/");
  const start = Date.now();
  await input.fill("现在在做什么，哪些做了，哪些还没做");
  await button(page, "发送").click();
  const told = answers(page, "也没有在等你的。");
  await expect(told).toContainText(project.name);
  await expect(told).toContainText(/截至 \d\d-\d\d \d\d:\d\d/);
  await expect(
    told.getByRole("link", { name: "待开始 · 1" }),
  ).toHaveAttribute("href", "/progress?show=idle");
  expect(Date.now() - start).toBeLessThan(10000);
  // The project's own conversation, and the one that keeps this answer.
  expect(
    (await (await request.get("/api/v1/threads")).json()).threads,
  ).toHaveLength(2);
  expect(await events()).toBe(spent);
  await capture(page, "status");
  await told.getByRole("link", { name: "待开始 · 1" }).click();
  const idle = page.locator("[data-progress-state=idle]");
  await expect(idle.locator("article"), "点进来就摊开着").toBeInViewport();
  await expect(idle.locator("article")).toContainText(project.name);
});
test("运行中未挂事项的会话显示在正在做，审批进入等你，本人停下的不留在任何一栏", async ({
  page,
  request,
}) => {
  const started = await request.post("/api/v1/chat/send", {
    data: { prompt: "独立测试 [FAKE:SLOW]", harness: "fake" },
  });
  const id = (await started.json()).thread_id;
  await request.post("/api/v1/chat/send", {
    data: { prompt: "需要决策 [FAKE:APPROVAL]", harness: "fake" },
  });
  await page.goto("/progress");
  await expect(page.locator("[data-progress-lane=doing]")).toContainText(
    "独立测试",
  );
  await expect(page.locator("[data-progress-lane=owner]")).toContainText(
    "需要决策",
  );
  await capture(page, "active");
  await expect(button(page,"飞书摘要")).toHaveCount(0);
  expect((await current(request)).summary).toContain("独立测试");
  await page.goto("/c/" + id);
  await button(page, "停止执行").click();
  await expect(button(page, "停止执行")).toBeHidden();
  await page.goto("/progress");
  await expect(page.locator("[data-progress-lane=owner]")).toContainText("需要决策");
  await expect(page.locator("main").getByText(/独立测试/)).toHaveCount(0);
});
test("从对话一句话启动目标并回到执行记录，等待实际有回执", async ({
  page,
  request,
}) => {
  await page.goto("/c");
  const input = page.locator(".composer-editor [role=textbox]:visible");
  const receipt = page.locator("[data-owner-receipt]").last();
  await input.fill(asks("继续帮我把这个项目做好", "goal", { goal: "把这个项目做好" }));
  await button(page, "发送消息").click();
  await expect(receipt).toContainText("已接手目标「把这个项目做好」");
  const thread = page.url().split("/").at(-1);
  const m = (await (await request.get("/api/v1/threads/" + thread)).json())
    .thread.MissionID;
  expect(m).toBeTruthy();
  await input.fill(asks("等 2 小时后再检查进度", "wait", { until: "time", seconds: 7200, then: "检查进度" }));
  await button(page, "发送消息").click();
  await expect(receipt).toContainText("接着做：检查进度");
  await page.reload();
  await expect(receipt).toContainText("接着做：检查进度");
  const state = await current(request);
  expect(state.waiting[0].mission_id).toBe(m);
  expect(state.waiting[0].thread_id).toBe(thread);
});

test("原对话提问可直接回复中文时长，过期后再发自然语言会取消等待并执行一次", async ({
  page,
  request,
  hubHome,
}) => {
  await page.goto("/c");
  const input = page.locator(".composer-editor [role=textbox]:visible");
  const send = async (text) => {
    await input.fill(text);
    await button(page, "发送消息").click();
    await expect(input).toHaveValue("");
  };
  await send(asks("等 2 小时后再确认交付物", "wait", { until: "time", seconds: 7200, then: "确认交付物" }));
  await expect(page.getByText(/接着做：确认交付物/)).toBeVisible();
  const item = (await current(request)).waiting[0];
  askNow(hubHome, item.mission_id);
  await page.reload();
  await expect(
    page.getByRole("region", { name: "这件事等你决定" }),
  ).toBeVisible();
  await send(asks("再等半小时", "extend_wait", { seconds: 1800 }));
  await expect(page.getByText(/\d\d:\d\d 接着做：确认交付物/)).toHaveCount(2);
  const { waiting, conditions } = await current(request);
  expect(waiting.map((w) => w.mission_id)).toEqual([item.mission_id]);
  const again = conditions.find((w) => w.mission_id === item.mission_id && w.next_at);
  expect(+new Date(again.next_at) - Date.now()).toBeGreaterThan(1780000);
  expect(+new Date(again.next_at) - Date.now()).toBeLessThanOrEqual(1800000);
  askNow(hubHome, item.mission_id);
  await page.reload();
  await send("先查本地记录");
  const last = page.locator("[data-turn-answer]").last();
  await expect(last).toContainText(/ack: /);
  await expect(last).toContainText("先查本地记录");
  await expect(last).not.toContainText("登记的等待条件已满足");
  expect((await current(request)).waiting).toHaveLength(0);
  const { messages } = await (
    await request.get("/api/v1/threads/" + page.url().split("/").at(-1), { headers })
  ).json();
  expect(messages.map((m) => m.SenderType).filter((who) => who !== "system")).toEqual(["user", "assistant", "user", "assistant", "user", "assistant"]);
  expect(messages.at(-2).Content).toBe("先查本地记录");
  const detail = await (
    await request.get("/api/v1/missions/" + item.mission_id, { headers })
  ).json();
  expect(detail.mailbox).toHaveLength(0);
});

test("停滞时的人工指令立即送进正在执行的原会话", async ({
  page,
  request,
  hubHome,
}) => {
  await page.goto("/c");
  const input = page.locator(".composer-editor [role=textbox]:visible");
  await input.fill(asks("持续推进这个工作", "goal", { goal: "推进这个工作" }));
  await button(page, "发送消息").click();
  await expect(page.locator("[data-owner-receipt]")).toContainText("已接手目标");
  await input.fill("先做第一步 [FAKE:SLOW]");
  await button(page, "发送消息").click();
  await expect(button(page, "停止执行")).toBeVisible();
  const ongoing = (await current(request)).doing[0];
  expect(ongoing.mission_id).toBeTruthy();
  askNow(hubHome, ongoing.mission_id);
  await page.reload();
  await button(page.getByRole("region", { name: "这件事等你决定" }), "直接干预").click();
  const d = page.getByRole("dialog", { name: "直接干预" });
  await d.getByLabel("你希望怎么做").fill("先回报现在的情况");
  await button(d, "交给原事项").click();
  await expect(page.getByText(/STEER_APPLIED: 先回报现在的情况/)).toBeVisible();
  expect((await current(request)).owner).toHaveLength(0);
  await button(page, "停止执行").click();
});

for (const mobile of [false, true]) {
  test(
    (mobile ? "手机" : "桌面") +
      "进度摘要明确还有几项，同名目标能区分并打开被省略的那条",
    async ({ page, request, hubHome }) => {
      if (mobile) await page.setViewportSize({ width: 390, height: 844 });
      const oldest = await create(request, "需要核对的最早一项");
      askNow(hubHome, oldest);
      for (let i = 0; i < 5; i++)
        askNow(hubHome, await create(request, "继续帮我把这个项目做好"));
      const initial = await current(request);
      expect(initial.owner).toHaveLength(6);
      expect(initial.owner.at(-1).mission_id).toBe(oldest);
      const prompt = "现在在做什么，哪些做了，哪些还没做";
      const service = await decider({ [prompt]: ["overall"] });
      await useDecider(request, service);
      await page.goto("/");
      const input = page.locator("main .composer-editor [role=textbox]:visible");
      await input.fill(prompt);
      const start = Date.now();
      await button(page, "发送").click();
      const reply = answers(page);
      await expect(reply).toContainText("等你 · 6");
      const more = reply.getByRole("link", { name: "另有 1 项，查看全部" });
      await expect(more).toHaveAttribute("href", "/progress?show=owner");
      expect(Date.now() - start).toBeLessThan(10000);
      const duplicates = reply.getByRole("link", {
        name: /继续帮我把这个项目做好/,
      });
      await expect(duplicates).toHaveCount(5);
      expect(new Set(await duplicates.allTextContents()).size).toBe(5);
      for (let i = 0; i < 5; i++) {
        await expect(duplicates.nth(i)).toHaveAttribute(
          "href",
          "/missions/" + initial.owner[i].mission_id,
        );
      }
      await capture(page, "summary");
      await more.click();
      await expect(page).toHaveURL(/\/progress\?show=owner$/);
      const lane = page.locator("[data-progress-lane=owner]");
      await expect(lane).toBeVisible();
      await expect(lane.locator("[data-progress-card]")).toHaveCount(6);
      const hidden = lane
        .locator("article")
        .filter({ hasText: "需要核对的最早一项" });
      await hidden.getByRole("link", { name: "打开事项" }).click();
      await expect(page).toHaveURL(new RegExp("/missions/" + oldest + "$"));
      expect(
        (await (await request.get("/api/v1/status")).json()).telemetry
          .event_count,
      ).toBe(0);
    },
  );
}

for (const width of [1440, 390]) {
  test(
    width + "px 总台查询后整段进度可见，底部输入框不遮住最后一项",
    async ({ page, request, baseURL, hubHome }) => {
      await page.setViewportSize({ width, height: width === 390 ? 844 : 900 });
      for (let i = 0; i < 5; i++)
        askNow(
          hubHome,
          await create(
            request,
            "同类审计先 hold 住，等 266f4d2 推到 origin 之后再开始",
          ),
        );
      for (let i = 1; i <= 3; i++) {
        const mid = await create(
          request,
          "第 " + i + " 个版本已完成交接，继续核对剩余交付清单和当前设备",
        );
        const r = await request.post("/api/v1/missions/" + mid + "/workspace", {
          headers: { ...headers, Origin: baseURL },
          data: { action: "complete", checked: [], revision: 1 },
        });
        expect(r.ok()).toBeTruthy();
      }
      const service = await decider({ "现在在做什么，哪些做了，哪些还没做": ["overall"] });
      await useDecider(request, service);
      await page.goto("/");
      await expect(count(page, "owner")).toHaveText(tally("等你", 5));
      const input = page.locator("main .composer-editor [role=textbox]:visible");
      await input.fill("现在在做什么，哪些做了，哪些还没做");
      await button(page, "发送").click();
      const block = answers(page);
      await expect(block.locator("strong")).toHaveText([
        "等你 · 5",
        "刚完成 · 3",
      ]);
      const full = block.locator('a[href="/progress?show=done"]');
      await expect(full).toContainText("另有 2 项");
      await expect(block).toBeInViewport({ ratio: 0.995 });
      await expect(block.locator("li").last()).toBeInViewport({ ratio: 0.99 });
      await capture(page, "overview-full-answer");
      await full.click();
      await expect(
        page.locator("[data-progress-lane=done] article"),
      ).toHaveCount(3);
    },
  );
}

const box = (page) => page.locator("main .composer-editor [role=textbox]:visible");
/** 线上最后一行：发出去、还没有下文的那句。 */
const going = (page) => page.locator("[data-sending]");
/** 那一行先是他的话，下面写着到哪一步了；还在路上的，前面写着从哪儿说的。 */
const line = (at, words) => new RegExp("^" + words.replace(/[[\]]/g, "\\$&") + "\\s*" + (at === THINKING ? "域名\\s*" : "") + at);
const THINKING = "正在看放到哪", BEHIND = "等前一句有了着落就发", UNHEARD = "没等到回音，不知道送到没有";
const SAID = "**/api/v1/chat/said/**";
const FAILED = "没送到：刚才断开了一会儿";
/** 从导航切到事项页，再切回首页。 */
const away = async (page) => {
  const nav = page.locator("nav:visible, aside:visible");
  await nav.getByRole("link", { name: "事项", exact: true }).click();
  await expect(page).toHaveURL("/missions");
  await nav.getByRole("link", { name: "总台", exact: true }).click();
};
/** Alex 实际收到这句几次。 */
const said = async (request, words) => {
  const { threads } = await (await request.get("/api/v1/threads", { headers })).json();
  const all = await Promise.all((threads ?? []).map(async ({ ID }) => (await (await request.get("/api/v1/threads/" + ID, { headers })).json()).messages ?? []));
  return all.flat().filter((m) => m.SenderType === "user" && m.Content === words).length;
};
const fits = async (page) =>
  expect(await page.locator("main").evaluate((el) => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(1);
const send = async (request, prompt, more) => {
  const res = await request.post("/api/v1/chat/send", { data: { prompt, harness: "fake", ...more } });
  expect(res.ok(), await res.text()).toBeTruthy();
  return (await res.json()).thread_id;
};

for (const width of [1440, 390])
  test.describe("域名入口 " + width, () => {
    test.use({ entry: "domain", viewport: { width, height: 844 } });

    test(width + "px 在首页连着交代三件，一直留在首页，三件都在正在做，点开才进对话", async ({ page, request }) => {
      const slots = await request.patch("/api/v1/nodes/local", { data: { turns: 3 } });
      expect(slots.ok()).toBeTruthy();
      await page.goto("/");
      for (const words of ["整理值班手册", "核对发布清单", "清点备用钥匙"]) {
        if (words !== "整理值班手册") await anew(page);
        await box(page).fill(words + " [FAKE:SLOW]");
        await box(page).press("Enter");
        await expect(box(page)).toHaveValue("");
        await expect(mine(page)).toContainText(words);
        await expect(mine(page)).toHaveAttribute("data-state", "running");
        await expect(mine(page)).toBeInViewport({ ratio: 1 });
        await expect(page).toHaveURL("/");
      }
      await expect(count(page, "doing")).toHaveText(tally("在做", 3));
      await expect(page.locator("[data-doing]")).toHaveCount(3);
      await fits(page);
      await capture(page, "three-sent");
      await expect(page.locator("[data-mine]")).toHaveText([/整理值班手册/, /核对发布清单/, /清点备用钥匙/]);
      await enter(page);
      await expect(page).toHaveURL(/\/c\/thr_/);
      await expect(page.locator("[data-user-message]")).toContainText("清点备用钥匙");
    });

    test(width + "px 首页那句话后来停止、中断、转交终端还是答完了，各写各的", async ({ page, request }) => {
      await page.goto("/");
      const say = async (words, follows = true) => {
        if (follows) await anew(page);
        else await goesTo(page, "新开一件"); // 没有可接的
        await box(page).fill(words);
        await button(page, "发送").click();
        return threadOf(page, words);
      };
      const id = await say("跑一遍全部测试 [FAKE:SLOW]", false);
      await expect(page.locator(`[data-doing-thread="${id}"]`)).toBeVisible();
      const res = await request.post(`/api/v1/threads/${id}/interrupt`, { headers, data: {} });
      expect(res.ok()).toBeTruthy();
      await expect(halted(page)).toContainText("你停下了");
      await expect(page.locator("[data-doing]")).toHaveCount(0);
      await expect(page.locator("[data-answer]"), "停下的不算回答").toHaveCount(0);
      await fits(page);
      await capture(page, "stopped");
      await say("查慢查询 [FAKE:503]");
      await expect(answers(page)).toHaveAttribute("data-kind", "failed");
      await expect(answers(page)).toContainText("没做完");
      await capture(page, "failed");
      const taken = await say("查一下日志 [FAKE:SLOW]");
      const { session } = await (await request.get("/api/v1/threads/" + taken, { headers })).json();
      expect((await request.post(`/api/v1/sessions/${session.ID}/detach`, { headers, data: {} })).ok()).toBeTruthy();
      await expect(page.locator("[data-doing]")).toHaveCount(0);
      await expect(page.locator("[data-answer]"), "转到终端去的没有失败，也没有回答").toHaveCount(1);
      await expect(halted(page)).toContainText("已转交终端");
      await capture(page, "detached");
      // 转到终端去的那条，网页上说的不接着它。
      await say("珠峰有多高", false);
      await expect(answers(page)).toContainText("ack: 珠峰有多高");
    });

    test(width + "px 先存着的那句没发出去就写没发出，原话还在，点重发就发", async ({ page, request }) => {
      const id = await send(request, "推送发布分支 [FAKE:APPROVAL]");
      await page.route("**/api/v1/intake/send", async (r) => {
        const url = r.request().url().replace("intake/send", "chat/send");
        await r.fulfill({ response: await r.fetch({ url, postData: JSON.stringify({ ...r.request().postDataJSON(), thread_id: id }) }) });
      });
      await page.goto("/");
      await box(page).fill("顺便写个说明");
      await button(page, "发送").click();
      await expect(mine(page)).toContainText("顺便写个说明");
      await expect(mine(page)).toHaveAttribute("data-state", "queued");
      await expect(mine(page).getByRole("status")).toBeVisible();
      await capture(page, "held");
      const res = await request.post(`/api/v1/threads/${id}/interrupt`, { headers, data: {} });
      expect(res.ok()).toBeTruthy();
      await expect(mine(page)).toHaveAttribute("data-state", "unsent");
      await expect(mine(page)).toContainText("没有送到：你停止了上一轮。");
      await expect(mine(page)).toContainText("顺便写个说明");
      await expect(mine(page)).not.toContainText(/已存着|回复|做完就发/);
      await fits(page);
      await capture(page, "unsent");
      await button(mine(page), "重发").click();
      await expect(answers(page)).toContainText("ack: 顺便写个说明");
      await page.goto("/c/" + id);
      await expect(page.getByText("ack: 顺便写个说明")).toBeVisible();
    });

    test(width + "px 判断归哪件要三秒，按下去话马上离开输入框，写着在想放哪儿，判断完写交代得怎样", async ({ page, request }) => {
      test.setTimeout(60_000);
      let late = 0;
      const service = await decider({}, () => new Promise((done) => setTimeout(done, late)));
      await useDecider(request, service);
      late = 3000;
      await page.goto("/");
      await box(page).fill("核对发布清单 [FAKE:SLOW]");
      await page.locator("[data-timeline]").evaluate((el) => el.scrollTo(0, el.scrollHeight));
      await button(page, "发送").click();
      await expect(going(page)).toHaveText(line(THINKING, "核对发布清单 [FAKE:SLOW]"), { timeout: 1000 });
      await expect(box(page)).toHaveValue("");
      await expect(going(page)).toBeInViewport({ ratio: 1 });
      await expect(page.locator("[data-mine]")).toHaveCount(0); // 还没判断完，不写归到了哪儿
      await fits(page);
      await capture(page, "sorting");
      await expect(mine(page)).toHaveAttribute("data-state", "running");
      await expect(going(page)).toHaveCount(0);
      await expect(mine(page)).toContainText("核对发布清单 [FAKE:SLOW]");
      await expect(mine(page)).toBeInViewport({ ratio: 1 });
      await expect(place(page)).toBeVisible();
      await expect(count(page, "doing")).toHaveText(tally("在做", 1));
      await capture(page, "sorted");
      // 离开再回来，还在安排的那句也看得到。
      let answer;
      const held = new Promise((done) => (answer = done));
      await page.route("**/api/v1/intake/send", async (r) => { await held; await r.continue(); });
      await box(page).fill("整理值班手册 [FAKE:SLOW]");
      await button(page, "发送").click();
      await expect(going(page)).toContainText("整理值班手册 [FAKE:SLOW]", { timeout: 1000 });
      await away(page);
      await expect(going(page)).toContainText("整理值班手册 [FAKE:SLOW]");
      await expect(box(page)).toHaveValue("");
      answer();
      await expect(count(page, "doing")).toHaveText(tally("在做", 2));
      await expect(going(page)).toHaveCount(0);
      expect(service.asked.map((one) => one.said)).toEqual(["核对发布清单 [FAKE:SLOW]", "整理值班手册 [FAKE:SLOW]"]);
    });

    test(width + "px 首页的话一直没有回音，半分钟内写出来，自己问清楚：送到了就写交代得怎样，没送到就回到框里，不做两遍", async ({ page, request }) => {
      test.setTimeout(120_000);
      await page.clock.install();
      await page.goto("/");
      // 送到了，回音一直不来，一时也问不到，线上也读不到。
      const open = await lineShut(page);
      await page.route(SAID, (r) => r.abort("connectionreset"));
      const delivered = Promise.withResolvers();
      await page.route("**/api/v1/intake/send", r => delivered.resolve(r.fetch()), { times: 1 });
      await box(page).fill("核对发布清单");
      const started = await page.evaluate(() => Date.now() + 1000);
      await page.clock.pauseAt(new Date(started));
      await button(page, "发送").click();
      // 真正发给 Hub，但不给页面回包。到 25 秒前仍要显示正在发送。
      expect((await delivered.promise).ok()).toBe(true);
      await page.clock.runFor(100);
      await expect(going(page)).toContainText("正在看放到哪");
      await page.clock.fastForward(24_999 - 100);
      await expect(going(page)).toContainText("正在看放到哪");
      const checking = page.waitForRequest(SAID);
      await page.clock.runFor(1);
      await page.clock.resume();
      await checking;
      await expect(going(page)).toContainText(line(UNHEARD, "核对发布清单"), { timeout: 32_000 });
      expect(await page.evaluate(() => Date.now()) - started).toBeLessThanOrEqual(32_000);
      await expect(box(page)).toHaveValue("");
      await capture(page, "no-reply");
      await page.unroute(SAID);
      open();
      await expect(mine(page)).toContainText("核对发布清单");
      await expect(going(page)).toHaveCount(0);
      await expect(box(page)).toHaveValue("");
      expect(await said(request, "核对发布清单")).toBe(1);
      // 没送到就刷新了。
      await page.route("**/api/v1/intake/send", () => {}, { times: 1 });
      await box(page).fill("整理值班手册");
      const left = page.waitForRequest("**/api/v1/intake/send");
      await button(page, "发送").click();
      await expect(going(page)).toBeVisible();
      await left; // 已经交出去了才刷新，不是还没来得及发
      await page.reload();
      await expect(box(page)).toHaveValue("整理值班手册");
      await expect(page.locator("main").getByRole("alert")).toHaveText(FAILED);
      await capture(page, "reloaded");
      expect(await said(request, "整理值班手册")).toBe(0);
      await button(page, "发送").click();
      await expect(mine(page)).toContainText("整理值班手册");
      expect(await said(request, "整理值班手册")).toBe(1);
    });

    test(width + "px 首页那句刚发出，页面就被系统收掉了，再打开自己问到送到了哪儿，只做一次", async ({ page, request }) => {
      await page.goto("/");
      // 页面自己什么都来不及做，发送的结果它永远收不到。
      await page.evaluate(() => {
        const real = window.fetch;
        window.fetch = (url, how) => (String(url).endsWith("/intake/send") ? (real(url, { ...how, signal: undefined, keepalive: true }).catch(() => {}), new Promise(() => {})) : real(url, how));
      });
      await box(page).fill("核对发布清单");
      await button(page, "发送").click();
      await expect(box(page)).toHaveValue("");
      await expect.poll(() => said(request, "核对发布清单")).toBe(1);
      await page.reload();
      await expect(mine(page)).toContainText("核对发布清单");
      await expect(answers(page)).toContainText("ack: 核对发布清单");
      await expect(going(page)).toHaveCount(0);
      await expect(page.locator("[data-unheard]")).toHaveCount(0);
      await expect(box(page)).toHaveValue("");
      expect(await said(request, "核对发布清单")).toBe(1);
    });

    test(width + "px 第一句还在安排时发第二句就排上；第一句没有回音又刷新，两句都留着，各做一次", async ({ page, request }) => {
      test.setTimeout(60_000);
      await page.goto("/");
      let cut;
      const held = new Promise((done) => (cut = done));
      const open = await lineShut(page);
      await page.route(SAID, (r) => r.abort("connectionreset"));
      await page.route("**/api/v1/intake/send", async (r) => { await r.fetch(); await held; await r.abort("connectionreset"); }, { times: 1 });
      await box(page).fill("核对发布清单");
      await button(page, "发送").click();
      await expect(going(page)).toBeVisible();
      await box(page).fill("整理值班手册");
      if (width === 1440) await box(page).press("Enter");
      else await button(page, "发送").click();
      await expect(going(page)).toHaveText([line(THINKING, "核对发布清单"), line(BEHIND, "整理值班手册")]);
      await expect(box(page)).toHaveValue("");
      await fits(page);
      await capture(page, "early");
      cut();
      await expect(going(page)).toHaveText([line(UNHEARD, "核对发布清单"), line(BEHIND, "整理值班手册")]);
      expect(await going(page).getByText("核对发布清单", { exact: true }).evaluate((el) => el.scrollWidth - el.clientWidth), "哪一句要看得全").toBeLessThanOrEqual(1);
      await fits(page);
      await capture(page, "unheard");
      expect(await said(request, "整理值班手册")).toBe(0);
      await page.reload();
      await expect(going(page)).toHaveText(line(UNHEARD, "核对发布清单"));
      await expect(box(page)).toHaveValue("整理值班手册");
      await expect(page.locator("main").getByRole("alert")).toHaveText("没送到：刷新页面时还没发出去");
      await page.unroute(SAID);
      open();
      await expect(mine(page)).toContainText("核对发布清单");
      await expect(going(page)).toHaveCount(0);
      await expect(box(page)).toHaveValue("整理值班手册");
      await button(page, "发送").click();
      await expect(mine(page)).toContainText("整理值班手册");
      for (const words of ["核对发布清单", "整理值班手册"]) expect(await said(request, words)).toBe(1);
    });

    test(width + "px 第一句还在安排，接着打的一个字都不少，跟第一句开头一样、整句一样也留着", async ({ page, request }) => {
      await page.goto("/");
      let go;
      const hold = () => {
        const held = new Promise((done) => (go = done));
        return page.route("**/api/v1/intake/send", async (r) => { await held; await r.continue(); }, { times: 1 });
      };
      await hold();
      await box(page).fill("继续");
      await button(page, "发送").click();
      await expect(going(page)).toContainText("继续");
      await box(page).pressSequentially("继续做第二个", { delay: 20 });
      await expect(box(page)).toHaveValue("继续做第二个");
      go();
      await expect(mine(page)).toContainText("继续");
      await expect(box(page)).toHaveValue("继续做第二个");
      await hold();
      await button(page, "发送").click();
      await expect(going(page)).toContainText("继续做第二个");
      await box(page).fill("继续做第二个");
      await expect(box(page)).toHaveValue("继续做第二个");
      go();
      await expect(mine(page)).toContainText("继续做第二个");
      await expect(box(page)).toHaveValue("继续做第二个");
      await button(page, "发送").click();
      await expect(box(page)).toHaveValue("");
      await expect.poll(() => said(request, "继续做第二个")).toBe(2);
      expect(await said(request, "继续")).toBe(1);
      // Alex 说没办的那句单独列着，正在写的一个字都不动。
      await page.route("**/api/v1/intake/send", async (r) => { await new Promise((done) => (go = done)); await r.fulfill({ status: 503, contentType: "text/plain", body: "设备都不在线" }); }, { times: 1 });
      await expect(going(page)).toHaveCount(0);
      await box(page).fill("核对发布清单");
      await button(page, "发送").click();
      await expect(going(page)).toContainText("核对发布清单");
      await box(page).fill("整理值班手册");
      go();
      const lost = page.locator("[data-unheard]");
      await expect(lost).toContainText(/核对发布清单\s*没送到：设备都不在线/);
      await expect(box(page)).toHaveValue("整理值班手册");
      await expect(page.locator("main").getByRole("alert")).toHaveCount(0); // 原因只写一处
      await fits(page);
      await capture(page, "refused-line");
      await page.reload();
      await expect(lost).toContainText(/核对发布清单\s*没送到：设备都不在线/);
      await expect(box(page)).toHaveValue("整理值班手册");
      await button(page, "发送").click();
      await expect(mine(page)).toContainText("整理值班手册");
      await button(lost, "再发一次").click();
      await expect(mine(page)).toContainText("核对发布清单");
      await expect(lost).toHaveCount(0);
      for (const words of ["核对发布清单", "整理值班手册"]) expect(await said(request, words)).toBe(1);
    });

    test(width + "px 第一句被说没办时正在改第二句，光标不动，打到一半的拼音不断；写的是一样的一句也各是各的，框里不变成两行", async ({ page }) => {
      await page.goto("/");
      const lost = page.locator("[data-unheard]");
      const first = async (words) => {
        let go;
        const held = new Promise((done) => (go = done));
        await page.route("**/api/v1/intake/send", async (r) => { await held; await r.fulfill({ status: 503, contentType: "text/plain", body: "设备都不在线" }); }, { times: 1 });
        await box(page).fill(words);
        await button(page, "发送").click();
        await expect(going(page)).toBeVisible();
        return async () => { go(); await expect(going(page)).toHaveCount(0); };
      };
      let refuse = await first("核对发布清单");
      await box(page).fill("整理手册");
      await box(page).evaluate((el) => el.setSelectionRange(2, 2));
      await box(page).pressSequentially("值");
      await refuse();
      await expect(lost).toContainText(/核对发布清单\s*没送到：设备都不在线/);
      await box(page).pressSequentially("班");
      await expect(box(page)).toHaveValue("整理值班手册");
      await button(lost, "不管它了").click();
      await expect(lost).toHaveCount(0);
      refuse = await first("清点备用钥匙");
      const cdp = await page.context().newCDPSession(page);
      await box(page).focus();
      const spell = (text) => cdp.send("Input.imeSetComposition", { text, selectionStart: text.length, selectionEnd: text.length });
      for (const text of ["z", "zh", "zhen", "zheng"]) await spell(text);
      await refuse();
      await expect(lost).toContainText("清点备用钥匙");
      await spell("zhengl");
      await cdp.send("Input.insertText", { text: "整理" });
      await expect(box(page)).toHaveValue("整理");
      await button(lost, "不管它了").click();
      refuse = await first("继续");
      await box(page).fill("继续");
      await refuse();
      await expect(lost).toContainText(/继续\s*没送到：设备都不在线/);
      await expect(box(page)).toHaveValue("继续");
      await expect(page.locator("main").getByRole("alert")).toHaveCount(0);
      await button(lost, "不管它了").click();
      await expect(lost).toHaveCount(0);
      await expect(box(page)).toHaveValue("继续");
      // 列在上面的那句，打字路过一样的字也还在。
      refuse = await first("继续");
      await box(page).fill("整理");
      await refuse();
      await expect(lost).toContainText("继续");
      await box(page).fill("");
      await box(page).pressSequentially("继续");
      await expect(lost).toContainText(/继续\s*没送到：设备都不在线/);
      await expect(page.locator("main").getByRole("alert")).toHaveCount(0);
      await box(page).pressSequentially("做第二个");
      await expect(lost).toContainText(/继续\s*没送到：设备都不在线/);
      await expect(box(page)).toHaveValue("继续做第二个");
    });

    test(width + "px 切到别的页时没发成，回来写着为什么；再发的时候旧的那句收起来", async ({ page, request }) => {
      await page.goto("/");
      let answer;
      const held = new Promise((done) => (answer = done));
      await page.route("**/api/v1/intake/send", async (r) => { await held; await r.fulfill({ status: 503, contentType: "text/plain", body: "设备都不在线" }); }, { times: 1 });
      await box(page).fill("核对发布清单");
      await button(page, "发送").click();
      await expect(going(page)).toBeVisible();
      await page.locator("nav:visible, aside:visible").getByRole("link", { name: "事项", exact: true }).click();
      await expect(page).toHaveURL("/missions");
      answer();
      await page.waitForTimeout(500);
      await page.locator("nav:visible, aside:visible").getByRole("link", { name: "总台", exact: true }).click();
      const why = page.locator("main").getByRole("alert");
      await expect(why).toHaveText("没送到：设备都不在线");
      await expect(box(page)).toHaveValue("核对发布清单");
      await capture(page, "failed-away");
      await page.route("**/api/v1/intake/send", async (r) => { await new Promise((done) => setTimeout(done, 1500)); await r.continue(); }, { times: 1 });
      await button(page, "发送").click();
      await expect(going(page)).toBeVisible();
      await expect(why).toHaveCount(0);
      await expect(going(page)).toBeVisible(); // 还在安排的时候就已经收起来了
      await expect(mine(page)).toContainText("核对发布清单");
      expect(await said(request, "核对发布清单")).toBe(1);
    });

    test(width + "px 设备重启打断的两件，首页写着没做完、给接着做，和进展页数得一样，点进去接着说完就少一件", async ({ page, request, site }) => {
      const broken = page.locator("[data-answer][data-kind=failed]").filter({ has: button(page, "接着做") });
      const listed = page.locator("[data-progress-state=outcome_unknown]");
      const token = await pair(request, "laptop");
      const before = await connect(site.hub, "laptop", token);
      for (const words of ["生成压测报表", "整理发布说明"]) {
        await send(request, words, { node: "laptop" });
        before.report(await before.turn(), "session.started", {});
      }
      await page.goto("/");
      await expect(count(page, "doing")).toHaveText(tally("在做", 2));
      await expect(broken).toHaveCount(0);
      // 设备重启，回来时手上已经没有这两轮。页面没有重开。
      before.leave();
      const laptop = await connect(site.hub, "laptop", token, { seq: before.seq() });
      await expect(broken).toHaveText([/生成压测报表[^]*没做完/, /整理发布说明[^]*没做完/]);
      await expect(count(page, "owner"), "没做完的算在等他的里面").toHaveText(tally("等你", 2));
      await expect(count(page, "doing"), "没有在做的").toHaveCount(0);
      await expect(page.locator("[data-doing]")).toHaveCount(0);
      await fits(page);
      await capture(page, "broken-home");
      await page.goto("/progress?show=outcome_unknown");
      await expect(listed.locator("article")).toHaveCount(2);
      await expect(page.locator("[data-owner-none]")).toHaveCount(0);
      await expect(listed).toBeInViewport({ ratio: 1 });
      await fits(page);
      await capture(page, "broken-progress");
      await listed.locator("article").filter({ hasText: "生成压测报表" }).getByRole("link", { name: "打开对话" }).click();
      await expect(page.locator("[data-orphan-banner]")).toContainText("这一轮没做完就断了");
      await box(page).fill("接着做完");
      await button(page, "发送消息").click();
      const turn = await laptop.turn();
      for (const [kind, payload] of [["session.started", {}], ["assistant.message", { text: "报表做好了" }], ["session.completed", {}]]) laptop.report(turn, kind, payload);
      await expect(page.getByText("报表做好了", { exact: true })).toBeVisible();
      await page.goto("/");
      await expect(broken).toHaveCount(1);
      await expect(broken).toContainText("整理发布说明");
      await expect(broken).not.toContainText("生成压测报表");
      laptop.leave();
    });

    test(width + "px 断掉的事项和对话，首页写没做完，进展页、对话列表、事项列表区分待核对和失败；看过的失败仍然没做完", async ({ page, request, site }) => {
      const { mission } = await (await request.post("/api/v1/missions", { data: { title: "登录页上线", goal: "登录页上线" } })).json();
      const failed = await send(request, "查慢查询 [FAKE:503]");
      await expect.poll(async () => (await current(request)).owner.map((it) => it.thread_id)).toEqual([failed]);
      const token = await pair(request, "laptop");
      const before = await connect(site.hub, "laptop", token);
      for (const [words, more] of [["登录页改好", { mission_id: mission.ID }], ["整理发布说明", {}]]) {
        await send(request, words, { node: "laptop", ...more });
        before.report(await before.turn(), "session.started", {});
      }
      before.leave();
      const laptop = await connect(site.hub, "laptop", token, { seq: before.seq() });
      await page.goto("/progress");
      await button(page.locator("[data-progress-lane=owner]"), "先放着").click();
      await expect.poll(async () => (await current(request)).owner).toEqual([]);
      await page.goto("/");
      const broken = page.locator("[data-answer][data-kind=failed]");
      for (const words of ["登录页改好", "整理发布说明"]) await expect(broken.filter({ hasText: words })).toContainText("没做完");
      await expect(button(broken.filter({ hasText: "整理发布说明" }), "先放着")).toBeVisible();
      await expect(button(broken.filter({ hasText: "查慢查询" }), "先放着"), "看过的失败不再提").toHaveCount(0);
      await expect(count(page, "owner"), "目标断的和对话断的都数进去，看过的失败不算").toHaveText(tally("等你", 2));
      await page.goto("/progress?show=outcome_unknown");
      const listed = page.locator("[data-progress-state=outcome_unknown]");
      await expect(listed.locator("article")).toHaveCount(2);
      await expect(listed).toContainText("登录页上线");
      await fits(page);
      await capture(page, "broken-goal");
      await page.goto("/missions/" + mission.ID);
      await expect(page.locator(".ws-state").filter({ hasText: "已中断" }).first()).toBeVisible();
      await page.goto("/c");
      await openTree(page);
      await showAll(page);
      await arrange(page, "按状态");
      const group = inGroup(page, "s:failed");
      await expect(inGroup(page, "s:unknown").locator(".ws-count")).toHaveText("2");
      await expect(group.locator(".ws-count")).toHaveText("1");
      await expect(group).toContainText("没做完");
      await expect(group).toContainText("查慢查询");
      await expect(inGroup(page, "s:done").locator(`[data-thread="${failed}"]`)).toHaveCount(0);
      laptop.leave();
    });

    test(width + "px 接着说完的那条说，读到新的样子以前不写已回复；没做完就写没做完", async ({ page, request }) => {
      test.setTimeout(60_000);
      const id = await send(request, "珠峰有多高");
      await expect.poll(async () => (await (await request.get("/api/v1/threads/" + id)).json()).thread.Status).toBe("completed");
      await page.route("**/api/v1/intake/send", async (r) => {
        const url = r.request().url().replace("intake/send", "chat/send");
        await r.fulfill({ response: await r.fetch({ url, postData: JSON.stringify({ ...r.request().postDataJSON(), thread_id: id }) }) });
      });
      await page.goto("/");
      await expect(answers(page)).toContainText("ack: 珠峰有多高");
      // 发出去以后，新的一次读取先都压着。
      let go;
      const held = new Promise((done) => (go = done));
      for (const url of ["**/api/v1/timeline?*", "**/api/v1/threads", "**/api/v1/progress"]) await page.route(url, async (r) => { await held; await r.fallback().catch(() => {}); });
      await box(page).fill("那第二高呢 [FAKE:503]");
      await button(page, "发送").click();
      const there = page.locator("[data-landed]");
      await expect(there).toContainText("那第二高呢");
      for (let i = 0; i < 5; i++) {
        expect(await there.innerText()).toContain("那第二高呢");
        await expect(page.locator("[data-answer]"), "前一句的回答不算它的").toHaveCount(1);
        await page.waitForTimeout(100);
      }
      go();
      await expect(answers(page)).toContainText("没做完");
      await expect(answers(page)).not.toContainText("等你");
      await fits(page);
      await capture(page, "not-done");
    });

    test(width + "px 先存着的那句在另一个窗口删掉了，首页上也没有了，前一句的回答不写成它的", async ({ page, request }) => {
      test.setTimeout(60_000);
      const id = await send(request, "推送发布分支 [FAKE:APPROVAL]");
      await page.route("**/api/v1/intake/send", async (r) => {
        const url = r.request().url().replace("intake/send", "chat/send");
        await r.fulfill({ response: await r.fetch({ url, postData: JSON.stringify({ ...r.request().postDataJSON(), thread_id: id }) }) });
      });
      await page.goto("/");
      await box(page).fill("顺便写个说明");
      await button(page, "发送").click();
      await expect(mine(page, "顺便写个说明")).toHaveAttribute("data-state", "queued");
      const { followups } = await (await request.get("/api/v1/threads/" + id, { headers })).json();
      expect((await request.delete("/api/v1/followups/" + followups[0].id, { headers })).ok()).toBeTruthy();
      await expect(page.locator("[data-mine]")).toHaveCount(1);
      await expect(page.locator("main")).not.toContainText("顺便写个说明");
      await capture(page, "dropped");
      // 前一轮后来答完了，跟这一句没关系。
      const { approvals } = await (await request.get("/api/v1/approvals?status=pending", { headers })).json();
      expect((await request.post("/api/v1/approvals/" + approvals[0].ID + "/resolve", { headers, data: { approved: true } })).ok()).toBeTruthy();
      await expect(answers(page)).toContainText("ack: 推送发布分支");
      await expect(page.locator("main")).not.toContainText("顺便写个说明");
    });

    test(width + "px 没等到回音、问到其实存着的，写已存着；回音还在路上就轮到它发了出去的，不写成已删掉", async ({ page, request }) => {
      test.setTimeout(60_000);
      const id = await send(request, "推送发布分支 [FAKE:APPROVAL]");
      const there = async (r) => {
        const url = r.request().url().replace("intake/send", "chat/send");
        return r.fetch({ url, postData: JSON.stringify({ ...r.request().postDataJSON(), thread_id: id }) });
      };
      await page.goto("/");
      await page.route("**/api/v1/intake/send", async (r) => { await there(r); await r.abort("connectionreset"); }, { times: 1 });
      await box(page).fill("顺便写个说明");
      await button(page, "发送").click();
      await expect(mine(page)).toContainText("顺便写个说明");
      await expect(mine(page)).toHaveAttribute("data-state", "queued");
      const { followups } = await (await request.get("/api/v1/threads/" + id, { headers })).json();
      // 后一句的回音还在路上，前一轮就做完了，存着的两句都发了出去。
      await page.route("**/api/v1/intake/send", async (r) => {
        const response = await there(r);
        const { approvals } = await (await request.get("/api/v1/approvals?status=pending", { headers })).json();
        await request.post("/api/v1/approvals/" + approvals[0].ID + "/resolve", { headers, data: { approved: true } });
        await expect.poll(() => said(request, "再列个清单")).toBe(1);
        // 对话里记的是交给设备的那一刻，比前一句存下的时候早（约定的数据）。
        await page.route("**/api/v1/threads/" + id + "?*", async (r) => {
          const json = await (await r.fetch()).json();
          await r.fulfill({ json: { ...json, messages: json.messages.map((m) => (m.Content === "再列个清单" ? { ...m, CreatedAt: new Date(Date.parse(followups[0].at) - 1000).toISOString() } : m)) } });
        });
        await r.fulfill({ response });
      }, { times: 1 });
      await box(page).fill("再列个清单");
      await button(page, "发送").click();
      await expect(mine(page)).toContainText("再列个清单");
      await expect(answers(page, "ack: 顺便写个说明"), "排着的两句各起一轮，先说的先答").toBeVisible();
      await expect(answers(page)).toContainText("ack: 再列个清单");
      await page.waitForTimeout(1000);
      // 回音丢了或来晚了都不改变入队顺序，每句各有一个回答。
      const replies = page.locator("[data-answer]").filter({ hasText: /ack: (顺便写个说明|再列个清单)/ });
      await expect(replies.locator("[data-answers]")).toHaveText(["答：顺便写个说明", "答：再列个清单"]);
      await expect(replies).toHaveCount(2);
      for (const words of ["顺便写个说明", "再列个清单"]) {
        await expect(mine(page, words)).toHaveAttribute("data-state", "done");
        expect(await said(request, words)).toBe(1);
      }
    });

    test(width + "px 停在设置页时来了一个批准，标题和导航上的数字跟着变，从总台查看等你", async ({ page, request }) => {
      await page.goto("/settings");
      const work = bar(page).getByRole("link", { name: "总台", exact: true });
      await expect(work).toHaveCount(1);
      const count = page.locator("[data-owner-count]:visible");
      await expect(page).toHaveTitle("Alex");
      await expect(count).toHaveCount(0);
      const thread = await send(request, "推送发布分支 [FAKE:APPROVAL]");
      await expect(page).toHaveTitle("(1) Alex");
      await expect(count).toHaveText("1");
      await capture(page, "counted");
      await expect(work.locator("[data-owner-count]")).toHaveText("1");
      await work.click();
      await expect(page).toHaveURL("/");
      await openBar(page);
      const card = page.locator("[data-owner-card] [data-progress-card]");
      await expect(card).toContainText("推送发布分支");
      await expect(card).toBeInViewport();
      await page.goBack();
      await expect(page).toHaveURL(/\/settings/);
      const { approvals } = await (await request.get("/api/v1/approvals?status=pending")).json();
      expect(approvals[0].ThreadID).toBe(thread);
      await request.post("/api/v1/approvals/" + approvals[0].ID + "/resolve", { data: { approved: false } });
      await expect(page).toHaveTitle("Alex");
      await expect(count).toHaveCount(0);
    });

    test(width + "px 全部事项写总数，往下拉能到最早那件，搜它的标题也能找到", async ({ page, request }) => {
      test.setTimeout(60_000);
      await create(request, "最早那件还没做完");
      for (let i = 1; i <= 104; i++) {
        const id = await create(request, "值班记录第 " + i + " 份");
        const res = await request.post("/api/v1/missions/" + id + "/workspace", { headers, data: { action: "complete", checked: [], revision: 1 } });
        expect(res.ok()).toBeTruthy();
      }
      await page.goto("/missions");
      const rows = page.locator("[data-mission-row]");
      await expect(page.locator("[data-mission-total]")).toHaveText("105");
      await expect(rows.first()).toContainText("值班记录第 104 份");
      await expect(rows.last()).toContainText("最早那件还没做完");
      expect(await rows.count()).toBeLessThan(105);
      await capture(page, "missions");
      await expect(async () => {
        await rows.last().scrollIntoViewIfNeeded();
        await expect(rows).toHaveCount(105, { timeout: 300 });
      }).toPass();
      await expect(rows.nth(103)).toContainText("值班记录第 1 份");
      await expect(rows.last()).toContainText("最早那件还没做完");
      await expect(page.locator("[data-mission-more]")).toHaveCount(0);
      await page.reload();
      await page.getByRole("searchbox", { name: "搜索事项" }).fill("记录第 2 份");
      await expect(rows).toHaveCount(1);
      await rows.click();
      await expect(page.getByRole("heading", { name: "值班记录第 2 份" })).toBeVisible();
    });
  });

test.describe("三千件事项", () => {
  test.use({ entry: "domain" });

  test("看进行中的不去翻早就做完的，来了更新只重读一次；找很少见的，翻几页就停下来问", async ({ page, request, hubHome }) => {
    test.setTimeout(90_000);
    const db = openFixtureDatabase(join(hubHome, "alex.db"));
    db.exec("BEGIN IMMEDIATE");
    const agent = db.prepare("SELECT id FROM agents").get().id;
    const mission = db.prepare("INSERT INTO missions(id,agent_id,title,status,current_revision_no,current_revision_id,ledger_json,created_at,updated_at) VALUES(?,?,?,?,1,?,?,?,?)");
    const revision = db.prepare("INSERT INTO mission_revisions(id,mission_id,revision_no,goal,created_at) VALUES(?,?,1,?,?)");
    for (let i = 0; i < 3000; i++) {
      const id = "mis_vol_" + String(i).padStart(6, "0"), at = new Date(Date.now() - 86_400_000 - (3000 - i) * 60_000).toISOString();
      mission.run(id, agent, "值班记录第 " + i + " 份", i === 7 ? "archived" : i < 3 ? "active" : "completed", "rev_" + id, JSON.stringify({ objective: "值班记录第 " + i + " 份" }), at, at);
      revision.run("rev_" + id, id, "值班记录第 " + i + " 份", at);
    }
    db.exec("COMMIT");
    db.close();
    let asked = [];
    page.on("request", (r) => { if (/\/api\/v1\/missions(\?|$)/.test(r.url())) asked.push(r.url()); });
    const rows = page.locator("[data-mission-row]");
    await page.goto("/missions");
    await expect(page.locator("[data-mission-total]")).toHaveText("2999"); // 归档的那件不算
    await filterMissions(page, "待开始");
    await expect(rows).toHaveCount(3);
    await page.waitForTimeout(1500);
    expect(asked.length).toBeLessThanOrEqual(3);
    await expect(page.locator("[data-mission-more]")).toHaveCount(0);
    await capture(page, "open-ones");
    // 往下拉过几页以后来了更新，不把每一页都重读。
    await filterMissions(page, "全部状态");
    await expect(async () => {
      await rows.last().scrollIntoViewIfNeeded();
      expect(await rows.count()).toBeGreaterThan(250);
    }).toPass();
    asked = [];
    await create(request, "新来的一件");
    await expect(page.locator("[data-mission-total]")).toHaveText("3000");
    await expect(rows.first()).toContainText("新来的一件");
    await page.waitForTimeout(2000);
    expect(await rows.count()).toBeGreaterThan(250);
    expect(asked.length).toBeLessThanOrEqual(4);
    asked = [];
    await page.goto("/missions?status=已归档");
    await expect(button(page, "继续往前找")).toBeVisible();
    await expect(page.locator("[data-mission-more]")).toContainText(/已看过最近 \d+ 件/);
    expect(asked.length).toBeLessThanOrEqual(4);
    await capture(page, "rare");
  });
});

test("手机底栏有事项，模型从更多里的设置进", async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto("/");
  await expect(bar(page).locator("a, button")).toHaveText(["总台", "对话", "事项", "成果", "更多"]);
  await expect((await openMore(page)).getByRole("menuitem")).toHaveText(["项目", "设备", "全部进度", "知识库", "自动化", "仓库", "设置", "搜索", "调整菜单"]);
  await capture(page, "more");
  await page.keyboard.press("Escape");
  await visit(page, "模型");
  await expect(page).toHaveURL("/models");
});

for (const width of [390, 1440])
  test.describe(width + "px", () => {
  test.use({ entry: width === 1440 ? "domain" : "local" });
  test(width + "px 事项能删：首页和进度页点一下就没了，按错能撤，删掉的在归档里能恢复", async ({ page, request }) => {
    await page.setViewportSize({ width, height: 900 });
    const [slip, junk, open] = [await create(request, "按错的一件"), await create(request, "测试残留"), await create(request, "点开再删")];
    const status = async (id) => (await (await request.get("/api/v1/missions/" + id, { headers })).json()).mission.Status;
    const row = (name) => page.locator("[data-progress-card]").filter({ hasText: name });
    const drop = (name) => row(name).getByRole("button", { name: "删除事项：" + name }).click();
    await page.goto("/");
    // 桌面在右栏，手机从顶上打开抽屉，是同一份清单。
    if (width < 1000) await page.locator(".hm-mtop").getByRole("button", { name: "任务清单", exact: true }).click();
    // 待开始的目标在首页归入「没做完」，默认展开。
    const idle = page.locator("[data-task-group=failed]");
    await expect(idle.locator("summary")).toContainText("没做完");
    await expect(idle.getByRole("button", { name: "删除事项：按错的一件" })).toBeVisible();
    await capture(page, "side");
    await drop("按错的一件");
    await expect(row("按错的一件")).toHaveCount(0);
    expect(await status(slip)).toBe("archived");
    await capture(page, "undo");
    await page.locator(".toast").getByRole("button", { name: "撤销" }).click();
    await expect(row("按错的一件")).toHaveCount(1);
    expect(await status(slip)).toBe("active");
    await page.goto("/progress?show=idle");
    await capture(page, "idle");
    await drop("测试残留");
    await expect(page.locator(".toast")).toContainText("已删除「测试残留」");
    await expect(row("测试残留")).toHaveCount(0);
    await expect(row("点开再删")).toHaveCount(1);

    await page.goto("/missions/" + open);
    await capture(page, "detail");
    await page.getByRole("button", { name: "删除事项", exact: true }).click();
    await expect(page).toHaveURL(/\/missions$/);
    const listed = page.locator("[data-mission-row]");
    await expect(listed).toHaveCount(1);
    await page.reload();
    await expect(listed).toHaveCount(1);
    await expect(listed).toContainText("按错的一件");
    await filterMissions(page, "已归档");
    await expect(listed).toHaveCount(2);
    await listed.filter({ hasText: "测试残留" }).click();
    await page.getByRole("button", { name: "恢复事项" }).click();
    await expect(page.getByRole("button", { name: "删除事项", exact: true })).toBeVisible();
    expect(await status(junk)).toBe("active");
  });
  });
