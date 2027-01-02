import { test as base, expect as plain } from "@playwright/test";
import { execFileSync, spawn } from "node:child_process";
import { createHash, randomUUID } from "node:crypto";
import { chmod, mkdir, mkdtemp, readFile, rm, writeFile, realpath } from "node:fs/promises";
import http from "node:http";
import https from "node:https";
import { homedir, tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { once } from "node:events";
import { DatabaseSync } from "node:sqlite";
import { devices, seed, tokenOf } from "./seed.js";

/** The box to write in draws Markdown, so it is no form control. Its value is the text as it was written and will be sent. */
export const expect = plain.extend({
  async toHaveValue(locator, want, { timeout = this.timeout } = {}) {
    const own = String(locator).includes("[role=textbox]");
    const is = own ? plain.poll(() => locator.evaluate((el) => el.value), { timeout }) : plain(locator);
    const how = own ? (want instanceof RegExp ? "toMatch" : "toBe") : "toHaveValue";
    try {
      await (this.isNot ? is.not : is)[how](want, ...(own ? [] : [{ timeout }]));
      return { pass: !this.isNot, message: () => `${locator} has this value` };
    } catch (e) {
      return { pass: this.isNot, message: () => `${locator}\n${e.message}` };
    }
  },
});

async function stop(child) {
  if (!child || child.exitCode !== null || child.signalCode !== null) return;
  const exit = once(child, "exit");
  child.kill("SIGTERM");
  const timer = setTimeout(() => child.kill("SIGKILL"), 6500);
  try { await exit; } finally { clearTimeout(timer); }
}

// Use a real HTTPS hop. A direct loopback request would bypass the production
// browser identity gate, even with a synthetic cookie.
export async function ownerHTTPS(home, options) {
  const token = randomUUID();
  const file = join(home, "owner-access.db");
  const db = new DatabaseSync(file);
  try {
    await chmod(file, 0o600);
    db.exec(
      "CREATE TABLE owner_tokens(id TEXT PRIMARY KEY,hash TEXT UNIQUE NOT NULL,expires_at INTEGER NOT NULL);CREATE TABLE owner_sessions(hash TEXT PRIMARY KEY,token_id TEXT NOT NULL REFERENCES owner_tokens(id),expires_at INTEGER NOT NULL)",
    );
    db.prepare("INSERT INTO owner_tokens VALUES('fixture',?,0)").run(createHash("sha256").update(token).digest("hex"));
  } finally { db.close(); }
  execFileSync("openssl", ["req", "-new", "-x509", "-newkey", "rsa:2048", "-nodes", "-subj", "/CN=localhost",
    "-days", "1", "-keyout", "test.key", "-out", "test.crt"], { ...options, stdio: "ignore" });
  const hop = { token };
  const proxy = https.createServer(
    { key: await readFile(join(home, "test.key")), cert: await readFile(join(home, "test.crt")) },
    (req, res) => {
      const forward = http.request(hop.hub + req.url, {
        method: req.method,
        headers: { ...req.headers, "x-forwarded-proto": "https", "x-forwarded-for": "192.0.2.5" },
      }, reply => {
        res.shouldKeepAlive = !hop.rested;
        res.writeHead(reply.statusCode, reply.headers);
        reply.pipe(res);
      });
      forward.on("error", () => {
        if (!res.headersSent) res.writeHead(502);
        res.end();
      });
      res.on("close", () => forward.destroy());
      req.pipe(forward);
    },
  );
  // A terminal on the page has a WebSocket of its own.
  proxy.on("upgrade", (req, socket, head) => {
    const forward = http.request(hop.hub + req.url, { headers: { ...req.headers, "x-forwarded-proto": "https", "x-forwarded-for": "192.0.2.5" } });
    const say = (reply) => socket.write(`HTTP/1.1 ${reply.statusCode} ${reply.statusMessage}\r\n` + reply.rawHeaders.reduce((all, x, i) => all + x + (i % 2 ? "\r\n" : ": "), "") + "\r\n");
    forward.on("upgrade", (reply, to, first) => {
      say(reply);
      socket.write(first);
      to.write(head);
      to.pipe(socket).pipe(to);
      for (const [one, other] of [[to, socket], [socket, to]]) one.on("error", () => other.destroy()).on("close", () => other.destroy());
    });
    forward.on("response", (reply) => { say(reply); socket.end(); });
    forward.on("error", () => socket.destroy());
    socket.on("error", () => forward.destroy());
    forward.end();
  });
  // Bound idle sockets to the fixture lifetime. Node's default 5 s + 1 s
  // timer can close an idle connection while the next assertion reuses it.
  // Scenarios that exercise a disconnect explicitly call rest() below.
  proxy.keepAliveTimeout = 0;
  proxy.listen(0, "127.0.0.1");
  await once(proxy, "listening");
  hop.origin = "https://127.0.0.1:" + proxy.address().port;
  // As after a while without requests: what comes next has to connect anew.
  hop.rest = () => { hop.rested = true; proxy.closeIdleConnections(); };
  hop.close = () => { proxy.closeAllConnections(); proxy.close(); };
  return hop;
}

// Never reuse an existing Hub or the operator's ALEX_HOME, even on retries.
export const test = base.extend({
  // "domain" reaches the same Hub the way the owner does every day: HTTPS, then sign in.
  entry: ["local", { option: true }],
  // The Hub's own time zone, for specs where it differs from the browser's.
  hubZone: [undefined, { option: true }],
  // Only scenarios for a pre-existing policy set this. A clean Hub keeps
  // its real default, including after a restart.
  initialPermission: [undefined, { option: true }],
  toolPath: [undefined, { option: true }],
  // A stand-in for the claude program. With it the local device offers cc as well.
  // One that does not come back from --version counts as stuck and gets no work.
  claude: [undefined, { option: true }],
  // The same for codex.
  codex: [undefined, { option: true }],
  // Two months of made-up conversations and four devices, instead of an empty library.
  volume: [false, { option: true }],
  // Whether the computer the Hub runs on takes work as well. Without it a test has
  // only the devices it connects itself, and none once they have left.
  here: [true, { option: true }],
  // A made-up screen for the devices, and where they write what is done with it. See internal/desktop/pretend.go.
  desktop: [false, { option: true }],
  // Whatever does not go to a stand-in never leaves this computer.
  sealed: [false, { option: true }],
  // Where else, besides the Hub's own directory, projects may be.
  roots: async ({}, use) => use([]),
  hubHome: async ({}, use) => {
    const home = await realpath(await mkdtemp(join(tmpdir(), "alex-ux-")));
    try { await use(home); } finally { await rm(home, { recursive: true, force: true }); }
  },
  site: async ({ hubHome: home, entry, hubZone, initialPermission, toolPath, claude, codex, volume, here, desktop, sealed, roots }, use, info) => {
    const binary = resolve(process.env.UX_BIN || "./bin/alex");
    const programs = Object.entries({ claude, codex }).filter(([, script]) => script);
    for (const [name, script] of programs) await writeFile(join(home, name), script, { mode: 0o700 });
    // The home is empty. A device without Chrome still has the browser that was fetched for it once.
    const browsers = process.env.PLAYWRIGHT_BROWSERS_PATH || join(homedir(), process.platform === "darwin" ? "Library/Caches/ms-playwright" : ".cache/ms-playwright");
    const options = { cwd: home, env: { PATH: (programs.length ? home + ":" : "") + (toolPath ?? process.env.PATH), HOME: home, TMPDIR: tmpdir(), ALEX_HOME: home, PLAYWRIGHT_BROWSERS_PATH: browsers, ...(hubZone && { TZ: hubZone }), ...(desktop && { ALEX_DESKTOP_PRETEND: join(home, "desktop.log") }), ...(sealed && { HTTPS_PROXY: "http://127.0.0.1:9" }) } };
    const others = new Map();
    let child, hop, log = "";
    try {
      execFileSync(binary, ["hub", "init"], options);
      if (volume) seed(home);
      await mkdir(join(home,"nodes","local"),{recursive:true});
      await writeFile(join(home,"nodes","local","project-roots.json"),JSON.stringify([home, ...roots]));
      if (entry === "domain") hop = await ownerHTTPS(home, options);
      const start = async (addr) => {
        const before = log.length;
        child = spawn(binary, ["hub", "serve", "--addr", addr, "--local-harnesses", ["fake", claude && "cc", codex && "codex"].filter(Boolean).join(","), "--local-node=" + here,
          ...(hop ? ["--owner-origin", hop.origin, "--trusted-proxy", "127.0.0.1/32"] : [])], options);
        child.stderr.on("data", chunk => { log += chunk; });
        // The Hub announces its bound port. Wake on that line instead of
        // sleeping through an already completed startup or restart.
        const server = child;
        return new Promise((resolve, reject) => {
          const timeout = setTimeout(() => done(null, new Error("Hub did not announce its port")), 7000);
          function done(url, error) {
            clearTimeout(timeout);
            server.stderr.off("data", check);
            server.off("exit", exited);
            server.off("error", failed);
            if (error) reject(error);
            else resolve(url);
          }
          function check() {
            const url = log.slice(before).match(/hub listening on (http:\/\/127\.0\.0\.1:\d+)\s/)?.[1];
            if (url) done(url);
          }
          function exited(code) { failed(new Error("Hub exited before listening: " + code)); }
          function failed(error) { done(null, error); }
          server.stderr.on("data", check);
          server.once("exit", exited);
          server.once("error", failed);
          check();
        });
      };
      const online = async (at) => (await (await fetch(at + "/api/v1/status")).json()).nodes_online;
      const url = await start("127.0.0.1:0");
      // Local registration usually follows the listening notice by a few
      // milliseconds. Only shorten the first retry, keeping the normal backoff.
      const pollOnline = () => expect.poll(() => online(url), { intervals: [35, 250, 500, 1000] });
      // The same data at the same address, as after an update. What is put into the data by hand
      // goes in between: a Hub that still runs writes over it.
      const restart = async (between) => {
        await stop(child);
        await between?.();
        await start(new URL(url).host);
        await pollOnline().toBeGreaterThanOrEqual(Number(here));
      };
      if (volume) for (const { id, name } of devices.filter((d) => d.name !== "local" && !d.away)) {
        const own = join(home, "devices", id);
        await mkdir(own, { recursive: true });
        others.set(id, spawn(binary, ["node", "up", "--hub-url", url, "--node-id", id, "--name", name, "--harnesses", "fake", "--token", tokenOf({ id })],
          { cwd: own, env: { ...options.env, HOME: own, ALEX_HOME: own }, stdio: "ignore" }));
      }
      await pollOnline().toBe(Number(here) + others.size);
      const setup = await fetch(url + "/api/v1/tiers/workhorse", {
        method: "PUT", headers: { Origin: url, "X-Alex-Web": "1" }, body: JSON.stringify({ candidates: [{ harness: "fake" }], is_default: true }),
      });
      expect(setup.ok).toBeTruthy();
      if (initialPermission) {
        const set = await fetch(url + "/api/v1/config", {
          method: "PATCH", headers: { Origin: url, "X-Alex-Web": "1", "Content-Type": "application/json" },
          body: JSON.stringify({ default_permission: initialPermission }),
        });
        expect(set.ok, await set.text()).toBeTruthy();
      }
      if (hop) hop.hub = url;
      await use({ url: hop?.origin ?? url, token: hop?.token, hub: url, leave: (id) => stop(others.get(id)), restart, rest: () => hop?.rest(), log: () => log }); // devices connect to hub
    } finally {
      hop?.close();
      await Promise.all([...others.values(), child].map(stop));
      await info.attach("hub.log", { body: log, contentType: "text/plain" });
    }
  },
  baseURL: async ({ site }, use) => use(site.url),
  ignoreHTTPSErrors: async ({ entry }, use) => use(entry === "domain"),
  storageState: async ({ site, playwright }, use) => {
    if (!site.token) return use(undefined);
    const visitor = await playwright.request.newContext({ baseURL: site.url, ignoreHTTPSErrors: true });
    const login = await visitor.post("/api/v1/auth/login", {
      headers: { Origin: site.url }, form: { access_token: site.token },
    });
    expect(login.ok()).toBeTruthy();
    const state = await visitor.storageState();
    await visitor.dispose();
    await use(state);
  },
  // Stands in for the owner's page, so it sends what the page sends.
  request: async ({ playwright, site }, use) => {
    const request = await playwright.request.newContext({ extraHTTPHeaders: { Origin: site.url, "X-Alex-Web": "1" } });
    await use(request);
    await request.dispose();
  },
  // Some other program, which does not say that it is the owner's page.
  outsider: async ({ playwright }, use) => {
    const outsider = await playwright.request.newContext();
    await use(outsider);
    await outsider.dispose();
  },
  page: async ({ page, baseURL }, use) => {
    const errors = [];
    page.on("pageerror", e => errors.push(e.message));
    await page.route("**/*", route => {
      const url = new URL(route.request().url());
      return url.origin === baseURL ? route.continue() : route.abort();
    });
    await use(page);
    expect(errors, "页面未捕获异常").toEqual([]);
    // A page that asks again and again may have asked just now. Nobody waits for that answer.
    await page.unrouteAll({ behavior: "ignoreErrors" });
  },
});

// A transition may be replaced when the selection or dialog size changes.
// The old Animation.finished rejects on cancellation. Sample the current set
// again after paint and wait for two quiet frames, not a stale promise.
export async function settledPanel(locator, { parentDialog = false } = {}) {
  await expect(locator).toBeVisible();
  await expect.poll(() => locator.evaluate(async (element, parentDialog) => {
    const root = parentDialog ? element.closest('[role="dialog"]') ?? element : element;
    for (let n = 0; n < 2; n++) {
      await new Promise(resolve => requestAnimationFrame(resolve));
      // 自己收起的一段是停着一帧一帧往前拨的，也算在动。
      // 跟着滚动走的不算，滚到哪就停在哪。
      if (!root.isConnected || root.getAnimations({ subtree: !parentDialog }).some(a => a.timeline === document.timeline &&
        (a.pending || a.playState === "running" || a.playState === "paused") && a.effect?.getComputedTiming().endTime !== Infinity
      )) return false;
    }
    return true;
  }, parentDialog), { message: "面板和替换后的动效都要停稳" }).toBe(true);
  await expect(locator).toBeVisible();
}

export async function capture(page, name) {
  const path = test.info().outputPath(name + ".png");
  await page.screenshot({ path });
  await test.info().attach(name, { path, contentType: "image/png" });
}

/** 桌面左栏菜单里的一项，写名字或者地址。收在「更多」里的先打开。 */
export async function inMenu(page, to) {
  // 设置是左下角的齿轮，菜单里不再列一遍。
  if (["设置", "Settings", "/settings"].includes(to)) return page.locator(".sb-dock").getByRole("link", to === "/settings" ? { name: /^(设置|Settings)$/ } : { name: to, exact: true });
  const nav = page.locator(".hm-nav"), link = to.startsWith("/") ? nav.locator(`a[href="${to}"]`) : nav.locator("a").filter({ hasText: new RegExp(`^${to}\\d*$`) });
  if (await link.evaluate((el) => !!el.closest("[inert]"))) {
    await nav.locator(".hm-nav-more").click();
    await expect(nav.locator(".hm-nav-more")).toHaveAttribute("aria-expanded", "true");
  }
  return link;
}
/** 不整页刷新地换一页。新对话不在桌面的菜单里：已经开着就切过去，没开就按加号。 */
export async function go(page, path) {
  if (path === "/c" && page.viewportSize().width >= 768) {
    const open = page.getByRole("tablist", { name: "打开着的" }).getByRole("tab", { name: "新对话", exact: true });
    const more = page.getByRole("button", { name: "新标签", exact: true });
    await (await open.count() ? open : await more.count() ? more : page.getByRole("button", { name: "新建对话", exact: true }).first()).click(); // 一格都没开时没有标签栏
  } else await (await inMenu(page, path)).click();
  await expect(page).toHaveURL(path);
}
/** 手机的底栏，和从它上面拉出来的「更多」。 */
export const bar = (page) => page.getByRole("navigation", { name: "页面", exact: true });
export async function openMore(page) {
  await bar(page).getByRole("button", { name: "更多", exact: true }).click();
  return page.getByRole("menu", { name: "更多", exact: true });
}
/** 调整菜单只列一级入口。用明确的名单，免得漏一项又多一项时数量碰巧相同。 */
export async function expectMenuChoices(panel) {
  const names = ["总台", ...(panel.page().viewportSize().width < 768 ? ["对话"] : []), "事项", "飞书", "项目", "知识库", "设备", "自动化", "运行", ...(panel.page().viewportSize().width < 768 ? ["设置"] : [])];
  await expect(panel.getByRole("switch")).toHaveCount(names.length);
  for (const name of names) {
    await expect(panel.getByRole("switch", { name: name + " 留在菜单里", exact: true })).toHaveCount(1);
  }
}

/** 从菜单去一页。桌面在左栏里，手机在底栏和「更多」里，归在设置里的从设置进，用量是运行那一页的一个视图。 */
export async function visit(page, name) {
  const exact = { name, exact: true }, phone = page.viewportSize().width < 768;
  if (name === "用量与额度") {
    await visit(page, "运行");
    await page.getByRole("tab", exact).click();
  } else if (name === "对话" && !phone) {
    await go(page, "/c");
  } else if (["渠道", "机器人档案", "模型"].includes(name)) {
    await visit(page, "设置");
    await chooseSetting(page, name === "模型" ? "模型" : "飞书");
    if (name === "机器人档案") await settingsSection(page, "bots", name);
  } else if (name === "仓库") {
    await visit(page, "设备");
    await page.locator("main").getByRole("tab", { name: /^仓库/ }).click();
  } else if (!phone) await (await inMenu(page, name)).click();
  else {
    await bar(page).waitFor();
    // 底栏的「对话」拉出那棵树，从那儿新开一条就到了对话页。
    if (name === "对话") {
      await bar(page).getByRole("button", exact).click();
      await page.getByRole("dialog", exact).getByRole("button", { name: "新建对话", exact: true }).click();
      const box = page.locator("main .composer-editor [role=textbox]:visible");
      await expect(box).toBeFocused();
      await box.evaluate((el) => el.blur()); // 收起键盘，底栏才回来
      // 键盘收放时底栏会短暂隐藏，链接仍在页面里。按归属判断，别把隐藏误认成收进了「更多」。
    } else if (await page.locator(".mob-bnav").getByRole("link", { ...exact, includeHidden: true }).count()) await bar(page).getByRole("link", exact).click();
    else {
      await (await openMore(page)).getByRole("menuitem", { name: new RegExp("^" + name) }).click();
      await expect(page.locator(".rsheet")).toHaveCount(0);
    }
  }
}
/** 搜索。桌面按 ⌘K，手机从「更多」里打开。 */
export const searchBox = (page) => page.getByPlaceholder(/^(搜一件事、一页，或者你说过的话|Find a task, a page, or something you said)$/);
export async function openSearch(page) {
  if (page.viewportSize().width < 768) await (await openMore(page)).getByRole("menuitem", { name: "搜索", exact: true }).click();
  else {
    // 页面还没画出来时按的键没有人收，之后等多久都打不开。
    await expect(page.locator("main").first()).toBeVisible();
    await page.keyboard.press("ControlOrMeta+k");
  }
  await expect(searchBox(page)).toBeFocused();
  return searchBox(page);
}
/** 有退出登录的那张菜单：桌面点左栏最下面的头像，手机是「更多」。 */
export async function openAccount(page) {
  if (page.viewportSize().width < 768) return openMore(page);
  await page.getByRole("button", { name: "外观和退出登录", exact: true }).click();
  return page.getByRole("menu", { name: "外观和退出登录", exact: true });
}
export const signOut = async (page) => (await openAccount(page)).getByRole("menuitem", { name: "退出登录", exact: true }).click();
/** 设备、飞书、登录出了事才写：桌面在左栏最下面，手机在右上角。平时都没有。 */
export const corner = (page) => page.locator(".sb .hm-now, .mob-top :is(.host-chip, .companion-top-pill), [data-remote-access]");
/** 桌面左栏最下面换深浅色。 */
export async function wear(page, name) {
  await page.getByRole("button", { name: /^外观(和退出登录)?$/ }).click();
  await page.getByRole("menuitemradio", { name, exact: true }).click();
}

// Which group of the settings each part is in.
const GROUP = { profile: "你", scope: "你", appearance: "界面", language: "界面", menu: "界面", identity: "助理", instructions: "助理", desk: "助理", permission: "助理",
  skills: "技能与工具", market: "技能与工具", mcp: "技能与工具", hooks: "技能与工具", login: "系统", backup: "系统", migration: "系统",
  tiers: "模型", executors: "模型", judge: "模型", feishu: "飞书", bots: "飞书", groups: "飞书", notice: "飞书", mine: "飞书" };
/** One group of the settings. On the phone its list is one step back from what is open. */
export async function chooseSetting(page, name) {
  const main = page.locator("main"), back = main.getByRole("button", { name: "设置", exact: true }), row = main.locator(".k-list").getByRole("button", { name, exact: true });
  await expect(back.or(row).first()).toBeVisible();
  if (await back.count()) await back.click();
  await main.locator(".k-list").getByRole("button", { name, exact: true }).click();
}

export async function settingsSection(page, key, label) {
  const main = page.locator("main"), tab = main.getByRole("tab", { name: label, exact: true });
  await expect(main.getByText("设置", { exact: true }).or(tab).first()).toBeVisible();
  if (!await tab.count()) await chooseSetting(page, GROUP[key]);
  await tab.click();
  await expect(tab).toHaveAttribute("aria-selected", "true");
  await expect(page).toHaveURL(new RegExp("/settings[?]section=" + key + "$"));
}

/** Opens a closed choice and takes one. */
export async function choose(page, box, name) {
  await box.click();
  await page.getByRole("option", { name, exact: true }).click();
}
const SKINS = { graphite: "Graphite", codex: "Codex", alex: "Alex", "night-owl": "Night Owl", og: "OG", "rose-pine": "Rosé Pine", "tokyo-night": "Tokyo Night", "vscode-plus": "VS Code Plus", github: "GitHub", custom: "自定义" };
export const skinName = (id) => SKINS[id] ?? id[0].toUpperCase() + id.slice(1);
/** The closed choice of a theme on the appearance page. */
export const skinOf = (page, mode) => page.locator(`[data-skin-preset="${mode}"]`);
export const wearSkin = (page, mode, id) => choose(page, skinOf(page, mode), skinName(id));

// What a stand-in was handed along with a [FAKE:NOTE], all of it: a list in the
// middle breaks it into several blocks.
export const handedOver = (page) => page.getByText(/^带来的记录：/).locator("xpath=..");

// What he says is read for the knowledge base by a model that costs money. A test that
// counts what was spent leaves that out.
export async function stopLearning(request) {
  const res = await request.post("/api/v1/settings/knowledge/learning", { headers: { "X-Alex-Web": "1" }, data: { Action: "settings", Config: { Paused: true, Hide: false, Limit: 300 } } });
  expect(res.ok(), await res.text()).toBeTruthy();
}

/** Rows on the settings tabs for skills, plugins, services and hooks, found by their name. */
export const kept = (page, name) => page.locator("main .k-row").filter({ has: page.getByRole("button", { name, exact: true, includeHidden: true }) });
/** Opens one from the side and gives back that pane. */
export async function openKept(page, name) {
  await kept(page, name).getByRole("button", { name, exact: true }).click();
  const pane = page.getByRole("dialog", { name, exact: true });
  await expect(pane).toBeVisible();
  return pane;
}
export async function closeKept(page) {
  // Whatever was asked on top of it has to be gone first.
  await expect(page.getByRole("dialog")).toHaveCount(1);
  await page.keyboard.press("Escape");
  await expect(page.getByRole("dialog")).toHaveCount(0);
}
/** One of a closed list, by its name. */
export async function pickFrom(page, label, name, within = page) {
  await within.getByRole("combobox", { name: label, exact: true }).click();
  await page.getByRole("option", { name }).first().click();
}
