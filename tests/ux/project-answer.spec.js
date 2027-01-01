import { execFileSync } from "node:child_process";
import { join } from "node:path";
import { test, expect, capture } from "./fixture.js";
import { connect, pair } from "./device.js";
import { part, pick } from "./project.js";

test.use({ entry: "domain" });

test("识别仓库区分没找到、回答读不了和设备没有回应", async ({ page, request, site, hubHome }) => {
  const path = join(hubHome, "client");
  execFileSync("git", ["init", "-q", path]);
  const { nodes: [{ ID: node }] } = await (await request.get("/api/v1/nodes")).json();
  const map = await (await request.get("/api/v1/projects/map")).json();
  expect((await request.post("/api/v1/projects/map", { data: { Action: "scan", Revision: map.State.Revision, Nodes: [node] } })).ok()).toBeTruthy();
  const made = await request.post("/api/v1/projects", { data: { name: "Atlas", folders: [{ node_id: node, path }] } });
  expect(made.ok()).toBeTruthy();
  const { id } = await made.json();
  const device = await connect(site.hub, "study", await pair(request, "study"), { harnesses: [{ Harness: "cc", Status: "ready" }] });
  try {
    for (const [text, why] of [
      ['{"reasons":{}}', "没找到有明确依据的相关仓库"],
      ["{", "读不懂这次的仓库识别结果"],
      [null, "设备没有返回识别结果"],
    ]) {
      await page.goto("/projects/" + id);
      await part(page, "仓库与目录");
      await page.getByRole("button", { name: "让 Agent 找相关仓库" }).click();
      await pick(page, "用哪个执行器", "Claude Code");
      await page.getByRole("button", { name: "开始找" }).click();
      const turn = await device.turn();
      device.report(turn, "session.started", {});
      if (text) device.report(turn, "assistant.message", { text });
      device.report(turn, "session.completed", {});
      await page.getByRole("link", { name: /去看这条对话/ }).click();
      const talk = page.locator("[data-talk]");
      await expect(talk).toContainText(why);
      await expect(talk).toContainText("再识别");
      await expect(talk).not.toContainText("未收到可核对的建议");
      if (text === "{") for (const width of [1440, 390]) {
        await page.setViewportSize({ width, height: 860 });
        await capture(page, "recognition-" + width);
      }
    }
  } finally { device.leave(); }
});
