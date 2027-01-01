import { showAll } from "./sidebar.js";
import { test, expect } from "./fixture.js";
import { laptop } from "./device.js";

// 左栏一次读两百条对话。几件事一起在做时变化来得很密，不能来一个读一回。
const line = (page, name) => page.locator("#hm-threads [data-thread]").filter({ hasText: name });
const show = (page, state) => page.evaluate((state) => {
  Object.defineProperty(document, "visibilityState", { value: state, configurable: true });
  document.dispatchEvent(new Event("visibilitychange", { bubbles: true }));
}, state);
const send = async (request, prompt) => expect((await request.post("/api/v1/chat/send", { data: { prompt, harness: "fake" } })).ok()).toBeTruthy();

test("变得再密，左栏的对话也是读完一次隔两秒再读，最后的样子不漏；页面在后台不读，回来补读一次", async ({ page, request }) => {
  const reads = [];
  page.on("request", (r) => /\/api\/v1\/threads\?.*limit=200/.test(r.url()) && reads.push(Date.now()));
  await send(request, "先有一件");
  await page.goto("/");
  await showAll(page);
  await expect(line(page, "先有一件")).toBeVisible();

  reads.length = 0;
  for (let n = 1; n <= 14; n++) {
    await send(request, `第 ${n} 件要查的事`);
    await page.waitForTimeout(400);
  }
  await expect(line(page, "第 14 件要查的事"), "末尾那次变化也读到了").toBeVisible();
  await expect(page.locator("#hm-threads .is-running")).toHaveCount(0);
  expect(reads.length).toBeGreaterThan(1);
  for (const [i, at] of reads.slice(1).entries()) expect(at - reads[i], "两次读之间隔多久：" + reads.map((t) => t - reads[0]).join()).toBeGreaterThan(1800);

  // 无头浏览器的页面一直算在前台，这里把切走、切回的信号发给页面。
  await page.waitForTimeout(2500);
  await show(page, "hidden");
  reads.length = 0;
  await send(request, "在后台的时候来的");
  await expect.poll(async () => (await (await request.get("/api/v1/threads")).json()).threads.find((th) => th.Title === "在后台的时候来的")?.Status, "已经答完").toBe("completed");
  await page.waitForTimeout(2500);
  expect(reads, "没有人在看，不读").toEqual([]);
  await show(page, "visible");
  await expect(line(page, "在后台的时候来的")).toBeVisible();
  await page.waitForTimeout(1000);
  expect(reads).toHaveLength(1);
});

test("页面在后台时，别处的动静只读标题上那个数要用的，开着的对话照常跟上；切回来，别处发生的也看得到", async ({ page, request }) => {
  const sent = await request.post("/api/v1/chat/send", { data: { prompt: "开着的这条", harness: "fake" } });
  const id = (await sent.json()).thread_id;
  await page.goto("/c/" + id);
  await expect(page.locator("#hm-threads .is-running")).toHaveCount(0);
  await expect(page.locator("[data-turn-answer]").filter({ hasText: "ack: 开着的这条" })).toBeVisible();
  await page.waitForTimeout(2500);

  const reads = [];
  page.on("request", (r) => r.method() === "GET" && new URL(r.url()).pathname.startsWith("/api/v1/") && reads.push(new URL(r.url()).pathname));
  await show(page, "hidden");
  await send(request, "后台时另起的一件");
  await expect.poll(async () => (await (await request.get("/api/v1/threads")).json()).threads.filter((th) => th.Status === "completed").length, "都已经答完").toBe(2);
  await page.waitForTimeout(2500);
  expect([...new Set(reads)].filter((p) => !["/api/v1/status", "/api/v1/progress", "/api/v1/events"].includes(p)), "没有人在看，这些不读").toEqual([]);
  expect(reads, "标题上的数照样跟着变").toContain("/api/v1/status");

  // 开着的这条照常跟上，切回来就是最后的样子，不用等。
  await request.post("/api/v1/chat/send", { data: { prompt: "后台时接着问的", thread_id: id, harness: "fake" } });
  await expect(page.locator("[data-turn-answer]").filter({ hasText: "ack: 后台时接着问的" })).toBeVisible();
  await show(page, "visible");
  await expect(line(page, "后台时另起的一件")).toBeVisible();
  await expect(page.locator("#hm-threads .is-running")).toHaveCount(0);
});

test("清单读完、实时更新还没接上的那一小段里做完的，接上以后也写成做完；没有在做的就不多读一次", async ({ page, request }) => {
  const reads = [];
  page.on("request", (r) => /\/api\/v1\/threads\?.*limit=200/.test(r.url()) && reads.push(Date.now()));
  await send(request, "要做一会儿的事 [FAKE:SLOW]");
  let letIn, held = new Promise((done) => (letIn = done));
  await page.route("**/api/v1/events", async (route) => (await held, route.continue()));
  await page.goto("/");
  await expect(page.locator("#hm-threads .is-running")).toHaveCount(1);
  await expect(page.locator("[data-doing]")).toHaveCount(1);
  await expect.poll(async () => (await (await request.get("/api/v1/threads")).json()).threads[0].Status, { message: "在别处看已经做完了", timeout: 30_000 }).toBe("completed");
  letIn();
  await expect(page.locator("#hm-threads .is-running"), "左栏").toHaveCount(0, { timeout: 5000 });
  await expect(page.locator("[data-doing]"), "线上").toHaveCount(0, { timeout: 5000 });

  held = new Promise((done) => (letIn = done));
  reads.length = 0;
  await page.reload();
  await showAll(page);
  await expect(line(page, "要做一会儿的事")).toBeVisible();
  letIn();
  await page.waitForTimeout(2500);
  expect(reads, "都做完了，只读打开时那一次").toHaveLength(1);
});

test.describe("域名入口", () => {
  test.use({ entry: "domain", here: false, viewport: { width: 1440, height: 900 } });
  test("总台收到上一轮进度时，同一对话的新指令仍在进行中", async ({ page, request, site }) => {
    const device = await laptop(request, site);
    try {
      const ask = async (prompt, thread_id) => {
        const res = await request.post("/api/v1/chat/send", { data: { prompt, thread_id, harness: "fake" } });
        expect(res.ok()).toBeTruthy();
        return (await res.json()).thread_id;
      };
      const id = await ask("核对清单");
      (await device.turn()).ends("第一份已完成。");
      let old;
      await expect.poll(async () => {
        old = await (await request.get("/api/v1/progress")).json();
        return old.done?.some(item => item.thread_id === id && item.phase === "replied");
      }).toBe(true);
      expect(await ask("继续核对第二份", id)).toBe(id);
      const next = await device.turn();
      next.writes("正在核对第二份。");
      // 只让进度落后一轮。实际清单和时间线都已收到第二条指令。
      await page.route("**/api/v1/progress", route => route.fulfill({ json: old }));
      const receipt = page.waitForResponse("**/api/v1/progress");
      await page.goto("/");
      await receipt;
      await showAll(page);
      await expect(page.locator(`[data-doing-thread="${id}"]`)).toContainText("正在核对第二份。");
      const row = page.locator(`#hm-threads [data-thread="${id}"]`);
      await expect(row).toHaveClass(/is-running/);
      await expect(page.locator('.sb-seg [data-v="run"] .num'), "进度落后一轮也算在做").toHaveText("1");
      await page.unroute("**/api/v1/progress");
      next.ends("第二份也已完成。");
      await expect(page.locator("[data-answer]").filter({ hasText: "第二份也已完成。" })).toHaveCount(1);
      await expect(row).toHaveAttribute("title", /已回复/);
    } finally {
      device.leave();
    }
  });
});

test.describe("离开与恢复", () => {
  test.use({ entry: "domain" });
  test("刷新前停止旧会话回读，取消离开后重新连接且草稿仍在", async ({ page, request }) => {
    // Observe the native stream without replacing the network or its events.
    await page.addInitScript(() => {
      const Native = window.EventSource;
      window.EventSource = class extends Native {
        constructor(url, options) {
          super(url, options);
          if (new URL(url, location.href).pathname === "/api/v1/events") window.testStream = this;
        }
      };
    });
    await page.goto("/c");
    const opened = () => page.evaluate(() => window.testStream?.readyState === EventSource.OPEN);
    await expect.poll(opened).toBe(true);
    const box = page.locator("main .composer-editor [role=textbox]:visible");
    await box.fill("留在原对话的内容");
    const [closed, stream, refreshed] = await Promise.all([
      page.evaluate(() => {
        const event = new Event("beforeunload", { cancelable: true });
        window.addEventListener("beforeunload", e => e.preventDefault(), { once: true });
        window.dispatchEvent(event);
        return event.defaultPrevented && window.testStream.readyState === EventSource.CLOSED;
      }),
      page.waitForResponse("**/api/v1/events", { timeout: 7000 }),
      page.waitForResponse("**/api/v1/status", { timeout: 7000 }),
    ]);
    expect(closed && stream.ok() && refreshed.ok()).toBe(true);
    await expect.poll(opened).toBe(true);
    await expect(box).toHaveValue("留在原对话的内容");
    await send(request, "取消离开后核对任务");
    await showAll(page);
    await expect(line(page, "取消离开后核对任务")).toBeVisible();

    // A real navigation can start loading its response before pagehide.
    // Observe the old document in that gap, then recheck the new one.
    await page.evaluate(() => {
      window.addEventListener("beforeunload", () => {
        sessionStorage.setItem("test-closed-before-hide", String(window.testStream.readyState === EventSource.CLOSED));
      }, { once: true });
    });
    await page.reload();
    expect(await page.evaluate(() => sessionStorage.getItem("test-closed-before-hide"))).toBe("true");
    await expect.poll(opened).toBe(true);
    await showAll(page);
    await expect(line(page, "取消离开后核对任务")).toBeVisible();
  });
});
