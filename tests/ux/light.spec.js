import { test, expect } from "./fixture.js";

// 手机在外面打开：读的东西都是压缩过的，程序文件只下一次。
const files = (page) => page.evaluate(() => performance.getEntriesByType("resource")
  .filter((r) => /\/assets\/index-.*\.(js|css)$/.test(r.name))
  .map((r) => ({ sent: r.transferSize, small: r.encodedBodySize, whole: r.decodedBodySize })));
const ready = (page) => expect(page.locator("main textarea:visible")).toBeVisible();
const viewport = { width: 390, height: 844 };

test.describe(() => {
  test.use({ entry: "domain", viewport });

  test("从域名打开 Alex，程序是压缩过的，浏览器可以留着", async ({ page }) => {
    const script = page.waitForResponse(/\/assets\/index-.*\.js$/);
    await page.goto("/");
    await ready(page);
    const got = await files(page);
    expect(got.length).toBeGreaterThanOrEqual(2);
    for (const f of got) expect(f.small * 2, JSON.stringify(f)).toBeLessThan(f.whole);
    expect((await script).headers()["cache-control"]).toContain("immutable");
  });
});

// 用例里的域名用的是自己签的证书，浏览器对这样的站什么都不留；拦着请求的页面也不留。
test("再打开一次，程序不用再下", async ({ browser, baseURL }) => {
  const context = await browser.newContext({ baseURL, viewport, locale: "zh-CN" });
  const page = await context.newPage();
  await page.goto("/");
  await ready(page);
  expect((await files(page)).every((f) => f.sent > 0)).toBe(true);
  for (const again of [() => page.reload(), () => page.goto("/missions").then(() => page.goto("/"))]) {
    await again();
    await ready(page);
    expect((await files(page)).map((f) => f.sent)).toEqual([0, 0]);
  }
  await context.close();
});
