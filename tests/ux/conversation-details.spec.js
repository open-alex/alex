import { test, expect, capture } from "./fixture.js";
import { within } from "./home.js";
import { itemRow, part } from "./items.js";

test.use({ entry: "domain", viewport: { width: 390, height: 844 } });

test("中文机器人档案和渠道只显示档位名称", async ({ page, request }) => {
  await page.goto("/settings?section=bots");
  await expect(page.getByText("还没有机器人档案")).toBeVisible();
  expect.soft(await page.locator("main").innerText()).not.toMatch(/profile/i);
  expect((await request.put("/api/v1/channels/feishu/config", {
    data: { mode: "http", base_url: "http://127.0.0.1:1", display_name: "回归机器人", default_tier: "workhorse" },
  })).ok()).toBeTruthy();
  await page.goto("/settings?section=feishu");
  await expect(page.getByText(/日常主力/).first()).toBeVisible();
  expect(await page.locator("main").innerText()).not.toContain("workhorse");
});

test("推进记录在事项的进展里，搜索框与标题分开", async ({ page, request }) => {
  expect((await request.post("/api/v1/missions", { data: { title: "核对账单", goal: "核对账单" } })).ok()).toBeTruthy();
  for (const width of [390, 1440]) {
    await page.setViewportSize({ width, height: 844 });
    await page.goto("/results");
    const search = page.getByRole("searchbox", { name: "搜标题、编号、成果或原话" });
    await search.fill("账单");
    await expect(itemRow(page)).toHaveCount(1);
    await expect(page.getByRole("tab", { name: "全部", exact: true })).toHaveAttribute("aria-selected", "true");
    const title = await page.getByRole("heading", { level: 1, name: "事项" }).boundingBox();
    expect.soft((await search.boundingBox()).y - title.y - title.height).toBeGreaterThanOrEqual(8);
    await itemRow(page).getByRole("button").click();
    await expect((await part(page, "进展")).getByText("执行记录", { exact: true })).toBeVisible();
    await capture(page, "records-" + width);
  }
});

test("历史档案回执、项目识别和超大图片报错按用户可读的方式显示", async ({ page, request, hubHome }) => {
  const { thread_id } = await (await request.post("/api/v1/chat/send", { data: { prompt: "核对仓库", harness: "fake" } })).json();
  await expect.poll(async () => (await (await request.get("/api/v1/threads/" + thread_id)).json()).thread.Status).toBe("completed");
  within(hubHome, db => {
    const add = db.prepare("INSERT INTO messages(id,chat_id,thread_id,session_id,sender_type,sender_id,direction,content,created_at) SELECT ?,chat_id,thread_id,session_id,?,?,'outbound',?,? FROM messages WHERE thread_id=? AND sender_type='assistant' LIMIT 1");
    const lines = [
      ["assistant", "Alex", "读取完成 1/2 个来源，共 2 个会话、3 条有效输入，复用 0 个文件。\n\ncc · example-model · 输入 123，输出 24，采纳 1 项。\n\ncodex 未完成，模型处理未完成。请在个人档案中选择其他在线设备后重新生成。\n\n部分来源或模型处理未完成，请在个人档案中核对。\n\n[查看个人档案与来源会话](/settings)"],
      ["assistant", "codex", "识别完成。\n\n[查看待确认候选](/projects?draft=sample)"],
      ["assistant", "Alex", "已自动关联 1 个仓库，0 个待确认。没有新增执行目录或托管权限。"],
      ["system", "cc", '[error: protocol_error] API Error: 400 {"error":{"message":"image exceeds 2000 pixel maximum for multi-image requests"},"request_id":"example-id"}'],
    ];
    lines.forEach(([role, sender, text], i) => add.run("msg_sample_" + i, role, sender, text, new Date(Date.now() + i).toISOString(), thread_id));
  });
  await page.goto("/c/" + thread_id);
  const talk = page.locator("[data-talk]");
  await expect(talk).toContainText("读取完成");
  const visible = await talk.innerText();
  expect.soft(visible).not.toMatch(/example-model|输入 123|查看待确认候选|example-id/);
  expect.soft(visible.match(/模型处理未完成/g)).toHaveLength(1);
  const stop = talk.locator("[data-stopped]");
  expect.soft(await stop.innerText()).toMatch(/图片/);
  expect.soft(await stop.innerText()).not.toMatch(/继续/);
  await capture(page, "receipts");
  await stop.getByRole("button", { name: "看原因" }).click({ timeout: 2000 });
  await expect(stop).toContainText("example-id");
});

test("宽表格提示可以左右滑动，全部显示时收起提示", async ({ page, request, hubHome }) => {
  const { thread_id } = await (await request.post("/api/v1/chat/send", { data: { prompt: "核对表格", harness: "fake" } })).json();
  await expect.poll(async () => (await (await request.get("/api/v1/threads/" + thread_id)).json()).thread.Status).toBe("completed");
  const line = Array.from({ length: 9 }, (_, i) => "第" + i + "列").join("|");
  within(hubHome, db => db.prepare("UPDATE messages SET content=? WHERE thread_id=? AND sender_type='assistant'").run([line, Array(9).fill("---").join("|"), line].join("\n"), thread_id));
  await page.goto("/c/" + thread_id);
  const table = page.locator("[data-table]");
  await expect(table).toBeVisible();
  expect(await table.evaluate(el => el.scrollWidth > el.clientWidth)).toBe(true);
  const open = page.getByRole("button", { name: "查看完整表格" });
  await expect(open).toHaveCSS("opacity", "1");
  await capture(page, "wide-table");
  const hint = page.getByText("左右滑动查看更多");
  await expect(hint).toBeVisible({ timeout: 2000 });
  expect(await table.evaluate(el => { el.scrollLeft = el.scrollWidth; return el.scrollLeft; })).toBeGreaterThan(0);
  await page.setViewportSize({ width: 1440, height: 900 });
  await expect(hint).toBeHidden();
  await table.hover();
  await expect(open).toHaveCSS("opacity", "1");
  await open.click();
  await expect(page.getByRole("dialog", { name: "完整表格" })).toBeVisible();
});
