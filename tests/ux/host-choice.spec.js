import { feishuTown, ownerInFeishu } from "./feishu-town.js";
import { mkdirSync } from "node:fs";
import { join } from "node:path";
import { decider, useDecider } from "./decider.js";
import { connect, pair } from "./device.js";
import { test, expect, capture } from "./fixture.js";
import { runBy, tiers } from "./home.js";

test.use({ entry: "domain", initialPermission: "auto" });
const headers = { "X-Alex-Web": "1" };
const send = (page) => page.getByRole("button", { name: "发送消息", exact: true }).click();
const box = (page) => page.locator("main .composer-editor [role=textbox]:visible");
const choice = (page) => page.locator("[data-host-choice]");
async function begin(page, request, cwd) {
  const res = await request.post("/api/v1/chat/send", { headers, data: { prompt: "初始需求", node: "local", harness: "fake", cwd } });
  const { thread_id } = await res.json();
  await page.goto("/c/" + thread_id);
  await expect(page.getByText("ack: 初始需求")).toBeVisible();
  await expect(page.locator("[data-will-move]")).toHaveCount(0);
  return async () => (await (await request.get("/api/v1/threads/" + thread_id, { headers })).json()).session;
}

for (const width of [1440, 390]) {
  test(`换档位保留已选设备，再换执行器沿用该档的型号与强度 ${width}`, async ({ page, site, request }) => {
    await page.setViewportSize({ width, height: 850 });
    const remote = await connect(site.hub, "laptop", await pair(request, "laptop"), {
      harnesses: ["fake", "cc"].map(Harness => ({ Harness, Status: "ready" })),
    });
    try {
      const configure = async (id, candidates) => {
        const saved = await request.put("/api/v1/tiers/" + id, { headers, data: { candidates, is_default: id === "workhorse" } });
        expect(saved.ok(), await saved.text()).toBeTruthy();
      };
      await configure("workhorse", [{ harness: "cc", model: "daily", effort: "low" }]);
      await configure("frontier", [{ harness: "fake", model: "first" }, { harness: "cc", model: "second", effort: "high" }]);
      const session = await begin(page, request);
      const post = async (words) => {
        await box(page).fill(words);
        const sending = page.waitForRequest("**/api/v1/chat/send");
        await send(page);
        return (await sending).postDataJSON();
      };
      await runBy(page, { on: "laptop" });
      await (await tiers(page)).getByRole("menuitemradio", { name: /^最强推理/ }).click();
      expect(await post("换档")).toMatchObject({ node: "laptop", tier: "frontier", picked_node: true });
      const first = await remote.turn();
      expect(first).toMatchObject({ harness: "fake", model: "first" });
      remote.report(first, "assistant.message", { text: "已换档" });
      remote.report(first, "session.completed", {});
      await expect(page.getByText("已换档", { exact: true })).toBeVisible();
      await expect.poll(async () => (await session()).Tier).toBe("frontier");
      await page.reload();
      await runBy(page, { by: "Claude Code" });
      await expect(page.locator("[data-will-move]")).toContainText("second");
      expect(await post("换执行器")).toMatchObject({ harness: "cc", model: "second", effort: "high" });
      const second = await remote.turn();
      expect(second).toMatchObject({ thread_id: first.thread_id, harness: "cc", model: "second", effort: "high" });
      remote.report(second, "session.completed", {});
    } finally { remote.leave(); }
  });

  test(`只换执行器，唯一设备也要确认，取消保留草稿，确认只发一次 ${width}`, async ({ page, site, request }) => {
    await page.setViewportSize({ width, height: 850 });
    const remote = await connect(site.hub, "laptop", await pair(request, "laptop"), { harnesses: [{ Harness: "cc", Status: "ready" }] });
    const words = "让 Claude Code 接手";
    const service = await decider({}, undefined, { [words]: "by Claude Code" });
    try {
      await useDecider(request, service);
      const session = await begin(page, request);
      await runBy(page, { by: "Claude Code" });
      await expect(page.locator("[data-will-move]")).toContainText("待选设备");
      await box(page).fill(words);
      await send(page);
      await expect(choice(page)).toContainText("带上摘要");
      await expect(choice(page)).toContainText("未绑定目录");
      await expect(page.getByRole("menuitemradio")).toHaveCount(0);
      await capture(page, "choose-host");
      await choice(page).getByRole("button", { name: /取消切换/ }).click();
      await expect(box(page)).toHaveValue(words);
      await expect(page.locator("[data-will-move]")).toHaveCount(0);
      expect((await session()).Harness).toBe("fake");
      const attempts = [];
      page.on("request", (req) => { if (req.url().endsWith("/chat/send")) attempts.push(req.postDataJSON()); });
      await send(page);
      await expect(choice(page)).toContainText("Claude Code");
      await choice(page).getByRole("button", { name: "交给 laptop 并发送" }).click();
      const turn = await remote.turn();
      expect(turn.harness).toBe("cc");
      expect(turn.user_prompt).toContain(words);
      expect(turn.ledger_block).toContain("初始需求");
      remote.report(turn, "assistant.message", { text: "已接手" });
      remote.report(turn, "session.completed", {});
      await expect(page.getByText("已接手", { exact: true })).toBeVisible();
      expect(attempts).toHaveLength(2);
      expect(attempts[1].external_msg_id).toBe(attempts[0].external_msg_id);
      expect(attempts[1].node).toBe("laptop");
      await expect(choice(page)).toHaveCount(0);
    } finally { remote.leave(); service.close(); }
  });

  test(`没有同仓映射，保留原文和附件，可以明确不带项目过去 ${width}`, async ({ page, site, request, hubHome }) => {
    await page.setViewportSize({ width, height: 850 });
    const remote = await connect(site.hub, "laptop", await pair(request, "laptop"));
    try {
      const dir = join(hubHome, "current");
      mkdirSync(dir);
      const session = await begin(page, request, dir);
      await runBy(page, { on: "laptop" });
      await box(page).fill("接着核对");
      await page.locator('input[type=file]').first().setInputFiles({ name: "note.txt", mimeType: "text/plain", buffer: Buffer.from("demo") });
      await expect(page.locator("[data-pending-attachments]")).toContainText("note.txt");
      await send(page);
      await expect(choice(page)).toContainText("对应的仓库目录");
      await expect(choice(page).getByText("留在 local 并发送")).toBeVisible();
      await expect(choice(page).getByText("选 laptop 的目录")).toBeVisible();
      await expect(box(page)).toHaveValue("接着核对");
      await expect(page.locator("[data-pending-attachments]")).toContainText("note.txt");
      expect((await session()).CWD).toBe(dir);
      await capture(page, "missing-checkout");
      if (width === 1440) {
        await choice(page).getByText("选 laptop 的目录").click();
        const path = page.getByLabel("自定义 Workdir 路径");
        await expect(path).toHaveValue("");
        await path.fill("/srv/example");
        await path.press("Enter");
        await expect(page.locator("[data-will-move]")).toContainText("example");
        await send(page);
      } else {
        await choice(page).getByText("不带项目去 laptop 并发送").click();
      }
      const turn = await remote.turn();
      expect(turn.cwd).toBe(width === 1440 ? "/srv/example" : ".");
      expect(turn.attachments).toHaveLength(1);
      remote.report(turn, "session.completed", {});
      await expect.poll(async () => (await session()).CWD).toBe(turn.cwd);
    } finally { remote.leave(); }
  });
}

test.describe("飞书私聊", () => {
  test.use({ sealed: true });
  test("设备是操作对象时续用原会话，明确换机才交接", async ({ page, request, site, hubHome }) => {
    const town = await feishuTown();
    const check = "在 laptop 上看一下磁盘";
    const move = "换到 laptop 接着做";
    const service = await decider({ [check]: ["say", "初始需求"], [move]: ["say", "初始需求"] }, undefined, { [move]: "laptop" });
    const remote = await connect(site.hub, "laptop", await pair(request, "laptop"));
    try {
      const owner = await ownerInFeishu(request, hubHome, town);
      const session = await begin(page, request);
      const before = await session();
      await useDecider(request, service);
      owner.says(check);
      await expect(page.getByText("ack: " + check)).toBeVisible({ timeout: 12000 });
      expect((await session()).ID).toBe(before.ID);
      owner.says(move);
      const turn = await remote.turn();
      expect(turn.user_prompt).toContain(move);
      expect(turn.thread_id).toBe(before.ThreadID);
      remote.report(turn, "assistant.message", { text: "切换完成" });
      remote.report(turn, "session.completed", {});
      await expect.poll(() => town.told).toContain("切换完成");
      expect((await session()).NodeID).not.toBe(before.NodeID);
      await capture(page, "feishu-host");
    } finally { remote.leave(); town.close(); service.close(); }
  });
});
