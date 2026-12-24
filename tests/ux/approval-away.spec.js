import { spawn } from "node:child_process";
import { once } from "node:events";
import { mkdtemp, realpath, rm } from "node:fs/promises";
import { connect, createServer } from "node:net";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { test, expect, capture } from "./fixture.js";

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
      const row = page.locator("[data-approval-row]");
      await expect(row).toContainText("git push origin main");
      wire.lid(lid);
      if (lid === "gone") await expect.poll(online).toBe(1);

      await row.getByRole("button", { name: "批准" }).click();
      await expect(row).toHaveCount(0);
      if (lid === "gone") {
        await expect(page.getByRole("status").filter({ hasText: "已记下，设备回来后执行" })).toBeVisible();
        await expect(page.locator("[data-progress-strip]").getByRole("link", { name: /等你/ }).locator("strong")).toHaveText("0");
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
      await expect(page.getByRole("button", { name: "复制回复内容" })).toHaveCount(1);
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
