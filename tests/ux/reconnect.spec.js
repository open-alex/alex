import { test as base, expect } from "@playwright/test";
import { execFileSync, spawn } from "node:child_process";
import { createHash, randomUUID } from "node:crypto";
import { once } from "node:events";
import { chmod, mkdtemp, readFile, realpath, rm } from "node:fs/promises";
import http from "node:http";
import https from "node:https";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { DatabaseSync } from "node:sqlite";
import { settingsSection } from "./fixture.js";

const LIVE = "/api/v1/events";
const ACCESS = "/api/v1/web/access";

// 和本人每天用的一样：浏览器走 HTTPS 域名，中间隔一层反向代理。Hub 真的停掉再启动；
// 停着的时候代理自己就回 502，badGateways 让它在 Hub 起来后再多回几次。
const test = base.extend({
  site: async ({}, use, info) => {
    const home = await realpath(await mkdtemp(join(tmpdir(), "alex-reconnect-")));
    const binary = resolve(process.env.UX_BIN || "./bin/alex");
    const options = { cwd: home, env: { PATH: process.env.PATH, HOME: home, TMPDIR: tmpdir(), ALEX_HOME: home } };
    const accounts = (work) => {
      const db = new DatabaseSync(join(home, "owner-access.db"));
      try { return work(db); } finally { db.close(); }
    };
    const site = { token: randomUUID(), badGateways: 0, live: new Set(), asked: [], all: [] };
    let hub, proxy, log = "";
    site.stop = async () => {
      if (!hub || hub.exitCode !== null || hub.signalCode !== null) return;
      const exit = once(hub, "exit");
      hub.kill("SIGTERM");
      const timer = setTimeout(() => hub.kill("SIGKILL"), 6500);
      try { await exit; } finally { clearTimeout(timer); }
    };
    site.start = async () => {
      let out = "";
      hub = spawn(binary, ["hub", "serve", "--addr", "127.0.0.1:0", "--owner-origin", site.origin,
        "--trusted-proxy", "127.0.0.1/32", "--local-harnesses", "fake"], options);
      hub.stderr.on("data", (chunk) => { out += chunk; log += chunk; });
      const address = () => out.match(/hub listening on (http:\/\/127\.0\.0\.1:\d+)/)?.[1];
      await expect.poll(address).toBeTruthy();
      site.desktop = address();
      await expect.poll(async () => (await (await fetch(site.desktop + "/api/v1/status")).json()).nodes_online).toBe(1);
    };
    // 坐在 Hub 那台电脑前用网页操作：不经过代理。
    site.post = async (path, body) => {
      const res = await fetch(site.desktop + path, {
        method: "POST", headers: { Origin: site.desktop, "X-Alex-Web": "1" }, body: JSON.stringify(body),
      });
      expect(res.ok, path + " " + res.status).toBe(true);
      return res.json();
    };
    site.say = (thread, prompt) => site.post("/api/v1/chat/send", { thread_id: thread, prompt });
    site.expire = () => accounts((db) => db.exec("DELETE FROM owner_sessions"));
    site.cut = () => { for (const stream of site.live) stream.res.destroy(); };
    try {
      execFileSync(binary, ["hub", "init"], options);
      accounts((db) => {
        db.exec("CREATE TABLE owner_tokens(id TEXT PRIMARY KEY,hash TEXT UNIQUE NOT NULL,expires_at INTEGER NOT NULL);CREATE TABLE owner_sessions(hash TEXT PRIMARY KEY,token_id TEXT NOT NULL REFERENCES owner_tokens(id),expires_at INTEGER NOT NULL)");
        db.prepare("INSERT INTO owner_tokens VALUES('fixture',?,0)").run(createHash("sha256").update(site.token).digest("hex"));
      });
      await chmod(join(home, "owner-access.db"), 0o600);
      execFileSync("openssl", ["req", "-new", "-x509", "-newkey", "rsa:2048", "-nodes", "-subj", "/CN=localhost",
        "-days", "1", "-keyout", "test.key", "-out", "test.crt"], { ...options, stdio: "ignore" });
      proxy = https.createServer(
        { key: await readFile(join(home, "test.key")), cert: await readFile(join(home, "test.crt")) },
        (req, res) => {
          const ask = { path: req.url, status: 0, at: Date.now() };
          site.all.push(ask);
          if (site.hole) return; // 请求收下了，永远没有回音
          if (site.refuse && req.url.startsWith("/api/v1/")) {
            ask.status = 502;
            res.writeHead(502, { "content-type": "text/html" });
            return res.end("<html><h1>502 Bad Gateway</h1></html>");
          }
          if (req.url === LIVE || req.url === ACCESS) site.asked.push(ask);
          const fail = () => {
            ask.status = 502;
            if (!res.headersSent) res.writeHead(502);
            res.end();
          };
          if (req.url === LIVE && site.badGateways > 0) {
            site.badGateways--;
            return fail();
          }
          const forward = http.request(site.desktop + req.url, {
            method: req.method,
            headers: { ...req.headers, "x-forwarded-proto": "https", "x-forwarded-for": "192.0.2.5" },
          }, (reply) => {
            ask.status = reply.statusCode;
            res.writeHead(reply.statusCode, reply.headers);
            reply.pipe(res);
            if (req.url !== LIVE || reply.statusCode !== 200) return;
            // silence 只断上游那一头，浏览器收不到任何断开的信号，和手机换网络时一样。
            const stream = { res, silence: () => { stream.silent = true; forward.destroy(); } };
            site.live.add(stream);
            res.on("close", () => site.live.delete(stream));
            reply.on("close", () => { if (!stream.silent) res.destroy(); });
          });
          forward.on("error", () => { if (!res.headersSent) fail(); });
          res.on("close", () => forward.destroy());
          req.pipe(forward);
        },
      );
      proxy.listen(0, "127.0.0.1");
      await once(proxy, "listening");
      site.origin = "https://127.0.0.1:" + proxy.address().port;
      await site.start();
      const tier = await fetch(site.desktop + "/api/v1/tiers/workhorse", {
        method: "PUT", body: JSON.stringify({ candidates: [{ harness: "fake" }], is_default: true }),
      });
      expect(tier.ok).toBe(true);
      await use(site);
    } finally {
      proxy?.closeAllConnections();
      proxy?.close();
      await site.stop();
      await info.attach("hub.log", { body: log, contentType: "text/plain" });
      await rm(home, { recursive: true, force: true });
    }
  },
  page: async ({ page }, use) => {
    const errors = [];
    page.on("pageerror", (e) => errors.push(e.message));
    await use(page);
    expect(errors, "页面未捕获异常").toEqual([]);
    await page.goto("about:blank");
  },
});
test.use({ ignoreHTTPSErrors: true, trace: "off" });

const button = (page, name) => page.getByRole("button", { name, exact: true });
const box = (page) => page.locator("main textarea:visible");
const said = (page, text) => page.locator("[data-user-message]").filter({ hasText: text });
const answer = (page, text) => page.locator("[data-turn-answer]").filter({ hasText: "ack: " + text });
const waitLive = (site, n = 1) => expect.poll(() => site.live.size, { timeout: 35000 }).toBe(n);
const shot = (page, name) => page.screenshot({ path: test.info().outputPath(name + ".png") });

// 无头浏览器的页面一直算在前台，这里只能把切走、切回的信号发给页面；真手机要另外验。
const show = (page, state, online) => page.evaluate(([state, online]) => {
  if (online) window.dispatchEvent(new Event("online"));
  Object.defineProperty(document, "visibilityState", { value: state, configurable: true });
  document.dispatchEvent(new Event("visibilitychange", { bubbles: true }));
}, [state, online]);

async function login(page, site) {
  await page.getByLabel("访问令牌").fill(site.token);
  await button(page, "登录").click();
}

async function chat(page, site, first) {
  await page.goto(site.origin + "/c");
  await login(page, site);
  await box(page).fill(first);
  await button(page, "发送消息").click();
  await expect(answer(page, first)).toBeVisible();
  // 刷新或重新打开都会丢掉这个记号。
  await page.evaluate(() => { window.untouched = true; });
  return page.url().split("/").pop();
}

test("手机开着对话，Hub 重启、代理回了几次 502，不刷新也能看到电脑上接着说的话", async ({ page, site }) => {
  test.setTimeout(90000);
  await page.setViewportSize({ width: 390, height: 844 });
  const thread = await chat(page, site, "先记一句");
  await waitLive(site);

  await site.stop();
  site.asked.length = 0;
  await expect.poll(() => site.asked.some((r) => r.status === 502), { timeout: 15000 }).toBe(true);
  site.badGateways = 2;
  await site.start();
  await site.say(thread, "电脑上接着说");
  await expect(answer(page, "电脑上接着说")).toBeVisible({ timeout: 35000 });
  await expect(said(page, "电脑上接着说")).toHaveCount(1);
  expect(site.badGateways).toBe(0);

  // 自己再说一句，做完就停，不会一直显示在忙。
  await box(page).fill("手机上再说一句");
  await button(page, "发送消息").click();
  await expect(answer(page, "手机上再说一句")).toBeVisible();
  await expect(page.locator("[data-live-activity]")).toHaveCount(0);
  await shot(page, "phone-after-restart");
  expect(await page.evaluate(() => window.untouched)).toBe(true);
  await waitLive(site);
});

test("电脑开着项目页，断开那会儿新建的项目，接上以后自己出现", async ({ page, site }) => {
  test.setTimeout(60000);
  await page.goto(site.origin + "/projects");
  await login(page, site);
  await expect(button(page, "新建项目")).toBeVisible();
  await waitLive(site);
  await page.evaluate(() => { window.untouched = true; });

  site.badGateways = 2;
  site.cut();
  await expect.poll(() => site.live.size).toBe(0);
  await site.post("/api/v1/projects", { name: "断开时建的项目" });
  await expect(page.getByText("断开时建的项目").first()).toBeVisible({ timeout: 35000 });
  await waitLive(site);
  await shot(page, "projects-after-reconnect");
  expect(await page.evaluate(() => window.untouched)).toBe(true);
});

for (const width of [390, 1440]) {
  test(width + "px 登录过期就不再重连并写明，别的标签页登录过就自己接上，也能当场重新登录", async ({ page, site, context }) => {
    test.setTimeout(90000);
    await page.setViewportSize({ width, height: 844 });
    const thread = await chat(page, site, "过期前的一句");
    await box(page).fill("写到一半的话");
    const bar = page.locator("[data-remote-access]");
    const expireAndCut = async () => {
      site.asked.length = 0;
      site.expire();
      site.cut();
      await expect(bar).toContainText("登录已过期", { timeout: 15000 });
      await expect(bar).not.toContainText("已登录");
    };

    await expireAndCut();
    await shot(page, "expired-" + width);
    const tries = site.asked.length;
    await page.waitForTimeout(6000);
    expect(site.asked.length, "过期后不再重连").toBe(tries);
    expect(site.asked.filter((r) => r.path === LIVE)).toEqual([]);

    const other = await context.newPage();
    await other.goto(site.origin + "/projects");
    await login(other, site);
    await expect(button(other, "新建项目")).toBeVisible();
    await other.close();
    await show(page, "hidden");
    await show(page, "visible");
    await expect(bar).toContainText("已登录 · 本人");
    await waitLive(site);
    await site.say(thread, "登录后从电脑说的");
    await expect(answer(page, "登录后从电脑说的")).toBeVisible();
    expect(await page.evaluate(() => window.untouched)).toBe(true);

    await expireAndCut();
    await button(page, "重新登录").click();
    await login(page, site);
    await expect(page).toHaveURL(site.origin + "/c/" + thread);
    await expect(answer(page, "登录后从电脑说的")).toBeVisible();
    await expect(box(page)).toHaveValue("写到一半的话");
    await expect(button(page, "退出登录")).toBeVisible();
    await waitLive(site);
  });
}

test("手机切到后台时连接悄悄断了，回来马上接上", async ({ page, site }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await page.clock.install();
  const thread = await chat(page, site, "切走之前的一句");
  await waitLive(site);
  await show(page, "hidden");
  // 手机睡着时定时器全停，只有钟表在走。睡前积压的消息醒来那一刻才送到，看着像连接还活着。
  await page.clock.setSystemTime(Date.now() + 10 * 60_000);
  await site.say(thread, "切走时电脑上说的");
  await expect(answer(page, "切走时电脑上说的")).toBeVisible();
  const [phone] = site.live;
  phone.silence();
  await show(page, "visible");
  // 切回来那一下本来就会重读一次，等它过去，之后的话只能靠实时更新。
  await page.waitForTimeout(2000);
  await site.say(thread, "回来以后电脑上说的");
  await expect(answer(page, "回来以后电脑上说的")).toBeVisible();
  expect(site.live.has(phone)).toBe(false);
  expect(site.live.size).toBe(1);
  expect(await page.evaluate(() => window.untouched)).toBe(true);
});

test("页面一直开着没动，连接悄悄断了会自己发现；好好的连接再安静也不重连", async ({ page, site, context }) => {
  test.setTimeout(90000);
  const thread = await chat(page, site, "离开座位前的一句");
  await waitLive(site);
  const [dead] = site.live;
  const other = await context.newPage();
  await other.goto(site.origin + "/c/" + thread);
  await expect(answer(other, "离开座位前的一句")).toBeVisible();
  await waitLive(site, 2);
  const [, healthy] = site.live;
  dead.silence();
  await page.waitForTimeout(40_000);
  await site.say(thread, "过了一会儿电脑上说的");
  await expect(answer(page, "过了一会儿电脑上说的")).toBeVisible();
  await expect(answer(other, "过了一会儿电脑上说的")).toBeVisible();
  expect(site.live.has(dead)).toBe(false);
  expect(site.live.has(healthy)).toBe(true);
  expect(site.live.size).toBe(2);
});

test("反复断网、切走又回来，始终只留一条连接，一句话只出现一次", async ({ page, site, context }) => {
  test.setTimeout(60000);
  const thread = await chat(page, site, "断网之前的一句");
  await waitLive(site);
  for (let i = 0; i < 4; i++) {
    await context.setOffline(true);
    if (i % 2) site.cut();
    await context.setOffline(false);
    // 手机解锁时，网络恢复和回到前台会在同一刻到。
    await show(page, "hidden");
    await show(page, "visible", true);
  }
  // Chrome 挂断刚接通的连接时会先空读最多 5 秒，等它过去再数。
  await page.waitForTimeout(6000);
  expect(site.live.size).toBe(1);
  await site.say(thread, "网络稳定后说的");
  await expect(answer(page, "网络稳定后说的")).toBeVisible();
  await expect(answer(page, "网络稳定后说的")).toHaveCount(1);
  await expect(said(page, "网络稳定后说的")).toHaveCount(1);
  expect(await page.evaluate(() => window.untouched)).toBe(true);
});

// 断开一次，接上以后这个接口再失败几次，和代理还没恢复好时一样。
async function cutAndFail(page, site, path, times) {
  let failed = 0;
  await page.route(site.origin + path, (r) => {
    failed++;
    return r.fulfill({ status: 502, body: "代理还没恢复" });
  }, { times });
  await waitLive(site);
  site.cut();
  await expect.poll(() => failed, { timeout: 15000 }).toBe(times);
  await page.waitForTimeout(500); // 页面若会因此换掉内容，这时已经换了
}

test("设置写到一半断开过，接上后有一次没读到，写好的字都还在，也能保存", async ({ page, site }) => {
  await page.goto(site.origin + "/settings");
  await login(page, site);
  const preferences = page.getByRole("textbox", { name: "沟通偏好", exact: true });
  const instructions = page.getByRole("textbox", { name: "Markdown 指令" });
  await preferences.fill("写到一半的偏好");
  await settingsSection(page, "instructions", "全局指令");
  await instructions.fill("写到一半的指令");
  await cutAndFail(page, site, "/api/v1/settings", 1);
  await shot(page, "settings-after-failed-read");
  await expect(instructions).toHaveValue("写到一半的指令");
  await settingsSection(page, "profile", "个人档案");
  await expect(preferences).toHaveValue("写到一半的偏好");
  await button(page, "保存设置").click();
  await expect(page.getByRole("status")).toContainText("已保存");
});

test("事项开着时断开过，接上后没读到列表或详情，页面不会被换掉", async ({ page, site }) => {
  test.setTimeout(60000);
  const { mission } = await site.post("/api/v1/missions", { title: "核对发布清单", goal: "核对发布清单" });
  await page.goto(site.origin + "/missions/" + mission.ID);
  await login(page, site);
  const chats = button(page, "相关对话");
  await chats.click();
  for (const path of ["/api/v1/missions", "/api/v1/missions/" + mission.ID]) {
    await cutAndFail(page, site, path, 2);
    await expect(chats).toHaveAttribute("aria-pressed", "true");
  }
});

test("连接总是刚接上就断，重连越来越慢；稳定一阵后再断，又马上接上", async ({ page, site }) => {
  test.setTimeout(60000);
  await chat(page, site, "先记一句");
  await waitLive(site);
  site.asked.length = 0;
  const opened = () => site.asked.filter((r) => r.path === LIVE && r.status === 200).length;
  const seen = new Set();
  const cutter = setInterval(() => {
    for (const stream of site.live) {
      if (seen.has(stream)) continue;
      seen.add(stream);
      setTimeout(() => stream.res.destroy(), 300);
    }
  }, 20);
  await page.waitForTimeout(7000);
  clearInterval(cutter);
  expect(opened()).toBeLessThanOrEqual(3);

  // Hub 每 15 秒报一次平安，收到过一次才算稳定。
  await expect.poll(() => [...site.live].some((s) => !seen.has(s)), { timeout: 10000 }).toBe(true);
  await page.waitForTimeout(15_500);
  site.cut();
  await expect.poll(() => site.live.size).toBe(0);
  await expect.poll(() => site.live.size, { timeout: 3000 }).toBe(1);
});

const savedDrafts = (page) => page.evaluate(() => Object.keys(sessionStorage).filter((k) => k.startsWith("alex.draft.")));

test("登录其实已经过期，点退出登录也能回到登录页，没发的字清掉", async ({ page, site }) => {
  await chat(page, site, "退出前的一句");
  await box(page).fill("还没发的私密草稿");
  // 页面还没来得及发现过期。发现了按钮就是“重新登录”，字要留着。
  await page.route(site.origin + ACCESS, (r) => r.abort());
  site.expire();
  await button(page, "退出登录").click();
  await expect(page.getByLabel("访问令牌")).toBeVisible();
  expect(await savedDrafts(page)).toEqual([]);
});

test("一个标签页退出登录，另一个也回到登录页，两边没发的字都清掉", async ({ page, site, context }) => {
  const thread = await chat(page, site, "两个标签页都开着");
  const other = await context.newPage();
  await other.goto(site.origin + "/c/" + thread);
  await expect(answer(other, "两个标签页都开着")).toBeVisible();
  await box(page).fill("第一页的私密草稿");
  await box(other).fill("第二页的私密草稿");
  await button(page, "退出登录").click();
  for (const tab of [page, other]) {
    await expect(tab.getByLabel("访问令牌")).toBeVisible();
    expect(await savedDrafts(tab)).toEqual([]);
  }
  await login(other, site);
  await expect(other).toHaveURL(site.origin + "/c/" + thread);
  await expect(box(other)).toBeEnabled();
  await expect(box(other)).toHaveValue("");
});

test("在设置的技能一栏登录过期，重新登录后还在这一栏", async ({ page, site }) => {
  const skills = site.origin + "/settings?section=skills";
  await page.goto(skills);
  await login(page, site);
  await expect(page).toHaveURL(skills);
  await expect(button(page, "导入技能")).toBeVisible();
  await waitLive(site);
  site.expire();
  site.cut();
  await button(page, "重新登录").click();
  await login(page, site);
  await expect(page).toHaveURL(skills);
  await expect(button(page, "导入技能")).toBeVisible();
});

const lost = (page) => page.locator("[data-connection-lost]");

for (const width of [390, 1440]) {
  test(width + "px 首页开着时断开，顶部写明下面是几点的内容，接上自己消失，断开那会儿的事也补上", async ({ page, site }) => {
    test.setTimeout(90000);
    await page.setViewportSize({ width, height: 844 });
    await page.goto(site.origin + "/");
    await login(page, site);
    await site.say("", "先记一句");
    const row = (text) => page.locator('main a[href^="/c/thr_"]').filter({ hasText: text });
    await expect(row("先记一句")).toBeVisible();
    await waitLive(site);
    await expect(lost(page)).toHaveCount(0);
    const before = await page.locator("[data-remote-access]").boundingBox();

    await site.stop();
    await expect(lost(page)).toHaveText(/^连不上 Alex，下面是 \d\d:\d\d 的内容，正在重连$/, { timeout: 15000 });
    await expect(row("先记一句")).toBeVisible();
    expect((await page.locator("[data-remote-access]").boundingBox()).height, "提示就在登录条里，下面的内容不跳").toBe(before.height);
    await expect(button(page, "退出登录")).toBeHidden();
    await shot(page, "lost-" + width);
    // 断着的时候点开别的页，也只说没读到。
    if (width === 1440) {
      await page.getByRole("link", { name: "项目", exact: true }).click();
      await expect(page.locator("main")).toContainText("没读到");
      await expect(page.locator("main")).not.toContainText("把相关工作放进一个项目");
      await shot(page, "lost-projects");
      await page.goBack();
    }

    await site.start();
    await site.say("", "断开后电脑上说的");
    await expect(lost(page)).toHaveCount(0, { timeout: 35000 });
    await expect(row("断开后电脑上说的")).toBeVisible({ timeout: 35000 });
    await expect(button(page, "退出登录")).toBeVisible();
  });
}

test("手机没信号时一样写明，有信号自己消失", async ({ page, site, context }) => {
  test.setTimeout(60000);
  await page.setViewportSize({ width: 390, height: 844 });
  await chat(page, site, "没信号之前的一句");
  await waitLive(site);
  await context.setOffline(true);
  site.cut();
  await expect(lost(page)).toContainText("连不上 Alex", { timeout: 15000 });
  await context.setOffline(false);
  await expect(lost(page)).toHaveCount(0, { timeout: 15000 });
});

test("登录过期不说成连不上", async ({ page, site }) => {
  test.setTimeout(60000);
  await chat(page, site, "过期前的一句");
  await waitLive(site);
  site.expire(); // 实时更新还连着，只有读取被拒
  await expect(page.locator("[data-remote-access]")).toContainText("登录已过期", { timeout: 20000 });
  await expect(lost(page)).toHaveCount(0);
});

test("各页读不到时都写没读到，不写成没有，重试能读回来", async ({ page, site }) => {
  test.setTimeout(120000);
  await page.goto(site.origin + "/");
  await login(page, site);
  await expect(page.getByText("现在的进度")).toBeVisible();
  const nothing = /暂无|还没有|尚未|当前没有|没有未完结|没有需要|未接入|未开启|找不到|把一次讨论|把相关工作|没有匹配|没有可用|没有人|\b0\/0\b|0 启用|0 触发器|boom/;
  const api = (url) => url.pathname.startsWith("/api/v1/") && ![LIVE, ACCESS].includes(url.pathname);
  const wrong = [];
  for (const path of ["/", "/progress", "/missions", "/projects", "/nodes", "/models", "/repositories", "/channels", "/knowledge", "/telemetry"]) {
    await page.route(api, (r) => r.fulfill({ status: 500, body: "boom" }));
    await page.goto(site.origin + path);
    const retry = page.locator("main").getByRole("button", { name: "重试" });
    const offered = await retry.first().waitFor({ timeout: 6000 }).then(() => true, () => false);
    await shot(page, "unread" + path.replace("/", "-"));
    const text = await page.locator("main").innerText();
    if (nothing.test(text)) wrong.push(path + " 写成 " + text.match(nothing)[0]);
    await page.unroute(api);
    if (!offered) {
      wrong.push(path + " 没有重试");
      continue;
    }
    await expect(async () => {
      if (await retry.count()) await retry.first().click({ timeout: 500 });
      expect(await page.locator("main").innerText()).not.toMatch(/没读到|boom/);
    }).toPass({ timeout: 10000 });
  }
  expect(wrong).toEqual([]);
});

test("请求发出去一直没有回音，三十秒内写明连不上，通了以后自己接上", async ({ page, site }) => {
  test.setTimeout(150000);
  await page.goto(site.origin + "/");
  await login(page, site);
  await waitLive(site);
  await page.waitForTimeout(3000);
  site.hole = true;
  for (const stream of site.live) stream.silence();
  await expect(lost(page)).toHaveText(/^连不上 Alex，下面是 \d\d:\d\d 的内容，正在重连$/, { timeout: 30000 });
  await shot(page, "no-answer");
  // 断着的时候点开没去过的一页，通了以后要读得到。
  await page.getByRole("link", { name: "项目", exact: true }).click();
  await page.waitForTimeout(12000);
  await expect(lost(page)).toBeVisible();
  site.hole = false;
  await site.post("/api/v1/projects", { name: "没有回音时建的项目" });
  await expect(lost(page)).toHaveCount(0, { timeout: 60000 });
  await expect(page.getByText("没有回音时建的项目").first()).toBeVisible({ timeout: 60000 });
});

test("登录过期后在另一个窗口登录，这个窗口自己接上实时更新，断开那会儿的也补上", async ({ page, site, context }) => {
  test.setTimeout(90000);
  await page.goto(site.origin + "/");
  await login(page, site);
  await waitLive(site);
  const row = (text) => page.locator('main a[href^="/c/thr_"]').filter({ hasText: text });
  const bar = page.locator("[data-remote-access]");
  site.expire();
  await expect(bar).toContainText("登录已过期", { timeout: 25000 });
  site.cut();
  await page.waitForTimeout(3000);
  await site.say("", "过期那会儿电脑上说的");
  const other = await context.newPage();
  await other.goto(site.origin + "/projects");
  await login(other, site);
  await expect(bar).toContainText("已登录 · 本人", { timeout: 25000 });
  await waitLive(site, 2);
  await expect(row("过期那会儿电脑上说的")).toBeVisible();
  await site.say("", "接上以后电脑上说的");
  await expect(row("接上以后电脑上说的")).toBeVisible({ timeout: 5000 });
});

test("一直读不到时，连不上那一条不闪，也不反复把全部重读", async ({ page, site }) => {
  test.setTimeout(90000);
  await page.goto(site.origin + "/");
  await login(page, site);
  await waitLive(site);
  site.refuse = true;
  await page.goto(site.origin + "/");
  await expect(lost(page)).toHaveText("连不上 Alex，正在重连", { timeout: 15000 });
  await page.evaluate(() => {
    window.gone = 0;
    let there = true;
    const look = () => {
      const now = !!document.querySelector("[data-connection-lost]");
      if (there && !now) window.gone++;
      there = now;
      requestAnimationFrame(look);
    };
    look();
  });
  const from = site.all.length;
  await page.waitForTimeout(25000);
  expect(await page.evaluate(() => window.gone), "提示消失过几次").toBe(0);
  const asked = site.all.slice(from).filter((r) => r.path === "/api/v1/budget");
  expect(asked.length, "没有定时重读的，不该跟着一遍遍重读").toBeLessThanOrEqual(2);
  site.refuse = false;
  await expect(lost(page)).toHaveCount(0, { timeout: 35000 });
  await expect(page.locator("main")).toContainText("还没有对话", { timeout: 35000 });
});

for (const width of [1440, 390])
  test(width + "px 只有进度读不到时，在别的页也写明等你的事停在几点", async ({ page, site }) => {
    test.setTimeout(90000);
    await page.setViewportSize({ width, height: 844 });
    await page.goto(site.origin + "/settings");
    await login(page, site);
    await site.say("", "推送发布分支 [FAKE:APPROVAL]");
    await expect(page).toHaveTitle("(1) Alex");
    const note = page.locator("[data-progress-stale]");
    await expect(note).toHaveCount(0);
    await page.route("**/api/v1/progress", (r) => r.fulfill({ status: 500, body: "boom" }));
    await site.say("", "同步账单 [FAKE:503]");
    await expect(note).toHaveText(/^进度没读到，等你的事停在 \d\d:\d\d$/);
    await expect(lost(page)).toHaveCount(0);
    await shot(page, "stale-" + width);
    await page.reload();
    await expect(note).toHaveText("进度没读到，不知道有没有事在等你");
    await expect(page.getByRole("heading", { name: "设置", exact: true })).toBeVisible();
    await shot(page, "unread-" + width);
    await page.unroute("**/api/v1/progress");
    await expect(note).toHaveCount(0, { timeout: 30000 });
    await expect(page).toHaveTitle("(2) Alex");
  });
