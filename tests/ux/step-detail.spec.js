import { connect, pair } from "./device.js";
import { test, expect, capture } from "./fixture.js";

// 打开对话只带每一步的标题，命令的输出点开才取。本人看到的、复制到的和以前一样多。
test.use({ here: false, entry: "domain", contextOptions: { permissions: ["clipboard-read", "clipboard-write"] } });

const head = (page) => page.locator("[data-trace-disclosure] [data-f=proc]").last();
const row = (page, text) => page.locator("[data-steps] :is([data-trace-cmd], [data-trace-tool], [data-trace-edit])").filter({ hasText: text });
const card = (page) => page.locator("[data-steps] .hm-out");
const copied = (page) => page.evaluate(() => navigator.clipboard.readText());

async function begin(request, site, prompt) {
  const active = [], device = await connect(site.hub, "laptop", await pair(request, "laptop"), { active_session_ids: active });
  const sent = await request.post("/api/v1/chat/send", { data: { prompt, harness: "fake" } });
  expect(sent.ok(), await sent.text()).toBeTruthy();
  const turn = await device.turn();
  active.push(turn.session_id);
  device.report(turn, "session.started", {});
  return {
    thread: turn.thread_id, leave: () => device.leave(),
    step: (id, target, output_preview, more = {}) => {
      const step = { id, kind: "command", tool: "shell", target, input_preview: target, ...more }, started_at = new Date().toISOString();
      device.report(turn, "tool.started", { ...step, status: "running", started_at });
      device.report(turn, "tool.completed", { status: "ok", ...step, output_preview, started_at, completed_at: new Date().toISOString() });
    },
    says: (text) => device.report(turn, "assistant.delta", { text }),
    ends: (text) => { active.length = 0; device.report(turn, "assistant.message", { text }); device.report(turn, "session.completed", {}); },
  };
}

/** 页面读对话时收到的几步，和单独取过的几步。 */
function reads(page) {
  const got = { runs: [], steps: [] };
  page.on("response", async (r) => {
    const path = new URL(r.url()).pathname;
    if (/^\/api\/v1\/threads\/[^/]+$/.test(path)) got.runs = (await r.json().catch(() => ({}))).tool_runs ?? got.runs;
    if (path.startsWith("/api/v1/steps/")) got.steps.push(decodeURIComponent(path.split("/").at(-1)));
  });
  return got;
}

for (const width of [1440, 390]) test(`做完的步骤点开才取输出，取过的留着，没读到能再试 ${width}`, async ({ page, request, site }) => {
  await page.setViewportSize({ width, height: 900 });
  const turn = await begin(request, site, "核对两份清单");
  turn.step("s1", "wc -l list.txt", "128 list.txt");
  turn.says("数量对得上。");
  turn.step("s2", "请核对第二份", "一共 64 条，没有缺的", { kind: "mcp", tool: "check_list", input_preview: '{"list":2}', target: "" });
  turn.says("再看一眼格式。");
  turn.step("s3", "cat broken.txt", "第 3 行缺了日期", { status: "error" });
  turn.ends("两份都核对过了。");
  const got = reads(page);
  await page.goto("/c/" + turn.thread);
  await head(page).click();
  await expect(row(page, "wc -l list.txt")).toBeVisible();
  await expect.poll(() => got.runs.length).toBe(3);
  const read = JSON.stringify(got.runs);
  expect(read, "输出没有跟着对话一起来").not.toContain("128 list.txt");
  expect(read).not.toContain("64 条");
  expect(read, "没做成的照旧直接带上").toContain("第 3 行缺了日期");
  expect(got.steps).toEqual([]);

  if (width === 1440) {
    await row(page, "wc -l list.txt").hover();
    await expect.poll(() => got.steps, "鼠标移上去就先取").toEqual(["s1"]);
  }
  await row(page, "wc -l list.txt").click();
  await expect(card(page)).toContainText("128 list.txt");
  await card(page).getByRole("button", { name: "复制命令与输出" }).click();
  await expect.poll(() => copied(page)).toBe("$ wc -l list.txt\n128 list.txt");
  await row(page, "wc -l list.txt").or(page.locator("[data-trace-cmd][aria-expanded=true]")).first().click();
  await expect(card(page)).toHaveCount(0);
  await row(page, "wc -l list.txt").click();
  await expect(card(page)).toContainText("128 list.txt");
  expect(got.steps, "取过的不再取").toEqual(["s1"]);
  await page.locator("[data-trace-cmd][aria-expanded=true]").click();
  await expect(card(page)).toHaveCount(0);

  // Alex 出错和整个断网是两回事，都要说没读到。
  if (width === 1440) await page.route("**/api/v1/steps/*", (r) => r.fulfill({ status: 502, body: "" }));
  else await page.context().setOffline(true);
  await row(page, "check_list").click();
  await expect(card(page).getByRole("status")).toHaveText("正在读取…");
  await expect(card(page).getByRole("button", { name: /复制/ }), "没读全的不给复制").toHaveCount(0);
  await expect(card(page).getByRole("alert")).toContainText("没读到");
  await capture(page, "unread-" + width);
  if (width === 1440) {
    await page.unroute("**/api/v1/steps/*");
    await card(page).getByRole("button", { name: "再试一次" }).click();
  } else await page.context().setOffline(false); // 网络回来自己会再读
  await expect(card(page)).toContainText("一共 64 条，没有缺的");
  await expect(card(page).getByRole("alert")).toHaveCount(0);
  await capture(page, "read-" + width);
  turn.leave();
});

test("看着它做完的一步，这一轮结束后还是那些字，不变回正在读取", async ({ page, request, site }) => {
  const turn = await begin(request, site, "跑检查");
  turn.says("先跑一遍。");
  const got = reads(page);
  await page.goto("/c/" + turn.thread);
  turn.step("w1", "npm test", "18 passed");
  turn.step("w2", "docs/guide.md", "已更新 +12 -3", { kind: "file", tool: "Edit" });
  await expect(row(page, "guide.md")).toContainText("+12−3");
  await row(page, "npm test").click();
  await expect(card(page)).toContainText("18 passed");
  await page.route("**/api/v1/steps/*", (r) => r.abort());
  await page.evaluate(() => {
    window.wasReading = false;
    new MutationObserver(() => { if (document.querySelector(".hm-out [role=status]")) window.wasReading = true; }).observe(document.body, { subtree: true, childList: true });
  });
  turn.ends("都过了。");
  await expect(page.locator("[data-turn-answer]")).toHaveText("都过了。");
  await expect.poll(() => got.runs.find((r) => r.id === "w1")?.more, "这一轮结束后读到的不再带输出").toBe(true);
  if (await head(page).getAttribute("aria-expanded") === "false") await head(page).click();
  await expect(card(page)).toContainText("18 passed");
  expect(await page.evaluate(() => window.wasReading)).toBe(false);
  expect(got.steps).toEqual([]);

  await page.reload();
  await head(page).click();
  await expect(row(page, "guide.md"), "增减行数由 Alex 算好").toContainText("+12−3");
  turn.leave();
});
