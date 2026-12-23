import { test, expect, capture } from "./fixture.js";
import { connect, pair } from "./device.js";
import { join } from "node:path";
import { DatabaseSync } from "node:sqlite";

// A device that is gone, as the owner meets it: what ran there says so wherever it
// is shown, other work goes on, and its result still arrives.
const lost = "设备 laptop 不在线，还不知道做到哪了";

for (const [entry, width] of [["local", 390], ["domain", 1440]])
  test.describe(entry === "domain" ? "域名入口" : "本机入口", () => {
    test.use({ entry });
    test(width + "px 设备掉线后每个地方都写不知道做到哪了，别的照做，回来后收到结果", async ({ page, request, site }) => {
      await page.setViewportSize({ width, height: 900 });
      const token = await pair(request, "laptop");
      let laptop = await connect(site.hub, "laptop", token);
      const send = async (data) => (await request.post("/api/v1/chat/send", { data: { harness: "fake", ...data } })).json();
      const { thread_id } = await send({ prompt: "生成压测报表", node: "laptop" });
      const turn = await laptop.turn();
      laptop.report(turn, "session.started", {});
      laptop.report(turn, "tool.started", { id: "t1", kind: "command", tool: "shell", target: "make bench", status: "running" });

      const goto = async (name) => {
        if (width === 390) await page.getByRole("button", { name: "更多页面" }).click();
        await page.getByRole("link", { name: new RegExp("^" + name) }).first().click();
      };
      const live = page.locator("[data-live-activity]");
      await page.goto("/c/" + thread_id);
      await expect(live).toContainText("正在执行 1 条命令");

      laptop.leave();
      await expect(live.getByRole("status")).toHaveText(lost);
      await expect(live).not.toContainText("正在执行");
      await expect(live).not.toContainText("已中断");
      if (width === 1440) await expect(page.locator("[data-thread-state=doing]")).toContainText(lost);
      await capture(page, "chat");

      await page.goto("/");
      const row = page.locator(`main a[href="/c/${thread_id}"]`).filter({ hasText: "生成压测报表" });
      await expect(row.last()).toContainText(lost);
      await capture(page, "home");
      await page.locator("[data-progress-strip]").getByRole("link", { name: /正在做/ }).click();
      await expect(page.locator("[data-progress-lane=doing] article").filter({ hasText: "生成压测报表" })).toContainText(lost);
      await capture(page, "progress");
      await goto("设备");
      if (width === 390) await page.locator('[data-node-version="laptop"]:visible').click();
      else await page.locator('[data-node-row="laptop"]').click();
      await expect(page.locator("main")).toContainText("还不知道做到哪了");
      await expect(page.locator("main")).not.toContainText("运行中");
      expect(await page.locator("main").evaluate((m) => m.scrollWidth - m.clientWidth)).toBeLessThanOrEqual(1);
      await capture(page, "device");

      const other = await send({ prompt: "整理会议纪要" });
      await expect.poll(async () => (await (await request.get("/api/v1/threads/" + other.thread_id)).json()).thread.Status).toBe("completed");

      await page.goto("/c/" + thread_id);
      await expect(live.getByRole("status")).toHaveText(lost);
      laptop = await connect(site.hub, "laptop", token, { seq: laptop.seq(), active_session_ids: [turn.session_id] });
      await expect(live).toContainText("正在执行 1 条命令");
      laptop.report(turn, "tool.completed", { id: "t1", kind: "command", tool: "shell", target: "make bench", status: "ok" });
      laptop.report(turn, "assistant.message", { text: "报表做好了" });
      laptop.report(turn, "session.completed", {});
      await expect(page.getByText("报表做好了", { exact: true })).toHaveCount(1);
      await expect(page.getByText(lost)).toHaveCount(0);
      await capture(page, "back");
      laptop.leave();
    });

    test(width + "px 一条存不下的记录只少这一条，设备不掉线，断掉的一轮写明原因", async ({ page, request, site, hubHome }) => {
      await page.setViewportSize({ width, height: 900 });
      const db = new DatabaseSync(join(hubHome, "alex.db"));
      try { db.exec("CREATE TRIGGER refuse BEFORE INSERT ON messages WHEN NEW.content='bad' BEGIN SELECT RAISE(ABORT,'not a valid record'); END"); } finally { db.close(); }
      const token = await pair(request, "laptop");
      const laptop = await connect(site.hub, "laptop", token);
      const send = async (data) => (await request.post("/api/v1/chat/send", { data: { harness: "fake", node: "laptop", ...data } })).json();
      const { thread_id } = await send({ prompt: "生成压测报表" });
      const turn = await laptop.turn();
      await page.goto("/c/" + thread_id);
      for (const text of ["bad", "报表做好了"]) laptop.report(turn, "assistant.message", { text });
      laptop.report(turn, "session.completed", {});
      await expect(page.locator("[data-system-notice]")).toHaveText("设备发来的一段回答没能存下来，已经跳过。可以让它再说一遍，或者到那台设备上看。");
      await expect(page.getByText("报表做好了", { exact: true })).toHaveCount(1);
      expect((await (await request.get("/api/v1/status")).json()).nodes_online).toBe(2);
      await capture(page, "left-out");

      await send({ prompt: "再跑一遍", thread_id });
      await laptop.turn();
      laptop.leave();
      await expect(page.locator("[data-live-activity]").getByRole("status")).toHaveText(lost);
      const again = await connect(site.hub, "laptop", token, { seq: laptop.seq() });
      await expect(page.locator("[data-orphan-banner]")).toContainText("设备重新连上时，这一轮已经中断");
      await expect(page.locator("[data-orphan-banner]")).not.toContainText("槽位");
      expect(await page.locator("main").evaluate((m) => m.scrollWidth - m.clientWidth)).toBeLessThanOrEqual(1);
      await capture(page, "cut-off");
      again.leave();
    });
  });
