import { deviceMenu, inspectDevice } from "./node-list.js";
import { spawn } from "node:child_process";
import { once } from "node:events";
import { mkdir, realpath, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { capture, expect, settledPanel, test, visit } from "./fixture.js";

test.use({ entry: "domain", trace: "off" }); // 配对凭据只属于这个临时 Hub

const wide = async (page) => expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(0);

test.describe("从设备页重启节点", () => {
  test.use({ here: false, initialPermission: "bypass" });

  for (const width of [390, 1440]) {
    test(width + "px 真节点进程换一个新的，同一台设备回来，任务接着做，等批准的重新问，停了以后写明到那台设备上运行什么", async ({ page, request, site, hubHome }) => {
      test.setTimeout(90_000);
      const { token, node } = await (await request.post("/api/v1/nodes/pair", { data: { name: "studio" } })).json();
      const home = join(await realpath(hubHome), "studio"), dir = join(home, "nodes", node.ID);
      await mkdir(dir, { recursive: true });
      for (const [name, text] of Object.entries({ token, node_id: node.ID, node_name: "studio", hub_url: site.hub })) await writeFile(join(dir, name), text, { mode: 0o600 });
      // XPC_SERVICE_NAME 不带进去：测试可能本身就在一个服务里跑。
      const device = spawn(resolve(process.env.UX_BIN), ["node", "up", "--node-id", node.ID, "--harnesses", "fake"],
        { cwd: home, env: { PATH: process.env.PATH, HOME: home, ALEX_HOME: home, TMPDIR: tmpdir() } });
      let log = "";
      device.stderr.on("data", (part) => { log += part; });
      const seen = async () => (await (await request.get("/api/v1/nodes")).json()).nodes.find((n) => n.Name === "studio");
      const stop = async () => {
        if (device.exitCode !== null || device.signalCode !== null) return;
        const gone = once(device, "exit");
        device.kill("SIGTERM");
        await gone;
      };
      try {
        await expect.poll(async () => (await seen()).Status, { message: "设备连上" }).toBe("online");
        const thread = async (id) => (await request.get("/api/v1/threads/" + id)).json();
        await page.goto("/c");
        await page.locator("main .composer-editor [role=textbox]:visible").fill("跑完基准测试 [FAKE:CUT]");
        await page.getByRole("button", { name: "发送消息", exact: true }).click();
        await expect(page).toHaveURL(/\/c\/thr_/);
        const bench = new URL(page.url()).pathname.split("/").at(-1);
        const asks = (await (await request.post("/api/v1/chat/send", { data: { prompt: "发一版 [FAKE:APPROVAL]", harness: "fake", permission_mode: "default" } })).json()).thread_id;
        await expect.poll(async () => (await thread(asks)).session.Status).toBe("waiting_approval");
        const pending = async () => (await (await request.get("/api/v1/approvals")).json()).approvals.filter((a) => a.ThreadID === asks && a.Status === "pending").map((a) => a.ID);
        const [first] = await pending();
        const before = (await thread(bench)).session, old = await seen();

        await page.setViewportSize({ width, height: 860 });
        await page.goto("/nodes");
        await inspectDevice(page, "studio");
        await expect(page.locator('[data-node-service="studio"]:visible')).toContainText("关掉终端就会断开");
        await wide(page);
        await capture(page, "terminal-" + width);
        await page.getByRole("button", { name: "把 studio 装成后台服务" }).click();
        const install = page.getByRole("dialog", { name: "后台运行和远程升级" });
        await expect(install).toContainText("alex node install --node-id '" + node.ID + "' --allow-update");
        await install.getByRole("checkbox", { name: "允许从总台远程升级" }).uncheck();
        await expect(install).not.toContainText("--allow-update");
        await settledPanel(install);
        await capture(page, "install-" + width);
        await install.getByRole("button", { name: "关闭", exact: true }).last().click();

        await deviceMenu(page, "studio", "重启服务");
        const dialog = page.getByRole("dialog", { name: "重启服务" });
        await expect(dialog.getByRole("button", { name: "确认重启" }), "忙着，不给直接重启").toHaveCount(0);
        await dialog.getByRole("button", { name: "现在重启（打断后自动接着做）" }).click();
        const confirm = page.getByRole("alertdialog");
        await expect(confirm).toContainText("有 2 件在跑");
        await expect(confirm.locator('[data-cut-turn="goes-on"]')).toHaveCount(2);
        await expect(confirm).toContainText("不会当成同意");
        await settledPanel(confirm);
        await capture(page, "confirm-" + width);
        await confirm.getByRole("button", { name: "打断并重启" }).click();
        await expect(dialog).toHaveCount(0);
        const row = page.locator('[data-node-upgrade="studio"]:visible');
        await expect(row).toContainText("服务已重启", { timeout: 30_000 });
        await wide(page);
        await capture(page, "restarted-" + width);

        const now = await seen();
        expect(now.ID, "还是同一台").toBe(old.ID);
        expect(Date.parse(now.StartedAt), "程序是新起的").toBeGreaterThan(Date.parse(old.StartedAt));
        expect(device.exitCode, "进程号不变，守着它的服务不会以为它退了").toBe(null);
        await expect.poll(async () => (await thread(bench)).session.Status, { timeout: 20_000 }).toBe("completed");
        const after = (await thread(bench)).session;
        expect([after.ID, after.CLISessionRef]).toEqual([before.ID, before.CLISessionRef]);
        await expect.poll(async () => (await pending()).length, { message: "重新问一次" }).toBe(1);
        expect((await pending())[0], "是新的一次，旧的没有变成同意").not.toBe(first);
        expect((await thread(asks)).session.Status).toBe("waiting_approval");

        await stop();
        await expect.poll(async () => (await seen()).Status).toBe("offline");
        await deviceMenu(page, "studio", "重启服务");
        await expect(dialog).toContainText("设备离线，总台够不着它");
        await expect(dialog).toContainText("alex node install --node-id '" + node.ID + "'");
        await expect(dialog.getByRole("button", { name: /确认重启|现在重启/ })).toHaveCount(0);
        await settledPanel(dialog);
        expect(await dialog.evaluate((el) => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(1);
        await capture(page, "offline-" + width);
      } finally {
        await stop();
        await test.info().attach("device.log", { body: log, contentType: "text/plain" });
      }
    });
  }
});

test("旧节点不认重启，写明要先升级，指令不发过去；随总台一起跑的没有这个按钮", async ({ page, request, site }) => {
  const device = await (await request.post("/api/v1/nodes/pair", { data: { name: "studio" } })).json();
  const conn = new WebSocket(site.hub.replace(/^http/, "ws") + "/ws/node", {
    headers: { Authorization: "Bearer " + device.token, "X-Alex-Node-ID": device.node.ID, "X-Alex-Node-Name": "studio" },
  });
  const got = [];
  try {
    await new Promise((resolve, reject) => {
      conn.onerror = () => reject(new Error("test node did not connect"));
      conn.onopen = () => conn.send(JSON.stringify({ jsonrpc: "2.0", id: "register", method: "node.register", params: { protocol_version: 1, node_name: "studio", labels: {}, harnesses: [], last_node_event_seq: 0, version: "3.0.3" } }));
      conn.onmessage = ({ data }) => { const msg = JSON.parse(data); got.push(msg.method); if (msg.id === "register") resolve(); };
    });
    await page.goto("/");
    await visit(page, "设备");
    await inspectDevice(page, "local");
    await expect(page.locator('[data-node-version="local"]:visible')).toBeVisible();
    await page.getByRole("button", { name: "local，更多操作" }).click();
    await expect(page.getByRole("menuitem", { name: "名称和别名" })).toBeVisible();
    await expect(page.getByRole("menuitem", { name: "重启服务" })).toHaveCount(0);
    await page.keyboard.press("Escape");
    await inspectDevice(page, "studio");
    await deviceMenu(page, "studio", "重启服务");
    const dialog = page.getByRole("dialog", { name: "重启服务" });
    await expect(dialog).toContainText("要先升级它");
    await expect(dialog.getByRole("button", { name: "确认重启" })).toHaveCount(0);
    expect((await request.post(`/api/v1/nodes/${device.node.ID}/restart`, { data: { action: "restart" } })).status()).toBe(409);
    expect(got).not.toContain("hub.restart_program");
    await capture(page, "old");
  } finally {
    conn.close();
  }
});

test("配对默认给装成后台服务的命令，远程升级看得见、能取消，前台运行是次选", async ({ page }) => {
  // 截图里不留真的一次性凭据。
  await page.route("**/nodes/pair/tokens", async (route) => {
    const reply = await route.fetch(), body = await reply.json();
    await route.fulfill({ response: reply, json: { ...body, pairing_token: "alex_pair_example" } });
  });
  for (const width of [390, 1440]) {
    await page.setViewportSize({ width, height: 860 });
    await page.goto("/nodes");
    await page.getByRole("button", { name: "配对设备" }).click();
    await page.getByLabel("设备名称").fill("Studio " + width);
    await page.getByRole("button", { name: "生成配对命令" }).click();
    const dialog = page.getByRole("dialog");
    await expect(dialog).toContainText("alex node install");
    await expect(dialog, "令牌不在参数里").not.toContainText("--pair-token");
    await expect(dialog).toContainText("--allow-update");
    await expect(dialog).toContainText("让总台决定那台设备上跑什么程序");
    await settledPanel(dialog);
    expect(await dialog.evaluate((el) => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(1);
    await capture(page, "pair-" + width);
    await dialog.getByRole("checkbox", { name: "允许从总台远程升级" }).uncheck();
    await expect(dialog).not.toContainText("--allow-update");
    await dialog.getByRole("button", { name: "只想在终端里临时跑一下？" }).click();
    await expect(dialog).toContainText("alex node up");
    await expect(dialog).toContainText("关掉终端就断开");
    await dialog.getByRole("button", { name: "改为装成后台服务（推荐）" }).click();
    await expect(dialog).toContainText("alex node install");
  }
});
