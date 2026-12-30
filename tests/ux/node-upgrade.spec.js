import { createHash } from "node:crypto";
import { readFile } from "node:fs/promises";
import { capture, expect, test, visit } from "./fixture.js";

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
      const action=page.getByRole("button",{name:"升级 studio 上的 Alex"});
      const dialog=page.getByRole("dialog");
      await action.click();
      await expect(dialog.getByText(/设备没有报告平台/)).toBeVisible();
      await expect(dialog.getByRole("button", { name: "确认升级并重启" })).toHaveCount(0);
      if (!/^[0-9a-f]{40}$/.test(alex.commit)) {
        await expect(dialog.getByText(/make build-releases/)).toBeVisible();
        return;
      }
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
      await page.locator('[data-node-version="studio"]:visible').click();
      await expect(page).toHaveURL(/\/nodes\/nod_/);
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
  test(width + "px 升级走到哪一步写在设备那一行，刷新后仍在，换程序前能取消再来，失败和没连回来都说清", async ({ page, request, site }) => {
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
      await page.getByRole("dialog").getByRole("button", { name: "确认升级并重启" }).click();
      await expect(page.getByRole("dialog")).toHaveCount(0);
    };
    const step = (name) => expect(row.locator('[aria-current="step"]')).toHaveText(name);
    const fits = async () => expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(0);
    try {
      close.push(await attach(site, device, old, onPart));
      await page.goto("/");
      await visit(page, "设备");

      // 传到一半：看得到第几步、传了多少、用了多久，刷新后接着看。
      const block = later();
      answer = (kind, frame) => (frame.offset > 0 ? block.until : undefined);
      await start();
      await expect(row).toContainText("正在下载");
      await step("下载");
      await expect(row).toContainText("1.0 MB /");
      const time = row.locator("[data-upgrade-time]");
      const before = await time.textContent();
      await expect(time, "时间在走").not.toHaveText(before);
      await capture(page, "download-" + width);
      await page.reload();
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
    if (release) {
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
