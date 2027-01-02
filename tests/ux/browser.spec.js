import http from "node:http";
import { existsSync } from "node:fs";
import { appendFile, chmod, readdir, readFile, writeFile } from "node:fs/promises";
import { homedir } from "node:os";
import { join } from "node:path";
import { once } from "node:events";
import { chromium } from "@playwright/test";
import { test as base, expect as patient, capture } from "./fixture.js";

// An agent that does in its browser what the test writes down, line by line, until it says "end".
// The browser, and the program that drives it, are the real ones.
const claude = `#!/usr/bin/env node
const { readFileSync, appendFileSync, existsSync } = require("fs"), { spawn } = require("child_process");
const args = process.argv.slice(2), home = process.env.HOME, out = (it) => process.stdout.write(JSON.stringify(it) + "\\n");
if (args[0] === "--version") { console.log("2.1.0 (Claude Code)"); process.exit(); }
const config = args[args.indexOf("--mcp-config") + 1];
const { command, args: how } = JSON.parse(readFileSync(config, "utf8")).mcpServers.alexbrowser;
const mcp = spawn(command, how, { stdio: ["pipe", "pipe", "inherit"] }), waits = new Map();
let rest = "", n = 0;
mcp.stdout.on("data", (some) => {
  const lines = (rest + some).split("\\n"); rest = lines.pop();
  for (const line of lines) { const got = JSON.parse(line); waits.get(got.id)?.(got); }
});
const ask = (method, params) => new Promise((done) => { waits.set(++n, done); mcp.stdin.write(JSON.stringify({ jsonrpc: "2.0", id: n, method, params }) + "\\n"); });
(async () => {
  out({ type: "system", subtype: "init", session_id: "0b7a51c6-6f0e-4d7b-9d0c-1f2e3d4c5b6b" });
  await ask("initialize", { protocolVersion: "2025-03-26", capabilities: {}, clientInfo: { name: "fake", version: "1" } });
  mcp.stdin.write('{"jsonrpc":"2.0","method":"notifications/initialized"}\\n');
  const at = home + "/done", file = home + "/steps";
  for (;;) {
    const past = existsSync(at) ? readFileSync(at, "utf8").split("\\n").length - 1 : 0;
    const next = existsSync(file) && readFileSync(file, "utf8").split("\\n").slice(0, -1)[past];
    if (!next) { await new Promise((r) => setTimeout(r, 50)); continue; }
    const [name, input] = JSON.parse(next);
    if (name === "end") { appendFileSync(at, '"end"\\n'); break; }
    const id = "toolu_" + process.pid + "_" + past;
    out({ type: "assistant", message: { id: "msg_" + id, role: "assistant", content: [{ type: "tool_use", id, name: "mcp__alexbrowser__" + name, input }] } });
    const got = await ask("tools/call", { name, arguments: input });
    const text = (got.result?.content ?? []).map((it) => it.text ?? "").join("");
    out({ type: "user", message: { role: "user", content: [{ type: "tool_result", tool_use_id: id, content: text.slice(0, 2000) }] } });
    appendFileSync(at, JSON.stringify(text || JSON.stringify(got)) + "\\n");
  }
  out({ type: "result", result: "看完了" });
  process.exit();
})();
`;

const page = (body, title) => `<!doctype html><title>${title}</title><body style="margin:0;font:20px sans-serif">${body}`;
const test = base.extend({
  // A site that only lets somebody in after he has signed in.
  shop: async ({}, use) => {
    const seen = [];
    const server = http.createServer((req, res) => {
      const url = new URL(req.url, "http://shop"), name = /who=([^;]+)/.exec(req.headers.cookie ?? "")?.[1];
      res.setHeader("Content-Type", "text/html; charset=utf-8");
      if (url.pathname === "/ask") {
        res.end(page(`<button style="position:absolute;left:20px;top:20px;width:260px;height:50px" onclick="document.title=confirm('真的删掉？')?'删了':'留着'">删掉</button><textarea oninput="document.title=this.value" style="position:absolute;left:20px;top:90px;width:260px;height:80px;font-size:24px"></textarea>`, "要问的"));
      } else if (url.pathname === "/note") {
        // 写的字只有这家店收到，不进网址和标题：那两样本来就记在设备的浏览记录里。
        if (req.method === "POST") req.setEncoding("utf8").on("data", (some) => seen.push(some)).on("end", () => res.end());
        else res.end(page(`<textarea oninput="fetch('/note',{method:'POST',body:this.value})" style="position:absolute;left:20px;top:90px;width:260px;height:80px;font-size:24px"></textarea>`, "便条"));
      } else if (url.pathname === "/in") {
        seen.push(url.searchParams.get("name"));
        res.writeHead(303, { Location: "/orders", "Set-Cookie": "who=" + encodeURIComponent(url.searchParams.get("name")) + "; Path=/; HttpOnly" }).end();
      } else if (!name) {
        res.end(page(`<form action="/in"><input name="name" aria-label="名字" style="position:absolute;left:20px;top:20px;width:260px;height:50px;font-size:24px"><button style="position:absolute;left:20px;top:90px;width:260px;height:50px">登录</button></form>`, "请登录"));
      } else res.end(page(`<h1>${decodeURIComponent(name)} 的订单</h1><button onclick="document.title='点过了'">看一眼</button>`, "订单"));
    });
    server.listen(0, "127.0.0.1");
    await once(server, "listening");
    await use({ url: "http://127.0.0.1:" + server.address().port, seen });
    server.closeAllConnections();
    server.close();
  },
  agent: async ({ site, hubHome }, use) => {
    // It is the same program every time, so it need not be fetched into each home.
    await writeFile(join(hubHome, ".npmrc"), `cache=${process.env.npm_config_cache || join(homedir(), ".npm")}\nprefer-offline=true\n`);
    let n = 0;
    const done = async () => (existsSync(join(hubHome, "done")) ? (await readFile(join(hubHome, "done"), "utf8")).split("\n").slice(0, -1).map((it) => JSON.parse(it)) : []);
    // The browser outlives the Hub on purpose, but not the test.
    const at = join(hubHome, "nodes", "local", "browser", "keep.at");
    const quit = async () => { if (existsSync(at)) await new Promise(async (gone) => http.request({ socketPath: await readFile(at, "utf8"), path: "/quit", method: "POST" }, (res) => res.resume().on("end", gone)).on("error", gone).end()); };
    await use({
      quit,
      begin: async (name, input = {}) => { n++; await appendFile(join(hubHome, "steps"), JSON.stringify([name, input]) + "\n"); },
      done,
      does: async function (name, input) {
        await this.begin(name, input);
        await expect.poll(async () => (await done()).length, { timeout: 15_000, message: name }).toBe(n);
        return (await done()).at(-1);
      },
    });
    await quit();
  },
});
test.use({ claude, entry: "domain", actionTimeout: 8000 });
test.describe.configure({ timeout: 60_000 });
const expect = patient.configure({ timeout: 10_000 });

async function begun(page, request, prompt = "去店里看看") {
  expect((await request.put("/api/v1/tiers/workhorse", { data: { candidates: [{ harness: "cc" }], is_default: true } })).ok()).toBeTruthy();
  const sent = await request.post("/api/v1/chat/send", { data: { prompt, tier: "workhorse" } });
  expect(sent.ok(), await sent.text()).toBeTruthy();
  const { thread_id } = await sent.json();
  const { ways: { browser } } = await (await request.get("/api/v1/threads/" + thread_id)).json();
  base.skip(process.platform === "linux" && browser === "none", "这台 Linux 上没有 Chrome");
  await page.goto("/c/" + thread_id);
  return thread_id;
}
const panel = (page) => page.getByRole("region", { name: "浏览器", exact: true });
const tab = (page, name) => panel(page).getByRole("tab", { name });
/** Where on the picture a place of the page is. Nothing is scaled unless an agent asked for a size. */
const press = (page, x, y, touch) => {
  const picture = panel(page).locator("canvas");
  return touch ? picture.tap({ position: { x, y }, force: true }) : picture.click({ position: { x, y }, force: true });
};

test("它一用浏览器就展开，接过来登录再交还，它接着用同一个登录", async ({ page, request, shop, agent }) => {
  await begun(page, request);
  await expect(page.getByRole("button", { name: "浏览器", exact: true })).toBeVisible();
  await expect(panel(page)).toHaveCount(0);
  await agent.does("browser_navigate", { url: shop.url });
  await expect(panel(page)).toHaveAttribute("data-browser", "live");
  await expect(tab(page, "请登录")).toBeVisible();
  await expect(panel(page)).toHaveAttribute("data-drives", "true");
  await capture(page, "它在操作");

  await panel(page).getByRole("button", { name: "接管", exact: true }).click();
  await expect(panel(page)).toHaveAttribute("data-held", "true");
  await agent.begin("browser_snapshot");
  await press(page, 100, 45);
  await page.keyboard.type("lee");
  // 输入法写完一个词才给出来。
  await page.keyboard.insertText("老李");
  await capture(page, "在登录");
  await press(page, 100, 115);
  await expect(tab(page, "订单")).toBeVisible();
  expect(shop.seen).toEqual(["lee老李"]);
  expect((await agent.done()).length, "他接管着，它等着").toBe(1);
  await panel(page).getByRole("button", { name: "交还给 Alex", exact: true }).click();
  await expect.poll(async () => (await agent.done())[1], { message: "交还以后按现在的页面接着做" }).toContain("lee老李 的订单");

  // 收起以后这一轮不再弹出来，要看再点开。
  await panel(page).getByRole("button", { name: "收起浏览器" }).click();
  await expect(panel(page)).toHaveCount(0);
  await agent.does("browser_evaluate", { function: "() => document.querySelector('button').click()" });
  await page.waitForTimeout(1000);
  await expect(panel(page)).toHaveCount(0);
  await page.getByRole("button", { name: "浏览器", exact: true }).click();
  await expect(tab(page, "点过了")).toBeVisible();
  await agent.does("end");
  await expect(page.getByText("看完了")).toBeVisible();
  await expect(panel(page)).not.toHaveAttribute("data-drives", "true");
  await capture(page, "做完了");

  // 换一条对话：看不到上一条的标签，登录还在。
  await begun(page, request, "再去一次");
  expect(await agent.does("browser_navigate", { url: shop.url })).toContain("Page Title: 订单");
  await expect(panel(page)).toHaveAttribute("data-browser", "live");
  await expect(panel(page).getByRole("tab")).toHaveCount(1);
  await agent.does("end");
});

test("看得见它点在哪，网页弹出来问的能答，点一下画面就接过来，中文照输入法写进去", async ({ page, request, shop, agent }) => {
  await begun(page, request);
  await agent.does("browser_navigate", { url: shop.url + "/ask" });
  await expect(tab(page, "要问的")).toBeVisible();
  await agent.does("browser_click", { target: "button", element: "删掉" });
  await expect(panel(page).locator(".bw-cursor")).toBeVisible();
  await expect(panel(page).getByText("Alex 刚才：点击 删掉")).toBeVisible();
  const asks = panel(page).getByRole("alertdialog", { name: "网页在问" });
  await expect(asks).toContainText("真的删掉？");
  await capture(page, "网页在问");
  await panel(page).getByRole("button", { name: "接管", exact: true }).click();
  await asks.getByRole("button", { name: "取消" }).click();
  await expect(tab(page, "留着")).toBeVisible();
  await panel(page).getByRole("button", { name: "交还给 Alex" }).click();
  await agent.does("browser_evaluate", { function: "() => 1" });

  await panel(page).getByRole("button", { name: "接管浏览器", exact: true }).click({ position: { x: 300, y: 300 } });
  await expect(panel(page)).toHaveAttribute("data-held", "true");
  await press(page, 100, 120);
  const ime = await page.context().newCDPSession(page);
  for (const text of ["n", "ni", "ni hao"]) await ime.send("Input.imeSetComposition", { text, selectionStart: text.length, selectionEnd: text.length });
  await ime.send("Input.insertText", { text: "你好" });
  await expect(tab(page, "你好")).toBeVisible();
  await page.keyboard.press("Backspace");
  await page.keyboard.type("x");
  await expect(tab(page, "你x")).toBeVisible();
  await agent.begin("end");
});

test("自己打开网页：地址栏、新标签、后退、占满，刷新后还在", async ({ page, request, shop, agent }) => {
  await begun(page, request);
  await agent.does("end");
  await page.getByRole("button", { name: "浏览器", exact: true }).click();
  await expect(panel(page).getByText("还没有打开网页")).toBeVisible();
  await capture(page, "空着");
  const address = panel(page).getByRole("combobox", { name: "网址" });
  await address.fill(shop.url.replace("http://", ""));
  await address.press("Enter");
  await expect(tab(page, "请登录")).toBeVisible();
  await address.fill(shop.url + "/in?name=ann");
  await address.press("Enter");
  await expect(tab(page, "订单")).toBeVisible();
  await panel(page).getByRole("button", { name: "后退" }).click();
  await expect(panel(page).getByRole("button", { name: "前进" })).toBeEnabled();
  await press(page, 300, 300);
  await page.keyboard.press("ControlOrMeta+]");
  await expect(tab(page, "订单")).toBeVisible();
  await expect(panel(page).getByRole("button", { name: "后退" })).toBeEnabled();
  await page.keyboard.press("ControlOrMeta+l");
  await expect(address).toBeFocused();
  await panel(page).getByRole("button", { name: "打开新标签页" }).click();
  await expect(panel(page).getByRole("tab")).toHaveCount(2);
  await panel(page).getByRole("button", { name: "占满" }).click();
  await expect(page.getByRole("region", { name: "对话", exact: true })).toBeHidden();
  await capture(page, "占满");
  await panel(page).getByRole("button", { name: "和对话并排" }).click();
  await page.reload();
  await page.getByRole("button", { name: "浏览器", exact: true }).click();
  await expect(panel(page).getByRole("tab")).toHaveCount(2);
});

/** 本人平时用的 Chrome：登录过这家店，也登录过另一个站点，去过店里，收藏了一页。 */
async function hisChrome(home, shop) {
  const linux = process.platform === "linux";
  base.skip(!existsSync(linux ? "/opt/google/chrome/chrome" : "/Applications/Google Chrome.app"), "这台设备没有 Chrome");
  const data = join(home, ...(linux ? [".config", "google-chrome"] : ["Library", "Application Support", "Google", "Chrome"]));
  const chrome = await chromium.launchPersistentContext(data, { channel: "chrome" });
  const expires = Date.now() / 1000 + 9000;
  await chrome.addCookies([{ name: "who", value: encodeURIComponent("老李"), url: shop.url, expires }, { name: "who", value: "other", url: "http://else.test", expires }]);
  await chrome.pages()[0].goto(shop.url + "/orders");
  await chrome.pages()[0].waitForTimeout(500);
  await chrome.close();
  // 他有几个用户，上次用的是另一个。
  const state = JSON.parse(await readFile(join(data, "Local State"), "utf8"));
  Object.assign(state.profile, { last_used: "Profile 3", last_active_profiles: ["Profile 3"] });
  await writeFile(join(data, "Local State"), JSON.stringify(state));
  await writeFile(join(data, "Default", "Bookmarks"), JSON.stringify({ roots: { bookmark_bar: { type: "folder", name: "bar", children: [{ type: "url", name: "常买的", url: shop.url + "/mine" }] } } }));
  return data;
}

test("从自己的 Chrome 里挑一个站点导入，开着的网页马上是登录的，没挑的不带，书签和去过的写网址时找得到", async ({ page, request, shop, agent, hubHome }) => {
  const data = await hisChrome(hubHome, shop);
  await begun(page, request);
  await agent.does("browser_navigate", { url: shop.url });
  await agent.does("end");
  await expect(tab(page, "请登录")).toBeVisible();
  const open = async () => {
    await panel(page).getByRole("button", { name: "更多", exact: true }).click();
    await page.getByRole("menuitem", { name: "导入登录" }).click();
  };
  const dialog = page.getByRole("dialog", { name: "从你自己的浏览器导入登录" });

  // 系统不让读的时候说清去哪里打开，打开以后重试就行。
  await chmod(join(data, "Local State"), 0);
  await open();
  await expect(dialog).toContainText("完全磁盘访问权限");
  await expect(dialog.getByRole("button", { name: "导入", exact: true })).toBeDisabled();
  await capture(page, "没有授权");
  await chmod(join(data, "Local State"), 0o600);
  await dialog.getByRole("button", { name: "重试" }).click();

  // 什么都没替他选。
  await expect(dialog.getByRole("checkbox", { name: "127.0.0.1" })).not.toBeChecked();
  await expect(dialog.getByRole("checkbox", { name: "else.test" })).not.toBeChecked();
  await expect(dialog.getByRole("button", { name: "导入", exact: true })).toBeDisabled();
  await dialog.getByRole("checkbox", { name: "127.0.0.1" }).click();
  await dialog.getByRole("switch", { name: "浏览记录" }).click();
  await dialog.getByRole("switch", { name: "书签" }).click();
  await capture(page, "挑好了");
  await dialog.getByRole("button", { name: "导入", exact: true }).click();
  await expect(page.getByText("已导入：1 个站点的登录、浏览记录、书签")).toBeVisible();
  await expect(tab(page, "订单")).toBeVisible();

  const address = panel(page).getByRole("combobox", { name: "网址" });
  await panel(page).getByRole("button", { name: "打开新标签页" }).click();
  await expect(panel(page).getByRole("option", { name: "常买的" })).toBeVisible();
  await address.fill("orders");
  await expect(panel(page).getByRole("option", { name: "订单" })).toBeVisible();
  await capture(page, "写网址时的提示");
  await address.fill("常买");
  await expect(panel(page).getByRole("option")).toHaveCount(1);
  await address.press("ArrowDown");
  await address.press("Enter");
  await expect(address).toHaveValue(/\/mine$/);
  await expect(panel(page).getByRole("option")).toHaveCount(0);
});

test("不经过对话，从设备页打开浏览器：标签是设备自己的，离开再回来还在", async ({ page, request, shop, agent }) => {
  const [device] = (await (await request.get("/api/v1/nodes")).json()).nodes;
  base.skip(process.platform === "linux" && device.Ways.browser === "none", "这台 Linux 上没有 Chrome");
  await page.goto("/nodes/" + device.ID);
  const open = page.getByRole("region", { name: "连接" }).getByRole("button", { name: "打开浏览器" });
  await open.click();
  await expect(panel(page)).toHaveAttribute("data-browser", "live", { timeout: 20_000 });
  await expect(panel(page).getByRole("button", { name: "收起浏览器" })).toHaveCount(0);
  await panel(page).getByRole("combobox", { name: "网址" }).fill(shop.url);
  await page.keyboard.press("Enter");
  await expect(tab(page, "请登录")).toBeVisible();
  await capture(page, "device-browser");
  await page.getByRole("link", { name: "回到 " + device.Name }).click();
  await open.click();
  await expect(tab(page, "请登录")).toBeVisible();
  expect(shop.seen).toEqual([]);
});

test("在设备的浏览器里写的字和看到的画面，不进 Hub 的数据库、文件和日志", async ({ page, request, shop, agent, site, hubHome }) => {
  const [device] = (await (await request.get("/api/v1/nodes")).json()).nodes, words = "只写在网页里的一句话";
  base.skip(process.platform === "linux" && device.Ways.browser === "none", "这台 Linux 上没有 Chrome");
  const pictures = [];
  page.on("websocket", (ws) => ws.on("framereceived", ({ payload }) => { if (typeof payload !== "string" && payload.length > 2000) pictures.push(payload); }));
  await page.goto("/nodes/" + device.ID + "/browser");
  await expect(panel(page)).toHaveAttribute("data-browser", "live", { timeout: 20_000 });
  await panel(page).getByRole("combobox", { name: "网址" }).fill(shop.url + "/note");
  await page.keyboard.press("Enter");
  await expect(tab(page, "便条")).toBeVisible();
  await press(page, 100, 120);
  await page.keyboard.insertText(words);
  await expect.poll(() => shop.seen).toEqual([words]);
  await capture(page, "写进去了");
  await expect.poll(() => pictures.length).toBeGreaterThan(0);
  await page.goto("/nodes/" + device.ID);
  await agent.quit(); // 它收尾时才写下开着哪些网页
  await expect.poll(() => existsSync(join(hubHome, "nodes", "local", "browser", "open.json"))).toBe(true);

  // 画面取中间一段认，原样的和 base64 的都算。
  const parts = pictures.flatMap((it) => { const some = it.subarray(900, 960); return [some, some.toString("base64")]; });
  const keeps = (raw) => raw.includes(words) || raw.includes(JSON.stringify(words)) || raw.includes(encodeURIComponent(words)) || parts.some((it) => raw.includes(it));
  // Chrome 自己的用户资料不归 Alex 管。旁边由 Alex 写的照查：开着的网页、浏览记录、登录。
  const own = join(hubHome, "nodes", "local", "browser", "owner") + "/", found = [], read = [];
  for (const file of await readdir(hubHome, { recursive: true, withFileTypes: true })) {
    const at = join(file.parentPath, file.name);
    if (!file.isFile() || at.startsWith(own)) continue;
    const raw = await readFile(at).catch(() => undefined);
    if (raw) read.push(at.slice(hubHome.length + 1));
    if (raw && keeps(raw)) found.push(read.at(-1));
  }
  expect(read).toEqual(expect.arrayContaining(["alex.db", "nodes/local/browser/open.json", "nodes/local/browser/places.db"]));
  if (keeps(Buffer.from(site.log()))) found.push("Hub 的日志");
  expect(found).toEqual([]);
});

test("没有能导入的浏览器，就说没有", async ({ page, request, agent }) => {
  await begun(page, request);
  await page.getByRole("button", { name: "浏览器", exact: true }).click();
  await panel(page).getByRole("button", { name: "从你的浏览器导入登录" }).click();
  await expect(page.getByRole("dialog")).toContainText("这台设备上没有用过 Chrome 这类浏览器");
});

test.describe("手机", () => {
  test.use({ viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true });
  test("它要人登录，从输入框上面过去，点着写着登录好，做好了就回到对话", async ({ page, request, shop, agent }) => {
    await begun(page, request);
    await agent.does("browser_navigate", { url: shop.url });
    await expect(page.locator("[data-browser-hint]")).toContainText("Alex 正在用浏览器");
    await agent.does("browser_hand_over", { what: "登录这家店" });
    await agent.does("end");
    await expect(page.locator("[data-browser-hint]")).toContainText("Alex 等你在浏览器里操作");
    await capture(page, "要登录");
    await page.getByRole("button", { name: "去操作" }).tap();
    await expect(panel(page).getByText("等你：登录这家店")).toBeVisible();
    await press(page, 100, 45, true);
    await panel(page).getByRole("button", { name: "键盘" }).tap();
    await expect(panel(page).getByRole("textbox", { name: "在网页里输入" })).toBeFocused();
    await page.keyboard.insertText("老李");
    await capture(page, "写好了");
    await press(page, 100, 115, true);
    await expect.poll(() => shop.seen).toEqual(["老李"]);
    await expect(tab(page, "订单")).toBeVisible();
    await capture(page, "登录好了");
    await panel(page).getByRole("button", { name: "做好了" }).tap();
    await expect(panel(page)).toHaveCount(0);
    await expect(page.getByText("浏览器交还给你了，接着做")).toBeVisible();
    expect(await agent.does("browser_snapshot")).toContain("老李 的订单");
    await agent.does("end");
  });
});
