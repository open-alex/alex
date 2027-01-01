import { test, expect } from "./fixture.js";
import { laptop } from "./device.js";
import { info } from "./home.js";
import { showAll, talk } from "./sidebar.js";

// 哪些变化要重读，哪些不用：少读了，页面就停在旧样子；多读了，别处每动一下都要把开着的这条整份再取一遍。

/** 网络和 Hub 都是真的，只在页面这一头听不见 deaf 说的那几种，也能替 Hub 说一句。 */
const listen = (page) => page.addInitScript(() => {
  const Native = window.EventSource;
  window.EventSource = class extends Native {
    constructor(...args) { super(...args); window.testStream = this; }
    addEventListener(name, fn) { super.addEventListener(name, (e) => { if (!window.testDeaf?.(name)) fn(e); }); }
  };
});

/** 说一句，等它答完，回这条对话的编号。 */
const ask = async (request, prompt, more) => {
  const sent = await request.post("/api/v1/chat/send", { data: { prompt, harness: "fake", ...more } });
  expect(sent.ok(), await sent.text()).toBeTruthy();
  const { thread_id: id } = await sent.json();
  await expect.poll(async () => (await (await request.get("/api/v1/threads/" + id)).json()).thread.Status).toBe("completed");
  return id;
};
/** 页面读了什么，按地址记。 */
const reading = (page) => {
  const reads = [];
  page.on("request", (r) => r.method() === "GET" && reads.push(new URL(r.url()).pathname.replace("/api/v1/", "")));
  return { reads, of: (path) => reads.filter((one) => one === path).length };
};

/** 实时更新断一次，等它接上。 */
const cutOnce = (page) => Promise.all([page.waitForResponse("**/api/v1/events"), page.evaluate(() => window.testStream.onerror())]);
/** 切走，切回来。 */
const show = (page, state) => page.evaluate((state) => {
  Object.defineProperty(document, "visibilityState", { value: state, configurable: true });
  document.dispatchEvent(new Event("visibilitychange", { bubbles: true }));
}, state);

test("连着的时候漏听了一件变化，Hub 说漏过，页面就整体补读一次", async ({ page, request }) => {
  await listen(page);
  await page.goto("/projects");
  await expect.poll(() => page.evaluate(() => window.testStream?.readyState)).toBe(1);
  await page.waitForTimeout(1000);
  await page.evaluate(() => { window.testDeaf = (name) => name !== "ping"; });
  const made = await request.post("/api/v1/projects", { data: { name: "漏听时建的项目" } });
  expect(made.ok(), await made.text()).toBeTruthy();
  await page.waitForTimeout(1000);
  await expect(page.locator("main").getByText("漏听时建的项目")).toHaveCount(0);
  await page.evaluate(() => {
    window.testDeaf = undefined;
    window.testStream.dispatchEvent(new MessageEvent("ready", { data: JSON.stringify({ status: "ok", revision: Date.now() + 1000 }) }));
  });
  await expect(page.locator("main").getByText("漏听时建的项目").first()).toBeVisible();
});

test("别的对话跑一轮，并排开着的只重读跑的那条，没关系的那条一次也不读", async ({ page, request }) => {
  const a = await ask(request, "搬家清单"), b = await ask(request, "阳台浇水提醒"), c = await ask(request, "没有打开的那条");
  await page.goto("/");
  await showAll(page);
  await talk(page, /^搬家清单/).dblclick();
  await expect(page.locator(`[data-pane-key="${a}"]`)).toContainText("ack: 搬家清单");
  await talk(page, /^阳台浇水提醒/).dblclick();
  await page.getByRole("tablist", { name: "打开着的" }).getByRole("tab", { name: "搬家清单", exact: true }).click({ button: "right" });
  await page.getByRole("menuitem", { name: "分到右边" }).click();
  await expect(page.locator("[data-pane-id]")).toHaveCount(2);
  await expect(page.locator(`[data-pane-key="${b}"]`)).toContainText("ack: 阳台浇水提醒");
  await page.waitForTimeout(2500);

  const { reads, of } = reading(page);
  await ask(request, "另一条接着做", { thread_id: c });
  await page.waitForTimeout(2500);
  expect(of("threads"), "左栏照常跟上").toBeGreaterThan(0);
  expect([of("threads/" + a), of("threads/" + b)], "两条开着的都没有变").toEqual([0, 0]);

  reads.length = 0;
  await ask(request, "明早再浇一次", { thread_id: b });
  await expect(page.locator(`[data-pane-key="${b}"]`)).toContainText("ack: 明早再浇一次");
  await page.waitForTimeout(1500);
  expect(of("threads/" + b)).toBeGreaterThan(0);
  expect(of("threads/" + a), "旁边那条在变，这条没有").toBe(0);
});

test("从开着的这条第一次分出另一条，这条马上写上它们是一件事；那条后来改归别处，这条也跟着变", async ({ page, request }) => {
  const a = await ask(request, "整理值班手册");
  const { messages } = await (await request.get("/api/v1/threads/" + a)).json();
  await page.goto("/c/" + a);
  await expect(page.locator("main").getByText("ack: 整理值班手册").first()).toBeVisible();
  const side = await info(page), about = (words) => expect(side.getByRole("group", { name: "这件事", exact: true })).toContainText(words);
  await about("还没有关联事项");
  await page.waitForTimeout(2500);

  // 开着的这条到这时还没有提到过它。
  const b = await ask(request, "核对联系人", { fork: messages.at(-1).ID });
  await about("和它是一件事的：《整理值班手册》，2 条");
  await page.waitForTimeout(1500);
  const out = await request.delete(`/api/v1/threads/${b}/topic`);
  expect(out.ok(), await out.text()).toBeTruthy();
  await about("还没有关联事项");
});

for (const [where, lists] of [["总台", ["status", "progress", "timeline", "triggers", "publishing"]], ["对话页", ["status", "progress"]]])
  test(`打开${where}，中间没有变化，每份只读一次`, async ({ page, request }) => {
    const id = await ask(request, "核对联系人"), here = where === "总台" ? "/" : "/c/" + id;
    await page.waitForTimeout(1000); // 那一轮收尾的动静过去
    const { of } = reading(page);
    await Promise.all([page.waitForResponse("**/api/v1/events"), page.goto(here)]);
    await page.waitForTimeout(2500);
    for (const one of here === "/" ? lists : [...lists, "threads/" + id]) expect.soft(of(one), one).toBe(1);
  });

test("接上之前有变化，而变化之前读的那几份接上以后才到，也会补读", async ({ page, request }) => {
  const later = Promise.withResolvers(), arrive = Promise.withResolvers(), held = Promise.withResolvers();
  let late = true;
  await page.route(/\/api\/v1\/(?!web\/access|events)/, async (route) => {
    if (!late || route.request().method() !== "GET") return route.continue();
    const response = await route.fetch();
    if (route.request().url().includes("/threads?")) held.resolve();
    await arrive.promise;
    await route.fulfill({ response });
  });
  await page.route("**/api/v1/events", async (route) => (await later.promise, route.continue()), { times: 1 });
  const connected = page.waitForResponse("**/api/v1/events");
  await page.goto("/projects");
  await held.promise;
  await ask(request, "接上之前开的一条");
  await page.waitForTimeout(1500); // 那一轮收尾的动静也在接上之前
  late = false;
  later.resolve();
  await connected;
  await page.waitForTimeout(500);
  arrive.resolve();
  await expect(page.locator("#hm-threads [data-thread]").filter({ hasText: "接上之前开的一条" })).toBeVisible();
});

test("断开又接上，没听到变化也补读一次", async ({ page, request }) => {
  await listen(page);
  const id = await ask(request, "核对联系人");
  await page.goto("/c/" + id);
  await expect(page.locator("main").getByText("ack: 核对联系人").first()).toBeVisible();
  await page.waitForTimeout(2500);
  const { of } = reading(page);
  await Promise.all([page.waitForResponse("**/api/v1/events"), page.evaluate(() => window.dispatchEvent(new Event("online")))]);
  await page.waitForTimeout(2000);
  for (const one of ["status", "progress", "nodes"]) expect.soft(of(one), one).toBe(1);
  expect(of("threads/" + id)).toBeGreaterThan(0);

  // 断着的时候别处开了一条：左栏要看得到。
  await page.route("**/api/v1/web/access", async (route) => (await new Promise((done) => setTimeout(done, 2500)), route.continue()), { times: 1 });
  await Promise.all([cutOnce(page), ask(request, "断着时另开的一条")]);
  await expect(page.locator("#hm-threads [data-thread]").filter({ hasText: "断着时另开的一条" })).toBeVisible();
});

test("断着的时候只多说了几个字，接上以后那几个字也在", async ({ page, request, site }) => {
  await listen(page);
  const device = await laptop(request, site);
  try {
    const sent = await request.post("/api/v1/chat/send", { data: { prompt: "核对清单", harness: "fake", node: "laptop" } });
    const { thread_id: id } = await sent.json(), run = await device.turn();
    await page.goto("/c/" + id);
    run.writes("先看了两项，");
    await expect(page.locator("main")).toContainText("先看了两项，");
    await page.waitForTimeout(2500);
    await page.route("**/api/v1/web/access", async (route) => (await new Promise((done) => setTimeout(done, 1000)), route.continue()), { times: 1 });
    await page.evaluate(() => window.testStream.onerror());
    run.writes("又看了三项。");
    await expect(page.locator("main")).toContainText("先看了两项，又看了三项。");
  } finally {
    device.leave();
  }
});

for (const where of ["项目页", "对话页"])
  test(`没有人在看${where}的时候断开又接上，只读标题要用的和开着的那条；切回来，断开那会儿的也看得到`, async ({ page, request }) => {
    await listen(page);
    const id = where === "对话页" ? await ask(request, "核对联系人") : "";
    await page.goto(id ? "/c/" + id : "/projects");
    await page.waitForTimeout(2500);
    await show(page, "hidden");
    const { reads } = reading(page);
    await page.route("**/api/v1/web/access", async (route) => (await new Promise((done) => setTimeout(done, 2500)), route.continue()), { times: 1 });
    await Promise.all([cutOnce(page), ask(request, "断着时另开的一条")]);
    await page.waitForTimeout(2500);
    // waits 是进度的一部分：刚结束的那几条等待。开着的这条要读，未读标记看它。
    expect([...new Set(reads)].sort()).toEqual(["events", "progress", "status", ...(id ? ["threads/" + id] : []), "waits", "web/access"]);
    await show(page, "visible");
    await expect(page.locator("#hm-threads [data-thread]").filter({ hasText: "断着时另开的一条" })).toBeVisible();
  });

/** 先让页面听到一件平常的变化，它才知道自己听到哪里。 */
const hears = async (page, request) => {
  await page.waitForTimeout(1500);
  expect((await request.post("/api/v1/projects", { data: { name: "平常建的" } })).ok()).toBeTruthy();
  await page.waitForTimeout(1000);
};

// 有些东西存了，Hub 不说。断过线就照读，没听到变化不等于没有变。
test("别处加了一条记忆，知识库断开又接上就看得到", async ({ page, request }) => {
  await listen(page);
  await page.goto("/knowledge");
  await hears(page, request);
  const added = await request.post("/api/v1/settings/memories", { data: { title: "手机上加的记忆", content: "每周五整理版本更新。" } });
  expect(added.ok(), await added.text()).toBeTruthy();
  await cutOnce(page);
  await expect(page.locator("main").getByText("手机上加的记忆").first()).toBeVisible();
});

test("别处改了称呼，个人档案断开又接上就跟上，接着改也存得下", async ({ page, request }) => {
  await listen(page);
  await page.goto("/settings");
  const name = page.getByLabel("我的称呼");
  await expect(name).toBeVisible();
  await hears(page, request);
  const now = await (await request.get("/api/v1/settings")).json();
  const put = await request.put("/api/v1/settings", { data: { ...now, name: "手机上改的" } });
  expect(put.ok(), await put.text()).toBeTruthy();
  await cutOnce(page);
  await expect(name).toHaveValue("手机上改的");
  await name.fill("电脑上改的");
  await page.getByRole("button", { name: "保存设置", exact: true }).click();
  await expect.poll(async () => (await (await request.get("/api/v1/settings")).json()).name).toBe("电脑上改的");
});

test("断开又接上都在后台，切回来时别处加的记忆也在", async ({ page, request }) => {
  await listen(page);
  await page.goto("/knowledge");
  await hears(page, request);
  await show(page, "hidden");
  const added = await request.post("/api/v1/settings/memories", { data: { title: "手机上加的记忆", content: "每周五整理版本更新。" } });
  expect(added.ok(), await added.text()).toBeTruthy();
  await cutOnce(page);
  await page.waitForTimeout(1000);
  await show(page, "visible");
  await expect(page.locator("main").getByText("手机上加的记忆").first()).toBeVisible();
});

test("对话在做的时候断网三十秒，接上以后没有一处停在旧样子", async ({ page, context, request, browser, site }) => {
  test.setTimeout(90_000);
  const device = await laptop(request, site), desk = await browser.newPage();
  try {
    const sent = await request.post("/api/v1/chat/send", { data: { prompt: "核对发布清单", harness: "fake", node: "laptop" } });
    expect(sent.ok(), await sent.text()).toBeTruthy();
    const { thread_id: open } = await sent.json(), run = await device.turn();
    // 他在另一个窗口说的，断网那会儿答完，才算未读。
    await desk.goto(site.hub + "/c");
    await desk.locator("main .composer-editor [role=textbox]:visible").fill("整理周报 [FAKE:SLOW]");
    await desk.getByRole("button", { name: "发送消息", exact: true }).click();
    await expect(desk).toHaveURL(/\/c\/thr_/);
    const other = desk.url().split("/").at(-1);
    await desk.close();
    await page.goto("/c/" + open);
    await showAll(page);
    run.writes("先看了两项，");
    await expect(page.locator("main")).toContainText("先看了两项，");
    const row = (id) => page.locator(`#hm-threads [data-thread="${id}"]`);
    await expect(row(other)).toHaveClass(/is-running/);

    await context.setOffline(true);
    await page.waitForFunction(() => !navigator.onLine);
    run.writes("又看了三项，");
    run.uses("s1", "make check");
    run.used("s1", "make check", "ok");
    const asked = await request.post("/api/v1/chat/send", { data: { prompt: "清理旧目录 [FAKE:APPROVAL]", harness: "fake", node: "local" } });
    expect(asked.ok(), await asked.text()).toBeTruthy();
    const { thread_id: waits } = await asked.json();
    await page.waitForTimeout(30_000);
    run.writes("还剩一项。");
    await context.setOffline(false);

    await expect(page.locator("main")).toContainText("又看了三项，");
    await expect(page.locator("main")).toContainText("还剩一项。");
    await expect(row(other)).toHaveAttribute("aria-label", /有新结果/);
    await expect(row(other)).not.toHaveClass(/is-running/);
    await expect(row(waits)).toBeVisible();
    await expect(page, "标题上等他的数").toHaveTitle(/^\(1\)/);
    await expect(row(open)).toHaveClass(/is-running/);
    run.ends("六项都核对过了");
    await expect(page.locator("[data-turn-answer]")).toContainText("六项都核对过了");
    await expect(row(open)).not.toHaveClass(/is-running/);
  } finally {
    device.leave();
  }
});
