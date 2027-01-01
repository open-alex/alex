import { connect, pair } from "./device.js";
import { test, expect, capture, openSearch, searchBox, visit } from "./fixture.js";
import { tools, counts } from "./sidebar.js";

const box = searchBox, open = openSearch;
const firstRow = (page) => page.locator("[cmdk-item]").first();
const group = (page, name) => page.locator("[cmdk-group]").filter({ has: page.locator("[cmdk-group-heading]", { hasText: name }) });

async function send(request, prompt, more) {
  const res = await request.post("/api/v1/chat/send", { data: { prompt, harness: "fake", ...more } });
  expect(res.ok(), await res.text()).toBeTruthy();
  return (await res.json()).thread_id;
}

// The list of work stays away until the function it returns is called.
async function holdWork(page) {
  let arrive;
  const held = new Promise((done) => { arrive = done; });
  await page.route("**/api/v1/progress", async (route) => { await held; await route.fallback(); });
  return arrive;
}

// One waits for a yes or no, one was not done and is his to look at, one is at work and one went well.
async function work(request) {
  const waits = await send(request, "推送发布分支 [FAKE:APPROVAL]");
  const fails = await send(request, "同步账单 [FAKE:503]");
  const fine = await send(request, "整理值班手册");
  const busy = await send(request, "分析日志 [FAKE:SLOW]");
  await expect.poll(async () => {
    const { owner, doing, done } = await (await request.get("/api/v1/progress")).json();
    return [owner, doing, done].map((rows) => rows.map((r) => r.thread_id + " " + r.phase));
  }, { timeout: 15_000 }).toEqual([[waits + " approval", fails + " failed"], [busy + " running"], [fine + " replied"]]);
  return { waits, fails, busy };
}

for (const [width, entry] of [[1440, "domain"], [390, "local"]])
  test.describe(entry === "domain" ? "域名入口" : "本机入口", () => {
    test.use({ entry });

    test(width + "px 打开搜索先列等你和正在做，没做完的也在等你里，输入等我或失败，回车进到那件", async ({ page, request }) => {
      test.setTimeout(45_000);
      await page.setViewportSize({ width, height: 844 });
      const { waits, fails, busy } = await work(request);
      // The list of work arrives after the panel is open.
      const arrive = await holdWork(page);
      await page.goto("/settings");
      await open(page);
      await expect(group(page, "对话").getByRole("option")).toHaveCount(4);
      arrive();
      await expect(page.locator("[cmdk-group-heading]").filter({ visible: true })).toHaveText([/^等你.*2$/, /^正在做.*1$/, "对话", "操作"]);
      await expect(group(page, "对话").getByRole("option"), "上面列过的不再列一遍").toContainText(["整理值班手册"]);
      await expect(group(page, "等你").getByRole("option")).toContainText(["推送发布分支", "同步账单"]);
      await expect(group(page, "正在做").getByRole("option")).toContainText("分析日志");
      await expect(firstRow(page)).toHaveAttribute("aria-selected", "true");
      await capture(page, "opened");

      for (const [words, thread] of [["等我", waits], ["等你", waits], ["失败", fails], ["没做完", fails], ["正在做", busy]]) {
        await box(page).fill(words);
        await expect(firstRow(page)).toHaveAttribute("aria-selected", "true");
        await capture(page, "typed-" + words);
        await page.keyboard.press("Enter");
        await expect(page).toHaveURL("/c/" + thread);
        if (words === "等我") await expect(page.locator("[data-approval-card]")).toBeVisible();
        await open(page);
      }
    });
  });

test("输入页面名回车仍打开那一页，输入标题里的词能找到那件，标题里写着失败的不算失败的那件", async ({ page, request }) => {
  const thread = await send(request, "设置页改版，上次失败了 [FAKE:APPROVAL]");
  const fails = await send(request, "同步账单 [FAKE:503]");
  await expect.poll(async () => (await (await request.get("/api/v1/progress")).json()).owner.length).toBe(2);
  await page.goto("/");
  await open(page);
  await box(page).fill("设置");
  await expect(group(page, "等你").getByRole("option")).toContainText("设置页改版");
  await expect(firstRow(page)).toHaveText("设置在更多里");
  await page.keyboard.press("Enter");
  await expect(page).toHaveURL(/\/settings$/);
  await open(page);
  await box(page).fill("改版");
  await page.keyboard.press("Enter");
  await expect(page).toHaveURL("/c/" + thread);
  await open(page);
  await box(page).fill("失败");
  await expect(group(page, "等你").getByRole("option")).toContainText(["同步账单", "设置页改版"]);
  await page.keyboard.press("Enter");
  await expect(page).toHaveURL("/c/" + fails);
});

test("同一个对话里说过几次，搜索结果归在这个对话下面，标题只写一次", async ({ page, request }) => {
  const long = await send(request, "调整支付超时");
  const said = async (n) =>
    expect.poll(async () => (await (await request.get("/api/v1/threads/" + long)).json()).messages.length).toBe(n);
  await said(2);
  await send(request, "支付超时改成 30 秒", { thread_id: long });
  await said(4);
  const other = await send(request, "支付超时告警");
  await expect.poll(async () => (await (await request.get("/api/v1/threads/" + other)).json()).messages.length).toBe(2);
  expect((await (await request.get("/api/v1/search?q=" + encodeURIComponent("支付超时"))).json()).hits.length).toBeGreaterThan(2);
  await page.goto("/");
  await open(page);
  await box(page).fill("支付超时");
  await expect(page.locator("[cmdk-group-heading]").filter({ visible: true })).toHaveText(["支付超时告警", "调整支付超时"]);
  await expect(group(page, "支付超时告警").getByRole("option")).toHaveCount(2);
  const lines = group(page, "调整支付超时").getByRole("option");
  await expect(lines).toHaveCount(4);
  await capture(page, "merged");
  await lines.filter({ hasText: "支付超时改成 30 秒", hasNotText: "助手" }).click();
  await expect(page).toHaveURL(new RegExp("/c/" + long + "[?]reply=msg_"));
});

test("英文界面输入 failed 和 waiting 也进到那件", async ({ page, request }) => {
  const config = await (await request.get("/api/v1/config")).json();
  expect((await request.patch("/api/v1/config", { data: { ...config, language: "en" } })).ok()).toBeTruthy();
  const { waits, fails } = await work(request);
  await page.goto("/settings");
  await expect(page.locator("html")).toHaveAttribute("lang", "en-GB");
  await open(page);
  await expect(page.locator("[cmdk-group-heading]").filter({ visible: true }).first()).toHaveText(/^Waiting for you.*2$/);
  await capture(page, "english");
  for (const [words, thread] of [["failed", fails], ["waiting", waits]]) {
    await box(page).fill(words);
    await page.keyboard.press("Enter");
    await expect(page).toHaveURL("/c/" + thread);
    await open(page);
  }
});

test("打完字以后进度才到，选中的那一项还在，回车打得开", async ({ page }) => {
  const arrive = await holdWork(page);
  await page.goto("/projects");
  await open(page);
  await box(page).fill("设置");
  await expect(firstRow(page)).toHaveAttribute("aria-selected", "true");
  const known = page.waitForResponse("**/api/v1/progress");
  arrive();
  await (await known).finished();
  await page.waitForTimeout(300); // for the page to take it in
  await expect(firstRow(page)).toHaveAttribute("aria-selected", "true");
  await page.keyboard.press("Enter");
  await expect(page).toHaveURL("/settings");
});

test.describe("域名入口 · 下一个等你处理的对话", () => {
  test.use({ entry: "domain", viewport: { width: 1440, height: 900 } });
  const action = "下一个等你处理的对话";
  const progress = async request => (await request.get("/api/v1/progress")).json();
  const painted = page => page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))));
  const mutations = page => {
    const writes = [];
    page.on("request", r => {
      const path = new URL(r.url()).pathname;
      if (r.method() !== "GET" && /\/(?:approvals\/|chat\/send|intake\/send|threads\/[^/]+\/interrupt|choices\/)/.test(path)) writes.push(path);
    });
    return writes;
  };

  test("同名对话按待办顺序轮转，同一对话两次待批只走一站，草稿与附件各自保留", async ({ page, request, site }) => {
    const active = [];
    const device = await connect(site.hub, "laptop", await pair(request, "laptop"), { active_session_ids: active });
    try {
      const prompt = "核对发布清单 [FAKE:APPROVAL]";
      const one = await send(request, prompt, { node: "local" });
      await expect.poll(async () => (await progress(request)).owner.map(item => item.thread_id)).toEqual([one]);
      const two = await send(request, prompt, { node: "laptop" });
      expect(two).not.toBe(one);
      const turn = await device.turn();
      expect(turn.thread_id).toBe(two);
      active.push(turn.session_id);
      device.report(turn, "session.started", {});
      for (const id of ["apr_next_a", "apr_next_b"]) {
        device.report(turn, "approval.requested", {
          approval_id: id, kind: "tool_perm", payload: JSON.stringify({ command: "echo " + id }),
        });
      }
      await expect.poll(async () => (await progress(request)).owner.map(item => item.thread_id)).toEqual([two, two, one]);
      expect(new Set((await progress(request)).owner.map(item => item.title)).size).toBe(1);
      const pending = async () => (await progress(request)).owner.map(item => item.approval_id);
      const initial = await pending();
      const writes = mutations(page);
      await page.goto("/c");
      const editor = page.locator("main .composer-editor [role=textbox]:visible");
      const file = page.getByRole("button", { name: "移除 核对表.txt", exact: true });
      await editor.fill("新对话的未发草稿");
      await page.locator("main input[type=file]").setInputFiles({ name: "核对表.txt", mimeType: "text/plain", buffer: Buffer.from("待核对") });
      await expect(file).toBeVisible();
      await expect(page.locator("[data-pending-attachments]").getByRole("status")).toHaveCount(0);
      await page.keyboard.press("Control+Shift+p");
      await expect(box(page)).toBeFocused();
      const next = page.getByRole("option", { name: new RegExp(action) });
      await expect(next).toBeVisible();
      await page.keyboard.press("Control+Alt+a");
      await expect(box(page)).toBeFocused();
      // The API lists newest first. The owner sees the oldest approval
      // first, to keep an incoming item from moving the one being acted on.
      const shown = page.locator('[cmdk-item][data-value^="task-owner-"]');
      await expect(shown.first()).toHaveAttribute("data-value", "task-owner-" + initial[2]);
      await next.click();
      await expect(page).toHaveURL("/c/" + one);
      await expect(page.locator("[data-approval-card]")).toHaveCount(1);
      await expect(editor).toHaveValue("");
      await expect(file).toHaveCount(0);
      await editor.fill("只留给第一台设备");
      await page.keyboard.press("Control+Alt+a");
      await expect(page).toHaveURL("/c/" + two);
      await expect(page.locator("[data-approval-card]")).toHaveCount(2);
      await expect(editor).toHaveValue("");
      await page.keyboard.press("Meta+Alt+a");
      await expect(page).toHaveURL("/c/" + one);
      await expect(editor).toHaveValue("只留给第一台设备");
      await page.keyboard.press("Meta+Shift+p");
      await expect(box(page)).toBeFocused();
      await box(page).fill(action);
      await expect(next).toHaveAttribute("aria-selected", "true");
      await page.keyboard.press("Enter");
      await expect(page).toHaveURL("/c/" + two);
      await page.goto("/c");
      await expect(editor).toHaveValue("新对话的未发草稿");
      await expect(file).toBeVisible();
      expect(await pending()).toEqual(initial);
      expect(writes).toEqual([]);
    } finally {
      device.leave();
    }
  });

  test("编辑、输入法和其他快捷键不换页，刷新后无对话可处理或本人已离开也不跳转", async ({ page, request }) => {
    const id = await send(request, "核对待批准项目 [FAKE:APPROVAL]");
    await expect.poll(async () => (await progress(request)).owner[0]?.thread_id).toBe(id);
    const before = await progress(request);
    const writes = mutations(page);
    await page.goto("/projects");
    await counts(page, "等你", 1);
    const ignored = async (options = {}) => {
      const consumed = await page.evaluate(({ altGraph, ...options }) => {
        const key = new KeyboardEvent("keydown", {
          key: "a", code: "KeyA", ctrlKey: true, altKey: true, bubbles: true, cancelable: true, ...options,
        });
        if (altGraph) Object.defineProperty(key, "getModifierState", { value: name => name === "AltGraph" });
        return !document.activeElement.dispatchEvent(key);
      }, options);
      expect(consumed).toBe(false);
    };
    for (const options of [{ isComposing: true }, { altGraph: true }, { repeat: true }, { altKey: false },
      { shiftKey: true }, { key: "Tab", code: "Tab", altKey: false }, { key: "1", code: "Digit1", altKey: false }]) {
      await ignored(options);
    }
    await page.getByRole("button", { name: "新建项目", exact: true }).click();
    const name = page.getByLabel("项目名称", { exact: true });
    await name.fill("项目草稿");
    await ignored();
    await expect(name).toHaveValue("项目草稿");
    await page.getByRole("dialog").getByRole("button", { name: "取消", exact: true }).click();
    await expect(page.getByRole("dialog")).toHaveCount(0);
    await (await tools(page)).getByRole("button", { name: "在对话里找", exact: true }).click();
    const search = page.getByLabel("搜索对话");
    await search.fill("核对");
    await ignored();
    await expect(search).toHaveValue("核对");
    await search.press("Escape");
    await expect(search).toHaveValue("");
    await search.press("Escape");
    await expect(search).toHaveCount(0);
    await expect(page).toHaveURL("/projects");

    // Leave a stale actionable card in the cache. The fresh snapshot has
    // only an automation without a thread; neither can be a destination.
    const path = "**/api/v1/progress";
    const withoutChat = { ...before, owner: [{ phase: "failed", title: "未启动的定时任务", detail: "未启动",
      trigger_id: "trg_missing", path: "/automations", since: before.owner[0].since }] };
    await page.route(path, route => route.fulfill({ json: withoutChat }));
    const refreshed = page.waitForResponse(path);
    await page.keyboard.press("Control+Alt+a");
    await (await refreshed).finished();
    await expect(page.getByText("没有其他等你处理的对话", { exact: true })).toBeVisible();
    await expect(page).toHaveURL("/projects");

    const asked = Promise.withResolvers(), release = Promise.withResolvers();
    await page.route(path, async route => {
      asked.resolve();
      await release.promise;
      await route.fulfill({ json: before });
    }, { times: 1 });
    const slow = page.waitForResponse(path);
    try {
      await page.keyboard.press("Meta+Alt+a");
      await asked.promise;
      await visit(page, "总台");
      await expect(page).toHaveURL("/");
    } finally {
      release.resolve();
    }
    await (await slow).finished();
    await painted(page);
    await expect(page).toHaveURL("/");
    expect((await progress(request)).owner[0]?.approval_id).toBe(before.owner[0].approval_id);
    expect(writes).toEqual([]);
  });
});
