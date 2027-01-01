import { test, expect } from "./fixture.js";

// 手机在外面打开：读的东西都是压缩过的，程序文件只下一次。
const files = (page) => page.evaluate(() => performance.getEntriesByType("resource")
  .filter((r) => /\/assets\/.*\.(js|css)$/.test(r.name))
  .map((r) => ({ name: r.name.split("/").at(-1), sent: r.transferSize, small: r.encodedBodySize, whole: r.decodedBodySize })));
const ready = (page) => expect(page.locator("main .composer-editor [role=textbox]:visible")).toBeVisible();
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
    const headers = (await script).headers();
    expect(headers["cache-control"]).toContain("immutable");
    // 留着上线的程序里带着压到最小的那份，别的由 Hub 现场压。
    expect(headers["content-encoding"]).toBe(process.env.ALEX_KEEP_TEST_BUILD === "1" ? "br" : "gzip");
  });

  test("文字只取用得到的那一种语言，程序和样式在页面里写着名字，不用等文字取完", async ({ page, request }) => {
    const config = await (await request.get("/api/v1/config")).json();
    for (const language of ["zh", "en"]) {
      expect((await request.patch("/api/v1/config", { data: { ...config, language } })).ok()).toBeTruthy();
      await page.goto("/");
      await expect(page.locator("html")).toHaveAttribute("lang", language === "en" ? "en-GB" : "zh-CN");
      await ready(page);
      const names = (await files(page)).map((f) => f.name), words = names.filter((name) => /^(zh|en)-/.test(name));
      expect(words).toEqual([expect.stringMatching("^" + language + "-")]);
      const first = await (await request.get("/")).text();
      expect(names.filter((name) => !words.includes(name) && !first.includes(name))).toEqual([]);
    }
  });
});

// 请求被拦着的页面，浏览器什么都不留，所以另开一个。
test("再打开一次，程序不用再下", async ({ browser, baseURL }) => {
  const context = await browser.newContext({ baseURL, viewport, locale: "zh-CN" });
  const page = await context.newPage();
  await page.goto("/");
  await ready(page);
  const first = await files(page);
  expect(first.length).toBeGreaterThanOrEqual(2);
  expect(first.every((f) => f.sent > 0)).toBe(true);
  for (const again of [() => page.reload(), () => page.goto("/missions").then(() => page.goto("/"))]) {
    await again();
    await ready(page);
    expect((await files(page)).map((f) => f.sent)).toEqual(first.map(() => 0));
  }
  await context.close();
});
