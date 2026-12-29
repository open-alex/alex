import { test, expect, capture, visit } from "./fixture.js";
import { connect, pair } from "./device.js";
import { join } from "node:path";
import { openFixtureDatabase } from "./fixture-db.js";
import { count, mine, openBar, tally } from "./home.js";
import { talk } from "./sidebar.js";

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

      const live = page.locator("[data-live-activity]");
      await page.goto("/c/" + thread_id);
      await expect(live).toContainText("正在运行 make bench");

      laptop.leave();
      await expect(live.getByRole("status")).toHaveText(lost);
      await expect(live).not.toContainText("正在运行");
      await expect(live).not.toContainText("已中断");
      if (width === 1440) {
        const row = talk(page, /生成压测报表/);
        await expect(row.locator("[data-thread-state]")).toHaveText("没连上");
        await expect(row).toHaveAccessibleName(/没连上/);
        await expect(row).toHaveAttribute("title", new RegExp(lost));
      }
      await capture(page, "chat");

      await page.goto("/");
      await expect(mine(page)).toContainText("生成压测报表");
      await expect(page.locator(`[data-doing-thread="${thread_id}"]`)).toContainText(lost);
      await capture(page, "home");
      await expect(count(page, "doing")).toHaveText(tally("正在做", 1));
      await openBar(page);
      await expect(page.locator("[data-doing-card] article")).toContainText(lost);
      await page.goto("/progress");
      await expect(page.locator("[data-progress-lane=doing] article").filter({ hasText: "生成压测报表" })).toContainText(lost);
      await capture(page, "progress");
      await visit(page, "设备");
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
      await expect(live).toContainText("正在运行 make bench");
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
      const db = openFixtureDatabase(join(hubHome, "alex.db"));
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
      // A later refetch must not fix up a terminal snapshot that came without
      // its explanation. Inspect the first such response the page receives.
      const terminal = page.waitForResponse(async response => {
        if (new URL(response.url()).pathname !== "/api/v1/threads/" + thread_id || !response.ok()) return false;
        return (await response.json().catch(() => null))?.session?.Status === "outcome_unknown";
      });
      const again = await connect(site.hub, "laptop", token, { seq: laptop.seq() });
      const snapshot = await (await terminal).json();
      expect(snapshot.thread.Status).toBe("outcome_unknown");
      expect(snapshot.thread.SlotState).toBe("released");
      const notices = snapshot.messages.filter(m => m.SenderID === "hub-interrupted" && m.SessionID === snapshot.session.ID);
      expect(notices).toHaveLength(1);
      expect(notices[0].Content).toContain("设备重新连上时，这一轮已经中断");
      expect(snapshot.messages.filter(m => m.Content === "报表做好了")).toHaveLength(1);
      await expect(page.locator("[data-orphan-banner]")).toContainText("设备重新连上时，这一轮已经中断");
      await expect(page.locator("[data-orphan-banner]")).not.toContainText("槽位");
      expect(await page.locator("main").evaluate((m) => m.scrollWidth - m.clientWidth)).toBeLessThanOrEqual(1);
      await capture(page, "cut-off");
      again.leave();
    });

    test(width + "px 写到一半断了一下再连上，写出来的只有一份；断在哪儿就写在哪儿，按继续接着做", async ({ page, request, site }) => {
      await page.setViewportSize({ width, height: 900 });
      const token = await pair(request, "laptop");
      let laptop = await connect(site.hub, "laptop", token);
      const { thread_id } = await (await request.post("/api/v1/chat/send", { data: { harness: "fake", node: "laptop", prompt: "生成压测报表" } })).json();
      const turn = await laptop.turn();
      await Promise.all([page.waitForResponse("**/api/v1/events"), page.goto("/c/" + thread_id)]);
      const words = Array.from({ length: 30 }, (_, i) => "第 " + (i + 1) + " 段，压测的结果在这里。");
      laptop.report(turn, "session.started", {});
      for (const text of words) laptop.report(turn, "assistant.delta", { text: text + "\n\n" });
      const last = page.getByText(words.at(-1), { exact: true });
      await expect(last).toHaveCount(1);
      await page.evaluate((text) => {
        window.most = 0;
        const look = () => {
          window.most = Math.max(window.most, document.querySelector("main").innerText.split(text).length - 1);
          requestAnimationFrame(look);
        };
        look();
      }, words.at(-1));

      laptop.leave();
      await expect(page.locator("[data-live-activity]").getByRole("status")).toHaveText(lost);
      laptop = await connect(site.hub, "laptop", token, { seq: laptop.seq() });
      const told = page.locator("[data-orphan-banner]");
      await expect(told).toContainText(/这一轮没做完就断了.*\d\d:\d\d 设备重新连上时，这一轮已经中断/);
      await expect(told).toContainText("写出来的都在上面，按「继续」就接着做。");
      await expect(told).not.toContainText("还不清楚");
      await expect(told).toBeInViewport({ ratio: 1 });
      expect((await told.boundingBox()).y, "写在断掉的那一段后面").toBeGreaterThan((await last.boundingBox()).y);
      await page.waitForTimeout(1500);
      await expect(last).toHaveCount(1);
      expect(await page.evaluate(() => window.most), "同一段最多同时出现几遍").toBe(1);
      await capture(page, "broken-off");

      const [other, onward] = [told.getByRole("button", { name: "新建对话" }), told.getByRole("button", { name: "继续" })];
      expect((await onward.boundingBox()).x, "最可能要的排在前面，和别的卡一样").toBeLessThan((await other.boundingBox()).x);
      await onward.click();
      const next = await laptop.turn();
      expect(next.thread_id).toBe(thread_id);
      await expect(page.locator("[data-user-message]")).toHaveText(["生成压测报表", "继续"]);
      await expect(told).toHaveCount(0);
      laptop.report(next, "session.started", {});
      laptop.report(next, "assistant.message", { text: "报表做好了" });
      laptop.report(next, "session.completed", {});
      await expect(page.getByText("报表做好了", { exact: true })).toHaveCount(1);
      const order = await page.locator("main").innerText();
      const at = [words.at(-1), "上一轮没做完就断了", "继续\n", "报表做好了"].map((text) => order.indexOf(text));
      expect(at).toEqual([...at].sort((a, b) => a - b));
      expect(at[0]).toBeGreaterThan(0);
      await capture(page, "went-on");
      laptop.leave();
    });

    test(width + "px 默认项目的设备不在线，普通的话在在线的设备上做，对话里写明在哪、少了什么；点了那台就不换", async ({ page, request, site }) => {
      await page.setViewportSize({ width, height: 900 });
      const repo = "/work/app";
      const device = { project_dirs: true, answers: { "hub.project_dir": () => ({ path: repo, vcs: "git", git_root: repo, roots: ["/work"], entries: [], total: 0 }) } };
      const token = await pair(request, "laptop");
      const laptop = await connect(site.hub, "laptop", token, device);
      const { ID: node_id } = (await (await request.get("/api/v1/nodes")).json()).nodes.find((n) => n.Name === "laptop");
      const headers = { Origin: site.url, "X-Alex-Web": "1" };
      const project = await (await request.post("/api/v1/projects", { headers, data: { name: "记账", folders: [{ node_id, path: repo }] } })).json();
      const policy = { node_id, repository: repo, check: "go-test", finish: "commit", branch: "main", default: true };
      const saved = await request.put("/api/v1/projects/policy", { headers, data: { project_id: project.id, policy } });
      expect(saved.ok(), await saved.text()).toBeTruthy();
      laptop.leave();
      await expect.poll(async () => (await (await request.get("/api/v1/status")).json()).nodes_online).toBe(1);

      const text = "把日志采样率调低";
      const box = page.locator("main textarea:visible");
      await page.goto("/");
      await box.fill(text);
      await box.press("Enter");
      const opened = async () => (await (await request.get("/api/v1/threads")).json()).threads ?? [];
      // Alex 刚启动的头十秒会先等设备连回来。
      await expect.poll(async () => (await opened()).length, { timeout: 15000 }).toBe(1);
      await page.goto("/c/" + (await opened())[0].ID);
      await expect(page.getByText("ack: " + text)).toBeVisible();
      const notice = page.locator("[data-system-notice]");
      await expect(notice).toHaveText("laptop 不在线，这条对话改在 local 上做，不在项目「记账」的目录里，也没有独立检查。");
      expect(await page.locator("main").evaluate((m) => m.scrollWidth - m.clientWidth)).toBeLessThanOrEqual(1);
      await capture(page, "elsewhere");

      // 设备回来后，接着说的还在原来那台，这句话只写一次。
      const back = await connect(site.hub, "laptop", token, device);
      await box.fill("再调低一点");
      await box.press("Enter");
      await expect(page.getByText("ack: 再调低一点")).toBeVisible();
      await page.reload();
      await expect(page.getByText("ack: 再调低一点")).toBeVisible();
      await expect(notice).toHaveCount(1);
      back.leave();
      await expect.poll(async () => (await (await request.get("/api/v1/status")).json()).nodes_online).toBe(1);

      const named = await request.post("/api/v1/chat/send", { data: { prompt: "清理缓存", node: "laptop" } });
      expect(named.ok()).toBeFalsy();
      expect(await named.text()).toContain("laptop 不在线");
      expect(await opened()).toHaveLength(1);
    });
  });
