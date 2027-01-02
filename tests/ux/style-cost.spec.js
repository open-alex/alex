import { laptop } from "./device.js";
import { test, expect } from "./fixture.js";

// 一条规则写成「.look ::某某」，等于每次算样式都把页面上的每个元素再问一遍。
// 只数元素，不数毫秒：机器忙的时候毫秒说明不了什么。
test("整页重算一次样式，问到的元素不超过页面元素的三倍", async ({ page, request }, info) => {
  expect((await request.post("/api/v1/chat/send", { data: { prompt: "数一数样式", harness: "fake" } })).ok()).toBeTruthy();
  await page.goto("/");
  await expect(page.locator("#hm-threads [data-thread]").first()).toBeVisible();
  await page.waitForTimeout(1500);

  const cdp = await page.context().newCDPSession(page);
  const events = [];
  cdp.on("Tracing.dataCollected", ({ value }) => events.push(...value));
  await cdp.send("Tracing.start", { traceConfig: { includedCategories: ["devtools.timeline", "blink"] } });
  const nodes = await page.evaluate(() => {
    const root = document.querySelector(".look") ?? document.documentElement;
    root.style.setProperty("--style-cost", "1"); // 继承的变量变了，下面每个元素都要重算
    void getComputedStyle(document.body).color;
    void document.body.offsetHeight;
    return document.querySelectorAll("*").length;
  });
  const done = new Promise((ok) => cdp.once("Tracing.tracingComplete", ok));
  await cdp.send("Tracing.end");
  await done;
  const counts = events.filter((e) => e.name === "UpdateLayoutTree").map((e) => e.args?.elementCount ?? e.args?.data?.elementCount ?? 0);
  const asked = Math.max(...counts);
  info.annotations.push({ type: "元素", description: `${asked} / ${nodes}` });
  expect(asked, "真的重算过").toBeGreaterThan(nodes / 3);
  expect(asked / nodes).toBeLessThan(3);
});

// 有一条从不生效的规则（`:has()` 后面跟着 `> :not(…)`），曾让每个新段落都把整页八百多个元素重算一遍，手机上就是卡一下。
for (const where of ["对话页", "首页的主会话"]) test.describe(where, () => {
  test.use({ here: false, entry: "domain", viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true });
  test("写回答时新起一段，只算新的那几行，不把整页的样式重算一遍", async ({ page, request, site }) => {
    const desk = where !== "对话页", headers = { "X-Alex-Web": "1" };
    if (desk) expect((await request.put("/api/v1/desk", { headers, data: { on: true } })).ok()).toBeTruthy();
    const device = await laptop(request, site, { desk });
    try {
      const heard = device.turn();
      const sent = await request.post(desk ? "/api/v1/intake/send" : "/api/v1/chat/send", { headers, data: desk ? { prompt: "写长的一份" } : { prompt: "写长的一份", harness: "fake" } });
      expect(sent.ok(), await sent.text()).toBeTruthy();
      const turn = await heard;
      await page.goto(desk ? "/" : "/c/" + (await sent.json()).thread_id);
      const write = async (n) => {
        turn.writes(`第${n}段开头。` + "这里讲先查哪几项、查完写到哪里。".repeat(5) + `第${n}段写完。\n\n`);
        await expect(page.locator("main p").filter({ hasText: `第${n}段写完` })).toBeVisible();
      };
      for (let n = 1; n <= 10; n++) await write(n);
      await page.waitForTimeout(1200);
      const cdp = await page.context().newCDPSession(page), events = [];
      cdp.on("Tracing.dataCollected", ({ value }) => events.push(...value));
      await cdp.send("Tracing.start", { traceConfig: { includedCategories: ["devtools.timeline", "blink"] } });
      const nodes = await page.evaluate(() => document.querySelectorAll("*").length);
      for (let n = 11; n <= 16; n++) await write(n);
      const done = new Promise((ok) => cdp.once("Tracing.tracingComplete", ok));
      await cdp.send("Tracing.end");
      await done;
      const counts = events.filter((e) => e.name === "UpdateLayoutTree").map((e) => e.args?.elementCount ?? 0).sort((a, b) => b - a);
      expect(counts.length, "真的重算过").toBeGreaterThan(5);
      // 页面十秒问一次状态，那一下可能整页画一次。六个新段落，第四多的就该是新段落自己的。
      expect(counts[3], `整页 ${nodes} 个元素`).toBeLessThan(nodes / 4);
    } finally { device.leave(); }
  });
});
