import { test, expect, capture } from "./fixture.js";
import { showAll, arrange, inGroup, openTree, seek, talk } from "./sidebar.js";
import { asks } from "./tools.js";
import { openFixtureDatabase } from "./fixture-db.js";
import { join } from "node:path";
import { group, inGroup as among, instruct, nextStep, openedItem, part } from "./items.js";
const headers = { "X-Alex-Web": "1" };
const button = (el, name) => el.getByRole("button", { name, exact: true });
async function post(request, baseURL, path, data) {
  const r = await request.post("/api/v1/" + path, {
    headers: { ...headers, Origin: baseURL },
    data,
  });
  expect(r.ok(), await r.text()).toBeTruthy();
  return r.json();
}
for (const width of [1440, 390])
  test(
    width + "px 会话按状态分栏，等待指向具体事项，自动化不显示内部配置",
    async ({ page, request, baseURL }) => {
      await page.setViewportSize({ width, height: 880 });
      const create = async (title) =>
        (await post(request, baseURL, "missions", { title, goal: title }))
          .mission.ID;
      const dep = await create("修复移动端目录选择");
      const work = await create("验证发布版本");
      const completed = await post(request, baseURL, "chat/send", {
        prompt: "普通记录",
        harness: "fake",
      });
      const waiting = await post(request, baseURL, "chat/send", {
        prompt: "核对手机分页",
        harness: "fake",
      });
      const thread = async (tid) =>
        (await request.get("/api/v1/threads/" + tid, { headers })).json();
      await expect
        .poll(async () => (await thread(waiting.thread_id)).thread.Status)
        .toBe("completed");
      await post(request, baseURL, "missions/" + work + "/threads", {
        thread_id: waiting.thread_id,
      });
      await post(request, baseURL, "missions/" + work + "/wait", {
        kind: "mission",
        mission_id: dep,
        thread_id: waiting.thread_id,
        instruction: "复查手机翻页",
      });
      await post(request, baseURL, "chat/send", {
        prompt: "需要授权 [FAKE:APPROVAL]",
        permission_mode: "auto",
        harness: "fake",
      });
      await post(request, baseURL, "chat/send", {
        prompt: "正在核对 [FAKE:SLOW]",
        harness: "fake",
      });
      await page.goto("/c/" + completed.thread_id);
      await openTree(page);
      await showAll(page);
      await arrange(page, "按状态");
      const waits = inGroup(page, "s:run").getByRole("treeitem", { name: /核对手机分页/ });
      await expect(waits.locator("[data-thread-state]")).toHaveAttribute("title", /等条件/);
      await expect(waits).toHaveAttribute("title", /修复移动端目录选择/);
      await expect(inGroup(page, "s:run")).toContainText("正在核对");
      await expect(inGroup(page, "s:wait")).toContainText("需要授权");
      await expect(
        inGroup(page, "s:replied").getByRole("treeitem", { name: /普通记录/ }),
      ).toBeVisible();
      await capture(page, "states");
      await seek(page, "移动端目录");
      await expect(page.locator("#hm-threads [data-thread]")).toHaveCount(1);
      await waits.click();
      const context = page.locator("[data-wait-context]:visible").first();
      await expect(context).toContainText("复查手机翻页");
      await expect(
        context.getByRole("link", { name: /修复移动端目录选择/ }),
      ).toHaveAttribute("href", "/missions/" + dep);
      // 首页只列等他的和在做的。等条件的在事项的「进行中」，那一组写着在等哪件。
      await page.goto("/progress?show=waiting");
      const row = among(page, "wait");
      await expect(row).toContainText("在等你确认《修复移动端目录选择》做完");
      await page.goto("/automations?view=waits");
      const list = page.locator("[data-mission-waits]");
      await expect(list).toContainText("修复移动端目录选择");
      await expect(list).toContainText("复查手机翻页");
      await expect(list).not.toContainText(
        /0001-01-01|thread_id|mis_|thr_|condition/,
      );
      for (const n of ["启用", "现在跑一次", "停用", "删除"])
        await expect(list.getByRole("button", { name: n })).toHaveCount(0);
      await capture(page, "automatic-wait");
      await page.goto("/progress?show=waiting");
      await row.first().getByRole("button").click();
      await nextStep(page).getByRole("link", { name: /修复移动端目录选择/ }).click();
      await expect(page).toHaveURL("/missions/" + dep);
    },
  );
test("等待结束后恢复原话，事项最新和历史结果按 Markdown 显示", async ({
  page,
  request,
  baseURL,
  hubHome,
}) => {
  test.setTimeout(44000);
  await page.goto("/c");
  const prompt = asks("等 1 秒后再核对结果", "wait", { until: "time", seconds: 1, then: "核对结果" });
  await page.locator(".composer-editor [role=textbox]:visible").fill(prompt);
  await button(page, "发送消息").click();
  await page.waitForURL(/\/c\/thr_/);
  const thread = page.url().split("/").at(-1);
  const detail = async () =>
    (await request.get("/api/v1/threads/" + thread, { headers })).json();
  await expect
    .poll(
      async () =>
        (await detail()).messages.filter((x) => x.SenderType === "assistant")
          .length,
      { timeout: 24000 },
    )
    .toBe(2);
  const m = (await detail()).thread.MissionID;
  const db = openFixtureDatabase(join(hubHome, "alex.db"));
  const result =
    "**核对完成**\n\n| 核对项 | 结果 |\n|---|---|\n| 浏览器 | 通过 |\n\n- 已复查 `origin/main`\n- [查看进度](/progress)\n\n![不应加载](https://example.invalid/track.png)";
  try {
    db.prepare(
      "UPDATE messages SET content=? WHERE id=(SELECT id FROM messages WHERE thread_id=? AND sender_type='assistant' ORDER BY rowid DESC LIMIT 1)",
    ).run(result, thread);
  } finally {
    db.close();
  }
  await page.goto("/missions/" + m + "?tab=out");
  const output = page.locator("[data-execution-result]").first();
  await expect(output.locator("strong")).toHaveText("核对完成");
  await expect(output.locator("table")).toContainText("浏览器");
  await expect(output.locator("li code")).toHaveText("origin/main");
  await expect(output.getByRole("link", { name: "查看进度" })).toHaveAttribute(
    "href",
    "/progress",
  );
  await expect(output.locator("img")).toHaveCount(0);
  await expect(page.locator("main")).not.toContainText(
    "登记的等待条件已满足。按原要求",
  );
  await capture(page, "markdown");
  const run = await part(page, "进展");
  await expect(run).not.toContainText("登记的等待条件已满足。按原要求");
  await run.getByText("早先等过的").click();
  await expect(run.locator("[data-wait-context]").first()).toContainText(
    "已满足",
  );
  await page.goto("/automations?view=waits");
  const events = page.locator("[data-mission-waits]");
  await events.getByRole("radio", { name: /^已结束/ }).click();
  await expect(events).toContainText("已满足");
  await expect(events).toContainText("已唤醒 1 次");
  await expect(events).not.toContainText(
    /下次|未启用|thread_id|condition|0001-01-01/,
  );
  await expect(events.getByRole("link", { name: /查看结果/ })).toHaveAttribute(
    "href",
    "/missions/" + m,
  );
  await capture(page, "finished");
  await events.getByRole("link", { name: "查看结果" }).click();
  const mails = (await instruct(page, "仅确认上次回复可见")).locator("[data-mail]");
  await expect(mails).toHaveCount(2);
  await expect(mails.first()).toContainText("有结果", { timeout: 14000 });
  for (const one of await mails.all()) await button(one, "执行详情").click();
  await expect(page.locator("[data-execution-result]")).toHaveCount(2);
  const oldReply = page.locator("[data-execution-result]").last();
  await expect(oldReply.locator("strong")).toHaveText("核对完成");
  await expect(oldReply.locator("table")).toContainText("浏览器");
  await expect(oldReply.locator("img")).toHaveCount(0);
  await expect(output).toContainText("仅确认上次回复可见");
  await oldReply.scrollIntoViewIfNeeded();
  await capture(page, "history-markdown");
  await page.goto("/c/" + thread);
  await showAll(page);
  await arrange(page, "按状态");
  const row = inGroup(page, "s:replied").locator(`[data-thread="${thread}"]`);
  await expect(row).toHaveAttribute("title", /已回复/);
  await expect(row).not.toHaveAttribute("title", /已唤醒/);
});

test("旧等待不会被五十条新对话挤走，五十条之外的也都在，搜索能找回", async ({
  page,
  hubHome,
}) => {
  await page.goto("/c");
  await page.locator(".composer-editor [role=textbox]:visible").fill(asks("等 3 小时后再核对手机布局", "wait", { until: "time", seconds: 10800, then: "核对手机布局" }));
  await button(page, "发送消息").click();
  await expect(page.getByText(/接着做：核对手机布局/)).toBeVisible();
  const id = page.url().split("/").at(-1);
  const db = openFixtureDatabase(join(hubHome, "alex.db"));
  try {
    const insert = db.prepare(
      "INSERT INTO threads(id,chat_id,agent_id,persona_id,title,status,slot_state,created_at,updated_at) SELECT ?,chat_id,agent_id,persona_id,?,?,'released',created_at,? FROM threads WHERE id=?",
    );
    for (let i = 0; i < 56; i++) {
      expect(
        insert.run(
          "thr_extra_" + i,
          "第 " + i + " 个核对",
          i === 0 ? "outcome_unknown" : "completed",
          new Date().toISOString(),
          id,
        ).changes,
      ).toBe(1);
    }
  } finally {
    db.close();
  }
  await page.goto("/c");
  await showAll(page);
  await arrange(page, "按状态");
  await expect(inGroup(page, "s:run").locator(`[data-thread="${id}"]`)).toBeVisible();
  await expect(inGroup(page, "s:unknown")).toContainText("第 0 个核对");
  const ended = inGroup(page, "s:replied"), all = ended.locator("[data-thread]");
  await expect(ended.locator(".ws-count")).toHaveText("55");
  await talk(page, /^还有 \d+ 条$/).click();
  await expect(all).toHaveCount(55);
  await page.locator('[data-node="s:replied"]').click();
  await expect(all).toHaveCount(0);
  await seek(page, "第 7 个核对");
  await expect(all).toHaveCount(1);
  await page.goto("/progress?show=outcome_unknown");
  await expect(among(page, "stuck")).toHaveCount(1);
  await expect(among(page, "stuck")).toBeInViewport();
  await expect(among(page, "you")).toHaveCount(0);
  await among(page, "stuck").getByRole("button").click();
  await expect(nextStep(page)).toContainText("不会自动重发");
  await expect(nextStep(page).getByRole("button", { name: "接着做", exact: true })).toHaveCount(0); // 这一条是直接写进库里的，没有说过话
  await page.goto("/progress?show=waiting");
  await expect(among(page, "wait")).toHaveCount(1);
  await capture(page, "old-active");
});

test("旁观事项明确预览范围，从原对话定位回复，仓库文件只能复制路径", async ({
  page,
  request,
  baseURL,
}) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await page.addInitScript(() =>
    Object.defineProperty(navigator, "clipboard", {
      value: {
        async writeText(value) {
          window.copied = value;
        },
      },
    }),
  );
  const created = await post(request, baseURL, "missions", {
    title: "核对文件清单",
    goal: "核对文件清单",
  });
  const id = created.mission.ID;
  await page.goto("/missions/" + id);
  const path = ".alex-test/report/README.md";
  await instruct(page, "[核对报告](" + path + ")");
  await part(page, "成果");
  const output = page.locator("[data-execution-result]").first();
  await expect(output).toContainText("核对报告");
  await expect(output.locator("a")).toHaveCount(0);
  await button(output, "复制路径").click({ timeout: 3500 });
  await expect.poll(() => page.evaluate(() => window.copied)).toBe(path);
  const loaded = await (
    await request.get("/api/v1/missions/" + id, { headers })
  ).json();
  const item = loaded.mailbox.at(-1);
  expect(item.reply_message_id).toBeTruthy();
  await page.route("**/api/v1/progress", async (route) => {
    const response = await route.fetch();
    await route.fulfill({
      response,
      json: { ...(await response.json()), can_answer: false },
    });
  });
  await page.route("**/api/v1/missions/" + id, async (route) => {
    const answer = {
      ...loaded,
      latest_result: "",
      mailbox: loaded.mailbox.map((i) => ({ ...i, result: undefined })),
    };
    await route.fulfill({ json: answer });
  });
  await page.route("**/api/v1/web/access", (route) =>
    route.fulfill({ json: { remote: true, can_write: false } }),
  );
  try {
    await page.reload();
    await expect(openedItem(page)).toBeVisible();
    await expect(page.locator("[data-execution-result]")).toHaveCount(0);
    await part(page, "进展");
    await expect(page.locator("[data-execution-result]")).toHaveCount(0);
    const hint = page.locator("[data-reply-source]");
    await expect(hint).toContainText("本人可在此预览");
    await expect(hint).toContainText("原对话");
    await capture(page, "observer");
    await page.locator("[data-mail]").getByRole("link", { name: /定位回复/ }).click();
    await expect(page).toHaveURL(
      "/c/" + item.thread_id + "?reply=" + item.reply_message_id,
    );
    const reply = page.locator("#reply-" + item.reply_message_id);
    await expect(reply).toContainText("核对报告");
    await expect(reply.locator('a[href*="README.md"]')).toHaveCount(0);
    await expect(button(reply, "复制路径")).toBeVisible();
    await capture(page, "source-path");
  } finally {
    // A progress refresh can outlive the final screenshot. Let route.fetch()
    // finish reading the body before Playwright disposes the browser context.
    await page.unrouteAll({ behavior: "wait" });
  }
});

test.describe("域名入口", () => {
  test.use({ entry: "domain" });
  test("答完的写「已回复」，转到终端再交还的一轮没答完就写「已停止」，列表和事项页一致", async ({ page, request, baseURL }) => {
    const say = (prompt) => post(request, baseURL, "chat/send", { prompt, harness: "fake", force_new_session: true });
    const status = async (id) => (await (await request.get("/api/v1/threads/" + id, { headers })).json()).thread.Status;
    const answered = await say("整理值班手册"), cut = await say("查一下日志 [FAKE:SLOW]");
    await expect.poll(() => status(answered.thread_id)).toBe("completed");
    await expect.poll(() => status(cut.thread_id)).toBe("running");
    await post(request, baseURL, `sessions/${cut.session_id}/detach`, {});
    await post(request, baseURL, `sessions/${cut.session_id}/handback`, {});
    await expect.poll(() => status(cut.thread_id)).toBe("interrupted");
    await page.goto("/c/" + answered.thread_id);
    await showAll(page);
    await arrange(page, "按状态");
    const row = (id) => inGroup(page, id === cut.thread_id ? "s:stopped" : "s:replied").locator(`[data-thread="${id}"]`);
    await expect(row(answered.thread_id)).toHaveAttribute("title", /已回复/);
    await expect(row(cut.thread_id)).toHaveAttribute("title", /已停止/);
    await capture(page, "answered-and-cut");
    await page.goto("/missions?view=done");
    const done = group(page, "done");
    await expect(done).toContainText("整理值班手册");
    await expect(done).not.toContainText("查一下日志");
  });
});
