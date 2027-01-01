import { decider, useDecider } from "./decider.js";
import { connect, pair } from "./device.js";
import { test, expect, capture } from "./fixture.js";
import { openNow, showAll, talk } from "./sidebar.js";

const group = (page) => page.locator("[data-trace-disclosure]");
/** 对话里写着的。右栏「正在做的」也写执行器最近说的一句，不算在里面。 */
const talked = (page) => page.getByRole("region", { name: "对话记录" });
const said = (page, text) => talked(page).getByText(text, { exact: true });
/** 还在写的第一句。机器忙的时候，页面打开时后半句也到了。 */
const begun = (page) => talked(page).getByText(/^我先检查(项目目录。)?$/);
const start = async (page, script = "STREAM") => {
  await page.goto("/c");
  await page.locator(".composer-editor [role=textbox]:visible").fill(`请检查项目 [FAKE:${script}]`);
  await page.getByRole("button", { name: "发送消息" }).click();
  await expect(page).toHaveURL(/\/c\/[^/]+$/);
};
const order = async (page) => {
  const timeline = page.locator(
    "[data-turn-progress], [data-trace-disclosure], [data-turn-answer]",
  );
  // 做完收成一行，在最终答复之前。展开后每句话只出现一次。
  await expect(timeline).toHaveCount(2);
  await expect(timeline.nth(0)).toHaveText(/^已工作 \d+ 秒/);
  await expect(timeline.nth(1)).toHaveText("检查完成，可以继续。");
  await expect(
    page.getByText("检查完成，可以继续。", { exact: true }),
  ).toHaveCount(1);
};
for (const mobile of [false, true]) {
  test(
    (mobile ? "手机" : "桌面") + "文字先于完成到达，工具分组可折叠，刷新不乱序",
    async ({ page }) => {
      if (mobile) await page.setViewportSize({ width: 390, height: 844 });
      await start(page);
      // 左栏默认只列进行中的，做完的那条要在「全部」里看。
      if (!mobile) await showAll(page);
      await expect(begun(page)).toBeVisible();
      await expect(
        page.getByRole("button", { name: "停止执行" }),
      ).toBeVisible();
      await capture(page, "first-delta");
      const first = group(page).first();
      const toggle = first.locator("[data-f=proc]");
      await expect(first).toContainText("正在运行");
      await expect(toggle, "正在做的时候过程摊开着").toHaveAttribute("aria-expanded", "true");
      const cmd = first.locator("[data-trace-cmd]").first();
      await cmd.click();
      await expect(first.locator("[data-shell-card]")).toContainText(
        "正在读取目录",
      );
      await capture(page, "running-expanded");
      await toggle.click();
      await expect(first.locator("[data-shell-card]")).toBeHidden();
      await expect(page.getByText("检查完成，可以继续。", { exact: true })).toBeVisible();
      await expect(toggle).toHaveAttribute("aria-expanded", "false");
      await expect(page.getByRole("button", { name: "停止执行" })).toHaveCount(0);
      await expect(page.getByRole("button", { name: "发送消息", exact: true })).toBeVisible();
      // 手机上点一下气泡才出来。
      if (mobile) await page.getByText("检查完成，可以继续。", { exact: true }).click();
      await expect(
        page.getByRole("button", { name: "复制回复内容" }),
      ).toHaveCount(1);
      await order(page);
      if (!mobile) {
        const row = page.locator('[role=treeitem][data-thread][aria-current=true]');
        await expect(row).toBeVisible();
        await expect(row).not.toHaveClass(/is-running/);
        await expect(page.locator("[data-work-panel] [data-doing-card]")).toContainText("没有在做的");
      }
      await capture(page, "completed");
      await page.reload();
      await order(page);
      await toggle.click();
      await first.locator("[data-trace-group=command]").click();
      await expect(first.locator("[data-trace-cmd]")).toHaveCount(3);
      // 摊开来看得出哪几步是接着哪句做的。
      const steps = (await first.innerText()).replace(/\s+/g, " ");
      const at = ["我先检查项目目录。", "已运行", "目录已核对。接下来跑测试。", "检查完成，可以继续。"].map((words) => steps.indexOf(words));
      expect(at.slice(0, 3)).toEqual(at.slice(0, 3).toSorted((a, b) => a - b));
      expect(at[0]).toBeGreaterThanOrEqual(0);
      expect(at[3], "最后的回答不在过程里再写一遍").toBe(-1);
      await cmd.click();
      await expect(first.locator("[data-shell-card]")).toContainText(
        "工作区干净",
      );
      await expect(page.locator("main")).toHaveJSProperty("scrollLeft", 0);
      expect(
        await page.evaluate(
          () => document.documentElement.scrollWidth <= innerWidth,
        ),
      ).toBe(true);
      await capture(page, "restored");
    },
  );
}

test("增量不依赖反复查询详情，运行中刷新继续输出，其他对话完成不清空当前组", async ({
  page,
  request,
}) => {
  await start(page);
  await expect(begun(page)).toBeVisible();
  const detail = "**/api/v1/threads/thr_*";
  const pending = [];
  let held = true;
  await page.route(detail, async (route) => {
    if (held && route.request().method() === "GET") {
      await new Promise((resolve) => pending.push(resolve));
    }
    return route.continue();
  });
  try {
    await expect(
      page.getByText("我先检查项目目录。", { exact: true }),
    ).toBeVisible();
    await expect(group(page)).toHaveCount(1);
  } finally {
    held = false;
    for (const resume of pending) resume();
  }
  await page.reload();
  const toggle = group(page).first().locator("[data-f=proc]");
  await expect(group(page).first()).toContainText("正在运行");
  await toggle.click();
  await toggle.click(); // 他自己摊开的，做完也留着
  const other = await request.post("/api/v1/chat/send", {
    data: { prompt: "其他对话", harness: "fake" },
  });
  expect(other.ok()).toBeTruthy();
  await expect(
    page.getByText("目录已核对。接下来跑测试。", { exact: true }),
  ).toBeVisible();
  await expect(toggle).toHaveAttribute("aria-expanded", "true");
  await expect(page.getByRole("button", { name: "复制回复内容" })).toHaveCount(
    1,
  );
  await expect(toggle).toHaveAttribute("aria-expanded", "true");
  await expect(page.locator("[data-turn-answer]")).toHaveText(
    "检查完成，可以继续。",
  );
  await expect(page.locator("[data-turn-progress]")).toHaveCount(2);
  await expect(page.locator("[data-trace-group=command]")).toHaveText("已运行 2 条命令");
  await expect(page.locator("[data-trace-cmd]")).toHaveCount(1);
});

for (const inside of [false, true])
test("流式会话切换不会串内容，中断后保留已完成的文字和工具状态" + (inside ? "，在列表里切换也一样" : ""), async ({
  page,
}) => {
  await start(page, "STREAM:HOLD"); // however long the two pages take to load
  await expect(group(page).first()).toContainText("正在运行");
  const url = page.url();
  if (inside) await page.getByRole("button", { name: "新建对话", exact: true }).click();
  else await page.goto("/c");
  await expect(page).toHaveURL("/c");
  await expect(page.locator("[data-live-activity]")).toHaveCount(0);
  await expect(page.locator("[data-turn-progress]")).toHaveCount(0);
  if (inside) await talk(page, /请检查项目/).click();
  else await page.goto(url);
  await page.getByRole("button", { name: "停止执行" }).click();
  await expect(page.getByRole("button", { name: "停止执行" })).toBeHidden();
  await expect(group(page).first()).toContainText(/失败|已中断/);
  await page.reload();
  await expect(page.locator("[data-turn-progress]")).toHaveText(
    "我先检查项目目录。",
  );
  await expect(page.locator("[data-live-activity]")).toHaveCount(0);
});

// A turn that ends without a reply keeps its tool runs where they happened.
// Later turns on the same session must not pull them below newer messages.
test("中断的一轮留在原位，之后的继续按时间往下排", async ({ page }) => {
  await start(page);
  await expect(group(page).first()).toContainText("正在运行");
  await page.getByRole("button", { name: "停止执行" }).click();
  const notice = page.locator("[data-system-notice]");
  await expect(notice).toHaveCount(1);
  await expect(page.locator("[data-live-activity]")).toHaveCount(0);
  for (const prompt of ["继续", "再继续"]) {
    await page.locator(".composer-editor [role=textbox]:visible").fill(prompt);
    await page.getByRole("button", { name: "发送消息" }).click();
    await expect(page.locator("[data-turn-answer]").last()).toContainText(
      "ack: " + prompt,
    );
  }
  const feed = async () => {
    const items = page.locator(
      "[data-user-message], [data-turn-progress], [data-trace-disclosure], [data-system-notice], [data-turn-answer]",
    );
    await expect(items).toHaveCount(8);
    await expect(items.nth(0)).toContainText("请检查项目");
    // 没有结论的一轮不收起，说明排在过程里。
    await expect(items.nth(1)).toContainText(/失败|已中断/);
    await expect(items.nth(2)).toHaveText("我先检查项目目录。");
    await expect(items.nth(3)).toHaveAttribute("data-system-notice");
    await expect(items.nth(4)).toHaveText("继续");
    await expect(items.nth(5)).toContainText("ack: 继续");
    await expect(items.nth(6)).toHaveText("再继续");
    await expect(items.nth(7)).toContainText("ack: 再继续");
    await expect(page.locator("[data-live-activity]")).toHaveCount(0);
  };
  await feed();
  await capture(page, "interrupted-then-continued");
  await page.reload();
  await feed();
});

test("先读到已保存的回答、后收到结束事件时同一段只显示一次", async ({
  page,
}) => {
  // Simulate SSE delivery behind the already committed HTTP read. Only hold
  // the reply and its completion. Every delta and tool transition is real.
  await page.addInitScript(() => {
    const listen = EventSource.prototype.addEventListener;
    const deferred = [];
    window.releaseTerminal = () => deferred.splice(0).forEach((f) => f());
    EventSource.prototype.addEventListener = function (name, fn, opts) {
      if (name !== "assistant.message" && name !== "session.completed")
        return listen.call(this, name, fn, opts);
      return listen.call(
        this,
        name,
        (event) => {
          deferred.push(() => fn.call(this, event));
          this.dispatchEvent(
            new MessageEvent("thread.updated", { data: event.data }),
          );
        },
        opts,
      );
    };
  });
  await start(page);
  await expect(group(page).first()).toContainText("正在运行");
  await expect(page.locator("[data-live-activity]")).toHaveCount(1);
  const answers = page.locator("[data-turn-answer]");
  await expect(page.getByRole("button", { name: "复制回复内容" })).toHaveCount(
    1,
  );
  await expect(answers).toHaveCount(1);
  await expect(answers).toHaveText("检查完成，可以继续。");
  await page.evaluate(() => window.releaseTerminal());
  await order(page);
});

test("进入对话时第一个慢快照不能盖过随后到达的结束回执", async ({
  page,
  request,
}) => {
  const response = await request.post("/api/v1/chat/send", {
    data: { prompt: "慢速复现 [FAKE:SLOW]", harness: "fake" },
  });
  expect(response.ok()).toBeTruthy();
  const { thread_id: tid, session_id: sid } = await response.json();
  const url = "/api/v1/threads/" + tid;
  const { promise, resolve: release } = Promise.withResolvers();
  const first = Promise.withResolvers();
  let held = false;
  await page.addInitScript(() => {
    const Original = window.EventSource;
    window.EventSource = class extends Original {
      constructor(...args) {
        super(...args);
        this.addEventListener("ready", () => (window.sseReady = true));
        this.addEventListener(
          "session.error",
          () => (window.sseDone = true),
        );
      }
    };
  });
  await page.route("**" + url + "?*", async (route) => {
    if (held || route.request().method() !== "GET") return route.continue();
    held = true;
    const stale = await route.fetch();
    first.resolve((await stale.json()).thread.Status);
    await promise;
    await route.fulfill({ response: stale }).catch(() => {});
  });
  try {
    await page.goto("/c/" + tid);
    expect(await first.promise).toBe("running");
    await page.waitForFunction(() => window.sseReady === true);
    const done = await request.post(url + "/interrupt", {
      data: { session_id: sid, reason: "test interruption" },
    });
    expect(done.ok()).toBeTruthy();
    await page.waitForFunction(() => window.sseDone === true);
    await expect(page.locator('[data-thread="' + tid + '"]')).toHaveCount(1);
    await page.waitForTimeout(450);
  } finally {
    release();
  }
  await expect(page.locator("[data-system-notice]")).toHaveCount(1);
  await expect(page.locator("[data-turn-answer]")).toHaveCount(0);
  await expect(page.locator("[data-live-activity]")).toHaveCount(0);
});

test.describe(() => {
  test.use({ entry: "domain", here: false, viewport: { width: 1440, height: 900 } });

  test("首次详情和缺段补读都未返回时，最终答复先到且只出现一次", async ({ page, request, site }) => {
    const active = [];
    const device = await connect(site.hub, "laptop", await pair(request, "laptop"), { active_session_ids: active });
    const held = [];
    let reads = 0;
    try {
      const sent = await request.post("/api/v1/chat/send", { data: { prompt: "核对周三交付清单", harness: "fake" } });
      expect(sent.ok()).toBeTruthy();
      const turn = await device.turn();
      active.push(turn.session_id);
      device.report(turn, "session.started", {});
      const url = "/api/v1/threads/" + turn.thread_id;
      const first = "已核对交期。", second = "正在核对费用。";
      const rest = ["商品", " 120", " 元", "，", "运费", " 3", " 元", "。"];
      // The executor's final message includes the text it streamed.
      const final = first + second + rest.join("") + "周三交付，含税共 123 元。";
      device.report(turn, "assistant.delta", { text: first });
      const detail = async () => (await request.get(url)).json();
      await expect.poll(async () => (await detail()).live_draft).toBe(first);
      await Promise.all([page.waitForResponse("**/api/v1/events"), page.goto("/c")]);
      await showAll(page);
      await page.route("**" + url + "?*", async route => {
        if (route.request().method() !== "GET" || ++reads > 2) return route.continue();
        // Both responses come from the Hub. Neither may reach the page
        // before the real completed reply, even if its client aborted it.
        const response = await route.fetch();
        held.push({ route, response, snapshot: await response.json() });
      });
      const row = page.locator(`[role=treeitem][data-thread="${turn.thread_id}"]`);
      await row.click();
      await expect.poll(() => held[0]?.snapshot.live_draft).toBe(first);
      device.report(turn, "assistant.delta", { text: second });
      await expect.poll(() => held[1]?.snapshot.live_draft, "没收到首段，必须发起补读").toBe(first + second);
      expect(held.every(h => h.snapshot.thread.Status === "running")).toBe(true);
      // More fragments in the same gap must not spawn a request per event.
      for (const text of rest) device.report(turn, "assistant.delta", { text });
      device.report(turn, "assistant.message", { text: final });
      device.report(turn, "session.completed", {});
      active.length = 0;
      await expect.poll(async () => (await detail()).thread.Status).toBe("completed");
      const answer = page.locator('[id^="reply-"] [data-turn-answer]');
      await expect(answer).toHaveText([final]);
      await expect(answer).toBeVisible();
      await expect(page.locator("[data-live-activity]")).toHaveCount(0);
      await capture(page, "before-slow-reads");
      for (const { route, response } of held.splice(0).reverse()) {
        await route.fulfill({ response });
        const late = await route.request().response();
        if (late) await late.finished();
        else expect(route.request().failure()?.errorText).toMatch(/abort|cancel/i);
      }
      await expect(page.locator("[data-turn-answer]")).toHaveText([final]);
      await expect(page.locator("[data-live-activity]")).toHaveCount(0);
      await expect(row).not.toHaveClass(/is-running/);
      expect(reads, "两次被挂起的读取之外，结束与缺段事件只能合并补读").toBeLessThanOrEqual(5);
    } finally {
      await Promise.all(held.map(({ route, response }) => route.fulfill({ response }).catch(() => {})));
      device.leave();
    }
  });

  test("中途回复仍可停止，结束后两栏及时同步，旧回执不能清掉下一轮", async ({ page, request, site }) => {
    const active = [];
    const device = await connect(site.hub, "laptop", await pair(request, "laptop"), { active_session_ids: active });
    const stale = Promise.withResolvers(), release = Promise.withResolvers();
    const stop = page.getByRole("button", { name: "停止执行" });
    const row = page.locator('[role=treeitem][data-thread][aria-current=true]');
    const panel = page.locator("[data-work-panel] [data-doing-card]");
    const list = /\/api\/v1\/threads\?.*limit=200/;
    try {
      await page.addInitScript(() => {
        const Source = window.EventSource;
        window.EventSource = class extends Source {
          constructor(...args) {
            super(...args);
            this.addEventListener("session.completed", ({ data }) => {
              window.repeatEnd = () => this.dispatchEvent(new MessageEvent("session.completed", { data }));
            }, { once: true });
          }
        };
      });
      const send = async (text) => {
        await page.locator("main .composer-editor [role=textbox]:visible").fill(text);
        await page.getByRole("button", { name: "发送消息", exact: true }).click();
        const turn = await device.turn();
        active.push(turn.session_id);
        device.report(turn, "session.started", { cli_session_ref: "same-session" });
        await expect(stop).toBeVisible();
        await expect(row).toHaveClass(/is-running/);
        await openNow(page);
        await expect(panel.locator('[data-bar="doing"]')).toBeVisible();
        return turn;
      };
      await page.goto("/c");
      await showAll(page);
      const first = await send("核对交付时间");
      // 留住结束前读到的清单，保证结束事件落在一次慢读里。
      await page.route(list, async route => {
        const response = await route.fetch();
        stale.resolve((await response.json()).threads.find(t => t.ID === first.thread_id)?.Status);
        await release.promise;
        await route.fulfill({ response });
      }, { times: 1 });
      device.report(first, "assistant.message", { text: "周五能交付。" });
      await expect(page.locator("[data-turn-answer]")).toHaveText("周五能交付。");
      expect(await stale.promise).toBe("running");
      await expect(stop).toBeVisible();
      await expect(row).toHaveClass(/is-running/);
      const reads = [];
      page.on("request", r => { if (list.test(r.url())) reads.push(Date.now()); });
      device.report(first, "session.completed", {});
      await page.waitForFunction(() => !!window.repeatEnd);
      active.length = 0;
      await page.evaluate(() => { window.repeatEnd(); window.repeatEnd(); });
      await expect(stop).toHaveCount(0);
      await expect(panel).toContainText("没有在做的");
      expect(reads, "不能取消在途的清单读取").toHaveLength(0);
      const released = Date.now();
      release.resolve();
      await expect(row).not.toHaveClass(/is-running/);
      await expect(row).toBeVisible();
      expect(reads, "合并结束回执，只补一次清单").toHaveLength(1);
      const refreshMs = reads[0] - released;
      console.log({ refreshMs, requestsAfterRelease: reads.length });
      expect(refreshMs, "完成后不再等待两秒限流").toBeLessThan(1500);

      const next = await send("再核对运输时间");
      expect(next.session_id).toBe(first.session_id);
      device.report(next, "assistant.delta", { text: "正在核对运输记录。" });
      await expect(said(page, "正在核对运输记录。")).toBeVisible();
      const checked = page.waitForRequest("**/api/v1/threads/" + next.thread_id + "?*");
      await page.evaluate(() => window.repeatEnd());
      const snapshot = await (await checked).response();
      expect((await snapshot.json()).thread.Status).toBe("running");
      await expect(stop).toBeVisible();
      await expect(row).toHaveClass(/is-running/);
      await expect(panel.locator('[data-bar="doing"]')).toBeVisible();
      await expect(said(page, "正在核对运输记录。")).toBeVisible();
      device.report(next, "session.error", { error_class: "protocol_error", message: "interrupted" });
      await expect(stop).toHaveCount(0);
      await expect(row).not.toHaveClass(/is-running/);
      // 没做完的这件转到“等你”里，空了的“在做”整块不显示。
      await expect(page.locator("[data-work-panel] [data-owner-card] [data-row]")).toContainText("没做完");
      await expect(panel).toHaveCount(0);
    } finally {
      release.resolve();
      device.leave();
    }
  });
});

test.describe(() => {
  test.use({ here: false });
  let service;
  test.afterEach(() => { service?.close(); service = undefined; });

  test("写着的时候打开对话，读它的工夫又写出来的几句不会缺", async ({ page, request, site }) => {
    const laptop = await connect(site.hub, "laptop", await pair(request, "laptop"));
    const { thread_id } = await (await request.post("/api/v1/chat/send", { data: { prompt: "接着往下写", harness: "fake" } })).json();
    const turn = await laptop.turn();
    let n = 0;
    const write = () => laptop.report(turn, "assistant.delta", { text: "第 " + ++n + " 段。\n\n" });
    write();
    const { promise: reading, resolve: release } = Promise.withResolvers();
    let read = "";
    await page.route("**/api/v1/threads/" + thread_id + "?*", async (route) => {
      const response = await route.fetch();
      read = (await response.json()).live_draft ?? "";
      await reading;
      await route.fulfill({ response }).catch(() => {});
    });
    await page.goto("/c/" + thread_id);
    await expect.poll(() => read).toContain("第 1 段。");
    write();
    await expect.poll(() => read, "接不上的一句到了，就再读一遍").toContain("第 2 段。");
    write();
    await expect.poll(async () => (await (await request.get("/api/v1/threads/" + thread_id)).json()).live_draft).toContain("第 3 段。");
    await page.waitForTimeout(300);
    release();
    for (const i of [1, 2, 3]) await expect(said(page, "第 " + i + " 段。")).toBeVisible();
    laptop.leave();
  });

  for (const [entry, width] of [["local", 1440], ["domain", 390]]) {
    test.describe(() => {
      test.use({ entry });

      test(`还在写时打开改到别的对话，选单不被带出屏幕，点得到；关了接着跟到最新 ${entry} ${width}`, async ({ page, request, site }) => {
        await page.setViewportSize({ width, height: 844 });
        const laptop = await connect(site.hub, "laptop", await pair(request, "laptop"));
        service = await decider();
        await useDecider(request, service);
        await page.goto("/");
        await page.locator("main .composer-editor [role=textbox]:visible").fill("给楼下邻居写封信");
        await page.locator("main .composer-editor [role=textbox]:visible").press("Enter");
        const turn = await laptop.turn();
        await page.goto("/c/" + turn.thread_id);
        laptop.report(turn, "session.started", {});
        let n = 0;
        const write = async (count) => {
          for (let i = 0; i < count; i++) laptop.report(turn, "assistant.delta", { text: "第 " + ++n + " 段，接着往下写。\n\n" });
          await expect(said(page, "第 " + n + " 段，接着往下写。")).toBeAttached();
        };
        await write(8);
        const open = page.getByRole("button", { name: "改到别的对话", exact: true });
        await open.click();
        const menu = page.getByRole("dialog", { name: "这句话该去哪儿" });
        await expect(menu).toBeInViewport({ ratio: 1 });
        const at = (await open.boundingBox()).y;
        await write(40);
        await write(40);
        await expect(menu).toBeInViewport({ ratio: 1 });
        expect(Math.abs((await open.boundingBox()).y - at)).toBeLessThan(2);
        await capture(page, "menu-stays");
        await page.keyboard.press("Escape");
        await expect(menu).toHaveCount(0);
        await write(1);
        await expect(said(page, "第 " + n + " 段，接着往下写。")).toBeInViewport({ ratio: 1 });
        laptop.leave();
      });
    });
  }
});
