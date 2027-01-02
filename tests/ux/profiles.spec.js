import { test } from "@playwright/test";
import { execFileSync, spawn } from "node:child_process";
import { once } from "node:events";
import { mkdir, mkdtemp, realpath, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { openFixtureDatabase } from "./fixture-db.js";
import { decider } from "./decider.js";
import { feishuTown } from "./feishu-town.js";
import { capture, expect, ownerHTTPS, visit } from "./fixture.js";
import { showAll, talk } from "./sidebar.js";
import { inGroup, openItem } from "./items.js";

// The owner's own Alex behind his domain, signed in, with something to pick on
// every list. It can be stopped and started again at the same address.
async function alex(page) {
  const home = await realpath(await mkdtemp(join(tmpdir(), "alex-profiles-")));
  const binary = resolve(process.env.UX_BIN || "./bin/alex");
  // The proxy leads nowhere, so whatever does not go to the stand-in never reaches the real Feishu.
  const options = { cwd: home, env: { PATH: process.env.PATH, HOME: home, TMPDIR: tmpdir(), ALEX_HOME: home, HTTPS_PROXY: "http://127.0.0.1:9" } };
  execFileSync(binary, ["hub", "init"], options);
  // A service he has connected, with two of its three tools allowed. Not while the Hub runs.
  const service = (tail) => {
    const db = openFixtureDatabase(join(home, "alex.db"));
    const tool = (Name, Digest, ReadOnly) => ({ Name, Digest, ReadOnly });
    db.prepare("INSERT OR REPLACE INTO system_state(key,value) VALUES('owner-connectors-v1',?)").run(JSON.stringify({ Items: {
      logs: { Origin: "http", Allowed: { search: true, tail: true }, Reads: { search: true, tail: true }, Tools: [tool("search", "s1", true), tool("tail", tail, true), tool("drop", "d1", false)] },
    } }));
    db.close();
  };
  service("t1");
  await mkdir(join(home, "nodes", "local"), { recursive: true });
  await writeFile(join(home, "nodes", "local", "project-roots.json"), JSON.stringify([home]));
  const repo = join(home, "code", "pay");
  execFileSync("git", ["init", "-q", "-b", "main", repo]);
  execFileSync("git", ["-C", repo, "remote", "add", "origin", "git@github.com:acme/pay.git"]);

  const hop = await ownerHTTPS(home, options);
  const town = await feishuTown();
  const site = { home, town, service, url: hop.origin, log: "" };
  let hub;
  site.start = async () => {
    let log = "";
    hub = spawn(binary, ["hub", "serve", "--addr", "127.0.0.1:0", "--local-harnesses", "fake", "--owner-origin", hop.origin, "--trusted-proxy", "127.0.0.1/32"], options);
    hub.stderr.on("data", (chunk) => { log += chunk; site.log += chunk; });
    const address = () => log.match(/hub listening on (http:\/\/127\.0\.0\.1:\d+)/)?.[1];
    await expect.poll(address, { timeout: 20000 }).toBeTruthy();
    hop.hub = address();
    await expect.poll(async () => (await (await fetch(hop.hub + "/api/v1/status")).json()).nodes_online, { timeout: 20000 }).toBe(1);
  };
  site.stop = async () => {
    if (!hub || hub.exitCode !== null || hub.signalCode !== null) return;
    const exit = once(hub, "exit");
    hub.kill("SIGTERM");
    const timer = setTimeout(() => hub.kill("SIGKILL"), 6500);
    try { await exit; } finally { clearTimeout(timer); }
  };
  site.end = async () => {
    await site.stop();
    hop.close();
    town.close();
    await rm(home, { recursive: true, force: true });
  };
  site.call = async (method, path, data) => {
    const res = await page.request.fetch(site.url + "/api/v1/" + path, { method, data, headers: { Origin: site.url, "X-Alex-Web": "1" } });
    expect(res.ok(), path + " " + (res.ok() ? "" : await res.text())).toBeTruthy();
    return res.json();
  };
  try {
    await site.start();
    const login = await page.request.post(site.url + "/api/v1/auth/login", { headers: { Origin: site.url }, form: { access_token: hop.token } });
    expect(login.ok()).toBeTruthy();
    // Only in this mode does the main bot talk to the stand-in. In the other one it would call the real Feishu.
    await site.call("PUT", "channels/feishu/config", { enabled: true, mode: "http", base_url: town.url, default_tier: "workhorse", owner_open_id: "ou_me" });
    await site.call("PUT", "tiers/workhorse", { candidates: [{ harness: "fake" }], is_default: true });
    await site.call("POST", "channels/feishu/start");
    await site.call("POST", "settings/skills", { action: "import", revision: 0, markdown: "---\nname: refund-check\ndescription: 核对退款进度\n---\n先查订单，再查退款单" });
    await site.call("POST", "settings/memories", { title: "退款说明", content: "原路退回，1 到 3 个工作日到账" });
    const { nodes } = await site.call("GET", "nodes");
    await site.call("POST", "projects/map", { Action: "scan", Revision: 0, Nodes: nodes.map((n) => n.ID), Automatic: false, UseSessions: false });
  } catch (error) {
    await site.end();
    throw error;
  }
  return site;
}

const button = (page, name) => page.getByRole("button", { name, exact: true });
const wide = (page) => page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);

// One line for each kind of thing it may use. All there is to choose from is behind it.
const kind = (page, name) => page.locator(`[data-picks="${name}"]`);
const bots = (page) => page.getByRole("region", { name: "机器人档案", exact: true }).getByRole("listitem");
const remove = async (page) => {
  await page.locator("main").getByRole("button", { name: /答疑，更多操作$/ }).click();
  await page.getByRole("menuitem", { name: "删除这份机器人档案" }).click();
};
const none = (page) => expect(button(page, "保存"), "没有要保存的").toHaveCount(0);
async function scanned(page, card) {
  await button(card, "扫码建机器人").click();
  const code = page.getByRole("dialog", { name: "扫码建机器人", exact: true });
  await expect(code.getByRole("img", { name: "建机器人的二维码" })).toBeVisible();
  return code;
}
async function pick(page, list, names, then) {
  await kind(page, list).getByRole("button", { name: "选" + list, exact: true }).click();
  const dialog = page.getByRole("dialog", { name: list, exact: true });
  for (const name of names) await dialog.getByRole("checkbox", { name }).check();
  await expect(dialog).toBeVisible();
  if (list === "工具") {
    await expect(dialog.getByRole("checkbox", { name: "drop" })).toHaveCount(0);
    await expect(dialog).toContainText("新选的先算「会改」，群里用不上");
    await capture(page, "pick-tools");
  }
  await then?.(dialog);
  await button(dialog, "选好了").click();
  await expect(dialog).toHaveCount(0);
}

test.use({ ignoreHTTPSErrors: true });

for (const width of [390, 1440]) {
  test(width + "px 从菜单新建一份机器人档案，扫码连上机器人，刷新和重启后都在，改一版还能退回", async ({ page }) => {
    test.setTimeout(150000);
    await page.setViewportSize({ width, height: 900 });
    const site = await alex(page);
    const { town } = site;
    try {
      await page.goto(site.url);
      await visit(page, "机器人档案");
      await expect(page).toHaveURL(site.url + "/settings?section=bots");
      await expect(page.getByText("还没有机器人档案")).toBeVisible();
      await expect(page.getByText("谁把机器人拉进群都行，@ 它才回答")).toBeVisible();
      await expect(page.getByText("你自己的 Alex 不在这里")).toContainText("它的飞书机器人在连接里连");
      await capture(page, "empty");
      await button(page, "新建").click();
      await expect(button(page, "保存")).toBeDisabled();
      await expect(page.getByText("群里答疑开了")).toHaveCount(0);
      await expect(page.getByRole("region", { name: "能用什么", exact: true })).toContainText("它在群里只用得上这里选的");
      await expect(page.getByRole("region", { name: "回答的时候", exact: true })).toContainText("这一步还没做");
      await page.getByLabel("名字").fill("支付答疑");
      await page.getByLabel("解决什么").fill("退款多久到账、怎么查订单");
      await page.getByLabel("不管什么").fill("不改数据，不谈价格");
      await page.getByLabel("说话方式和规矩").fill("先说结论，再给一个例子");
      await pick(page, "技能", ["refund-check"]);
      await pick(page, "工具", ["search", "tail"], (all) => all.getByRole("radiogroup", { name: "search 查还是改" }).getByRole("radio", { name: "只查" }).click());
      await pick(page, "仓库", [/pay/]);
      await pick(page, "资料", ["退款说明"]);
      await page.getByRole("switch", { name: "可以讲代码细节" }).check();
      await page.getByLabel("多久没人回答就接").fill("5");
      await pick(page, "设备", ["local"]);
      await capture(page, "new");
      await button(page, "保存").click();
      await expect(page).toHaveURL(/profiles\/(?!new)/);

      const whole = async () => {
        await expect(page.locator("main .k-detail h2")).toHaveText("支付答疑");
        await expect(page.getByLabel("解决什么")).toHaveValue("退款多久到账、怎么查订单");
        await expect(page.getByLabel("不管什么")).toHaveValue("不改数据，不谈价格");
        await expect(page.getByLabel("说话方式和规矩")).toHaveValue("先说结论，再给一个例子");
        await expect(kind(page, "技能")).toContainText("refund-check");
        await expect(kind(page, "工具")).toContainText("search（只查）");
        await expect(kind(page, "工具")).toContainText("tail（会改）");
        await expect(kind(page, "仓库")).toContainText("pay");
        await expect(kind(page, "资料")).toContainText("退款说明");
        await expect(kind(page, "设备")).toContainText("local");
        await expect(page.getByRole("switch", { name: "可以讲代码细节" })).toBeChecked();
        await expect(page.getByLabel("多久没人回答就接")).toHaveValue("5");
        await none(page);
      };
      await page.reload();
      await whole();

      const card = page.getByRole("region", { name: "飞书机器人", exact: true });
      const code = await scanned(page, card);
      const link = await code.getByRole("link", { name: "在飞书里打开" }).getAttribute("href");
      expect(new URL(link).searchParams.get("name")).toBe("支付答疑");
      await capture(page, "scan");
      town.scan();
      await expect(card).toContainText("机器人已连上", { timeout: 15000 });
      await expect.poll(() => [...town.lines.keys()]).toEqual(["cli_dev10000000000"]);
      expect(await page.locator("body").innerText()).not.toContain("made-up-dev1");
      await capture(page, "connected");

      // While it is off, the service changes one of the tools he had picked.
      await site.stop();
      site.service("t2");
      await site.start();
      const [doc] = await site.call("GET", "settings/knowledge");
      await site.call("POST", "settings/knowledge", { action: "correct", id: doc.id, revision: doc.revision, content: "原路退回，3 个工作日内到账" });
      await page.reload();
      await whole();
      await expect(card).toContainText("机器人已连上", { timeout: 15000 });
      await expect(kind(page, "工具")).toContainText("logs · tail：服务改过它，去掉再选一次");
      await expect(kind(page, "工具")).not.toContainText("search：");
      // What he picked was the old text. The new one is for the group once he has said so.
      const docs = kind(page, "资料");
      await expect(docs).toContainText("内容变了，重新勾一次");
      await docs.scrollIntoViewIfNeeded();
      await capture(page, "changed-document");
      await pick(page, "资料", [], (all) => button(all, "重新勾上 退款说明").click());
      await expect(docs).not.toContainText("内容变了");
      await expect(docs).toContainText("退款说明");

      await page.getByLabel("说话方式和规矩").fill("只说一句");
      await page.getByLabel("名字").fill("支付和退款答疑");
      await button(page, "保存").click();
      const history = page.getByRole("region", { name: "改动记录", exact: true });
      await expect(history).toContainText("第 2 版");
      await expect(history).toContainText("名字、说话方式和规矩、重新勾了变过的资料");
      await page.reload();
      await expect(docs).toContainText("退款说明");
      await expect(docs).not.toContainText("内容变了");
      await button(history, "退回第 1 版").click();
      const ask = page.getByRole("alertdialog");
      await expect(ask).toContainText("支付和退款答疑");
      await expect(ask).toContainText("先说结论，再给一个例子");
      await expect(button(ask, "退回")).toBeInViewport({ ratio: 1 });
      await capture(page, "go-back");
      await button(ask, "退回").click();
      await expect(ask).toHaveCount(0);
      await expect(history).toContainText("第 3 版");
      await page.reload();
      await whole();
      await expect(docs).toContainText("内容变了，重新勾一次");
      await expect(card).toContainText("机器人已连上");
      expect(town.scans).toBe(1);

      expect(await wide(page), "横向溢出").toBeLessThanOrEqual(0);
      await capture(page, "saved");
      await kind(page, "工具").scrollIntoViewIfNeeded();
      await capture(page, "saved-tools");
      await button(page, "回到列表").click();
      await expect(bots(page).filter({ hasText: "支付答疑" })).toContainText("机器人已连上");
      await capture(page, "list");
    } finally {
      await page.goto("about:blank").catch(() => {}); // a page that is gone must not leave the Hub running
      await site.end();
      await test.info().attach("hub.log", { body: site.log, contentType: "text/plain" });
    }
  });
}

test("390px 拉机器人进群：打一次招呼，@ 才回，群聊页看得到用了多少，关掉以后重启也不回，移出就没了", async ({ page }) => {
  test.setTimeout(150000);
  await page.setViewportSize({ width: 390, height: 844 });
  const site = await alex(page);
  const { town } = site;
  const judge = await decider({}, undefined, {}, {}, [], ["住院"], ["refund.go"]);
  const under = (id) => town.posts.filter((p) => p.path.endsWith(`/messages/${id}/reply`)).map((p) => p.body).join();
  const toGroup = () => town.posts.filter((p) => p.body.includes('"receive_id":"oc_ops"'));
  try {
    const { id } = await site.call("POST", "profiles", { name: "支付答疑", solves: "退款多久到账、怎么查订单", not_for: "", style: "先说结论", skills: [], tools: [], repos: [], docs: [], code_details: false, wait_minutes: 3, devices: [], models: [] });
    await page.goto(site.url + "/profiles/" + id);
    const card = page.getByRole("region", { name: "飞书机器人", exact: true });
    await scanned(page, card);
    town.scan();
    await expect(card).toContainText("机器人已连上", { timeout: 15000 });
    const app = "cli_dev10000000000";
    await expect.poll(() => town.lines.has(app)).toBe(true);

    // 分类器没开，群里不出声，私聊告诉本人一次，这一页也写着。开了才去打招呼。
    town.happens(app, "im.chat.member.bot.added_v1", { chat_id: "oc_ops", name: "支付值班", operator_id: { open_id: "ou_colleague" } });
    const toOwner = () => town.posts.filter((p) => p.body.includes('"receive_id":"ou_me_dev1"')).map((p) => p.body);
    await expect.poll(toOwner).toHaveLength(1);
    expect(toOwner()[0]).toContain("我在群「支付值班」里，但是不会回答：本机的分类器没有开");
    const mute = town.asks(app, "有人吗");
    await expect(page.getByRole("alert").filter({ hasText: "现在哪个群都不回答：本机的分类器没有开" })).toBeVisible({ timeout: 15000 });
    await capture(page, "no-classifier");
    // 登录存在钥匙串里的 Claude 只在真机上才有，这里借一份答复看页面。
    await page.route("**/api/v1/groups", async (route) => route.fulfill({ json: { ...(await (await route.fetch()).json()), his_alone: ["书房"] } }).catch(() => {})); // 拦截撤掉时可能还有一次在路上
    await page.reload();
    await expect(page.getByText("书房 上的 Claude 没有能用来回答别人的登录")).toBeVisible();
    expect(await wide(page), "横向溢出").toBeLessThanOrEqual(0);
    await capture(page, "his-alone");
    await page.unroute("**/api/v1/groups");
    await page.getByRole("link", { name: "去开分类器" }).click();
    await expect(page).toHaveURL(/\/settings\?section=judge$/);
    await page.goBack();
    expect(toGroup()).toHaveLength(0);
    expect(under(mute)).toBe("");
    expect(toOwner()).toHaveLength(1);
    await site.call("PUT", "classifier", { on: true, candidates: [{ endpoint: judge.url, model: "test-model" }] });
    await expect(page.getByRole("alert")).toHaveCount(0, { timeout: 15000 });
    await expect.poll(() => toGroup().map((p) => p.body).join()).toContain("管这些：退款多久到账、怎么查订单");
    const first = town.asks(app, "退款几天到账");
    await expect.poll(() => under(first), { timeout: 20000 }).toContain("退款几天到账");
    expect(toGroup()).toHaveLength(1);

    // 答到一半发布新版：等设备连回来接着答，群里不会先听到一句“现在答不了”。
    const cut = town.asks(app, "[FAKE:SLOW] 退款慢不慢");
    await expect.poll(() => town.posts.some((p) => p.path.endsWith(`/messages/${cut}/reactions`))).toBe(true);
    await site.stop();
    await site.start();
    await expect.poll(() => under(cut), { timeout: 40000 }).not.toBe("");
    expect(under(cut)).toContain("退款慢不慢");
    expect(under(cut)).not.toContain("答不了");
    await expect.poll(() => town.lines.has(app), { timeout: 20000 }).toBe(true);
    await page.reload();

    await page.getByRole("link", { name: "看它在哪些群里" }).click();
    const row = page.locator("[data-group=oc_ops]");
    await expect(row).toContainText("支付值班");
    await expect(row).toContainText("支付答疑 · 同事拉进去的");
    await expect(row).toContainText(/今天 2 次/);
    await row.scrollIntoViewIfNeeded();
    expect(await wide(page), "横向溢出").toBeLessThanOrEqual(0);
    await capture(page, "groups");
    // 发出去才想起来 @，编辑补上：按补上以后的话答一次，再改也不重答。
    const late = town.asks(app, "退款走哪条", false);
    town.edits("退款到底走哪条路");
    await expect.poll(() => under(late), { timeout: 20000 }).toContain("退款到底走哪条路");
    town.edits("退款究竟走哪条路");
    const next = town.asks(app, "退款能撤吗");
    await expect.poll(() => under(next), { timeout: 20000 }).toContain("退款能撤吗");
    expect(town.posts.filter((p) => p.path.endsWith(`/messages/${late}/reply`))).toHaveLength(1);
    const networks = page.getByRole("listitem").filter({ hasText: "你的网段" });
    await expect(networks).toContainText("没有登记");
    await button(networks, "你的网段").click();
    // 保存前发出的那次定时刷新后到，带的是旧清单，不能把刚存的盖回去。
    {
      let caught, letGo;
      const holding = new Promise((done) => { caught = done; }), later = new Promise((done) => { letGo = done; });
      const list = (url) => url.pathname === "/api/v1/groups";
      let held = false, passed = false;
      await page.route(list, async (route) => {
        if (held || route.request().method() !== "GET") return route.continue();
        held = true;
        const old = await route.fetch();
        caught();
        await later;
        await route.fulfill({ response: old }).catch(() => {}); // 页面可能已经不要它了
        passed = true;
      });
      await holding;
      await page.getByLabel("一行一个").fill("10.77.0.0/16");
      await button(page, "保存网段").click();
      await expect(networks).toContainText("1 个");
      letGo();
      await expect.poll(() => passed).toBe(true);
      await page.waitForTimeout(500);
      await expect(networks).toContainText("1 个", { timeout: 1 });
      await page.unroute(list);
    }

    await row.getByRole("switch", { name: "在「支付值班」里回答" }).click();
    await expect(row).toContainText("关着");
    const closed = town.asks(app, "还在吗");
    await site.stop();
    await site.start();
    await expect.poll(() => town.lines.has(app), { timeout: 20000 }).toBe(true);
    await page.reload();
    await expect(row).toContainText("关着", { timeout: 15000 });
    await expect(networks).toContainText("1 个");
    const later = town.asks(app, "现在呢");
    await page.waitForTimeout(500);
    expect(under(closed) + under(later)).toBe("");
    await row.getByRole("switch", { name: "在「支付值班」里回答" }).click();
    await expect(row).toContainText("@ 它就回答");
    // 网段登记过，带着这个网段的地址就不往外说。
    const where = town.asks(app, "网关在哪 [FAKE:SAY:在 10.77.3.9 上]");
    await expect.poll(() => under(where), { timeout: 20000 }).toContain("请本人看一下");
    expect(under(where)).toContain("ou_me_dev1");
    expect(under(where)).not.toContain("10.77.3.9");

    // 只因为讲到代码才没发的，“等你”里带着去打开开关的路。打开以后同一句就直接答。
    const inside = "怎么算的 [FAKE:SAY:在 refund.go 里按天算]";
    const kept = town.asks(app, inside);
    await expect.poll(() => under(kept), { timeout: 20000 }).toContain("请本人看一下");
    await page.goto(site.url + "/progress?show=owner");
    await expect(inGroup(page, "you")).toHaveCount(2);
    const held = page.locator("[data-next] [data-group-ask]");
    await openItem(page, "网关在哪", { view: "mine", site: site.url });
    await expect(held).toContainText("网关在哪");
    await expect(held).not.toContainText("可以讲代码细节");
    await openItem(page, "怎么算的", { view: "mine", site: site.url });
    const why = held.filter({ hasText: "怎么算的" });
    await expect(why).toContainText("里面可能带出程序内部的细节。这些要是可以说，到它的机器人档案里打开「可以讲代码细节」，以后就直接答。");
    expect(await wide(page), "横向溢出").toBeLessThanOrEqual(0);
    await capture(page, "held-for-code");
    await why.getByRole("link", { name: "它的机器人档案" }).click();
    await expect(page).toHaveURL(site.url + "/profiles/" + id);
    await page.getByRole("switch", { name: "可以讲代码细节" }).check();
    await button(page, "保存").click();
    await none(page);
    const told = town.asks(app, inside);
    await expect.poll(() => under(told), { timeout: 20000 }).toContain("在 refund.go 里按天算");
    await page.goto(site.url + "/settings?section=groups");
    await expect(row).toContainText("支付值班", { timeout: 15000 });

    town.happens(app, "im.chat.member.bot.deleted_v1", { chat_id: "oc_ops", name: "支付值班", operator_id: { open_id: "ou_colleague" } });
    await expect(row).toHaveCount(0, { timeout: 15000 });
    await expect(page.getByText("还没有进过群。")).toBeVisible();
  } finally {
    judge.close();
    await page.goto("about:blank").catch(() => {});
    await site.end();
    await test.info().attach("hub.log", { body: site.log, contentType: "text/plain" });
  }
});

test("两份 profile 共用说话方式，停用再启用，删除前说清影响，删了之后重启也不回来", async ({ page }) => {
  test.setTimeout(150000);
  const site = await alex(page);
  const { town } = site;
  try {
    const make = (name, style) => site.call("POST", "profiles", { name, solves: name, not_for: "", style, skills: [], tools: [], repos: [], docs: [], code_details: false, wait_minutes: 3, devices: [], models: [] });
    const first = await make("支付答疑", "先说结论");
    const second = await make("退款答疑", "慢慢讲");
    await page.goto(site.url + "/profiles/" + second.id);
    await page.getByRole("combobox", { name: "说话方式用谁的" }).click();
    await page.getByRole("option", { name: "沿用「支付答疑」" }).click();
    await expect(page.getByLabel("说话方式和规矩")).toHaveValue("先说结论");
    await expect(page.getByText("保存以后和「支付答疑」用同一份，改哪边两边都变。")).toBeVisible();
    await button(page, "保存").click();
    await expect(page.getByText("和「支付答疑」共用，这里一改，对方也变。")).toBeVisible();
    await page.getByLabel("说话方式和规矩").fill("先说结论，不超过三句");
    // Saved already, and the answer takes its time. Nobody else changed it, and nothing typed now may get lost.
    await page.route("**/api/v1/profiles/*", async (route) => {
      const res = await route.fetch();
      await new Promise((done) => setTimeout(done, 1500));
      await route.fulfill({ response: res });
    });
    await button(page, "保存").click();
    await expect(page.locator("main [inert]").getByLabel("说话方式和规矩")).toHaveCount(1);
    await expect(page.getByText("第 3 版")).toBeVisible();
    expect(await page.getByText("刚刚在别处改过").count()).toBe(0);
    await expect(page.locator("main [inert]")).toHaveCount(0); // what is folded in the left bar is inert as well
    await page.unroute("**/api/v1/profiles/*");
    await none(page);
    await capture(page, "shared");

    // Going back gives it a copy of its own, and says so before.
    const history = page.getByRole("region", { name: "改动记录", exact: true });
    const ask = page.getByRole("alertdialog");
    await expect(history.getByRole("listitem").filter({ hasText: "第 2 版" })).toContainText("和「支付答疑」共用说话方式");
    await button(history, "退回第 2 版").click();
    await expect(ask).toContainText("退回后是自己的一份，不再和「支付答疑」共用。");
    await expect(button(ask, "退回")).toBeInViewport({ ratio: 1 });
    await capture(page, "go-back-alone");
    await button(ask, "退回").click();
    await expect(ask).toHaveCount(0);
    await expect(history.getByRole("listitem").filter({ hasText: "第 4 版" })).toContainText("说话方式不再共用");
    await expect(page.getByLabel("说话方式和规矩")).toHaveValue("先说结论");
    await page.getByRole("combobox", { name: "说话方式用谁的" }).click();
    await page.getByRole("option", { name: "沿用「支付答疑」" }).click();
    await expect(page.getByLabel("说话方式和规矩"), "对方还是后来改的那句").toHaveValue("先说结论，不超过三句");
    await button(page, "保存").click();
    await expect(page.getByText("和「支付答疑」共用，这里一改，对方也变。")).toBeVisible();

    // Leaving with something unsaved asks first. The browser's own way back cannot be held up, so nothing gets lost there.
    await page.getByLabel("不管什么").fill("不谈价格");
    await visit(page, "知识库");
    await expect(ask).toContainText("改动还没保存");
    await expect(button(ask, "不保存，离开")).toBeInViewport({ ratio: 1 });
    await capture(page, "leaving");
    await button(ask, "留下").click();
    await expect(page.getByLabel("不管什么")).toHaveValue("不谈价格");
    await button(page, "回到列表").click();
    await button(ask, "不保存，离开").click();
    await expect(page).toHaveURL(site.url + "/settings?section=bots");
    await expect(bots(page).filter({ hasText: "和「支付答疑」共用说话方式" })).toContainText("退款答疑");
    await expect(bots(page).filter({ hasText: "和「退款答疑」共用说话方式" })).toContainText("支付答疑");
    await capture(page, "sharing-in-the-list");
    await bots(page).filter({ hasText: "和「支付答疑」共用说话方式" }).getByRole("link").click();
    await expect(page.getByLabel("不管什么")).toHaveValue("");
    await page.getByLabel("不管什么").fill("不谈价格");
    await page.goBack();
    await expect(page).toHaveURL(site.url + "/settings?section=bots");
    await page.goForward();
    await expect(page.getByLabel("不管什么")).toHaveValue("不谈价格");
    await button(page, "放弃").click();
    await expect(page.getByLabel("不管什么")).toHaveValue("");

    await page.goto(site.url + "/profiles/" + first.id);
    await expect(page.getByLabel("说话方式和规矩")).toHaveValue("先说结论，不超过三句");

    const card = page.getByRole("region", { name: "飞书机器人", exact: true });
    await scanned(page, card);
    town.scan();
    await expect(card).toContainText("机器人已连上", { timeout: 15000 });
    // One application answers on one side only.
    const main = await site.call("GET", "channels/feishu/config");
    const both = await page.request.put(site.url + "/api/v1/channels/feishu/config", { data: { ...main, app_id: "cli_dev10000000000" }, headers: { Origin: site.url, "X-Alex-Web": "1" } });
    expect(both.status()).toBe(400);
    expect(await both.text()).toContain("「支付答疑」");
    await card.getByRole("switch", { name: "启用" }).click();
    await expect(card).toContainText("已停用");
    await expect.poll(() => town.lines.size).toBe(0);
    await page.reload();
    await expect(card.getByRole("switch", { name: "启用" })).not.toBeChecked();
    town.refused.add("cli_dev10000000000");
    await card.getByRole("switch", { name: "启用" }).click();
    await expect(card).toContainText("机器人连不上");
    await expect(card).toContainText("应用停用了");
    await expect(card).not.toContainText("app disabled");
    await capture(page, "refused");
    town.refused.clear();
    await button(card, "重新连接").click();
    await expect(card).toContainText("机器人已连上", { timeout: 15000 });

    await remove(page);
    for (const effect of ["改动记录一起删掉", "机器人马上断开", "正在答的也停掉", "飞书里的应用还在", "和「退款答疑」共用的部分留给对方", "已经有的对话还在"]) await expect(ask).toContainText(effect);
    await capture(page, "delete");
    await button(ask, "取消").click();
    await expect(page.getByLabel("名字")).toHaveValue("支付答疑");
    await remove(page);
    await button(ask, "删除").click();
    await expect(page).toHaveURL(site.url + "/settings?section=bots");
    await expect(bots(page)).toHaveCount(1);
    await expect.poll(() => town.lines.size).toBe(0);
    await site.stop();
    await site.start();
    await page.reload();
    await expect(bots(page)).toHaveCount(1);
    await expect(bots(page)).toContainText("退款答疑");
    await page.goto(site.url + "/profiles/" + second.id);
    await expect(page.getByLabel("说话方式和规矩")).toHaveValue("先说结论，不超过三句");
    expect(town.lines.size).toBe(0);
  } finally {
    await page.goto("about:blank").catch(() => {}); // a page that is gone must not leave the Hub running
    await site.end();
    await test.info().attach("hub.log", { body: site.log, contentType: "text/plain" });
  }
});

test("和第二个机器人说的话，换到网页接着说、再回飞书，都记得，停掉主机器人前说清会一起断开", async ({ page }) => {
  test.setTimeout(150000);
  const site = await alex(page);
  const { town } = site;
  try {
    const { id } = await site.call("POST", "profiles", { name: "支付答疑", solves: "支付", not_for: "", style: "先说结论", skills: [], tools: [], repos: [], docs: [], code_details: false, wait_minutes: 3, devices: [], models: [] });
    await page.goto(site.url + "/settings?section=feishu");
    await expect(button(page, "停止监听")).toBeVisible();
    await expect(page.getByText("其他档案绑定的机器人也一起断开")).toHaveCount(0);
    await page.goto(site.url + "/profiles/" + id);
    const card = page.getByRole("region", { name: "飞书机器人", exact: true });
    await scanned(page, card);
    town.scan();
    // The main bot of this test talks to a stand-in, so nobody tells the second one who the owner is.
    await expect(card).toContainText("它认不出你：不带你的记忆", { timeout: 15000 });
    await expect(card).not.toContainText("它记得你的事");
    await capture(page, "bot-connected");

    const [app] = town.lines.keys();
    const ask = async (text, answer) => {
      const before = town.told.length;
      town.says(app, "ou_me_dev1", text);
      await expect.poll(() => town.told.slice(before), { timeout: 20000 }).toContain(answer);
      return town.told.slice(before);
    };
    await ask("退款暗号是菠萝", "退款暗号是菠萝");
    await page.goto(site.url + "/c");
    await showAll(page);
    await talk(page, /退款暗号是菠萝/).click();
    const box = page.locator("main .composer-editor [role=textbox]:visible");
    await box.fill("网页上问暗号 [FAKE:RECALL]");
    await button(page, "发送消息").click();
    await expect(page.getByText(/^听到过：/)).toContainText("退款暗号是菠萝");
    expect(await ask("回到飞书再问一次 [FAKE:RECALL]", "网页上问暗号")).toContain("退款暗号是菠萝");
    await expect(page.getByText(/^听到过：/)).toHaveCount(2);
    expect(await page.locator("main").innerText()).not.toContain("已换新会话");
    await capture(page, "goes-on");

    await page.goto(site.url + "/settings?section=feishu");
    await expect(page.getByText("停止监听或解绑以后，其他档案绑定的机器人也一起断开。")).toBeVisible();
    await capture(page, "main-bot");
    await button(page, "停止监听").click();
    await expect.poll(() => town.lines.size).toBe(0);
  } finally {
    await page.goto("about:blank").catch(() => {}); // a page that is gone must not leave the Hub running
    await site.end();
    await test.info().attach("hub.log", { body: site.log, contentType: "text/plain" });
  }
});
