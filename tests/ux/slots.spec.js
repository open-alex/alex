import { openDevice } from "./node-list.js";
import { test, expect, capture, visit } from "./fixture.js";
import { writeFile } from "node:fs/promises";
import { join } from "node:path";
import { count, tally } from "./home.js";
import { connect, pair } from "./device.js";
import { inGroup, view } from "./items.js";

// How much a device does at once: what waits says so, and the owner can change it.
// The stand-in works until the file "go" exists, and ends with the case that wrote it.
const claude = `#!${process.execPath}
if (process.argv.includes("--version")) process.exit(0);
const fs = require("node:fs");
const line = (v) => console.log(JSON.stringify(v));
line({ type: "system", subtype: "init", session_id: "native" });
(function finish() {
  if (!fs.existsSync(__filename)) return;
  if (!fs.existsSync(process.env.HOME + "/go")) return setTimeout(finish, 30);
  line({ type: "assistant", message: { content: [{ type: "text", text: "办好了" }] } });
  line({ type: "result", is_error: false, result: "办好了", usage: { input_tokens: 1, output_tokens: 1 } });
})();
`;
test.use({ claude });

for (const [entry, width] of [["local", 390], ["local", 1440], ["domain", 1440]])
  test.describe(entry === "domain" ? "域名入口" : "本机入口", () => {
    test.use({ entry });
    test(width + "px 四件在做时第五件写明排队，把设备的数字调大后马上开始", async ({ page, request, hubHome }) => {
      await page.setViewportSize({ width, height: 900 });
      // Pin the original queue test. Automatic capacity varies across machines.
      const local = (await (await request.get("/api/v1/nodes")).json()).nodes.find((n) => n.Name === "local");
      expect(local.SlotSource).toBe("hardware");
      expect(local.Resources.cpu_millis).toBeGreaterThan(0);
      expect(local.Resources.memory_bytes).toBeGreaterThan(0);
      expect((await request.patch("/api/v1/nodes/" + local.ID, { data: { turns: 4 } })).ok()).toBeTruthy();
      for (const what of ["一", "二", "三", "四", "五"]) {
        const sent = await request.post("/api/v1/chat/send", { data: { prompt: "整理资料" + what, harness: "cc" } });
        expect((await sent.json()).queued ?? false).toBe(what === "五");
      }
      const doing = inGroup(page, "doing");
      await page.goto("/");
      await expect(count(page, "doing")).toHaveText(tally("在做", 5));
      await page.goto("/progress?show=doing");
      await expect(doing).toHaveCount(5);
      // 最新交代的在最上面。
      await expect(doing.first()).toContainText("整理资料五");
      await expect(doing.first()).toContainText("排队中，第 1 个");
      await expect(doing.filter({ hasText: "排队中" })).toHaveCount(1);
      await capture(page, "waits-" + entry);

      await visit(page, "设备");
      await openDevice(page, "local");
      const limit = page.getByRole("combobox", { name: "同时最多做几件" });
      await expect(limit).toHaveText("4");
      await expect(page.getByText("4/4", { exact: true })).toBeVisible();
      await expect(page.getByText("其中 1 个位置留给你刚说的话")).toBeVisible();
      await limit.click();
      await page.getByRole("option", { name: "5", exact: true }).click();
      await expect(page.getByText("5/5", { exact: true })).toBeVisible();
      expect(await page.locator("main").evaluate((m) => m.scrollWidth - m.clientWidth)).toBeLessThanOrEqual(1);
      await capture(page, "raised-" + entry);
      await page.reload();
      await expect(limit).toHaveText("5");
      await visit(page, "事项");
      await view(page, "进行中");
      await expect(doing).toHaveCount(5);
      await expect(doing.filter({ hasText: "排队中" })).toHaveCount(0);
      await writeFile(join(hubHome, "go"), "");
      await expect(doing).toHaveCount(0);
    });
  });

test.describe("按设备计算并发", () => {
  test.use({ entry: "domain", here: false });
  for (const width of [390, 1440])
    test(width + "px 设备上报、手动覆盖、重启再恢复自动，等待中的工作按新上限启动", async ({ site, request, page }) => {
      await page.setViewportSize({ width, height: 900 });
      const name = "laptop";
      const token = await pair(request, name);
      const start = (cpu, memory) => connect(site.hub, name, token, {
        resources: { cpu_millis: cpu * 1000, memory_bytes: memory * 2 ** 30, memory_limited: true },
      });
      let device = await start(8, 12);
      const view = async () => (await (await request.get("/api/v1/nodes")).json()).nodes.find((n) => n.Name === name);
      try {
        await page.goto("/");
        await visit(page, "设备");
        await openDevice(page, "laptop");
        const tile = page.locator("[data-slot-capacity]");
        const limit = tile.getByRole("combobox", { name: "同时最多做几件" });
        await expect(limit).toHaveText("自动 · 3");
        await tile.locator("summary").click();
        await expect(tile.getByText("8 核 CPU · 12 GiB 内存")).toBeVisible();
        await expect(tile.getByText("已计入容器限制")).toBeVisible();
        await expect(tile.getByText(/每 2 核、每 4 GiB/)).toBeVisible();
        await expect(tile.getByText("其中 1 个位置留给你刚说的话")).toBeVisible();
        await capture(page, "capacity-auto-" + width);
        await limit.click();
        await page.getByRole("option", { name: "1", exact: true }).click();
        await expect(limit).toHaveText("1");
        await expect(tile.getByText("手动上限")).toBeVisible();
        await expect(tile.getByText("其中 1 个位置留给你刚说的话")).toHaveCount(0);
        device.leave();
        await site.restart();
        device = await start(4, 24);
        await page.reload();
        await expect(limit).toHaveText("1");
        await expect(tile.getByText("自动建议 2 件")).toBeVisible();
        const send = async (prompt) => {
          const response = await request.post("/api/v1/chat/send", { data: { node: name, harness: "fake", prompt } });
          expect(response.ok(), await response.text()).toBeTruthy();
          return response.json();
        };
        const first = await send("核对第一份");
        expect((await device.turn()).session_id).toBe(first.session_id);
        const second = await send("核对第二份");
        expect(second.queued).toBeTruthy();
        expect(await view()).toMatchObject({ SlotSource: "manual", SlotCap: 1, AutoSlotCap: 2, ActiveSlots: 1 });
        await limit.click();
        await page.getByRole("option", { name: "自动 · 2", exact: true }).click();
        expect((await device.turn()).session_id).toBe(second.session_id);
        await expect(limit).toHaveText("自动 · 2");
        await page.reload();
        await expect(limit).toHaveText("自动 · 2");
        expect(await view()).toMatchObject({ SlotSource: "hardware", SlotCap: 2, AutoSlotCap: 2 });
        expect(await page.locator("main").evaluate((m) => m.scrollWidth - m.clientWidth)).toBeLessThanOrEqual(1);
      } finally {
        device.leave();
      }
    });
});
