import { closeDeviceSheet, inspectDevice } from "./node-list.js";
import { execFileSync, spawn } from "node:child_process";
import { createHash } from "node:crypto";
import { once } from "node:events";
import { mkdir, readFile, realpath, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { capture, expect, settledPanel, test, visit } from "./fixture.js";

test.use({ entry: "domain", trace: "off" }); // pairing credentials are only for this temporary Hub
const platform = (process.platform === "darwin" ? "darwin" : "linux") + "/" + (process.arch === "arm64" ? "arm64" : "amd64");
const [os, arch] = platform.split("/");
const sha = (bytes) => createHash("sha256").update(bytes).digest("hex");
const old = {version: "3.0.3", commit: "a".repeat(40), update_platform: platform, labels: { os, arch }};

async function attach(site, device, program, onPart) {
  const conn = new WebSocket(site.hub.replace(/^http/, "ws") + "/ws/node", {
    headers: { Authorization: "Bearer " + device.token, "X-Alex-Node-ID": device.node.ID, "X-Alex-Node-Name": device.node.Name },
  });
  const send = (msg) => conn.send(JSON.stringify({jsonrpc: "2.0", ...msg}));
  await new Promise((resolve, reject) => {
    conn.onerror = () => reject(new Error("test node did not connect"));
    conn.onopen = () => send({ id: "register", method: "node.register", params: {
      protocol_version: 1, node_name: device.node.Name, labels: {}, harnesses: [], last_node_event_seq: 0, ...program,
    }});
    conn.onmessage = async ({data}) => {
      const msg = JSON.parse(data);
      if (msg.id === "register") return msg.error ? reject(new Error("registration refused")) : resolve();
      if (msg.method === "hub.update_program") {
        const refused = await onPart(msg.params);
        if (conn.readyState === WebSocket.OPEN) send({id:msg.id,...(refused?.code ? {error:refused} : {result:{ok:true}})});
      }
    };
  });
  return () => conn.close();
}

for (const width of [390,1440]) {
  test(width + "px 旧设备从清单下载可信程序，详情仅在新版重新连接后报成功", async ({ page, request, site }) => {
    test.setTimeout(65_000);
    await page.setViewportSize({width,height:860});
    const name="studio";
    const alex = (await (await request.get("/api/v1/status")).json()).version;
    const device=await (await request.post("/api/v1/nodes/pair", {data:{name}})).json();
    const path = "/api/v1/nodes/"+device.node.ID+"/upgrade";
    let seen=0, frames=0, received="", digest=createHash("sha256");
    const errors = [];
    const accept = (frame) => {
      if (frame.cancel) errors.push("unexpected cancellation");
      if (frame.target?.commit !== alex.commit || frame.offset !== seen || frame.from_commit !== old.commit) errors.push("wrong transfer");
      if (frame.block) {
        const bytes=Buffer.from(frame.block,"base64");
        seen+=bytes.length;
        frames++;
        digest.update(bytes);
      } else {
        received=digest.digest("hex");
      }
    };
    const close=[];
    try {
      close.push(await attach(site,device,{},()=>errors.push("sent to old client")));
      await page.goto("/");
      await visit(page,"设备");
      await inspectDevice(page, name);
      const action=page.getByRole("button",{name:"升级 studio 上的 Alex"});
      const dialog=page.getByRole("dialog", { name: "升级设备上的 Alex" });
      await action.click();
      await expect(dialog.getByText(/设备没有报告平台/)).toBeVisible();
      await expect(dialog.getByRole("button", { name: "确认升级并重启" })).toHaveCount(0);
      if (!/^[0-9a-f]{40}$/.test(alex.commit)) {
        await expect(dialog.getByText(/make build-releases/)).toBeVisible();
        return;
      }
      const line=dialog.locator("[data-one-line]");
      await expect(line,"升不了的设备给一行命令").toContainText("ALEX_UPDATE_NODE='"+device.node.ID+"'");
      await expect(line).toContainText("/api/v1/nodes/pair/install.sh");
      await dialog.getByText("手动更新", { exact: true }).click();
      const [download]=await Promise.all([page.waitForEvent("download"),dialog.getByRole("button",{name:/下载/}).first().click()]);
      expect(download.suggestedFilename()).toBe("alex-"+os+"-"+arch);
      const bytes=await readFile(await download.path());
      const expected=sha(await readFile(process.env.UX_BIN));
      expect(sha(bytes)).toBe(expected);
      await expect(dialog.getByText(/不用重新配对/)).toBeVisible();
      await expect(dialog).toContainText(expected);
      expect(await dialog.evaluate(d=>d.scrollWidth-d.clientWidth)).toBeLessThanOrEqual(1);
      await capture(page,"legacy-"+width);
      expect((await request.post(path,{data:{ action:"install",sha256:expected,from:"" }})).status()).toBe(409);
      await dialog.getByRole("button",{name:"关闭",exact:true}).last().click();
      await expect(dialog).toHaveCount(0);
      close.push(await attach(site,device,{...old,active_session_ids:["busy"]},accept));
      await page.getByRole("link", { name: "设备详情" }).click();
      await expect(page).toHaveURL(/\/nodes\/nod_/);
      await expect(action).toHaveText("升级");
      await action.click();
      await expect(dialog.getByText(/等它空闲后再升级/)).toBeVisible();
      await expect(dialog.getByRole("button", { name: "确认升级并重启" })).toHaveCount(0);
      expect((await request.post(path,{data:{ action:"install",sha256:expected,from:old.commit }})).status()).toBe(409);
      close.push(await attach(site,device,old,accept));
      await dialog.getByRole("button",{name:"重新核对"}).click();
      await expect(dialog.getByRole("button",{name:"确认升级并重启"})).toBeEnabled();
      expect((await request.post(path,{data:{action:"install",sha256:"0".repeat(64),from:old.commit}})).status()).toBe(409);
      expect(frames).toBe(0);
      await capture(page,"upgrade-"+width);
      await dialog.getByRole("button",{name:"确认升级并重启"}).click();
      await expect(dialog,"往下的进度写在设备那里，不占着窗口").toHaveCount(0);
      const row=page.locator('[data-node-upgrade="studio"]:visible');
      await expect(row).toContainText("正在等设备重启后重新连上",{timeout:30_000});
      expect(received).toBe(expected);
      expect(seen).toBe(bytes.length);
      expect(frames).toBeGreaterThan(1);
      expect(errors).toEqual([]);
      close.push(await attach(site,device,{...old,version:alex.version},accept));
      await expect(row,"版本号对、提交号不对，不算升级好了").toContainText("报的不是新版");
      close.push(await attach(site,device,{...old,version:alex.version,commit:alex.commit},accept));
      await expect(row).toContainText("已升级到 "+alex.version);
      await capture(page,"verified-"+width);
      await page.reload();
      await expect(page.locator('[data-node-version="studio"]:visible')).toContainText(alex.commit.slice(0,8));
      await expect(action).toHaveCount(0);
      expect((await request.post(path,{data:{ action:"install",sha256:expected,from:old.commit }})).status()).toBe(409);
    } finally {
      for (const end of close) end();
    }
  });
}

for (const width of [390, 1440]) {
  test(width + "px 选中设备就能看到升级走到哪一步，刷新后仍在，换程序前能取消再来，失败和没连回来都说清", async ({ page, request, site }) => {
    test.setTimeout(60_000);
    await page.setViewportSize({ width, height: 860 });
    const alex = (await (await request.get("/api/v1/status")).json()).version;
    if (!/^[0-9a-f]{40}$/.test(alex.commit)) return; // 开发版没有可传的程序，上面那条查它怎么说
    const device = await (await request.post("/api/v1/nodes/pair", { data: { name: "studio" } })).json();
    const got = [], close = [];
    let answer = () => {}; // 设备怎么答一帧，可以拖着不答
    const later = () => { let open; const until = new Promise((r) => { open = r; }); return { until, open }; };
    const onPart = (frame) => {
      const kind = frame.cancel ? "cancel" : frame.block ? "block" : "commit";
      got.push(kind);
      return kind === "cancel" ? undefined : answer(kind, frame);
    };
    const row = page.locator('[data-node-upgrade="studio"]:visible');
    const action = page.getByRole("button", { name: "升级 studio 上的 Alex" });
    const cancel = page.getByRole("button", { name: "取消 studio 的升级" });
    const start = async () => {
      await action.click();
      const dialog = page.getByRole("dialog", { name: "升级设备上的 Alex" });
      await dialog.getByRole("button", { name: "确认升级并重启" }).click();
      await expect(dialog).toHaveCount(0);
    };
    const step = (name) => expect(row.locator('[aria-current="step"]')).toHaveText(name);
    const fits = async () => expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(0);
    try {
      close.push(await attach(site, device, old, onPart));
      await page.goto("/");
      await visit(page, "设备");
      await inspectDevice(page, "studio");

      // 传到一半：看得到第几步、传了多少、用了多久，刷新后接着看。
      const block = later();
      answer = (kind, frame) => (frame.offset >= 1 << 20 ? block.until : undefined); // 传满 1 MB 再扣住
      await start();
      await expect(row).toContainText("正在下载");
      await step("下载");
      await expect(row).toContainText("1.0 MB /");
      const time = row.locator("[data-upgrade-time]");
      const before = await time.textContent();
      await expect(time, "时间在走").not.toHaveText(before);
      await capture(page, "download-" + width);
      await page.reload();
      await inspectDevice(page, "studio");
      await expect(row).toContainText("正在下载");
      await expect(action, "升级途中不再给一个入口").toHaveCount(0);
      await fits();

      // 取消：设备没有收到换程序的那一帧，版本不变，马上能再点。
      await cancel.click();
      await expect(row).toContainText("已取消升级，设备仍是原来的版本");
      await expect(cancel).toHaveCount(0);
      expect(got).toContain("cancel");
      expect(got).not.toContain("commit");
      await expect(page.locator('[data-node-version="studio"]:visible')).toContainText(old.version);
      await capture(page, "cancelled-" + width);
      block.open();

      // 设备自己不收：写它给的原因。
      answer = () => ({ code: -32003, message: "device rejected the update: no space left on device" });
      await start();
      await expect(row).toHaveAttribute("data-state", "failed");
      await expect(row).toContainText("设备的磁盘满了");
      await capture(page, "failed-" + width);

      // 开始换程序以后没有取消，并说明为什么。
      const commit = later();
      answer = (kind) => (kind === "commit" ? commit.until : undefined);
      await start();
      await expect(row).toContainText("正在校验并安装", { timeout: 20_000 });
      await step("校验并安装");
      await expect(cancel).toHaveCount(0);
      await expect(row).toContainText("已经开始换程序，不能再取消");
      expect((await request.post("/api/v1/nodes/" + device.node.ID + "/upgrade", { data: { action: "cancel" } })).status()).toBe(409);
      await capture(page, "install-" + width);
      commit.open();
      await expect(row).toContainText("正在等设备重启后重新连上");
      await step("重启");
      await capture(page, "restart-" + width);

      // 一分钟没连回来的判断在 Hub，由 Go 用例核对。这里只看页面怎么说，不真等一分钟。
      await page.route("**/api/v1/nodes", async (route) => {
        const reply = await route.fetch(), body = await reply.json();
        for (const n of body.nodes) if (n.Upgrade) Object.assign(n.Upgrade, { state: "timeout", step: "reconnect", elapsed_ms: 75_000 });
        await route.fulfill({ response: reply, json: body });
      });
      await expect(row).toContainText("一分钟内没等到设备重新连上");
      await expect(row).toContainText("用时 1 分 15 秒");
      await expect(row.locator("[data-passed]"), "没连回来就不知道重启了没有，不打勾").toHaveText(["下载", "校验并安装"]);
      await expect(row).toContainText("alex.previous");
      await expect(action).toBeVisible();
      await fits();
      await capture(page, "timeout-" + width);
      await page.unroute("**/api/v1/nodes");

      close.push(await attach(site, device, { ...old, version: alex.version, commit: alex.commit }, onPart));
      await expect(row, "晚到的也自动核对").toContainText("已升级到 " + alex.version);
      await expect(action).toHaveCount(0);
      await capture(page, "done-" + width);
    } finally {
      for (const end of close) end();
    }
  });
}

const names = { "darwin/arm64": "macOS · Apple Silicon", "darwin/amd64": "macOS · Intel", "linux/amd64": "Linux · x86_64", "linux/arm64": "Linux · ARM64" };

test("没报平台的旧设备按自己的标签只列同平台的安装包，总台缺哪个就写哪个，并说明为什么没有一键升级", async ({ page, request, site }) => {
  test.setTimeout(60_000);
  const alex = (await (await request.get("/api/v1/status")).json()).version;
  const release = /^[0-9a-f]{40}$/.test(alex.commit);
  const other = platform === "linux/amd64" ? "darwin/arm64" : "linux/amd64";
  const labelled = (key) => ({ labels: { os: key.split("/")[0], arch: key.split("/")[1] } });
  const close = [];
  const open = async (name) => {
    await page.goto("/");
    await visit(page, "设备");
    await inspectDevice(page, name);
    await page.getByRole("button", { name: `升级 ${name} 上的 Alex` }).click();
    return page.getByRole("dialog");
  };
  try {
    // 一台旧设备什么都没报，只有注册时带的系统和芯片。总台手上的程序是另一个平台的，不能递给它。
    const devbox = await (await request.post("/api/v1/nodes/pair", { data: { name: "devbox" } })).json();
    close.push(await attach(site, devbox, labelled(other), () => {}));
    let dialog = await open("devbox");
    await expect(dialog.getByText(`按它自己的标签是 ${names[other]}`)).toBeVisible();
    await expect(dialog.getByText(`总台还没有 ${names[other]} 的安装包。`)).toBeVisible();
    await expect(dialog.getByRole("button", { name: /^下载/ }), "不把总台自己平台的程序递给别的平台").toHaveCount(0);
    await expect(dialog.getByRole("button", { name: "确认升级并重启" })).toHaveCount(0);
    await expect(dialog.locator('[data-remote="old"]')).toContainText("--allow-update");
    await expect(dialog.getByText(/make build-releases/)).toBeVisible();
    await capture(page, "old-other-platform");
    await dialog.getByRole("button", { name: "关闭", exact: true }).last().click();

    // 标签指的就是总台手上有的那个平台：只列它。
    const same = await (await request.post("/api/v1/nodes/pair", { data: { name: "samebox" } })).json();
    close.push(await attach(site, same, labelled(platform), () => {}));
    dialog = await open("samebox");
    await expect(dialog.getByText(`按它自己的标签是 ${names[platform]}`)).toBeVisible();
    await expect(dialog.locator("[data-one-line]"), "页面升不了的旧设备先给一行命令").toContainText(`ALEX_UPDATE_NODE='${same.node.ID}'`);
    await capture(page, "one-line");
    if (release) {
      await dialog.getByText("手动更新", { exact: true }).click();
      const downloads = dialog.getByRole("button", { name: /^下载/ });
      await expect(downloads).toHaveCount(1);
      await expect(downloads).toContainText(names[platform]);
    }
    await dialog.getByRole("button", { name: "关闭", exact: true }).last().click();

    // 报了平台、没开远程升级的：手动换，并说明开了以后这里就有一键升级。
    const closed = await (await request.post("/api/v1/nodes/pair", { data: { name: "closedbox" } })).json();
    close.push(await attach(site, closed, { ...old, update_platform: undefined, program_platform: platform }, () => {}));
    dialog = await open("closedbox");
    await expect(dialog.locator('[data-remote="off"]')).toContainText("--allow-update");
    await expect(dialog.locator('[data-remote="old"]')).toHaveCount(0);
    await expect(dialog.getByRole("button", { name: "确认升级并重启" })).toHaveCount(0);
    await capture(page, "off");
  } finally {
    for (const end of close) end();
  }
});

/** 上一版的设备程序：同一份程序，里面写的版本和提交号换成旧的。 */
async function earlier(alex, to) {
  const was = "3.0." + String(alex.version.split(".")[2] - 1).padStart(alex.version.split(".")[2].length, "0");
  let bytes = (await readFile(process.env.UX_BIN)).toString("latin1");
  for (const [now, then] of [[alex.commit, old.commit], [alex.version, was]]) {
    expect(then.length, "长度不变才能就地换").toBe(now.length);
    bytes = bytes.replaceAll(now, then);
  }
  await writeFile(to, Buffer.from(bytes, "latin1"), { mode: 0o700 });
  if (process.platform === "darwin") execFileSync("codesign", ["--force", "--sign", "-", to], { stdio: "ignore" });
}

test.describe("设备忙时升级", () => {
  test.use({ here: false, initialPermission: "bypass" });

  test("确认打断后换版重启，同一条对话自己接着做完，等批准的重新问本人", async ({ page, request, site, hubHome }) => {
    test.setTimeout(120_000);
    const alex = (await (await request.get("/api/v1/status")).json()).version;
    if (!/^[0-9a-f]{40}$/.test(alex.commit)) return; // 有未提交改动的构建不用于升级
    const { token, node } = await (await request.post("/api/v1/nodes/pair", { data: { name: "studio" } })).json();
    const home = join(await realpath(hubHome), "studio"), dir = join(home, "nodes", node.ID), exe = join(home, "alex");
    await mkdir(dir, { recursive: true });
    for (const [name, text] of Object.entries({ token, node_id: node.ID, node_name: "studio", hub_url: site.hub })) await writeFile(join(dir, name), text, { mode: 0o600 });
    await earlier(alex, exe);
    const device = spawn(exe, ["node", "up", "--node-id", node.ID, "--name", "studio", "--harnesses", "fake", "--allow-update"],
      { cwd: home, env: { PATH: process.env.PATH, HOME: home, ALEX_HOME: home, TMPDIR: tmpdir() } });
    let log = "";
    device.stderr.on("data", (part) => { log += part; });
    try {
      await expect.poll(async () => (await (await request.get("/api/v1/status")).json()).nodes_online, { message: "旧版设备连上" }).toBe(1);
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
      const before = (await thread(bench)).session;

      await visit(page, "设备");
      await inspectDevice(page, "studio");
      await page.getByRole("button", { name: "升级 studio 上的 Alex" }).click();
      const dialog = page.getByRole("dialog", { name: "升级设备上的 Alex" });
      await expect(dialog.getByRole("button", { name: "确认升级并重启" })).toHaveCount(0);
      const now = dialog.getByRole("button", { name: "现在升级（打断后自动接着做）" });
      await now.click();
      const confirm = page.getByRole("alertdialog");
      await expect(confirm).toContainText("有 2 件在跑");
      await expect(confirm.locator('[data-cut-turn="goes-on"]')).toHaveCount(2);
      await expect(confirm).toContainText("正在执行 make bench");
      await expect(confirm).toContainText("不会当成同意");
      await settledPanel(confirm);
      await capture(page, "interrupt-confirm");
      await confirm.getByRole("button", { name: "先不升级" }).click();
      await expect(confirm).toHaveCount(0);
      expect((await thread(bench)).session.Status, "没确认就什么都不动").toBe("running");

      await now.click();
      await confirm.getByRole("button", { name: "打断并升级" }).click();
      await expect(dialog, "和空闲时升级一样，进度写在设备那里").toHaveCount(0);
      const row = page.locator('[data-node-upgrade="studio"]:visible');
      await expect(row).toContainText("已升级到 " + alex.version, { timeout: 60_000 });
      const upgraded = (await (await request.get("/api/v1/nodes")).json()).nodes.find(n => n.ID === node.ID).Upgrade;
      expect(upgraded.sent).toBe(upgraded.size);
      expect(upgraded.size, "新版节点按压缩流的大小报告下载进度").toBeLessThan((await readFile(exe)).length);
      await capture(page, "interrupt-done");
      expect(sha(await readFile(exe)), "设备上换成了总台这一版").toBe(sha(await readFile(process.env.UX_BIN)));

      await page.goto("/c/" + bench);
      const main = page.locator("main");
      await expect(main).toContainText("核对过了，接着做完了。");
      await expect(main).toContainText("设备重启过，已接着做。");
      const after = (await thread(bench)).session;
      expect([after.ID, after.CLISessionRef, after.Status]).toEqual([before.ID, before.CLISessionRef, "completed"]);
      await capture(page, "goes-on");

      await expect.poll(async () => (await pending()).length, { message: "重新问一次" }).toBe(1);
      expect((await pending())[0], "是新的一次，旧的没有变成同意").not.toBe(first);
      expect((await thread(asks)).session.Status).toBe("waiting_approval");
      await page.goto("/c/" + asks);
      await page.locator("[data-approval-card]").getByRole("button", { name: "批准", exact: true }).click();
      await expect.poll(async () => (await thread(asks)).session.Status).toBe("completed");
    } finally {
      if (device.exitCode === null && device.signalCode === null) {
        const gone = once(device, "exit");
        device.kill("SIGTERM");
        await gone;
      }
      await test.info().attach("device.log", { body: log, contentType: "text/plain" });
    }
  });

  test("忙时升级用同一套进度，开始换程序前能取消，有停不得的活时不打断，旧程序写明要先空闲升一次", async ({ page, request, site }) => {
    test.setTimeout(60_000);
    const alex = (await (await request.get("/api/v1/status")).json()).version;
    if (!/^[0-9a-f]{40}$/.test(alex.commit)) return; // 有未提交改动的构建不用于升级
    const box = await (await request.post("/api/v1/nodes/pair", { data: { name: "studio" } })).json();
    const parts = [], close = [];
    const later = () => { let open; const until = new Promise((r) => { open = r; }); return { until, open }; };
    let answer = () => {};
    const onPart = (part) => { parts.push(part); return part.cancel ? undefined : answer(part); };
    const works = { ...old, active_session_ids: ["ses_working"] };
    await page.setViewportSize({ width: 390, height: 844 });
    try {
      close.push(await attach(site, box, works, onPart));
      await page.goto("/");
      await visit(page, "设备");
      await inspectDevice(page, "studio");
      await page.getByRole("button", { name: "升级 studio 上的 Alex" }).click();
      const dialog = page.getByRole("dialog", { name: "升级设备上的 Alex" });
      const now = dialog.getByRole("button", { name: "现在升级（打断后自动接着做）" });
      await expect(dialog.locator('[data-interrupt="old"]')).toContainText("要先等它空闲升这一次");
      await expect(dialog.getByText("手动更新", { exact: true })).toBeVisible();
      await expect(now).toHaveCount(0);
      await capture(page, "interrupt-old");
      expect(parts, "旧程序不认的，不发过去").toEqual([]);

      answer = () => ({ code: -32005, message: "node does something that cannot be cut off" });
      close.push(await attach(site, box, { ...works, update_interrupts: true }, onPart));
      await dialog.getByRole("button", { name: "重新核对" }).click();
      await now.click();
      const confirm = page.getByRole("alertdialog");
      await expect(confirm).toContainText("不会自动接着做（1）");
      await settledPanel(confirm);
      expect(await confirm.evaluate((el) => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(1);
      await capture(page, "interrupt-stays");
      await confirm.getByRole("button", { name: "打断并升级" }).click();
      await expect(dialog).toHaveCount(0);
      const row = page.locator('[data-node-upgrade="studio"]:visible');
      await expect(row).toHaveAttribute("data-state", "failed");
      await expect(row).toContainText("设备正在做停不得的事");
      await capture(page, "interrupt-refused");
      expect(parts.filter((part) => !part.cancel).map((part) => [part.offset, part.interrupt])).toEqual([[0, true]]);

      // 传到一半取消：设备没收到换程序的那一帧，任务照常。
      const again = async () => {
        parts.length = 0;
        await page.getByRole("button", { name: "升级 studio 上的 Alex" }).click();
        await now.click();
        await confirm.getByRole("button", { name: "打断并升级" }).click();
        await expect(dialog).toHaveCount(0);
      };
      const block = later();
      answer = (part) => (part.offset > 0 ? block.until : undefined);
      await again();
      await expect(row).toContainText("正在下载");
      await expect(row).toContainText("在跑的任务照常做，开始换程序时才打断");
      await capture(page, "interrupt-download");
      await page.getByRole("button", { name: "取消 studio 的升级" }).click();
      await expect(row).toContainText("已取消升级，设备仍是原来的版本");
      expect(parts.at(-1).cancel).toBe(true);
      expect(parts.filter((part) => !part.cancel && !part.block), "没有换程序的那一帧").toEqual([]);
      block.open();

      // 到了换程序那一步：没有取消，写明任务这时打断。
      const commit = later();
      answer = (part) => (part.block ? undefined : commit.until);
      await again();
      await expect(row).toContainText("正在校验并安装", { timeout: 20_000 });
      await expect(row).toContainText("在跑的任务这时打断");
      await expect(page.getByRole("button", { name: "取消 studio 的升级" })).toHaveCount(0);
      expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(0);
      await capture(page, "interrupt-install");
      commit.open();
      await expect(row).toContainText("正在等设备重启后重新连上");
    } finally {
      for (const end of close) end();
    }
  });
});

for (const width of [390, 1440]) {
  test(width + "px 批量升级只提交选中的空闲设备，单台变忙不影响其他设备，重新核对不重复提交", async ({ page, request, site }) => {
    test.setTimeout(60_000);
    await page.setViewportSize({ width, height: 860 });
    const alex = (await (await request.get("/api/v1/status")).json()).version;
    const close = [], installs = [], received = new Set();
    const busy = { ...old, active_session_ids: ["ses_working"], update_interrupts: true };
    const connect = async (device, program) => close.push(await attach(site, device, program, (part) => {
      received.add(device.node.Name);
      if (part.interrupt) received.add("interrupted");
    }));
    const pair = async (name, program) => {
      const device = await (await request.post("/api/v1/nodes/pair", { data: { name } })).json();
      if (program) await connect(device, program);
      return device;
    };
    try {
      const studio = await pair("studio", old);
      const laptop = await pair("laptop", old);
      await pair("spare", old);
      await pair("working", busy);
      await pair("manual", { ...old, update_platform: undefined, program_platform: platform });
      await pair("away");
      await pair("current", { ...old, version: alex.version, commit: alex.commit });
      page.on("request", (req) => {
        if (req.url().endsWith("/upgrade") && req.postDataJSON()?.action === "install")
          installs.push([req.url().split("/").at(-2), req.postDataJSON().interrupt]);
      });

      await page.goto("/");
      await visit(page, "设备");
      const open = page.getByRole("button", { name: "批量升级", exact: true });
      const single = page.getByRole("button", { name: "升级 studio 上的 Alex" });
      await inspectDevice(page, "studio");
      await expect(single).toHaveText("升级");
      await closeDeviceSheet(page);
      await open.scrollIntoViewIfNeeded();
      await expect(open).toBeInViewport();
      expect(await page.locator("main").evaluate(m => m.scrollWidth - m.clientWidth)).toBeLessThanOrEqual(1);
      await capture(page, "device-upgrades");
      await open.click();
      const dialog = page.getByRole("dialog", { name: "批量升级" });
      const box = (name) => dialog.getByRole("checkbox", { name, exact: true });
      const submit = (n) => dialog.getByRole("button", { name: "升级 " + n + " 台", exact: true });
      await expect(box("working")).toBeDisabled();
      await expect(box("manual")).toBeDisabled();
      await expect(box("away")).toHaveCount(0);
      await expect(box("current")).toHaveCount(0);
      if (!/^[0-9a-f]{40}$/.test(alex.commit)) {
        await expect(submit(0)).toBeDisabled();
        return;
      }
      await expect(box("studio")).toBeChecked();
      await expect(box("laptop")).toBeChecked();
      await expect(submit(3)).toBeEnabled();
      await dialog.getByRole("button", { name: "取消", exact: true }).click();
      await expect(dialog).toHaveCount(0);
      expect(installs).toEqual([]);
      await open.click();
      await expect(submit(3)).toBeEnabled();
      await box("全选").uncheck();
      await expect(submit(0)).toBeDisabled();
      await box("全选").check();
      await box("spare").uncheck();
      await settledPanel(dialog);
      expect(await dialog.evaluate((d) => d.scrollWidth - d.clientWidth)).toBeLessThanOrEqual(1);
      await capture(page, "batch");
      expect(installs).toEqual([]);

      // 核对之后才接到任务，不能替用户同意打断。另一台仍按原计划升级。
      await connect(laptop, busy);
      await submit(2).click();
      await expect(dialog.getByRole("alert")).toContainText("laptop");
      await expect(box("studio")).toBeDisabled();
      expect(installs).toHaveLength(2);
      await connect(laptop, old);
      await dialog.getByRole("button", { name: "重新核对" }).click();
      await expect(submit(1)).toBeEnabled();
      await expect(box("spare")).not.toBeChecked();
      await submit(1).click();
      await expect(dialog).toHaveCount(0);
      expect(installs).toHaveLength(3);
      expect(installs.filter(([id]) => id === studio.node.ID)).toEqual([[studio.node.ID, undefined]]);
      expect(installs.filter(([id]) => id === laptop.node.ID)).toEqual([[laptop.node.ID, undefined], [laptop.node.ID, undefined]]);
      for (const device of [studio, laptop]) {
        await inspectDevice(page, device.node.Name);
        const row = page.locator(`[data-node-upgrade="${device.node.Name}"]:visible`);
        await expect(row).toContainText("正在等设备重启后重新连上", { timeout: 30_000 });
        await connect(device, { ...old, version: alex.version, commit: alex.commit });
        await expect(row).toContainText("已升级到 " + alex.version);
        await closeDeviceSheet(page);
      }
      expect([...received].sort()).toEqual(["laptop", "studio"]);
    } finally {
      for (const end of close) end();
    }
  });
}
