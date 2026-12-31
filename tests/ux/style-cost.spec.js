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
