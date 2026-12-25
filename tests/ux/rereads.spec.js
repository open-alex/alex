import { test, expect } from "./fixture.js";

// 左栏一次读两百条对话。几件事一起在做时变化来得很密，不能来一个读一回。
const line = (page, name) => page.locator("#hm-threads [data-thread]").filter({ hasText: name });
const show = (page, state) => page.evaluate((state) => {
  Object.defineProperty(document, "visibilityState", { value: state, configurable: true });
  document.dispatchEvent(new Event("visibilitychange", { bubbles: true }));
}, state);
const send = async (request, prompt) => expect((await request.post("/api/v1/chat/send", { data: { prompt, harness: "fake" } })).ok()).toBeTruthy();

test("变得再密，左栏的对话也是读完一次隔两秒再读，最后的样子不漏；页面在后台不读，回来补读一次", async ({ page, request }) => {
  const reads = [];
  page.on("request", (r) => /\/api\/v1\/threads\?.*limit=200/.test(r.url()) && reads.push(Date.now()));
  await send(request, "先有一件");
  await page.goto("/");
  await expect(line(page, "先有一件")).toBeVisible();

  reads.length = 0;
  for (let n = 1; n <= 14; n++) {
    await send(request, `第 ${n} 件要查的事`);
    await page.waitForTimeout(400);
  }
  await expect(line(page, "第 14 件要查的事"), "末尾那次变化也读到了").toBeVisible();
  await expect(page.locator("#hm-threads .is-running")).toHaveCount(0);
  expect(reads.length).toBeGreaterThan(1);
  for (const [i, at] of reads.slice(1).entries()) expect(at - reads[i], "两次读之间隔多久：" + reads.map((t) => t - reads[0]).join()).toBeGreaterThan(1800);

  // 无头浏览器的页面一直算在前台，这里把切走、切回的信号发给页面。
  await page.waitForTimeout(2500);
  await show(page, "hidden");
  reads.length = 0;
  await send(request, "在后台的时候来的");
  await expect.poll(async () => (await (await request.get("/api/v1/threads")).json()).threads.find((th) => th.Title === "在后台的时候来的")?.Status, "已经答完").toBe("completed");
  await page.waitForTimeout(2500);
  expect(reads, "没有人在看，不读").toEqual([]);
  await show(page, "visible");
  await expect(line(page, "在后台的时候来的")).toBeVisible();
  await page.waitForTimeout(1000);
  expect(reads).toHaveLength(1);
});
