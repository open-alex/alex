import { once } from "node:events";
import http from "node:http";
import { captureProof, example } from "./demo-device.js";
import { test, expect, capture } from "./fixture.js";
import { asks } from "./tools.js";

test.use({ initialPermission: "auto",
  entry: "domain",
  continuationJudge: async ({}, use) => {
    const judge = http.createServer(async (req, res) => {
      let body = "";
      for await (const chunk of req) body += chunk;
      const { state, questions } = JSON.parse(body);
      if (!questions.stands || req.url !== "/v1/systemone") {
        res.writeHead(400).end();
        return;
      }
      const { recorded_facts } = JSON.parse(state);
      const choice = recorded_facts.round === 1 ? "go_on" : "done";
      res.setHeader("Content-Type", "application/json");
      res.end(JSON.stringify({ answers: { stands: { choice, probabilities: { [choice]: 0.99 } } } }));
    });
    judge.listen(0, "127.0.0.1");
    await once(judge, "listening");
    try {
      await use({ endpoint: `http://127.0.0.1:${judge.address().port}/v1/systemone`, model: "local" });
    } finally {
      judge.close();
    }
  },
});

test("域名交代两项工作，自动继续一轮后等本人验收，重启不重发", async ({ page, request, site, continuationJudge }) => {
  test.setTimeout(60_000);
  const configured = await request.put("/api/v1/classifier", { data: { on: true, candidates: [continuationJudge] } });
  expect(configured.ok(), await configured.text()).toBeTruthy();
  await page.goto("/c");
  const goal = "核对两份报告";
  await page.locator(".composer-editor [role=textbox]:visible").fill(asks("两份报告都由你负责到底", "goal", { goal, milestones: ["核对甲", "核对乙"] }));
  await page.getByRole("button", { name: "发送消息" }).click();
  await expect(page).toHaveURL(/\/c\/thr_/);
  await expect(page.locator("[data-owner-receipt]")).toContainText("最多接着做 8 轮");
  const id = page.url().split("/").at(-1);
  const { thread } = await (await request.get("/api/v1/threads/" + id)).json();
  const result = async () => (await request.get("/api/v1/missions/" + thread.MissionID)).json();
  await expect.poll(async () => (await result()).continuation.state, { timeout: 25_000 }).toBe("done");
  const before = await result();
  expect(before.continuation.evidence.map((r) => r.decision)).toEqual(["go_on", "done"]);
  expect(before.mission.Status).toBe("active");
  expect(before.mailbox).toHaveLength(1);
  expect(before.mailbox[0].bounded_round).toBe(2);
  await page.goto("/progress");
  const review = page.locator("[data-progress-lane=owner] article").filter({ hasText: goal });
  await expect(review).toContainText("等你确认");
  await capture(page, "review");
  await site.restart();
  await page.reload();
  await expect(review).toContainText("等你确认");
  await page.waitForTimeout(5500); // one sweep after the restart
  expect((await result()).mailbox).toEqual(before.mailbox);
});

for (const width of [1440, 390]) {
  test(width + "px 从事项详情查看每轮结果和未验收项，重启后能回看原答复", async ({ page, request, site, continuationJudge }) => {
    test.setTimeout(60_000);
    await page.setViewportSize({ width, height: 870 });
    const configured = await request.put("/api/v1/classifier", { data: { on: true, candidates: [continuationJudge] } });
    expect(configured.ok()).toBeTruthy();
    const goal = "核对两份出货记录";
    await page.goto("/c");
    await page.locator(".composer-editor [role=textbox]:visible").fill(asks("核对两份出货记录，负责到底", "goal", { goal, milestones: ["确认箱数", "核对装运日期"] }));
    await page.getByRole("button", { name: "发送消息" }).click();
    await expect(page).toHaveURL(/\/c\/thr_/);
    await expect(page.locator("[data-owner-receipt]")).toContainText("最多接着做 8 轮");
    const thread = new URL(page.url()).pathname.split("/").pop();
    await page.goto("/progress");
    const target = page.locator("[data-progress-lane=owner] article").filter({ hasText: goal });
    await target.getByRole("button", { name: "详情", exact: true }).click({ timeout: 25_000 });
    await target.getByRole("link", { name: "事项详情" }).click();
    await expect(page).toHaveURL(/\/missions\/mis_/);
    const task = new URL(page.url()).pathname.split("/").pop();
    const box = page.getByRole("region", { name: "自动推进", exact: true });
    await expect(box).toContainText("待你验收");
    await expect(box.locator("[data-round]")).toHaveCount(2);
    await expect(box.locator('[data-round="1"]')).toContainText("继续下一轮");
    await expect(box.locator('[data-round="2"]')).toContainText("已给出结果");
    await expect(box).toContainText("确认箱数");
    await expect(box).toContainText("核对装运日期");
    await expect(box.getByRole("button", { name: "停止自动推进" })).toHaveCount(0);
    const detail = async () => (await (await request.get("/api/v1/missions/" + task)).json());
    const result = await detail();
    expect(result.mission.Status).toBe("active");
    expect(JSON.stringify(result.continuation)).not.toMatch(/fingerprint|grant|judge|location|input_preview|output_preview/);
    await expect(page.locator("main")).not.toContainText("这是你负责的同一个目标");
    await expect(page.locator("main")).not.toContainText("只用获准的本地文件工具");
    expect(await box.evaluate((el) => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(1);
    await capture(page, "rounds");
    await page.getByRole("checkbox", { name: "确认箱数", exact: true }).check();
    await expect(box).not.toContainText("确认箱数");
    await expect(box).toContainText("核对装运日期");
    await site.restart();
    await page.reload();
    await expect(box.locator("[data-round]")).toHaveCount(2);
    await expect(box).toContainText("待你验收");
    await expect(box).not.toContainText("确认箱数");
    await expect(box).toContainText("核对装运日期");
    expect((await detail()).mailbox).toEqual(result.mailbox);
    const link = box.locator('[data-round="1"]').getByRole("link");
    const reply = result.continuation.evidence[0].reply_id;
    expect(reply).toBeTruthy();
    await expect(link).toHaveAttribute("href", "/c/" + thread + "?reply=" + reply);
    await link.click();
    await expect(page.locator('[id="reply-' + reply + '"]')).toBeVisible();
    await capture(page, "first-answer");
  });
}

example("从事项详情按停当前交代，重启后不重发，旁观者看不到续轮信息", async ({ page, request, site, continuationJudge, outsider, prepare }) => {
  test.setTimeout(60_000);
  await page.setViewportSize({ width: 390, height: 860 });
  expect((await request.put("/api/v1/classifier", { data: { on: true, candidates: [continuationJudge] } })).ok()).toBeTruthy();
  const goal = "核对每周会议纪要";
  await page.goto("/c");
  const prompt = "每周会议纪要请你负责到底，先核对到会人员。";
  await prepare({ prompt, goal, milestones: ["核对到会人员"], title: "会议纪要核对" });
  await page.locator(".composer-editor [role=textbox]:visible").fill(prompt);
  await page.getByRole("button", { name: "发送消息" }).click();
  await expect(page.locator("[data-owner-receipt]")).toContainText("最多接着做 8 轮");
  const thread = new URL(page.url()).pathname.split("/").pop();
  const mid = (await (await request.get("/api/v1/threads/" + thread)).json()).thread.MissionID;
  const path = "/api/v1/missions/" + mid;
  const current = async () => (await (await request.get(path)).json());
  const { continuation } = await current();
  const other = await outsider.get(site.hub + path);
  if (other.ok()) expect((await other.json()).continuation).toBeUndefined();
  else expect([401, 403]).toContain(other.status());
  await page.goto("/progress");
  await page.locator("[data-progress-lane=doing] article").getByRole("button", { name: "详情", exact: true }).click();
  await page.locator('[href="/missions/' + mid + '"]').filter({ visible: true }).first().click();
  const box = page.getByRole("region", { name: "自动推进", exact: true });
  const stop = box.getByRole("button", { name: "停止自动推进" });
  await expect(stop).toBeVisible();
  await captureProof(page, "working");
  const sent = page.waitForRequest((r) => r.url().includes("/interrupt?continuation="));
  await stop.click();
  expect(new URL((await sent).url()).searchParams.get("continuation")).toBe(continuation.id);
  await expect(box).toContainText("已停止");
  await expect(stop).toHaveCount(0);
  await expect.poll(async () => (await (await request.get("/api/v1/threads/" + thread)).json()).session.Status).toBe("interrupted");
  // The progress header has its own subscription. Wait for it to catch up too.
  await expect(page.locator(".ws-detail").getByText("等你", { exact: true })).toBeVisible();
  await captureProof(page, "stopped");
  await site.restart();
  await page.reload();
  await expect(box).toContainText("已停止");
  await expect(stop).toHaveCount(0);
  await page.waitForTimeout(5500);
  const after = await current();
  expect(after.continuation.state).toBe("stopped");
  expect(after.continuation.round).toBe(1);
  expect(after.mailbox ?? []).toHaveLength(0);
});
