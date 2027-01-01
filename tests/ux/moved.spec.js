import { closeDeviceSheet, inspectDevice } from "./node-list.js";
import { execFileSync, spawn } from "node:child_process";
import { once } from "node:events";
import { mkdtemp, realpath, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { test, expect, capture } from "./fixture.js";

const binary = resolve(process.env.UX_BIN || "./bin/alex");
const folder = async () => realpath(await mkdtemp(join(tmpdir(), "alex-moved-")));
const options = (home, more) => ({ cwd: home, env: { PATH: process.env.PATH, HOME: home, TMPDIR: tmpdir(), ALEX_HOME: home, ...more } });

async function stop(child) {
  if (child.exitCode !== null || child.signalCode !== null) return;
  const exit = once(child, "exit");
  child.kill("SIGTERM");
  const timer = setTimeout(() => child.kill("SIGKILL"), 6500);
  try { await exit; } finally { clearTimeout(timer); }
}

async function serve(home) {
  let log = "";
  const hub = spawn(binary, ["hub", "serve", "--addr", "127.0.0.1:0", "--local-harnesses", "fake"], options(home));
  hub.stderr.on("data", (chunk) => (log += chunk));
  const address = () => log.match(/hub listening on (http:\/\/127\.0\.0\.1:\d+)/)?.[1];
  await expect.poll(address).toBeTruthy();
  return { hub, url: address() };
}

async function say(page, text) {
  await page.locator("main .composer-editor [role=textbox]").fill(text);
  await page.getByRole("button", { name: "发送消息" }).click();
  await expect(page.getByText("ack: " + text)).toBeVisible();
}

test("换了一台电脑，恢复后打开原来的对话接着说，能收到回答", async ({ browser }) => {
  const homes = [await folder(), await folder(), await folder()];
  const [old, moved, parcel] = homes;
  let running;
  const page = await browser.newPage();
  try {
    execFileSync(binary, ["hub", "init"], options(old));
    running = await serve(old);
    const tier = await fetch(running.url + "/api/v1/tiers/workhorse", { method: "PUT", headers: { Origin: running.url, "X-Alex-Web": "1" }, body: JSON.stringify({ candidates: [{ harness: "fake" }], is_default: true }) });
    expect(tier.ok, await tier.text()).toBe(true);
    await page.goto(running.url + "/c");
    await say(page, "搬家前说的话");
    await page.waitForURL(/\/c\/thr_/);
    const path = new URL(page.url()).pathname;
    await say(page, "搬家前再说一句");
    await page.goto("about:blank");
    await stop(running.hub);

    execFileSync(binary, ["hub", "backup", "--out", join(parcel, "alex.zip")], options(old));
    execFileSync(binary, ["hub", "restore", "--from", join(parcel, "alex.zip")], options(moved));
    running = await serve(moved);
    await page.goto(running.url + "/nodes");
    await page.getByRole("button", { name: /^Alex Hub/ }).click();
    await expect(page.getByText(/1\s*\/\s*1 在线/)).toBeVisible();
    await page.goto(running.url + path);
    await expect(page.getByText("ack: 搬家前说的话")).toBeVisible();
    await say(page, "搬家后接着说");
    await capture(page, "moved");
  } finally {
    await page.close();
    if (running) await stop(running.hub);
    for (const home of homes) await rm(home, { recursive: true, force: true });
  }
});

test.describe("从自己的域名进来", () => {
  test.use({ entry: "domain" });
  for (const width of [390, 1440]) {
    test(width + "px 有电脑用不对的凭据来连时写明，设备仍显示离线，用同一个名字重新配对后还是原来那台", async ({ page, request, site }) => {
      await page.setViewportSize({ width, height: 900 });
      const paired = await (await request.post("/api/v1/nodes/pair", { data: { name: "书房电脑", labels: { alias: "小黑" } } })).json();
      const home = await folder();
      const up = (args, env) => spawn(binary, ["node", "up", "--name", "书房电脑", "--harnesses", "fake", "--hub-url", site.hub, ...args], { ...options(home, env), stdio: "ignore" });
      let device = up(["--token", "alex_node_from_another_life"]);
      const row = () => page.locator('[data-node-version="书房电脑"]:visible');
      try {
        await page.goto("/nodes");
        await inspectDevice(page, "书房电脑");
        await expect(row()).toHaveText(/^版本未知，有一台电脑用不对的凭据来连，最近一次在 \d\d:\d\d，没有让它连上。如果那就是这台设备，点「配对设备」填同一个名字，再到那台电脑上运行给出的命令$/);
        // Whoever that was, the device itself is only not here.
        await expect(page.locator("main").getByText("离线", { exact: true }).locator("visible=true")).not.toHaveCount(0);
        await expect(page.locator("main").getByText("连不上", { exact: true }).locator("visible=true")).toHaveCount(0);
        expect(await page.locator("main").evaluate((m) => m.scrollWidth - m.clientWidth)).toBeLessThanOrEqual(1);
        await row().scrollIntoViewIfNeeded();
        await capture(page, "strange");
        await closeDeviceSheet(page);
        await stop(device);

        await page.getByRole("button", { name: "配对设备" }).click();
        const dialog = page.getByRole("dialog");
        await dialog.getByLabel("设备名称").fill("书房电脑");
        // Nothing is replaced unless the owner says so, and the page is not the only one to check.
        await dialog.getByRole("button", { name: "生成配对命令" }).click();
        const ask = dialog.getByText("已经有这台设备。要替换就勾上，不替换就换个名字");
        await expect(ask).toHaveCSS("opacity", "1");
        const unasked = await page.evaluate(async () => (await fetch("/api/v1/nodes/pair/tokens", { method: "POST", headers: { "X-Alex-Web": "1" }, body: JSON.stringify({ node_name: "书房电脑" }) })).status);
        expect(unasked).toBe(409);
        await capture(page, "replace");
        await dialog.getByLabel("替换已有的「书房电脑」").check();
        const made = page.waitForResponse("**/nodes/pair/tokens");
        await dialog.getByRole("button", { name: "生成配对命令" }).click();
        const { pairing_token } = await (await made).json();
        await expect(dialog.getByText("等待", { exact: false }).first()).toBeVisible();
        const id = (await dialog.locator("code, pre").filter({ hasText: "--node-id" }).first().innerText()).match(/--node-id '([^']+)'/)[1];
        expect(id, "还用那台电脑上原来的目录").toBe("书房电脑");
        device = up(["--node-id", id], { ALEX_PAIR_TOKEN: pairing_token });
        await expect(dialog.getByText("书房电脑 已连接上线")).toBeVisible();
        await dialog.getByRole("button", { name: "完成" }).click();
        await inspectDevice(page, "书房电脑");
        await expect(row()).not.toContainText("凭据");
        const { nodes } = await (await request.get("/api/v1/nodes")).json();
        expect(nodes.filter((n) => n.Name === "书房电脑").map((n) => [n.ID, n.Status, n.Labels.alias])).toEqual([[paired.ID, "online", "小黑"]]);
        await row().scrollIntoViewIfNeeded();
        await capture(page, "paired-again");
        await closeDeviceSheet(page);

        await page.getByRole("button", { name: "配对设备" }).click();
        await dialog.getByLabel("设备名称").fill("书房电脑");
        await dialog.getByRole("button", { name: "生成配对命令" }).click();
        await expect(dialog).toContainText("已经有一台叫「书房电脑」的设备在线，换个名字");
      } finally {
        await stop(device);
        await rm(home, { recursive: true, force: true });
      }
    });
  }
});
