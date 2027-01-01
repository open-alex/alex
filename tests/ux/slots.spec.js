import { deviceMenu, inspectDevice } from "./node-list.js";
import { test, expect, capture, visit } from "./fixture.js";
import { writeFile } from "node:fs/promises";
import { join } from "node:path";
import { count, tally } from "./home.js";
import { connect, pair } from "./device.js";
import { inGroup, view } from "./items.js";

async function capacity(page, name) {
  await deviceMenu(page, name, "并发上限");
  const dialog = page.getByRole("dialog", { name: "并发上限" });
  const save = async () => {
    await dialog.getByRole("button", { name: "保存", exact: true }).click();
    await expect(dialog).toHaveCount(0);
  };
  return {
    dialog, save, how: (name) => dialog.getByRole("radio", { name, exact: true }), limit: dialog.getByRole("combobox", { name: "同时最多做几件" }),
    close: () => dialog.getByRole("button", { name: "取消", exact: true }).click(),
    async pick(turns) { await this.limit.click(); await page.getByRole("option", { name: String(turns), exact: true }).click(); },
  };
}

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
      await inspectDevice(page, "local");
      const facts = page.locator(".k-facts");
      await expect(facts).toContainText("4 / 4");
      const set = await capacity(page, "local");
      await expect(set.limit).toHaveText("4");
      await expect(set.dialog.getByText("其中 1 个位置留给你刚说的话")).toBeVisible();
      await set.pick(5);
      await set.save();
      await expect(facts).toContainText("5 / 5");
      expect(await page.locator("main").evaluate((m) => m.scrollWidth - m.clientWidth)).toBeLessThanOrEqual(1);
      await capture(page, "raised-" + entry);
      await page.reload();
      const again = await capacity(page, "local");
      await expect(again.limit).toHaveText("5");
      await again.close();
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
        await inspectDevice(page, "laptop");
        let set = await capacity(page, "laptop");
        const tile = page.locator("[data-slot-capacity]");
        await expect(set.how("自动")).toBeChecked();
        await expect(tile.getByText("3 件", { exact: true })).toBeVisible();
        await expect(tile.getByText("8 核 CPU · 12 GiB 内存")).toBeVisible();
        await expect(tile.getByText("已计入容器限制")).toBeVisible();
        await expect(tile.getByText(/每 2 核、每 4 GiB/)).toBeVisible();
        await expect(tile.getByText("其中 1 个位置留给你刚说的话")).toBeVisible();
        await capture(page, "capacity-auto-" + width);
        await set.how("手动").click();
        await set.pick(1);
        await expect(set.limit).toHaveText("1");
        await expect(tile.getByText("其中 1 个位置留给你刚说的话")).toHaveCount(0);
        await set.save();
        device.leave();
        await site.restart();
        device = await start(4, 24);
        await page.reload();
        set = await capacity(page, "laptop");
        await expect(set.how("手动")).toBeChecked();
        await expect(set.limit).toHaveText("1");
        await expect(tile.getByText("2 件", { exact: true })).toBeVisible();
        await set.close();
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
        set = await capacity(page, "laptop");
        await set.how("自动").click();
        await set.save();
        expect((await device.turn()).session_id).toBe(second.session_id);
        await expect(page.locator(".k-facts")).toContainText("2 / 2");
        await page.reload();
        set = await capacity(page, "laptop");
        await expect(set.how("自动")).toBeChecked();
        await expect(tile.getByText("2 件", { exact: true })).toBeVisible();
        await set.close();
        expect(await view()).toMatchObject({ SlotSource: "hardware", SlotCap: 2, AutoSlotCap: 2 });
        expect(await page.locator("main").evaluate((m) => m.scrollWidth - m.clientWidth)).toBeLessThanOrEqual(1);
      } finally {
        device.leave();
      }
    });
});
