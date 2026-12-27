import { once } from "node:events";
import http from "node:http";
import { test, expect, capture } from "./fixture.js";
import { asks } from "./tools.js";

test.use({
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
  await page.locator("textarea:visible").fill(asks("两份报告都由你负责到底", "goal", { goal, milestones: ["核对甲", "核对乙"] }));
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
