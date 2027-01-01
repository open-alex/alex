import { spawn } from "node:child_process";
import { once } from "node:events";
import { mkdtemp, realpath, rm } from "node:fs/promises";
import { connect, createServer } from "node:net";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { test, expect, capture, settledPanel } from "./fixture.js";
import { copies, count, openBar } from "./home.js";
import { openItem } from "./items.js";

test.use({ trace: "off" }); // the pairing credential must not end up in a report

// The laptop reaches the Hub through this relay, so the lid can be closed on it.
// "asleep" keeps the sockets open and drops every byte: the Hub's writes still
// succeed. "gone" cuts them and refuses new ones.
async function relay(port) {
  let mode = "open";
  const open = new Set();
  const drop = () => open.forEach((s) => s.destroy());
  const server = createServer((device) => {
    if (mode !== "open") return device.destroy();
    const hub = connect(port, "127.0.0.1");
    for (const [from, to] of [[device, hub], [hub, device]]) {
      open.add(from);
      from.on("data", (b) => mode === "open" && to.write(b));
      from.on("error", () => {});
      from.on("close", () => { open.delete(from); to.destroy(); });
    }
  });
  server.listen(0, "127.0.0.1");
  await once(server, "listening");
  return {
    url: "http://127.0.0.1:" + server.address().port,
    lid(next) {
      if (next !== "asleep") drop();
      mode = next;
    },
    close() { drop(); server.close(); },
  };
}

for (const [width, lid] of [[390, "gone"], [1440, "gone"], [1440, "asleep"]]) {
  test("合上笔记本时点的批准，打开后执行且只执行一次 " + width + " " + lid, async ({ page, request, baseURL }) => {
    await page.setViewportSize({ width, height: 844 });
    const token = await request.post("/api/v1/nodes/pair/tokens", { data: { node_name: "笔记本", node_id: "laptop" } });
    const wire = await relay(new URL(baseURL).port);
    const home = await realpath(await mkdtemp(join(tmpdir(), "alex-laptop-")));
    const laptop = spawn(
      resolve(process.env.UX_BIN || "./bin/alex"),
      ["node", "up", "--hub-url", wire.url, "--node-id", "laptop", "--name", "笔记本", "--harnesses", "fake"],
      {
        cwd: home,
        env: { PATH: process.env.PATH, HOME: home, TMPDIR: tmpdir(), ALEX_HOME: home, ALEX_PAIR_TOKEN: (await token.json()).pairing_token },
        stdio: "ignore",
      },
    );
    const exited = once(laptop, "exit");
    const online = async () => (await (await request.get("/api/v1/status")).json()).nodes_online;
    try {
      await expect.poll(online).toBe(2);
      const sent = await request.post("/api/v1/chat/send", { data: { prompt: "推送发布分支 [FAKE:APPROVAL]", node: "笔记本", harness: "fake" } });
      const { thread_id } = await sent.json();
      const thread = async () => (await request.get("/api/v1/threads/" + thread_id)).json();
      await expect.poll(async () => (await thread()).session.Status).toBe("waiting_approval");
      expect((await thread()).session.NodeID).toBe("laptop");
      await page.goto("/");
      await openBar(page);
      const row = page.locator("[data-approval-row]");
      await expect(row).toContainText("git push origin main");
      wire.lid(lid);
      if (lid === "gone") await expect.poll(online).toBe(1);

      await row.getByRole("button", { name: "批准" }).click();
      await expect(row).toHaveCount(0);
      if (lid === "gone") {
        await expect(page.getByRole("status").filter({ hasText: "已记下，设备回来后执行" })).toBeVisible();
        await expect(count(page, "needs")).toHaveCount(0);
        await capture(page, "saved-overview");
        await page.goto("/c/" + thread_id);
        await expect(page.locator("[data-system-notice]")).toHaveText("已记下，设备回来后执行「git push origin main」。");
        await expect(page.locator("[data-approval-card]")).toHaveCount(0);
        await capture(page, "saved-chat");
      } else {
        await page.goto("/c/" + thread_id);
        await expect(page.getByRole("status").filter({ hasText: "已批准，等设备确认" })).toBeVisible({ timeout: 15000 });
        await capture(page, "on-its-way");
      }
      await expect(page.getByText(/ack: 推送发布分支/)).toHaveCount(0);

      wire.lid("open");
      await expect(page.getByText(/ack: 推送发布分支/)).toBeVisible({ timeout: 15000 });
      await expect.poll(async () => (await thread()).session.Status).toBe("completed");
      await expect(copies(page)).toHaveCount(1);
      await capture(page, "executed");
    } finally {
      laptop.kill("SIGTERM");
      const timer = setTimeout(() => laptop.kill("SIGKILL"), 5000);
      await exited;
      clearTimeout(timer);
      wire.close();
      await rm(home, { recursive: true, force: true });
    }
  });
}

for (const width of [390, 1440])
  test.describe("域名入口 " + width, () => {
    test.use({ entry: "domain", viewport: { width, height: 844 } });

    test(width + "px 首页和事项页的批准、拒绝够大也隔得开，点了写明批准的是哪一步", async ({ page, request }) => {
      const ask = async (prompt) => {
        const res = await request.post("/api/v1/chat/send", { data: { prompt: prompt + " [FAKE:APPROVAL]", harness: "fake" } });
        expect(res.ok()).toBeTruthy();
      };
      for (const [path, verdict] of [["/", "批准"], ["/missions", "拒绝"]]) {
        await ask("推送发布分支");
        if (path === "/") { await page.goto(path); await openBar(page); }
        else await openItem(page, "推送发布分支", { view: "mine", state: "you" });
        const row = page.locator("[data-approval-row]");
        await expect(row).toContainText("git push origin main");
        // 抽屉进入视口时可能还在上移，清单刚变动的按钮也暂时不能按。
        await settledPanel(row, { parentDialog: width === 390 && path === "/" });
        const buttons = ["拒绝", "批准"].map(name => row.getByRole("button", { name, exact: true }));
        await Promise.all(buttons.map(button => expect(button).toBeEnabled()));
        const [no, yes] = await Promise.all(buttons.map(button => button.evaluate(el => {
          const { x, y, width, height } = el.getBoundingClientRect();
          return { x, y, width, height, layoutHeight: el.offsetHeight };
        })));
        const minimum = width === 390 ? 40 : 32;
        expect(Math.min(no.layoutHeight, yes.layoutHeight)).toBeGreaterThanOrEqual(minimum);
        // 视口坐标相减可能给出 39.999939。仅容纳小于 1/1024 CSS 像素的舍入误差。
        expect(Math.min(no.height, yes.height)).toBeGreaterThan(minimum - 1 / 1024);
        expect(no.x - yes.x - yes.width, "批准在左，拒绝在右，隔开").toBeGreaterThanOrEqual(12);
        expect(Math.abs(no.y - yes.y), "排在同一行").toBeLessThanOrEqual(1);
        if (width === 390) expect(Math.abs(no.width - yes.width)).toBeLessThanOrEqual(1);
        await expect(page.locator("main")).not.toContainText("⌘");
        expect(await page.locator("main").evaluate((el) => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(1);
        await capture(page, path === "/" ? "home" : "item");
        await row.getByRole("button", { name: verdict, exact: true }).click();
        await expect(row).toHaveCount(0);
        await expect(page.getByRole("status").filter({ hasText: "已" + verdict + "「" })).toBeVisible();
        await capture(page, path === "/" ? "home-done" : "item-done");
      }
    });
  });
