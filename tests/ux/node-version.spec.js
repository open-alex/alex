import { closeDeviceSheet, inspectDevice, openDevice } from "./node-list.js";
import { test, expect, settledPanel, capture, visit } from "./fixture.js";

// Speaks the device protocol. Without a version it behaves like 3.0.0 did: it
// registers and says nothing about requests it does not know.
async function connect(baseURL, name, token, program = {}) {
  const socket = new WebSocket(baseURL.replace("http", "ws") + "/ws/node", {
    headers: { Authorization: "Bearer " + token, "X-Alex-Node-Name": name },
  });
  const send = (message) => socket.send(JSON.stringify({ jsonrpc: "2.0", ...message }));
  await new Promise((resolve, reject) => {
    socket.onerror = () => reject(new Error(name + " could not connect"));
    socket.onopen = () =>
      send({
        id: "reg",
        method: "node.register",
        params: { protocol_version: 1, node_name: name, labels: {}, harnesses: [], last_node_event_seq: 0, project_dirs: true, ...program },
      });
    socket.onmessage = ({ data }) => {
      const message = JSON.parse(data);
      if (message.id === "reg") resolve();
      else if (message.id && program.version)
        send({ id: message.id, error: { code: -32601, message: "这台设备的版本不支持" } });
    };
  });
  return () => socket.close();
}

for (const width of [390, 1440]) {
  test(width + "px 设备页写明每台的版本，旧程序提示更新，扫描仓库不再白等", async ({ page, request, baseURL }) => {
    await page.setViewportSize({ width, height: 900 });
    const alex = (await (await request.get("/api/v1/status")).json()).version;
    const label = alex.commit === "dev" ? alex.version : `${alex.version} · ${alex.commit.slice(0, 8)}${alex.commit.endsWith("-dirty") ? "（有改动）" : ""}`;
    // The third part counts the commits.
    if (alex.commit !== "dev") expect(alex.patch).toBeGreaterThan(400);
    expect(alex.version).toBe(`${alex.major}.${alex.minor}.${alex.patch}`);
    const tokens = {};
    for (const name of ["studio", "laptop", "builder", "plain", "spare"])
      tokens[name] = (await (await request.post("/api/v1/nodes/pair", { data: { name } })).json()).token;
    const close = [
      await connect(baseURL, "studio", tokens.studio),
      await connect(baseURL, "laptop", tokens.laptop, { version: alex.version, commit: "1".repeat(40), started_at: "2025-03-04T05:06:00Z", booted_at: "2025-03-01T02:03:00Z" }),
      await connect(baseURL, "builder", tokens.builder, { version: "3.0.0", commit: "2".repeat(40) }),
      await connect(baseURL, "plain", tokens.plain, { version: "3.0.0", commit: "dev" }),
    ];
    const open = (name) => visit(page, name);
    const version = (name) => page.locator(`[data-node-version="${name}"]:visible`);
    const started = (name) => page.locator(`[data-node-started="${name}"]:visible`);
    const at = (iso) => page.evaluate((iso) => new Date(iso).toLocaleString("zh-CN", {
      year: new Date(iso).getFullYear() === new Date().getFullYear() ? undefined : "numeric", month: "short", day: "numeric", hour: "2-digit", minute: "2-digit" }), iso);

    await page.goto("/");
    await open("设备");
    await page.getByRole("button", { name: "接入方式" }).click();
    await expect(page.locator("[data-alex-version]")).toContainText(label);
    // Alex itself and its own device say it of the programs that really run here.
    const status = await (await request.get("/api/v1/status")).json();
    const local = (await (await request.get("/api/v1/nodes")).json()).nodes.find((n) => n.Name === "local");
    for (const time of [status.started_at, local.StartedAt]) expect(Math.abs(Date.now() - Date.parse(time))).toBeLessThan(10 * 60_000);
    await expect(page.locator("[data-alex-started]")).toHaveText(alex.commit === "dev"
      ? `这次 ${await at(status.started_at)} 启动。`
      : `这一版 ${await at(status.version_since)} 换上，这次 ${await at(status.started_at)} 启动。`);
    await page.getByRole("button", { name: "接入方式" }).click();
    for (const [name, build, since] of [
      ["local", label, `程序 ${await at(local.StartedAt)} 启动`],
      ["studio", "版本未知，这台设备要更新", "没有上报程序启动时间"],
      ["laptop", `${alex.version} · 11111111，和 Alex 不是同一版`, `程序 ${await at("2025-03-04T05:06:00Z")} 启动`],
      ["builder", "3.0.0 · 22222222，比 Alex 旧，要更新"],
      ["plain", "3.0.0，没有提交号，看不出和 Alex 是不是同一版"],
      ["spare", "版本未知，连上后才知道", null],
    ]) {
      const panel = await inspectDevice(page, name);
      await expect(version(name)).toHaveText(build);
      if (since === null) await expect(started(name)).toHaveCount(0);
      else if (since) await expect(started(name)).toHaveText(since);
      expect(await panel.evaluate((p) => p.scrollWidth - p.clientWidth)).toBeLessThanOrEqual(1);
      if (name === "spare") {
        await version(name).scrollIntoViewIfNeeded();
        await capture(page, "versions");
      }
      await closeDeviceSheet(page);
    }
    expect(await page.locator("main").evaluate((m) => m.scrollWidth - m.clientWidth)).toBeLessThanOrEqual(1);

    await open("仓库");
    await page.getByRole("button", { name: "扫描设备", exact: true }).click();
    const dialog = page.getByRole("dialog");
    await dialog.getByRole("button", { name: "扫描并更新清单" }).click();
    await expect(page.getByText(/清单已更新/)).toBeVisible();
    await page.getByRole("button", { name: "扫描设备", exact: true }).click();
    await expect(dialog.locator("label").filter({ hasText: "studio" })).toContainText("这台设备上的 Alex 版本太旧，更新后再试");
    await settledPanel(dialog);
    await capture(page, "scan");
    await dialog.getByRole("button", { name: "取消" }).click();

    await open("设备");
    await inspectDevice(page, "studio");
    await expect(version("studio")).toContainText("要更新");
    close.push(await connect(baseURL, "studio", tokens.studio, { version: alex.version, commit: alex.commit }));
    await expect(version("studio")).toHaveText(label);
    await closeDeviceSheet(page);
    await openDevice(page, "laptop");
    await expect(page).toHaveURL(/\/nodes\/nod_/);
    await expect(version("laptop")).toContainText("和 Alex 不是同一版");
    await expect(started("laptop")).toHaveText(`程序 ${await at("2025-03-04T05:06:00Z")} 启动`);
    await expect(page.getByText(`电脑 ${await at("2025-03-01T02:03:00Z")} 开机`)).toBeVisible();
    await capture(page, "detail");
    for (const leave of close) leave();
    await expect(started("laptop")).toHaveText(`上次连上时，程序是 ${await at("2025-03-04T05:06:00Z")} 启动的`);
  });
}

test.describe("从自己的域名进来", () => {
  test.use({ entry: "domain" });
  for (const width of [390, 1440]) {
    test(width + "px 设备和 Alex 的版本不能对话时，设备页写明原因和该怎么做，更新后自己变回在线", async ({ page, request, site }) => {
      await page.setViewportSize({ width, height: 900 });
      const tokens = {};
      for (const name of ["studio", "laptop"]) tokens[name] = (await (await request.post("/api/v1/nodes/pair", { data: { name } })).json()).token;
      const row = (name) => page.locator(`[data-node-version="${name}"]:visible`);
      const newer = "这台设备上的 Alex 版本比这里新，连不上。把这里的 Alex 更新到同一版，设备会自己连回来";
      const older = "这台设备上的 Alex 版本太旧，和这里连不上。在那台电脑上更新并重新启动 Alex 就能连上";

      await page.goto("/nodes");
      await inspectDevice(page, "studio");
      await expect(row("studio")).toHaveText("版本未知，连上后才知道");
      await connect(site.hub, "studio", tokens.studio, { protocol_version: 2, version: "9.9.9", commit: "9".repeat(40) });
      await connect(site.hub, "laptop", tokens.laptop, { protocol_version: 0 });
      await expect(row("studio")).toHaveText("9.9.9 · 99999999，" + newer);
      await expect(page.locator("main").getByText("连不上", { exact: true }).locator("visible=true")).not.toHaveCount(0);
      expect(await page.locator("main").evaluate((m) => m.scrollWidth - m.clientWidth)).toBeLessThanOrEqual(1);
      await row("studio").scrollIntoViewIfNeeded();
      await capture(page, "refused");

      await closeDeviceSheet(page);
      const panel = await inspectDevice(page, "laptop");
      await expect(row("laptop")).toHaveText("版本未知，" + older);
      await panel.getByRole("link", { name: "设备详情" }).click();
      await expect(page).toHaveURL(/\/nodes\/nod_/);
      await expect(page.getByText(older)).toBeVisible();
      await capture(page, "refused-detail");
      const leave = await connect(site.hub, "laptop", tokens.laptop, { version: "3.0.1", commit: "dev", started_at: new Date().toISOString() });
      await expect(page.locator('[data-node-started="laptop"]:visible')).toHaveText(/^程序 .+ 启动$/);
      await expect(page.getByText(older)).toHaveCount(0);
      await expect(page.locator("main").getByText("在线", { exact: true }).locator("visible=true")).not.toHaveCount(0);
      const config = await (await request.get("/api/v1/config")).json();
      expect((await request.patch("/api/v1/config", { data: { ...config, language: "en" } })).ok()).toBeTruthy();
      const unknown = "3.0.1, No commit hash, so it can’t be compared with Alex";
      await page.reload();
      await expect(row("laptop")).toHaveText(unknown);
      await page.goto("/nodes");
      await expect(page.locator("html")).toHaveAttribute("lang", "en-GB");
      await inspectDevice(page, "laptop");
      await expect(row("laptop")).toHaveText(unknown);
      await expect(page.locator('[data-node-started="laptop"]:visible')).toHaveText(/^Program running since /);
      leave();
    });
  }
});
