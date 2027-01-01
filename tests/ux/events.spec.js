import { test, expect } from "./fixture.js";

// 哪些变化要重读，哪些不用：少读了，页面就停在旧样子；多读了，别处每动一下都要把开着的这条整份再取一遍。

/** 网络和 Hub 都是真的，只在页面这一头听不见 deaf 说的那几种，也能替 Hub 说一句。 */
const listen = (page) => page.addInitScript(() => {
  const Native = window.EventSource;
  window.EventSource = class extends Native {
    constructor(...args) { super(...args); window.testStream = this; }
    addEventListener(name, fn) { super.addEventListener(name, (e) => { if (!window.testDeaf?.(name)) fn(e); }); }
  };
});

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
