import { test, expect } from "./fixture.js";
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
  const about = (name) => expect(page.locator("main").getByRole("button", { name })).toBeVisible();
  await about("这条对话归到哪件事");
  await page.waitForTimeout(2500);

  // 开着的这条到这时还没有提到过它。
  const b = await ask(request, "核对联系人", { fork: messages.at(-1).ID });
  await about("和它是一件事的：《整理值班手册》，2 条");
  await page.waitForTimeout(1500);
  const out = await request.delete(`/api/v1/threads/${b}/topic`);
  expect(out.ok(), await out.text()).toBeTruthy();
  await about("这条对话归到哪件事");
});
