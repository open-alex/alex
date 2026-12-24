import { test, expect, capture } from "./fixture.js";

const button = (p, name) => p.getByRole("button", { name, exact: true });
const box = (page) => page.getByPlaceholder(/搜索历史消息|Search past messages/);
const firstRow = (page) => page.locator("[cmdk-item]").first();
const group = (page, name) => page.locator("[cmdk-group]").filter({ has: page.locator("[cmdk-group-heading]", { hasText: name }) });

async function open(page) {
  if (page.viewportSize().width === 390) {
    await button(page, "更多页面").click();
    await button(page, "搜索").click();
  } else await page.keyboard.press("Control+k");
  await expect(box(page)).toBeFocused();
}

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

// One waits for a yes or no, one is at work, one has failed and one went well.
async function work(request) {
  const waits = await send(request, "推送发布分支 [FAKE:APPROVAL]");
  const fails = await send(request, "同步账单 [FAKE:503]");
  const fine = await send(request, "整理值班手册");
  const busy = await send(request, "分析日志 [FAKE:SLOW]");
  await expect.poll(async () => {
    const { owner, doing, recent } = await (await request.get("/api/v1/progress")).json();
    return [owner, doing, recent].map((rows) => rows.map((r) => r.thread_id + " " + r.phase));
  }, { timeout: 15_000 }).toEqual([[waits + " approval"], [busy + " running"], [fine + " completed", fails + " failed"]]);
  return { waits, fails, busy };
}

for (const [width, entry] of [[1440, "domain"], [390, "local"]])
  test.describe(entry === "domain" ? "域名入口" : "本机入口", () => {
    test.use({ entry });

    test(width + "px 打开搜索先列等你、正在做和刚失败，输入等我或失败，回车进到那件", async ({ page, request }) => {
      test.setTimeout(45_000);
      await page.setViewportSize({ width, height: 844 });
      const { waits, fails, busy } = await work(request);
      // The list of work arrives after the panel is open.
      const arrive = await holdWork(page);
      await page.goto("/settings");
      await open(page);
      await expect(firstRow(page)).toContainText("总台");
      arrive();
      await expect(page.locator("[cmdk-group-heading]").filter({ visible: true })).toHaveText([/^等你.*1$/, /^正在做.*1$/, /^刚失败.*1$/, "导航", "操作"]);
      await expect(group(page, "等你").getByRole("option")).toContainText("推送发布分支");
      await expect(group(page, "正在做").getByRole("option")).toContainText("分析日志");
      await expect(group(page, "刚失败").getByRole("option")).toContainText("同步账单");
      await expect(firstRow(page)).toHaveAttribute("aria-selected", "true");
      await capture(page, "opened");

      for (const [words, thread] of [["等我", waits], ["等你", waits], ["失败", fails], ["正在做", busy]]) {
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
  await expect.poll(async () => (await (await request.get("/api/v1/progress")).json()).owner.length).toBe(1);
  await page.goto("/");
  await open(page);
  await box(page).fill("设置");
  await expect(group(page, "等你").getByRole("option")).toContainText("设置页改版");
  await expect(firstRow(page)).toContainText("/settings");
  await page.keyboard.press("Enter");
  await expect(page).toHaveURL(/\/settings$/);
  await open(page);
  await box(page).fill("改版");
  await page.keyboard.press("Enter");
  await expect(page).toHaveURL("/c/" + thread);
  await open(page);
  await box(page).fill("失败");
  await expect(group(page, "等你").getByRole("option")).toContainText("设置页改版");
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
  await expect(page.locator("[cmdk-group-heading]").filter({ visible: true }).first()).toHaveText(/^Waiting for you.*1$/);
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
