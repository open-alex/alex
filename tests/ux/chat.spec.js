import { test, expect, capture } from "./fixture.js";
import { openBar } from "./home.js";

async function send(page, prompt) {
  const input = page.locator(".composer-editor [role=textbox]:visible");
  await input.fill(prompt);
  await page.getByRole("button", { name: "发送消息" }).click();
  await expect(page).toHaveURL(/\/c\/[^/]+$/);
  await expect(input).toHaveValue("");
}

test.beforeEach(async ({ page }) => {
  await page.goto("/c");
  await expect(page.locator("main .composer-editor [role=textbox]:visible")).toBeEnabled();
});

test("发送、追问、刷新后同一对话两轮回复各保留一次", async ({ page }) => {
  await send(page, "检查本次构建");
  await expect(page.getByText(/ack: 检查本次构建/)).toBeVisible();
  const thread = page.url();
  await send(page, "列出失败的用例");
  await expect(page.getByText(/ack: 列出失败的用例/)).toBeVisible();
  await expect(page).toHaveURL(thread);
  await page.reload();
  for (const prompt of ["检查本次构建", "列出失败的用例"]) {
    await expect(page.getByText("ack: " + prompt)).toBeVisible();
  }
  await expect(page.getByRole("button", { name: "复制回复内容" })).toHaveCount(2);
  await capture(page, "conversation");
});

// A link or a token has no spaces to break at.
for (const width of [390, 1440]) {
  test("很长的一串字符在气泡里换行，看得到开头 " + width, async ({ page }) => {
    await page.setViewportSize({ width, height: 844 });
    const link = "https://example.com/" + "abc123".repeat(80);
    await send(page, "看看 " + link);
    await expect(page.getByText("ack: 看看 " + link)).toBeVisible();
    const column = await page.locator("[data-user-message]").evaluate((el) => {
      const text = document.createRange();
      text.selectNodeContents(el);
      // The bubble itself, which is inside the window.
      const [inner, outer] = [text.getBoundingClientRect(), el.getBoundingClientRect()];
      return outer.left >= 0 && outer.right <= innerWidth && inner.left >= outer.left && inner.right <= outer.right;
    });
    expect(column).toBe(true);
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
    await capture(page, "long-word");
  });
}

for (const decision of ["批准", "拒绝"]) {
  test("审批卡展示命令，" + decision + "后同步清除待办", async ({ page, request }) => {
    await send(page, "检查提交 [FAKE:APPROVAL]");
    const card = page.locator("[data-approval-card]");
    await expect(card).toContainText("git push origin main");
    const pending = async () => (await (await request.get("/api/v1/status")).json()).pending_approvals;
    await expect.poll(pending).toBe(1);
    await capture(page, "approval");
    await card.getByRole("button", { name: decision }).click();
    await expect(page.getByText(decision === "批准" ? /ack: 检查提交/ : /Action denied by operator/)).toBeVisible();
    await expect.poll(pending).toBe(0);
    await expect(card).toHaveCount(0);
    await page.reload();
    await expect(page.getByRole("button", { name: "复制回复内容" })).toHaveCount(1);
    await expect(card).toHaveCount(0);
  });
}

for (const width of [1440, 1066, 390]) {
  test("批准和拒绝够大、隔得开，页面上没有按了没用的快捷键 " + width, async ({ page }) => {
    await page.setViewportSize({ width, height: 844 });
    await send(page, "推送发布分支 [FAKE:APPROVAL]");
    const card = page.locator("[data-approval-card]");
    const [no, yes, whole] = await Promise.all([card.getByRole("button", { name: "拒绝" }), card.getByRole("button", { name: "批准" }), card].map((l) => l.boundingBox()));
    const phone = width === 390;
    for (const button of [no, yes]) {
      expect(button.height).toBeGreaterThanOrEqual(phone ? 40 : 28);
      if (phone) expect(button.width).toBeGreaterThan(whole.width * 0.4);
    }
    expect(no.x - (yes.x + yes.width), "批准在左，拒绝在右，隔开").toBeGreaterThanOrEqual(phone ? 12 : 16);
    expect(Math.abs(no.y - yes.y), "排在同一行").toBeLessThanOrEqual(1);
    await expect(page.locator("main")).not.toContainText(/⌘|快捷键/);
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
    await capture(page, "approval-" + width);
  });
}

test("第一次读这条对话读得慢，读的时候才来的审批卡照样出来", async ({ page }) => {
  const asked = page.waitForResponse(async (r) => r.url().endsWith("/api/v1/status") && (await r.json()).pending_approvals > 0);
  // The executor can ask before the send response has opened the thread.
  // Deliver the progress update first, when there is no detail query yet.
  await page.route("**/api/v1/chat/send", async (route) => {
    const response = await route.fetch();
    await asked;
    await route.fulfill({ response });
  }, { times: 1 });
  let first = true;
  await page.route(/\/api\/v1\/threads\/thr_[^/?]+(\?|$)/, async (route) => {
    if (!first) return route.continue();
    first = false;
    // It is answered with what stood there before the executor asked, after the news of that.
    const response = await route.fetch();
    const before = { ...(await response.json()), approvals: null };
    await asked;
    await route.fulfill({ response, json: before });
  });
  await send(page, "检查提交 [FAKE:APPROVAL]");
  await expect(page.locator("[data-approval-card]")).toContainText("git push origin main");
  expect(first).toBe(false);
  await expect(page.locator("[data-approval-card]")).toHaveCount(1);
});

for (const width of [1440, 390]) {
  test("审批写明有效到几点，叫停后收走并说明没有执行 " + width, async ({ page, request }) => {
    await page.setViewportSize({ width, height: 844 });
    await send(page, "推送发布分支 [FAKE:APPROVAL]");
    const thread = page.url().split("/").pop();
    const card = page.locator("[data-approval-card]");
    await expect(card.locator("[data-approval-deadline]")).toHaveText(/^有效到(今天|明天) \d{2}:\d{2}$/);
    const [approval] = (await (await request.get("/api/v1/approvals?status=pending")).json()).approvals;
    expect(new Date(approval.ExpiresAt) - new Date(approval.CreatedAt)).toBe(12 * 3600 * 1000);
    await capture(page, "deadline");
    await page.goto("/");
    await openBar(page);
    await expect(page.locator("[data-approval-row] [data-approval-deadline]")).toHaveText(/^有效到/);
    await capture(page, "deadline-overview");

    await page.goto("/c/" + thread);
    await expect(card).toBeVisible();
    const { session } = await (await request.get("/api/v1/threads/" + thread)).json();
    expect((await request.post("/api/v1/threads/" + thread + "/interrupt", { data: { session_id: session.ID } })).ok()).toBeTruthy();
    await expect(card).toHaveCount(0);
    const notice = page.locator("[data-system-notice]").filter({ hasText: "没有执行" });
    await expect(notice).toHaveText("已叫停，等你批准的「git push origin main」没有执行。要继续就直接说。");
    await capture(page, "retired");
    await expect.poll(async () => (await (await request.get("/api/v1/status")).json()).pending_approvals).toBe(0);
    const late = await request.post("/api/v1/approvals/" + approval.ID + "/resolve", { data: { approved: true } });
    expect(late.status()).toBe(410);
    expect(await late.text()).toContain("这一轮已经停止，这一步没有执行");
  });
}

test("中断长任务后停止运行提示，并能继续对话", async ({ page }) => {
  await send(page, "分析日志 [FAKE:SLOW]");
  const stop = page.getByRole("button", { name: "停止执行" });
  await expect(stop).toBeVisible();
  await capture(page, "running");
  await stop.click();
  await expect(page.locator("[data-system-notice]")).toHaveCount(1);
  await expect(page.getByRole("button", { name: "复制回复内容" })).toHaveCount(0);
  await expect(stop).toBeHidden();
  await send(page, "改查最后一行");
  await expect(page.getByText(/ack: 改查最后一行/)).toBeVisible();
});

// Every failure says what happened and what to do, in words. The executor's own
// report is there for whoever wants to read it.
for (const { name, how, says, raw } of [
  { name: "限流", how: "[FAKE:429]", says: ["没做完：模型限流，或额度用完了", "等额度恢复后说「继续」，或者换个模型。"], raw: "429 upstream rate limit reached" },
  { name: "模型服务出错", how: "[FAKE:503]", says: ["没做完：模型服务出错", "过一会儿说「继续」。"], raw: "503 upstream unavailable" },
  { name: "登录失效", how: "[FAKE:FAIL:auth_invalid:0:Not logged in]", says: [/^没做完：Fake 在「.+」上的登录失效了$/, /^先在「.+」上登录好，再接着做。$/], raw: "Not logged in" },
  { name: "没装执行器", how: "[FAKE:FAIL:not_run:0:codex: not found]", says: ["没做完：设备上没能启动执行器", "看看设备上装了没有，再说「继续」。"], raw: "codex: not found" },
]) {
  test("没做完时写明原因和下一步，刷新后还在：" + name, async ({ page }) => {
    await send(page, "查询状态 " + how);
    const notice = page.locator("[data-stopped]");
    await expect(notice.locator("[data-slot=card-title], [data-slot=card-description]")).toHaveText(says);
    await expect(page.getByRole("button", { name: "停止执行" })).toBeHidden();
    await page.reload();
    await expect(notice.locator("[data-slot=card-title], [data-slot=card-description]")).toHaveText(says);
    await expect(page.locator("main")).not.toContainText("[error");
    const report = notice.getByText(raw);
    await expect(report).toBeHidden();
    await capture(page, "stopped");
    await notice.getByRole("button", { name: "看原因" }).click();
    await expect(report).toBeVisible();
  });
}

for (const [entry, width] of [["local", 1440], ["domain", 390]]) test.describe(entry, () => {
  test.use({ entry });
  test("登录失效连着停了几次，写明第几次，先给去登录的按钮，点了就到那台设备的命令行 " + width, async ({ page }) => {
    await page.setViewportSize({ width, height: 844 });
    for (const words of ["整理手册", "继续", "继续一下"]) {
      await send(page, words + " [FAKE:FAIL:auth_invalid:0:Not logged in]");
      await expect(page.locator("[data-stopped]").last()).toContainText("再接着做");
      await expect(page.getByRole("button", { name: "停止执行" })).toBeHidden();
    }
    const cards = page.locator("[data-stopped]");
    await expect(cards).toHaveCount(3);
    await expect(cards.last()).toContainText("连着 3 次停在这里。");
    // 前两次只剩一行，没有按钮可按。
    await expect(page.getByRole("button", { name: "去登录" })).toHaveCount(1);
    await page.goto("/");
    const home = page.locator("[data-timeline] [data-stopped]").last();
    await expect(home).toContainText("连着 3 次停在这里。");
    const [go, on, later] = ["去登录", "登录好了，接着做", "先放着"].map((name) => home.getByRole("button", { name }));
    await expect(on).toBeVisible();
    // 三个按钮在一行里，手机上也是。
    expect((await later.boundingBox()).y).toBe((await go.boundingBox()).y);
    await capture(page, "sign-in-" + width);
    await go.click();
    await expect(page.locator("[data-web-terminal=live]")).toBeVisible({ timeout: 20_000 });
  });
});

test("总台上失败卡已经在请他去登录的，顶上不再说一遍；先放着以后照样提醒", async ({ page }) => {
  await send(page, "整理手册 [FAKE:FAIL:auth_invalid:0:Not logged in]");
  await expect(page.locator("[data-stopped]")).toContainText("再接着做");
  // 那台设备也报了同一个程序没登录。
  await page.route(/\/api\/v1\/nodes$/, async (route) => {
    const res = await route.fetch(), body = await res.json();
    for (const n of body.nodes) for (const h of n.Harnesses ?? []) if (h.Harness === "fake") h.Status = "needs_auth";
    await route.fulfill({ response: res, json: body });
  });
  await page.goto("/");
  const card = page.locator("[data-timeline] [data-stopped]").last(), notice = page.locator("[data-trouble]");
  await expect(card.getByRole("button", { name: "去登录" })).toBeVisible();
  await expect(notice).toHaveCount(0);
  await capture(page, "asked-once");
  await card.getByRole("button", { name: "先放着" }).click();
  await expect(notice).toContainText("还没有登录");
});

test("没见过的报错原样写出来，不用点开", async ({ page }) => {
  await send(page, "查询状态 [FAKE:FAIL:protocol_error:0:unexpected frame (code 77)]");
  await expect(page.locator("[data-stopped]")).toContainText(/没做完：执行器报了错\s*说「继续」。/);
  await expect(page.locator("[data-stopped]").getByText("unexpected frame (code 77)")).toBeVisible();
});

for (const width of [1440, 1066, 390]) {
  test("额度用完没说几点恢复，原话放得回输入框 " + width, async ({ page }) => {
    await page.setViewportSize({ width, height: 844 });
    await page.locator("input[type=file]").setInputFiles({ name: "值班表.txt", mimeType: "text/plain", buffer: Buffer.from("周一 甲") });
    await expect(page.locator("[data-pending-attachments]")).toContainText("10 B");
    const words = "整理值班手册 [FAKE:FAIL:quota_exhausted:0:You've hit your usage limit]";
    await send(page, words);
    const notice = page.locator("[data-stopped]");
    await expect(notice).toContainText(/没做完：额度用完了\s*等额度恢复后说「继续」，或者换个模型。/);
    await capture(page, "quota-" + width);
    const input = page.locator(".composer-editor [role=textbox]:visible");
    await input.fill("再短一点");
    await notice.getByRole("button", { name: "放回输入框" }).click();
    await expect(input).toHaveValue("再短一点\n" + words);
    await expect(input).toBeFocused();
    await expect(page.locator("[data-pending-attachments]")).toContainText("值班表.txt");
    await capture(page, "put-back-" + width);
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);

    // Said and done, the advice under the old failure is out of date.
    await input.fill("换个说法再整理一遍");
    await page.getByRole("button", { name: "发送消息" }).click();
    await expect(page.getByText(/ack: 换个说法再整理一遍/)).toBeVisible();
    await expect(notice).toContainText("没做完：额度用完了");
    await expect(notice).not.toContainText("说「继续」");
    await expect(notice.getByRole("button", { name: "放回输入框" })).toHaveCount(0);
  });
}

// Stands in for Claude Code, which goes on where the first executor ran out.
const claude = `#!${process.execPath}
const args = process.argv.slice(2);
if (args[0] !== "-p") process.exit(0);
const line = (v) => console.log(JSON.stringify(v));
line({ type: "system", subtype: "init", session_id: "cli-1" });
line({ type: "assistant", message: { content: [{ type: "text", text: "第二家整理好了" }] } });
line({ type: "result", is_error: false, result: "第二家整理好了", usage: { input_tokens: 1, output_tokens: 1 } });
`;

test.describe("换执行器", () => {
  test.use({ claude });

  const candidates = [{ harness: "fake" }, { harness: "cc" }];
  const usedUp = "[FAKE:FAIL:quota_exhausted:7200:usage limit]";

  for (const width of [1440, 390]) {
    test("额度用完自动换一家，原话只出现一次，写明换了谁、为什么 " + width, async ({ page, request }) => {
      await page.setViewportSize({ width, height: 844 });
      expect((await request.put("/api/v1/tiers/workhorse", { data: { candidates, is_default: true } })).ok()).toBeTruthy();
      await page.reload();
      await send(page, "整理值班手册 " + usedUp);
      for (const again of [false, true]) {
        if (again) await page.reload();
        await expect(page.getByText("第二家整理好了", { exact: true })).toBeVisible();
        await expect(page.locator("[data-user-message]")).toHaveCount(1);
        await expect(page.locator("[data-system-notice]").filter({ hasText: /被限流或额度用完了，改由 Claude Code（.+）接着做/ })).toHaveCount(1);
        await expect(page.locator("[data-stopped]")).toContainText(/额度用完了，约 .+ 恢复/);
        await expect(page.locator("[data-stopped]")).not.toContainText("说「继续」");
      }
      await capture(page, "switched-" + width);
    });
  }

  test("有一步不知道做没做成，就不换，写明是哪一步", async ({ page, request }) => {
    expect((await request.put("/api/v1/tiers/workhorse", { data: { candidates, is_default: true } })).ok()).toBeTruthy();
    await page.reload();
    await send(page, "把改动推上去 [FAKE:PUSH] " + usedUp);
    await expect(page.locator("[data-system-notice]")).toContainText(/没有自动换执行器：停下的时候「.*git push origin main.*」还没有结果，不知道做没做成/);
    await expect(page.locator("[data-stopped]")).toContainText("等额度恢复后说「继续」");
    const step = page.locator("[data-trace-disclosure]");
    await expect(step.locator("[data-f=proc]")).toContainText("结果不明");
    await step.locator("[data-f=proc]").click();
    await expect(step.locator("[data-trace-cmd]")).toContainText(/git push origin main.*结果不明/);
    await expect(page.getByText("第二家整理好了")).toHaveCount(0);
    await capture(page, "unclear-step");
  });
});
