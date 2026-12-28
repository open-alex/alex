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
    conn.onmessage = ({data}) => {
      const msg = JSON.parse(data);
      if (msg.id === "register") return msg.error ? reject(new Error("registration refused")) : resolve();
      if (msg.method === "hub.update_program") {
        onPart(msg.params);
        send({id:msg.id,result:{ok:true}});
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
      await expect(dialog.getByText("确认升级并重启")).toHaveCount(0);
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
      await expect(dialog.getByText("确认升级并重启")).toHaveCount(0);
      expect((await request.post(path,{data:{ action:"install",sha256:expected,from:old.commit }})).status()).toBe(409);
      close.push(await attach(site,device,old,accept));
      await dialog.getByRole("button",{name:"重新核对"}).click();
      await expect(dialog.getByRole("button",{name:"确认升级并重启"})).toBeEnabled();
      expect((await request.post(path,{data:{action:"install",sha256:"0".repeat(64),from:old.commit}})).status()).toBe(409);
      expect(frames).toBe(0);
      await capture(page,"upgrade-"+width);
      await dialog.getByRole("button",{name:"确认升级并重启"}).click();
      await expect(dialog.getByText(/等待设备重新连接并报告版本/)).toBeVisible({timeout:30_000});
      expect(received).toBe(expected);
      expect(seen).toBe(bytes.length);
      expect(frames).toBeGreaterThan(1);
      expect(errors).toEqual([]);
      close.push(await attach(site,device,{...old,version:alex.version},accept));
      await expect(dialog.getByText(/版本与提交号均和 Alex 一致/)).toHaveCount(0);
      close.push(await attach(site,device,{...old,version:alex.version,commit:alex.commit},accept));
      await expect(dialog.getByText(/版本与提交号均和 Alex 一致/)).toBeVisible();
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
