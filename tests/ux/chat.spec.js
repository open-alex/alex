import { test, expect, capture } from "./fixture.js";

async function send(page, prompt) {
  const input = page.locator("textarea:visible");
  await input.fill(prompt);
  await page.getByRole("button", { name: "发送消息" }).click();
  await expect(page).toHaveURL(/\/c\/[^/]+$/);
  await expect(input).toHaveValue("");
}

test.beforeEach(async ({ page }) => {
  await page.goto("/c");
  await expect(page.getByPlaceholder(/描述任务/)).toBeEnabled();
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
      const [inner, outer] = [text.getBoundingClientRect(), el.parentElement.getBoundingClientRect()];
      return inner.left >= outer.left && inner.right <= outer.right;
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

test("第一次读这条对话读得慢，读的时候才来的审批卡照样出来", async ({ page }) => {
  const asked = page.waitForResponse(async (r) => /approvals\?status=pending/.test(r.url()) && (await r.json()).approvals?.length > 0);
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
  const stop = page.getByRole("button", { name: "中断执行" });
  await expect(stop).toBeVisible();
  await capture(page, "running");
  await stop.click();
  await expect(page.locator("[data-system-notice]")).toHaveCount(1);
  await expect(page.getByRole("button", { name: "复制回复内容" })).toHaveCount(0);
  await expect(stop).toBeHidden();
  await send(page, "改查最后一行");
  await expect(page.getByText(/ack: 改查最后一行/)).toBeVisible();
});

test("限流故障可见，运行按钮复位，刷新后仍能查到错误", async ({ page }) => {
  await send(page, "查询状态 [FAKE:429]");
  const error = page.getByText(/429 upstream rate limit reached/);
  await expect(error).toBeVisible();
  await expect(page.getByRole("button", { name: "中断执行" })).toBeHidden();
  await page.reload();
  await expect(error).toBeVisible();
  await capture(page, "rate-limit");
});
