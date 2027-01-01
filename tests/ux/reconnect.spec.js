import { test as base, expect } from "@playwright/test";
import { execFileSync, spawn } from "node:child_process";
import { createHash, randomUUID } from "node:crypto";
import { once } from "node:events";
import { chmod, mkdtemp, readFile, realpath, rm } from "node:fs/promises";
import http from "node:http";
import https from "node:https";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { openFixtureDatabase } from "./fixture-db.js";
import { inMenu, openAccount, settingsSection, signOut, visit } from "./fixture.js";
import { count, mine, tally } from "./home.js";
import { openedItem, part } from "./items.js";
import { knownGap } from "./known.js";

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
      const db = openFixtureDatabase(join(home, "owner-access.db"));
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
          if (site.holdOnce === req.url) {
            site.holdOnce = undefined;
            return;
          }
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
          // Let this POST through, then disconnect the browser before
          // the Hub commits it. A live event or a concurrent detail read
          // would otherwise confirm delivery before we lose the HTTP reply.
          if (site.loseOnSend && req.method === "POST" && /\/api\/v1\/(chat|intake)\/send$/.test(req.url)) {
            site.loseOnSend = false;
            cutOff(site);
          }
          const forward = http.request(site.desktop + req.url, {
            method: req.method,
            headers: { ...req.headers, "x-forwarded-proto": "https", "x-forwarded-for": "192.0.2.5" },
          }, (reply) => {
            if (site.loseOnSend === false && site.refuse && req.method === "GET" && req.url.startsWith("/api/v1/")) {
              reply.destroy();
              return fail();
            }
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
        method: "PUT", headers: { Origin: site.desktop, "X-Alex-Web": "1" }, body: JSON.stringify({ candidates: [{ harness: "fake" }], is_default: true }),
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
test.describe.configure({ mode: "parallel" });
test.use({ ignoreHTTPSErrors: true, trace: "off" });

const button = (page, name) => page.getByRole("button", { name, exact: true });
const box = (page) => page.locator("main textarea:visible");
/** 已经在对话里的那句。还在交出去、没送到的不算。 */
const said = (page, text) => page.locator("[data-user-message]:not([data-sending] *, [data-unheard] *)").filter({ hasText: text });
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
  // The page reads everything again as soon as Alex answers, and that may be before
  // the live connection gets through. It has to go on trying past both refusals.
  await expect.poll(() => site.badGateways, { timeout: 35000 }).toBe(0);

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
    };

    await expireAndCut();
    const tries = site.asked.length;
    await page.waitForTimeout(6000);
    await expect(button(page, "重新登录")).toBeInViewport({ ratio: 1 });
    await shot(page, "expired-" + width);
    expect(site.asked.length, "过期后不再重连").toBe(tries);
    expect(site.asked.filter((r) => r.path === LIVE)).toEqual([]);

    // 只看原标签页。恢复登录后，它也要恢复运行状况采样。
    const resumed = page.waitForResponse("**/api/v1/health/timing");
    const other = await context.newPage();
    await other.goto(site.origin + "/projects");
    await login(other, site);
    await expect(button(other, "新建项目")).toBeVisible();
    await other.close();
    await show(page, "hidden");
    await show(page, "visible");
    await expect(bar).toHaveCount(0);
    await waitLive(site);
    expect((await resumed).ok()).toBe(true);
    await site.say(thread, "登录后从电脑说的");
    await expect(answer(page, "登录后从电脑说的")).toBeVisible();
    expect(await page.evaluate(() => window.untouched)).toBe(true);

    await expireAndCut();
    await button(page, "重新登录").click();
    await login(page, site);
    await expect(page).toHaveURL(site.origin + "/c/" + thread);
    await expect(answer(page, "登录后从电脑说的")).toBeVisible();
    await expect(box(page)).toHaveValue("写到一半的话");
    await expect(bar).toHaveCount(0);
    await expect((await openAccount(page)).getByRole("menuitem", { name: "退出登录", exact: true })).toBeVisible();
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
  // 同一上下文的两页共用时钟。只记录页面收到的事件，不替 Hub 构造心跳。
  await page.clock.install();
  await context.addInitScript(() => {
    const Source = window.EventSource;
    window.EventSource = class extends Source {
      addEventListener(name, ...args) {
        super.addEventListener(name, () => {
          window.heardAt = Date.now();
          if (name === "ping") window.pingAt = window.heardAt;
        });
        return super.addEventListener(name, ...args);
      }
    };
  });
  const thread = await chat(page, site, "离开座位前的一句");
  await waitLive(site);
  const [dead] = site.live;
  const other = await context.newPage();
  await other.goto(site.origin + "/c/" + thread);
  await expect(answer(other, "离开座位前的一句")).toBeVisible();
  await waitLive(site, 2);
  const [, healthy] = site.live;
  dead.silence();
  const last = await page.evaluate(() => window.heardAt);
  expect(last).toBeGreaterThan(0);
  // 在静默阈值前停住两页，只让真实的 15 秒心跳在健康页重置计时。
  await page.clock.pauseAt(new Date(last + 34_900));
  await expect.poll(() => other.evaluate(() => window.pingAt ?? 0), { timeout: 25_000 }).toBeGreaterThanOrEqual(last + 34_900);
  expect(await page.evaluate(() => window.heardAt)).toBe(last);
  expect(site.live.has(dead), "静默不足 35 秒，不应重连").toBe(true);
  expect(site.live.has(healthy)).toBe(true);
  await page.clock.runFor(200);
  await expect.poll(() => site.live.has(dead)).toBe(false);
  expect(site.live.has(healthy)).toBe(true);
  expect(site.live.size, "第一次重连还要等一秒").toBe(1);
  await page.clock.runFor(1000);
  await expect.poll(() => site.live.size, { timeout: 5000 }).toBe(2);
  await page.clock.resume();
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
  const preferences = page.getByRole("textbox", { name: "协作与节奏", exact: true });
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
  await part(page, "对话与来源");
  const chats = openedItem(page).getByRole("tab", { name: "对话与来源" });
  for (const path of ["/api/v1/missions", "/api/v1/missions/" + mission.ID]) {
    await cutAndFail(page, site, path, 2);
    await expect(chats).toHaveAttribute("aria-selected", "true");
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
  // 页面还没来得及发现过期。发现了菜单里就没有退出登录，顶上写着“重新登录”，字要留着。
  await page.route(site.origin + ACCESS, (r) => r.abort());
  site.expire();
  await signOut(page);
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
  await signOut(page);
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
    await expect(page.locator("[data-remote-access]")).toHaveCount(0);

    await site.stop();
    await expect(lost(page)).toHaveText(/^连不上 Alex，下面是 \d\d:\d\d 的内容，正在重连$/, { timeout: 15000 });
    await expect(row("先记一句")).toBeVisible();
    await expect(page.locator("[data-remote-access]"), "首页自己写明了，顶上不再写一遍").toHaveCount(0);
    await shot(page, "lost-" + width);
    // 断着的时候点开没读过的页，也只说没读到。项目左栏一直读着，所以换仓库这一页。
    if (width === 1440) {
      // 仓库是设备页里的一个视图，返回时先回到设备，再回到总台。
      await visit(page, "设备");
      await expect(page).toHaveURL(site.origin + "/nodes");
      await page.getByRole("tab", { name: /^仓库/ }).click();
      await expect(page).toHaveURL(site.origin + "/nodes?view=repo");
      await expect(page.locator("main")).toContainText("没读到");
      await expect(page.locator("main")).not.toContainText("还没有发现仓库");
      await shot(page, "lost-repositories");
      await page.goBack();
      await expect(page).toHaveURL(site.origin + "/nodes");
      await page.goBack();
      await expect(page).toHaveURL(site.origin + "/");
      await page.evaluate(() => { history.pushState(null, "", "/repositories"); });
      await expect(page, "旧地址也落在这里").toHaveURL(site.origin + "/nodes?view=repo");
      await expect(page.locator("main")).toContainText("没读到");
      await page.goBack();
      await expect(page).toHaveURL(site.origin + "/");
    }

    await site.start();
    await site.say("", "断开后电脑上说的");
    await expect(lost(page)).toHaveCount(0, { timeout: 35000 });
    await expect(row("断开后电脑上说的")).toBeVisible({ timeout: 35000 });
    await expect(page.locator("[data-remote-access]")).toHaveCount(0);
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
  await expect(page.locator("[data-timeline]")).toBeVisible();
  const nothing = /暂无|还没有|尚未|当前没有|没有未完结|没有需要|未接入|未开启|找不到|把一次讨论|把相关工作|没有匹配|没有可用|没有人|\b0\/0\b|0 启用|0 触发器|boom/;
  const api = (url) => url.pathname.startsWith("/api/v1/") && ![LIVE, ACCESS].includes(url.pathname);
  const wrong = [];
  for (const path of ["/", "/progress", "/missions", "/projects", "/nodes", "/models", "/settings?section=executors", "/settings?section=judge", "/repositories", "/channels", "/knowledge", "/health", "/health?view=use", "/automations", "/profiles"]) {
    await page.route(api, (r) => r.fulfill({ status: 500, body: "boom" }));
    await page.goto(site.origin + path);
    const retry = page.locator("main").getByRole("button", { name: "重试" });
    const offered = await retry.first().waitFor({ timeout: 6000 }).then(() => true, () => false);
    await shot(page, "unread" + path.replace(/\W+/g, "-"));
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
  await page.clock.install();
  await page.goto(site.origin + "/");
  await login(page, site);
  await waitLive(site);
  await page.waitForTimeout(3000);
  await page.clock.pauseAt(new Date(await page.evaluate(() => Date.now() + 1000)));
  const cut = await page.evaluate(() => Date.now());
  const check = page.waitForRequest(site.origin + "/api/v1/status", { timeout: 5000 });
  const from = site.all.length;
  site.hole = true;
  for (const stream of site.live) stream.silence();
  // 代理仍收得到请求，但不再回答。状态每十秒检查一次，单次超时为八秒。
  await page.clock.fastForward(10_000);
  const stalled = await check;
  await expect.poll(() => site.all.slice(from).some(r => r.path === "/api/v1/status" && r.status === 0)).toBe(true);
  await page.clock.fastForward(7999);
  expect(stalled.failure()).toBeNull();
  await expect(lost(page)).toHaveCount(0);
  const expired = page.waitForEvent("requestfailed", { predicate: r => r === stalled, timeout: 5000 });
  await page.clock.runFor(1);
  await expired;
  await page.clock.runFor(100);
  await expect(lost(page)).toHaveText(/^连不上 Alex，下面是 \d\d:\d\d 的内容，正在重连$/);
  expect(await page.evaluate(() => Date.now()) - cut).toBeLessThanOrEqual(30_000);
  await shot(page, "no-answer");
  // 断着的时候点开没去过的一页，通了以后要读得到。
  await page.getByRole("link", { name: "项目", exact: true }).click();
  await page.clock.runFor(12_000);
  await expect(lost(page)).toBeVisible();
  const restored = site.all.length;
  site.hole = false;
  await site.post("/api/v1/projects", { name: "没有回音时建的项目" });
  // 浏览器仍有请求占着连接。逐秒运行定时器，给回环代理留下真实响应时间。
  // 两个恢复条件各自限时一分钟，不刷新页面，也不主动补发请求。
  async function waitUntil(ready) {
    for (let seconds = 0; seconds < 60 && !await ready(); seconds++) {
      await page.clock.runFor(1000);
      await page.waitForTimeout(100);
    }
  }
  const project = page.getByText("没有回音时建的项目").first();
  await waitUntil(async () => await lost(page).count() === 0);
  await expect(lost(page)).toHaveCount(0);
  await waitUntil(() => project.isVisible());
  await expect(project).toBeVisible();
  for (const path of ["/api/v1/status", "/api/v1/projects"])
    expect(site.all.slice(restored).some(r => r.path === path && r.status === 200), path).toBe(true);
  await page.clock.resume();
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
  await expect(bar).toHaveCount(0, { timeout: 25000 });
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
  await expect(page.locator("main")).toContainText("还没有说过话", { timeout: 35000 });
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

// 从这里起断开：读什么都是 502，实时更新也断。Hub 本身没停，正在做的继续做。
const cutOff = (site) => { site.refuse = true; site.cut(); };

for (const width of [390, 1440]) {
  test(width + "px 回答写到一半断开，几秒内写明，已经写出来的不动，接上以后自己收起并补上后面的", async ({ page, site }) => {
    test.setTimeout(60000);
    await page.setViewportSize({ width, height: 844 });
    await chat(page, site, "先记一句");
    await waitLive(site);
    await box(page).fill("看看项目 [FAKE:STREAM]");
    await button(page, "发送消息").click();
    await expect(page.getByText("我先检查项目目录。")).toBeVisible();
    await page.evaluate(() => {
      window.gone = 0;
      const look = () => {
        if (!document.querySelector("main").innerText.includes("我先检查项目目录。")) window.gone++;
        requestAnimationFrame(look);
      };
      look();
    });
    cutOff(site);
    // 平时两秒出头：等一秒再连、读不到再试一次。机器忙时多留一点，但不能等到下一个十秒。
    await expect(lost(page)).toHaveText(/^连不上 Alex，下面是 \d\d:\d\d 的内容，正在重连$/, { timeout: 5000 });
    await expect(lost(page)).toHaveAttribute("role", "status");
    await shot(page, "cut-" + width);
    await page.waitForTimeout(6000);
    site.refuse = false;
    await expect(lost(page)).toHaveCount(0, { timeout: 5000 });
    await expect(page.getByText("检查完成，可以继续。")).toBeVisible({ timeout: 5000 });
    await expect(page.locator("[data-live-activity]")).toHaveCount(0);
    expect(await page.evaluate(() => window.gone), "写出来的字没了多少帧").toBe(0);
    expect(await page.evaluate(() => window.untouched)).toBe(true);
  });
}

for (const width of [390, 1440]) {
  test(width + "px 首页上的回答写到一半断开，写出来的不动，人留在首页，接上以后补上后面的，刷新也还在", async ({ page, site }) => {
    test.setTimeout(60000);
    await page.setViewportSize({ width, height: 844 });
    await page.goto(site.origin + "/");
    await login(page, site);
    await waitLive(site);
    await box(page).fill("看看项目 [FAKE:STREAM]");
    await button(page, "发送").click();
    await expect(page.locator("[data-doing]").getByText("我先检查项目目录。")).toBeVisible();
    await page.evaluate(() => {
      window.untouched = true;
      window.gone = 0;
      const look = () => {
        if (!document.querySelector("[data-timeline]")?.innerText.includes("我先检查项目目录。")) window.gone++;
        if (!window.done) requestAnimationFrame(look);
      };
      look();
    });
    cutOff(site);
    await expect(lost(page)).toHaveText(/^连不上 Alex，下面是 \d\d:\d\d 的内容，正在重连$/, { timeout: 3000 });
    await shot(page, "home-cut-" + width);
    await page.waitForTimeout(6000);
    expect(await page.evaluate(() => { window.done = true; return window.gone; }), "断着的时候写出来的字没了多少帧").toBe(0);
    site.refuse = false;
    await expect(lost(page)).toHaveCount(0, { timeout: 5000 });
    const whole = page.locator("[data-answer]").filter({ hasText: "检查完成，可以继续。" });
    await expect(whole).toBeVisible({ timeout: 5000 });
    await expect(page.locator("[data-doing]")).toHaveCount(0);
    expect(await page.evaluate(() => window.untouched), "没有刷新过").toBe(true);
    expect(new URL(page.url()).pathname).toBe("/");
    await page.reload();
    await expect(whole).toHaveCount(1);
    await expect(page.locator("[data-mine]")).toHaveCount(1);
  });
}

for (const home of [false, true]) test((home ? "首页：" : "") + "断开时说的话先列在上面，不说成没送到；接上以后问清楚没送到，才回到输入框并写明", async ({ page, site }) => {
  test.setTimeout(60000);
  const send = button(page, home ? "发送" : "发送消息");
  await chat(page, site, "先记一句");
  if (home) await page.goto(site.origin + "/");
  await waitLive(site);
  cutOff(site);
  // 接上以后是退回框里等他自己发，断着的时候就不能写成会自己发。
  if (home) {
    await expect(page.getByText("正在做的不会停。话可以先写，连上再发。")).toBeVisible();
    await expect(box(page)).toHaveAttribute("placeholder", "可以先写，连上再发");
  }
  await box(page).fill("断开时说的一句");
  await send.click();
  await expect(page.locator("[data-sending]")).toContainText(/断开时说的一句\s*没等到回音，不知道送到没有/);
  await expect(box(page)).toHaveValue("");
  await shot(page, "not-sent");
  await expect(lost(page)).toBeVisible();
  await expect(page.getByText("没送到")).toHaveCount(0);
  site.refuse = false;
  await expect(lost(page)).toHaveCount(0, { timeout: 5000 });
  await expect(box(page)).toHaveValue("断开时说的一句");
  await expect(page.locator("[data-sending]")).toHaveCount(0);
  await expect(page.getByText("没送到：刚才断开了一会儿")).toBeVisible();
  await send.click();
  await expect(home ? page.locator("[data-answer]").filter({ hasText: "ack: 断开时说的一句" }) : answer(page, "断开时说的一句")).toBeVisible();
  await expect(page.getByText("没送到")).toHaveCount(0);
  await expect(said(page, "断开时说的一句")).toHaveCount(1);
});

// 话已经到了 Hub，回音在路上断了。
async function answerLost(page, site) {
  let sent = 0;
  site.loseOnSend = true;
  await page.route(/\/api\/v1\/(chat|intake)\/send$/, async (r) => {
    if (sent++) return r.continue();
    const ack = await r.fetch();
    expect(ack.ok()).toBe(true);
    await ack.body();
    expect(site.loseOnSend).toBe(false);
    return r.abort();
  });
  return () => sent;
}

test("发送途中断开、话其实已经送到，不回到输入框，接上以后那一行自己收起，不会让人再发一遍", async ({ page, site }) => {
  test.setTimeout(60000);
  await chat(page, site, "先记一句");
  await waitLive(site);
  const sent = await answerLost(page, site);
  const unsure = page.locator("[data-sending]");
  await box(page).fill("断开时说的一句");
  await button(page, "发送消息").click();
  await expect(unsure).toContainText(/断开时说的一句\s*没等到回音，不知道送到没有/);
  await page.waitForTimeout(2500);
  await expect(unsure, "没问到之前不当成送到了").toBeVisible();
  await expect(box(page), "也不当成没送到").toHaveValue("");
  site.refuse = false;
  await expect(unsure).toHaveCount(0, { timeout: 10000 });
  await expect(page.getByText("没送到")).toHaveCount(0);
  await expect(box(page)).toHaveValue("");
  await expect(said(page, "断开时说的一句")).toHaveCount(1);
  await expect(answer(page, "断开时说的一句")).toHaveCount(1);
  await shot(page, "arrived");
  expect(sent()).toBe(1);
});

test("发送回执晚于事件流、随后丢失，已看到的消息不再提示重发", async ({ page, site }) => {
  await chat(page, site, "先记一句");
  await waitLive(site);
  let sent = 0;
  const words = "先从事件流看到了";
  let release;
  const late = new Promise(resolve => { release = resolve; });
  await page.route("**/api/v1/chat/send", async route => {
    sent++;
    const ack = await route.fetch();
    expect(ack.ok()).toBe(true);
    await late;
    return route.abort();
  });
  await box(page).fill(words);
  await button(page, "发送消息").click();
  try {
    await expect(said(page, words)).toHaveCount(1);
    await expect(page.locator("[data-sending]")).toHaveCount(0);
  } finally {
    release();
  }
  await expect(answer(page, words)).toHaveCount(1);
  await expect(page.locator("[data-sending], [data-unheard]")).toHaveCount(0);
  await expect(box(page)).toHaveValue("");
  await page.reload();
  await expect(said(page, words)).toHaveCount(1);
  await expect(answer(page, words)).toHaveCount(1);
  expect(sent).toBe(1);
});

test("开新对话和在首页发的，发送途中断开、其实已经送到，接上以后带去看或写明送到了，断开后又写的字还在", async ({ page, site }) => {
  test.setTimeout(90000);
  await page.goto(site.origin + "/c");
  await login(page, site);
  await waitLive(site);
  await answerLost(page, site);
  await box(page).fill("新开一条说的");
  await button(page, "发送消息").click();
  await expect(lost(page)).toBeVisible();
  site.refuse = false;
  await expect(page).toHaveURL(/\/c\/[^/]+$/, { timeout: 10000 });
  await expect(answer(page, "新开一条说的")).toBeVisible();
  await expect(box(page)).toHaveValue("");

  await page.goto(site.origin + "/");
  await waitLive(site);
  await page.unrouteAll();
  await answerLost(page, site);
  await box(page).fill("在首页说的");
  await button(page, "发送").click();
  await expect(page.locator("[data-sending]")).toContainText(/在首页说的\s*没等到回音，不知道送到没有/);
  await box(page).fill("断开后又写的");
  site.refuse = false;
  const told = mine(page, "在首页说的");
  await expect(told).toBeVisible({ timeout: 10000 });
  await expect(box(page)).toHaveValue("断开后又写的");
  await shot(page, "home-arrived");
});

test("档位还没读到时断开又恢复，发出去的话照样带着默认档位", async ({ page, site }) => {
  test.setTimeout(60000);
  await chat(page, site, "先记一句");
  await waitLive(site);
  let reads = 0;
  await page.route("**/api/v1/tiers", async (r) => {
    if (reads++) return r.continue();
    await new Promise((done) => setTimeout(done, 6000));
    return r.continue().catch(() => {}); // 恢复时已经取消了
  });
  await page.goto(site.origin + "/c");
  await box(page).fill("用我设的那个做");
  cutOff(site);
  await expect(lost(page)).toBeVisible({ timeout: 12000 });
  site.refuse = false;
  const sent = page.waitForRequest("**/api/v1/chat/send");
  await button(page, "发送消息").click();
  expect((await sent).postDataJSON().tier).toBe("workhorse");
  await expect(answer(page, "用我设的那个做")).toBeVisible();
});

test("断了一阵，等下一次重连要很久了；一恢复，实时更新马上接上", async ({ page, site }) => {
  test.setTimeout(60000);
  await page.clock.install();
  await page.addInitScript(() => {
    const Source = window.EventSource;
    window.EventSource = class extends Source {
      constructor(...args) {
        super(...args);
        this.addEventListener("error", () => { window.disconnected = true; });
      }
    };
  });
  await chat(page, site, "先记一句");
  await waitLive(site);
  await page.clock.pauseAt(new Date(await page.evaluate(() => Date.now() + 2000)));
  const from = site.all.length;
  const attempts = () => site.all.slice(from).filter(r => r.path === ACCESS);
  cutOff(site);
  await expect.poll(() => page.evaluate(() => !!window.disconnected)).toBe(true);
  // 每次断开先等退避时间，再经真实代理核对登录。等这次 502 返回才推进下一段。
  for (const [n, delay] of [1000, 2000, 4000, 8000].entries()) {
    await page.clock.runFor(delay - 1);
    expect(attempts(), "提前请求登录").toHaveLength(n);
    const reply = page.waitForResponse(site.origin + ACCESS, { timeout: 5000 });
    await page.clock.runFor(1);
    const response = await reply;
    expect(response.status()).toBe(502);
    expect(await response.text()).toContain("502 Bad Gateway");
    expect(attempts()).toHaveLength(n + 1);
  }
  expect(attempts()).toHaveLength(4);
  // 下一次退避要 16 秒。恢复网络后应该能在五秒内经状态检查主动接回。
  site.refuse = false;
  await page.clock.resume();
  await expect.poll(() => site.live.size, { timeout: 5000 }).toBe(1);
});

test("没有信号的那一刻就写明，不等下一次来问", async ({ page, site, context }) => {
  await chat(page, site, "先记一句");
  await waitLive(site);
  const asks = () => site.all.filter((r) => r.path === "/api/v1/status").length;
  const before = asks();
  await expect.poll(asks, { timeout: 15000, intervals: [50] }).toBeGreaterThan(before);
  await page.waitForTimeout(500);
  await context.setOffline(true); // 每十秒才问一次，刚问过
  await expect(lost(page)).toContainText("连不上 Alex", { timeout: 4000 });
  await context.setOffline(false);
  await expect(lost(page)).toHaveCount(0, { timeout: 15000 });
});

test("在别的窗口重新登录过，这一页不用点，自己发现，实时更新也马上接上", async ({ page, site, context }) => {
  test.setTimeout(60000);
  const thread = await chat(page, site, "过期前的一句");
  await waitLive(site);
  site.expire();
  site.cut();
  const bar = page.locator("[data-remote-access]");
  await expect(bar).toContainText("登录已过期", { timeout: 15000 });
  const other = await context.newPage();
  await other.goto(site.origin + "/projects");
  await login(other, site);
  await expect(button(other, "新建项目")).toBeVisible();
  await other.close();
  await expect(bar).toHaveCount(0, { timeout: 15000 });
  await waitLive(site);
  await site.say(thread, "登录后从电脑说的");
  await expect(answer(page, "登录后从电脑说的")).toBeVisible();
  expect(await page.evaluate(() => window.untouched)).toBe(true);
});

test("请求发得出去、回音永远不来，二十秒内写明；那时打开的一页，恢复后马上读到", async ({ page, site }) => {
  test.setTimeout(90000);
  await chat(page, site, "先记一句");
  await waitLive(site);
  let silent = true;
  await page.route(/\/api\/v1\/(status|triggers)$/, (r) => (silent ? undefined : r.continue()));
  await expect(lost(page)).toContainText("连不上 Alex", { timeout: 20000 });
  await visit(page, "自动化");
  await expect(page.locator("main").getByText("加载中…")).toBeVisible();
  silent = false;
  await expect(lost(page)).toHaveCount(0, { timeout: 15000 });
  await expect(page.getByText("还没有定时任务")).toBeVisible({ timeout: 5000 });
});

test("只有一样读不到回音，一分钟后自己重读，不会一直转下去", async ({ page, site }) => {
  test.setTimeout(120000);
  await page.clock.install();
  await page.addInitScript(() => {
    const Source = window.EventSource;
    window.EventSource = class extends Source {
      constructor(...args) {
        super(...args);
        this.addEventListener("project.updated", () => { window.projectUpdate = Date.now(); });
      }
    };
  });
  await chat(page, site, "先记一句");
  await waitLive(site);
  const [live] = site.live;
  // 冻结请求时钟前展开「更多」，等菜单偏好保存完再计时。
  const savedMenu = page.waitForResponse(r => r.request().method() === "PUT" && r.url().endsWith("/api/v1/settings/layout"));
  const automations = await inMenu(page, "自动化");
  expect((await savedMenu).ok()).toBe(true);
  await page.clock.pauseAt(new Date(await page.evaluate(() => Date.now() + 2000)));
  const path = "/api/v1/triggers", url = site.origin + path;
  const from = site.all.length;
  const requests = () => site.all.slice(from).filter(r => r.path === path);
  site.holdOnce = path;
  const pending = page.waitForRequest(url, { timeout: 5000 });
  await automations.click();
  const request = await pending;
  const started = await page.evaluate(() => Date.now());
  const loading = page.locator("main").getByText("加载中…");
  await page.clock.runFor(100);
  await expect(loading).toBeVisible();
  await expect.poll(() => requests().length).toBe(1);
  // 一分钟内只有这一项收不到回音。用另一个真实操作保持事件流，避免静默重连触发提前补读。
  const status = page.waitForResponse(site.origin + "/api/v1/status");
  await page.clock.fastForward(29_900);
  expect((await status).ok()).toBe(true);
  await site.post("/api/v1/projects", { name: "定时任务还在加载时建的项目" });
  await expect.poll(() => page.evaluate(() => window.projectUpdate)).toBe(started + 30_000);
  await page.clock.fastForward(29_999);
  await expect(loading).toBeVisible();
  expect(requests()).toHaveLength(1);
  expect(request.failure()).toBeNull();
  expect(site.live.has(live)).toBe(true);
  const expired = page.waitForEvent("requestfailed", { predicate: r => r === request, timeout: 5000 });
  await page.clock.runFor(1);
  await expired;
  expect(await page.evaluate(() => Date.now())).toBe(started + 60_000);
  await page.clock.resume();
  await expect(page.getByText("还没有定时任务")).toBeVisible({ timeout: 15_000 });
  expect(requests().length).toBeGreaterThan(1);
  expect(requests().at(-1).status).toBe(200);
  expect(site.live.has(live)).toBe(true);
});

test("实时更新悄悄断了，叫停以后，写到一半的那段只有存下来的一份", async ({ page, site }) => {
  await chat(page, site, "先记一句");
  await waitLive(site);
  await box(page).fill("讲讲苏州 [FAKE:HALF]");
  await button(page, "发送消息").click();
  const live = page.locator("[data-live-activity] [data-turn-answer]");
  await expect(live).toBeVisible();
  const words = (await live.innerText()).trim();
  expect(words.length).toBeGreaterThan(3);
  const [stream] = site.live;
  stream.silence();
  // The page looks once the stop is answered. By then the turn is over and its last words are stored.
  await page.route("**/interrupt", async (r) => {
    const response = await r.fetch();
    const read = async () => (await (await page.request.get(site.origin + "/api/v1/threads/" + page.url().split("/").at(-1))).json()).messages.at(-1).SenderType;
    await expect.poll(read).toBe("system");
    await r.fulfill({ response });
  });
  await button(page, "停止执行").click();
  await expect(page.locator("[data-system-notice]")).toHaveText("已停止。");
  await expect(page.locator("[data-turn-answer]").filter({ hasText: words })).toHaveCount(1);
  await expect(page.locator("[data-turn-answer]").filter({ hasText: words })).toBeVisible();
  await shot(page, "stopped-while-silent");
});

test("只有进度没读到，顶上写明停在几点；还没读到过的，说不知道有没有事在等", async ({ page, site }) => {
  test.setTimeout(90000);
  await page.goto(site.origin + "/");
  await login(page, site);
  await waitLive(site);
  const stale = page.locator("[data-progress-stale]");
  await expect(page.locator("[data-timeline]")).toBeVisible();
  await expect(stale).toHaveCount(0);
  await page.route("**/api/v1/progress*", (r) => r.fulfill({ status: 500, body: "boom" }));
  await site.post("/api/v1/missions", { title: "核对发布清单", goal: "核对发布清单" }); // 有新动静，就重读进度
  await expect(stale).toHaveText(/^进度没读到，等你的事停在 \d\d:\d\d$/, { timeout: 30000 });
  await expect(lost(page)).toHaveCount(0);
  await shot(page, "progress-stale");
  await page.reload();
  await expect(stale).toHaveText("进度没读到，不知道有没有事在等你");
  await page.unrouteAll();
  await expect(stale).toHaveCount(0, { timeout: 30000 });
});

test("首页断开后，左栏最下面写连不上、进度变灰，不再写成此刻的样子；没读到过的写没读到、给重试；接上自己读回来", async ({ page, site }) => {
  test.setTimeout(60000);
  await page.goto(site.origin + "/");
  await login(page, site);
  await waitLive(site);
  await site.say("", "整理值班手册 [FAKE:SLOW]");
  const now = page.locator(".sb .hm-now");
  const strip = page.locator("[data-work-panel]");
  const device = page.locator("[data-doing] [data-live-activity-header]");
  await expect(count(page, "doing")).toHaveText(tally("在做", 1));
  await expect(device).toBeVisible();
  await expect(now).toHaveCount(0);
  await expect(strip).toHaveCSS("opacity", "1");
  cutOff(site);
  await expect(lost(page)).toBeVisible({ timeout: 5000 });
  await expect(now).toHaveText("连不上");
  await expect(device).toHaveCSS("filter", "grayscale(1)");
  await expect(device).toHaveCSS("opacity", "0.55");
  const gray = await strip.evaluate((el) => { for (; el; el = el.parentElement) if (getComputedStyle(el).filter !== "none") return true; return false; });
  await knownGap("断开后右栏不变灰，看着还像此刻的样子", () => expect(gray).toBe(true));
  await expect(page.getByText("读取失败，可重试")).toHaveCount(0);
  await shot(page, "home-cut");
  site.refuse = false;
  await expect(lost(page)).toHaveCount(0, { timeout: 5000 });
  await expect(now).toHaveCount(0);
  await expect(strip).toHaveCSS("filter", "none");

  const unread = /\/api\/v1\/(progress|approvals|nodes|missions|timeline)(\?|$)/;
  await page.route(unread, (r) => r.fulfill({ status: 500, body: "boom" }));
  await page.reload();
  const again = page.locator("main [data-unread]").getByRole("button", { name: "重试" });
  await expect(again).toHaveCount(1); // 首页要读的是那条线，等他的事在顶上写
  await expect(page.locator("main")).not.toContainText(/没有需要你决定的|尚未配对|没有未完结|暂无|还没有说过话|还没有接入/);
  await expect(page.locator("[data-progress-stale]")).toHaveText("进度没读到，不知道有没有事在等你");
  await shot(page, "home-unread");
  await page.unroute(unread);
  await again.first().click(); // reads all of them again
  await expect(again).toHaveCount(0);
  await expect(page.locator("[data-mine]")).toContainText("整理值班手册");
  await expect(page.locator("[data-progress-stale]")).toHaveCount(0, { timeout: 30000 });
  await expect(count(page, "doing")).toHaveText(tally("在做", 1));
});
