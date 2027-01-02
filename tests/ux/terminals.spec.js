import { spawn } from "node:child_process";
import { once } from "node:events";
import { mkdir, readdir, readFile, writeFile } from "node:fs/promises";
import { join, resolve } from "node:path";
import { test, expect as patient, capture } from "./fixture.js";
import { connect } from "./device.js";
import { more } from "./home.js";

test.use({ entry: "domain" });
test.describe.configure({ timeout: 90_000 });
const expect = patient.configure({ timeout: 20_000 });

const screen = (page) => page.locator("[data-web-terminal=live]:visible .xterm-rows");
const type = async (page, text) => {
  await page.locator("[data-web-terminal=live]:visible .xterm-screen").click();
  await page.keyboard.type(text + "\n");
};
const tab = (page, name) => page.getByRole("tablist", { name: "开着的终端" }).getByRole("tab", { name });
const device = async (request, name = "local") => (await (await request.get("/api/v1/nodes")).json()).nodes.find((n) => n.Name === name).ID;
const open = async (request) => (await request.get("/api/v1/terminals")).json();
const clean = async (request) => { for (const it of await open(request)) await request.post(`/api/v1/terminals/${it.id}/end`, { data: {} }); };

for (const [width, colorScheme] of [[1440, "light"], [390, "dark"]]) {
  test(`${width}px 不经过对话，从设备页开两个终端，换着看、改名、结束；刷新和 Alex 重启以后还在`, async ({ page, request, site }) => {
    await page.setViewportSize({ width, height: 844 });
    await page.emulateMedia({ colorScheme });
    const node = await device(request);
    await page.goto("/nodes/" + node);
    const part = page.getByRole("region", { name: "连接" });
    await expect(part.locator("[data-connect=terminal]")).toContainText("离开以后，里面的程序接着跑");
    await capture(page, "connect");
    await part.getByRole("button", { name: "新开终端" }).click();
    await expect(page).toHaveURL(/\/terminal\/term_\w+$/);
    await expect(page.locator("[data-web-terminal=live]")).toBeVisible();
    await type(page, "echo first-$((40+2)); pwd");
    await expect(screen(page)).toContainText("first-42");

    await page.getByRole("button", { name: "新开终端" }).click();
    await expect(page.getByRole("tab")).toHaveCount(2);
    await expect(page.locator("[data-web-terminal=live]:visible")).toHaveCount(1);
    await type(page, "echo second-$((40+3)); sleep 300");
    await expect(screen(page)).toContainText("second-43");
    await expect(tab(page, "sleep")).toHaveAttribute("aria-selected", "true"); // 叫正在跑的程序的名字
    await capture(page, "two");

    // 换过去是原来的画面，没有重新接。
    await page.getByRole("tab").first().click();
    await expect(screen(page)).toContainText("first-42");
    await expect(screen(page)).not.toContainText("second-43");
    await page.getByRole("button", { name: /更多操作$/ }).click();
    await capture(page, "menu");
    await page.getByRole("menuitem", { name: "改名" }).click();
    await page.getByRole("textbox", { name: "名称" }).fill("  看日志  ");
    await page.getByRole("button", { name: "保存" }).click();
    await expect(tab(page, "看日志")).toHaveAttribute("aria-selected", "true");

    const at = page.url();
    await page.reload();
    await expect(screen(page)).toContainText("first-42");
    expect(page.url()).toBe(at);
    await site.restart();
    await expect(page.locator("[data-web-terminal=live]:visible")).toBeVisible({ timeout: 30_000 });
    await expect(tab(page, "看日志")).toBeVisible(); // 名字记在设备上
    await type(page, "echo back-$((40+4))");
    await expect(screen(page)).toContainText("back-44");

    // 里面还有程序在跑，先问一声。
    await tab(page, "sleep").click();
    await expect(screen(page)).toContainText("second-43");
    await page.getByRole("button", { name: "结束「sleep」" }).click();
    const ask = page.getByRole("alertdialog");
    await expect(ask).toContainText("里面的 sleep 还在跑，会一起停下。");
    await capture(page, "end");
    await ask.getByRole("button", { name: "结束" }).click();
    await expect(page.getByRole("tab")).toHaveCount(1);
    await expect(screen(page)).toContainText("first-42");

    // 设备页上看得到开着的，点了回到它。
    await page.getByRole("link", { name: "回到 local" }).click();
    await part.getByRole("button", { name: "打开终端「看日志」" }).click();
    await expect(screen(page)).toContainText("back-44");
    await type(page, "exit");
    await expect(page.getByText("「local」上没有开着的终端")).toBeVisible();
    await capture(page, "none");
    expect(await open(request)).toEqual([]);
  });
}

test("手机上没有的键：Esc、Tab、方向键、Ctrl 和粘贴", async ({ page, request }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await page.context().grantPermissions(["clipboard-read", "clipboard-write"]);
  await page.goto("/nodes/" + await device(request));
  await page.getByRole("button", { name: "新开终端" }).click();
  await expect(page.locator("[data-web-terminal=live]")).toBeVisible();
  const keys = page.getByRole("toolbar", { name: "终端按键" }), press = (name) => keys.getByRole("button", { name, exact: true }).click();
  await expect(keys).toBeInViewport({ ratio: 1 });
  await type(page, "cat -vt");
  for (const name of ["Esc", "Tab", "上", "左"]) await press(name);
  await page.evaluate(() => navigator.clipboard.writeText("贴进来的话"));
  await press("粘贴");
  await press("回车");
  await expect(screen(page)).toContainText("^[^I^[[A^[[D");
  await expect(screen(page)).toContainText("贴进来的话");
  await capture(page, "keys");
  await press("Ctrl");
  await expect(keys.getByRole("button", { name: "Ctrl" })).toHaveAttribute("aria-pressed", "true");
  await page.keyboard.type("c");
  await expect(keys.getByRole("button", { name: "Ctrl" })).toHaveAttribute("aria-pressed", "false");
  await type(page, "echo out-$((40+5))");
  await expect(screen(page)).toContainText("out-45");
  // 剪贴板读不了，就贴在框里再送进去。
  await page.evaluate(() => { navigator.clipboard.readText = () => Promise.reject(new Error("no")); });
  await press("粘贴");
  const box = page.getByRole("dialog", { name: "粘贴到终端" });
  await box.getByRole("textbox").fill("echo box-$((40+6))");
  await box.getByRole("button", { name: "送进终端" }).click();
  await press("回车");
  await expect(screen(page)).toContainText("box-46");
  await clean(request);
});

test("开不了的设备写明为什么：不在线、版本太旧、限定了目录；新开时也选不了它们", async ({ page, request, site }) => {
  const pair = async (name, ways) => {
    const { token, node_id } = await (await request.post("/api/v1/nodes/pair", { data: { name } })).json();
    return [node_id ?? await device(request, name), await connect(site.hub, name, token, ways)];
  };
  const [old] = await pair("old-one", { terminal: "open", browser: "open" }); // 会接管，不会单独开
  const [shut] = await pair("shut-one", { terminal: "closed", browser: "none", shells: true });
  const part = page.getByRole("region", { name: "连接" }), line = (way) => part.locator(`[data-connect=${way}]`);
  await page.goto("/nodes/" + old);
  await expect(line("terminal")).toContainText("这台设备上的 Alex 版本太旧，升级以后就能用");
  await expect(line("terminal").getByRole("button")).toHaveCount(0);
  await expect(line("browser").getByRole("button", { name: "打开浏览器" })).toBeVisible();
  await page.goto("/nodes/" + shut);
  await expect(line("terminal")).toContainText("这台设备限定了工作目录，没有开放");
  await expect(line("browser")).toContainText("这台设备上没有找到 Chrome 这类浏览器");
  await capture(page, "closed");
  expect((await request.post("/api/v1/terminals", { data: { node: shut, cols: 80, rows: 24 } })).status()).toBe(409);

  await page.goto("/nodes/" + await device(request) + "/terminal");
  await expect(page.getByText("「local」上没有开着的终端")).toBeVisible();
  await page.getByRole("button", { name: "新开终端" }).click();
  await expect(page.locator("[data-web-terminal=live]")).toBeVisible();
  await page.getByRole("button", { name: "在别的设备上新开" }).click();
  const choice = page.getByRole("menuitem", { name: "old-one" });
  await expect(choice).toHaveAttribute("aria-disabled", "true");
  await expect(choice).toContainText("版本太旧");
  await page.waitForTimeout(800);
  await expect(choice).toBeVisible(); // 不会自己收起来
  await capture(page, "elsewhere");
  await page.keyboard.press("Escape");
  await clean(request);
});

test.describe("几台设备", () => {
  test.use({ volume: true });
  test("一台设备断开，它的终端还列着，连上才接；别的设备上的不受影响", async ({ page, request, site }) => {
    const all = (await (await request.get("/api/v1/nodes")).json()).nodes, there = all.find((n) => n.Name !== "local" && n.Status === "online"), name = there.Name;
    await page.goto("/nodes/" + there.ID);
    await page.getByRole("button", { name: "新开终端" }).click();
    await type(page, "echo away-$((40+2))");
    await expect(screen(page)).toContainText("away-42");
    await page.getByRole("button", { name: "在别的设备上新开" }).click();
    await page.getByRole("menuitem", { name: "local" }).click();
    await expect(page.getByRole("tab")).toHaveCount(2);
    await type(page, "echo here-$((40+2))");
    await expect(screen(page)).toContainText("here-42");
    await expect(tab(page, name)).toBeVisible(); // 不止一台，标签上写着是哪台
    await capture(page, "two-devices");
    await site.leave(there.ID);
    await tab(page, name).click();
    await expect(page.locator("[data-web-terminal=away]:visible")).toContainText("设备断开了，连上以后自动接回");
    await capture(page, "away");
    await tab(page, "local").click();
    await type(page, "echo still-$((40+2))");
    await expect(screen(page)).toContainText("still-42");
    await page.goto("/nodes/" + there.ID);
    await expect(page.locator("[data-connect=terminal]")).toContainText("这台设备不在线，连上以后就能用");
    await expect(page.locator("[data-terminal]")).toHaveCount(1);
    await request.post(`/api/v1/terminals/${(await open(request)).find((it) => !it.away).id}/end`, { data: {} });
  });
});

test("对话旁边的终端开在它干活的目录里，对话照常说；收起再打开还是那个，设备页上也列着", async ({ page, request }) => {
  const sent = await (await request.post("/api/v1/chat/send", { data: { prompt: "整理手册", harness: "fake" } })).json();
  await page.goto("/c/" + sent.thread_id);
  await expect(page.getByText("ack: 整理手册").first()).toBeVisible();
  await page.getByRole("button", { name: "终端", exact: true }).click();
  const beside = page.getByRole("region", { name: "旁边的终端" });
  await expect(beside.locator("[data-web-terminal=live]")).toBeVisible();
  await type(page, "echo side-$((40+2)); pwd");
  await expect(screen(page)).toContainText("side-42");
  const [it] = await open(request);
  expect(it).toMatchObject({ thread: sent.thread_id, shell: true });
  await expect(screen(page)).toContainText(it.dir.split("/").at(-1));
  await capture(page, "beside");
  await page.locator("main .composer-editor [role=textbox]:visible").fill("接着说");
  await page.getByRole("button", { name: "发送消息" }).click();
  await expect(page.getByText("ack: 接着说").first()).toBeVisible();
  await beside.getByRole("button", { name: "收起终端" }).click();
  await expect(beside).toHaveCount(0);
  await page.getByRole("button", { name: "终端", exact: true }).click();
  await expect(screen(page)).toContainText("side-42");
  expect(await open(request)).toHaveLength(1); // 没有又开一个
  await page.goto("/nodes/" + it.node);
  await expect(page.locator("[data-terminal]")).toContainText(/从「.+」开的/);
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto("/c/" + sent.thread_id);
  await more(page, /^终端 1/);
  await expect(screen(page)).toContainText("side-42");
  await capture(page, "beside-phone");
  await clean(request);
});

test("Agent 的浏览器和别的程序开不了、看不到；写过的、画过的不进数据库和日志", async ({ page, request, outsider, playwright, site, hubHome }) => {
  const node = await device(request);
  await page.goto("/nodes/" + node);
  await page.getByRole("button", { name: "新开终端" }).click();
  await expect(page.locator("[data-web-terminal=live]")).toBeVisible();
  await type(page, "echo TYPED''WORDS-$((4000+242))");
  await expect(screen(page)).toContainText("TYPEDWORDS-4242");
  const [it] = await open(request);
  const agent = await playwright.request.newContext({ baseURL: site.url, ignoreHTTPSErrors: true, storageState: await page.context().storageState(), userAgent: "Mozilla/5.0 AlexBrowser/1", extraHTTPHeaders: { Origin: site.url, "X-Alex-Web": "1" } });
  const calls = [["post", "/api/v1/terminals", { node, cols: 80, rows: 24 }], ["post", `/api/v1/terminals/${it.id}/open`, { node }], ["put", `/api/v1/terminals/${it.id}`, { name: "x" }], ["post", `/api/v1/terminals/${it.id}/end`, {}], ["post", `/api/v1/devices/${node}/browser`, {}], ["post", `/api/v1/devices/${node}/browser/import`, {}]];
  for (const [how, path, data] of calls) {
    expect((await agent[how](path, { data })).status(), "Agent " + path).toBe(403);
    expect((await outsider[how](site.hub + path, { data })).status(), "别的程序 " + path).toBe(403);
  }
  expect((await outsider.get(site.hub + "/api/v1/terminals")).status()).toBe(403);
  expect(await open(request)).toHaveLength(1);
  await agent.dispose();

  // 命令行自己的历史记录不归 Alex 管。
  const found = [];
  for (const file of await readdir(hubHome, { recursive: true, withFileTypes: true })) {
    if (!file.isFile() || /history|_sessions/.test(join(file.parentPath, file.name))) continue;
    const words = await readFile(join(file.parentPath, file.name)).catch(() => "");
    if (words.includes("TYPED''WORDS") || words.includes("TYPEDWORDS-4242")) found.push(file.name);
  }
  if (/TYPED''WORDS|TYPEDWORDS-4242/.test(site.log())) found.push("Hub 的日志");
  expect(found).toEqual([]);
  await clean(request);
});

test("设备建不起独立的 scope：从页面重启，终端还是原来那个，中间写的不断；服务整个被拉起，写明它随服务停了", async ({ page, request, site, hubHome }) => {
  const { token, node } = await (await request.post("/api/v1/nodes/pair", { data: { name: "studio" } })).json();
  const home = join(hubHome, "studio"), dir = join(home, "nodes", node.ID), fake = join(home, "fake");
  await mkdir(dir, { recursive: true });
  await mkdir(fake);
  for (const [name, text] of Object.entries({ token, node_id: node.ID, node_name: "studio", hub_url: site.hub })) await writeFile(join(dir, name), text, { mode: 0o600 });
  await writeFile(join(fake, "systemd-run"), "#!/bin/sh\necho no bus here >&2\nexit 1\n", { mode: 0o700 });
  let log = "", program;
  const up = () => {
    program = spawn(resolve(process.env.UX_BIN), ["node", "up", "--node-id", node.ID, "--harnesses", "fake"],
      { cwd: home, env: { PATH: fake + ":" + process.env.PATH, HOME: home, ALEX_HOME: home, TMPDIR: process.env.TMPDIR ?? "/tmp", SHELL: "/bin/sh", ALEX_NODE_SERVICE: "systemd" } });
    program.stderr.on("data", (part) => { log += part; });
  };
  const seen = async () => (await (await request.get("/api/v1/nodes")).json()).nodes.find((n) => n.Name === "studio");
  const ticks = async () => [...(await screen(page).innerText()).matchAll(/tick-(\d+)\./g)].map((m) => Number(m[1]));
  const last = async () => (await ticks()).at(-1) ?? 0;
  const on = async () => { await expect.poll(last).toBeGreaterThan(0); const n = await last(); await expect.poll(last).toBeGreaterThan(n + 2); };
  up();
  let prog;
  try {
    await expect.poll(async () => (await seen()).Status).toBe("online");
    await page.goto("/nodes/" + node.ID);
    await page.getByRole("button", { name: "新开终端" }).click();
    await type(page, "echo PROG''PID=$$.; i=0; while :; do i=$((i+1)); echo tick-$i.; sleep 0.3; done");
    await expect(screen(page)).toContainText(/PROGPID=\d+\./);
    prog = Number(/PROGPID=(\d+)\./.exec(await screen(page).innerText())[1]);
    await on();
    expect(log).toContain("has no scope of its own for a terminal");

    const old = await seen(), pid = program.pid;
    const asked = await request.post(`/api/v1/nodes/${node.ID}/restart`, { data: { action: "restart" } });
    expect(asked.ok(), await asked.text()).toBeTruthy();
    await expect.poll(async () => Date.parse((await seen()).StartedAt)).toBeGreaterThan(Date.parse(old.StartedAt));
    expect([program.pid, program.exitCode], "原地换的程序").toEqual([pid, null]);
    await expect(page.locator("[data-web-terminal=live]:visible")).toBeVisible();
    await on();
    const all = await ticks();
    expect(all, "一行不少").toEqual(all.map((_, i) => all[0] + i));
    expect(() => process.kill(prog, 0), "里面的程序没停过").not.toThrow();
    await page.keyboard.press("Control+c");
    await type(page, "echo SAME''PID=$$.");
    await expect(screen(page)).toContainText(`SAMEPID=${prog}.`);

    // systemd 重启服务时，单元里的进程一个不留，都没了才起新的。
    const gone = once(program, "exit");
    program.kill("SIGKILL");
    await gone;
    await once(spawn("pkill", ["-9", "-f", "node terminal --stay " + dir]), "exit");
    process.kill(-prog, "SIGKILL");
    up();
    const ended = page.locator("[data-web-terminal=ended]:visible");
    await expect(ended).toContainText("这台设备上的 Alex 服务重启了，这个终端没能留下，里面的程序已经停了");
    await capture(page, "lost-with-service");
    await page.reload();
    await expect(ended).toContainText("这台设备上的 Alex 服务重启了");
    await ended.getByRole("button", { name: "关掉" }).click();
    await expect(page.getByText("「studio」上没有开着的终端")).toBeVisible();
  } finally {
    program.kill("SIGTERM");
    spawn("pkill", ["-f", "node terminal --stay " + dir]);
    await test.info().attach("device.log", { body: log, contentType: "text/plain" });
  }
});
