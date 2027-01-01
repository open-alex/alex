import { test, expect, capture } from "./fixture.js";
import { connect, pair } from "./device.js";

// The only device is away for a moment. That is no reason to stop the owner from writing.
test.use({ here: false });
test.setTimeout(60000);

const box = (page) => page.locator("main .composer-editor [role=textbox]:visible");
const button = (page, name) => page.getByRole("button", { name, exact: true });
const going = (page) => page.locator("[data-sending]");
// What happens before a page listens is only seen the next time it looks by itself.
const listening = (page, path) => Promise.all([page.waitForResponse("**/api/v1/events"), page.goto(path)]);
const SEND = /\/api\/v1\/(chat|intake)\/send$/;
const waits = "设备没连上，连上就发，这一页先别关";

for (const [entry, width] of [["local", 1440], ["domain", 390]]) {
  test.describe(() => {
    test.use({ entry });

    test(`设备断开的一会儿，首页和对话里照样能写能发，先收在这一页，连上就交出去 ${entry} ${width}`, async ({ page, request, site }) => {
      await page.setViewportSize({ width, height: 844 });
      const token = await pair(request, "laptop");
      let laptop = await connect(site.hub, "laptop", token);
      const posts = [];
      page.on("request", (r) => SEND.test(r.url()) && posts.push(r.postDataJSON().prompt));
      await listening(page, "/");
      const notice = page.locator("[data-no-device]");
      await expect(box(page)).toBeVisible();
      await expect(notice).toHaveCount(0);

      laptop.leave();
      await expect(notice).toContainText("设备 laptop 断开了，正在等它回来");
      await expect(page.locator("main")).not.toContainText(/alex hub serve|配对命令/);
      await expect(box(page)).toHaveAttribute("aria-placeholder", "设备没连上，话照样写，连上就发…");
      await box(page).fill("整理值班手册");
      await capture(page, "home-can-write");
      await button(page, "发送").click();
      await expect(going(page)).toContainText(waits);
      await expect(going(page)).toContainText("整理值班手册");
      await expect(going(page)).toBeInViewport({ ratio: 1 });
      await expect(box(page)).toHaveValue("");
      await capture(page, "home-held");

      await button(page, "放回输入框").click();
      await expect(going(page)).toHaveCount(0);
      await expect(box(page)).toHaveValue("整理值班手册");
      await expect(page.locator("main").getByRole("alert")).toHaveCount(0);

      await button(page, "发送").click();
      await expect(going(page)).toBeVisible();
      await page.reload();
      await expect(box(page)).toHaveValue("整理值班手册");
      await expect(going(page)).toHaveCount(0);
      expect(posts).toEqual([]);

      await button(page, "发送").click();
      await expect(going(page)).toContainText(waits);
      laptop = await connect(site.hub, "laptop", token, { seq: laptop.seq() });
      const first = await laptop.turn();
      expect(posts).toEqual(["整理值班手册"]);
      laptop.report(first, "session.started", {});
      laptop.report(first, "assistant.message", { text: "手册理好了" });
      laptop.report(first, "session.completed", {});
      await listening(page, "/c/" + first.thread_id);
      await expect(page.getByText("手册理好了", { exact: true })).toBeVisible();
      await expect(page.locator("[data-live-activity]")).toHaveCount(0);

      // 在对话里也一样，没有哪一轮在做的时候。
      laptop.leave();
      await expect(box(page)).toHaveAttribute("aria-placeholder", "设备没连上，话照样写，连上就发…");
      await box(page).fill("再补一页目录");
      await button(page, "发送消息").click();
      await expect(going(page)).toContainText(waits);
      await expect(box(page)).toHaveValue("");
      await box(page).fill("等的时候接着写");
      await expect(going(page)).toBeInViewport({ ratio: 1 });
      await capture(page, "chat-held");
      await button(page, "放回输入框").click();
      await expect(box(page)).toHaveValue("再补一页目录\n等的时候接着写");
      await box(page).fill("再补一页目录");
      await button(page, "发送消息").click();
      await expect(going(page)).toContainText(waits);
      await box(page).fill("等的时候接着写");
      laptop = await connect(site.hub, "laptop", token, { seq: laptop.seq() });
      const second = await laptop.turn();
      expect(second.thread_id).toBe(first.thread_id);
      await expect(going(page)).toHaveCount(0);
      await expect(page.locator("[data-user-message]")).toHaveText(["整理值班手册", "再补一页目录"]);
      await expect(box(page)).toHaveValue("等的时候接着写");
      expect(posts).toEqual(["整理值班手册", "再补一页目录"]);
      expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
      laptop.leave();
    });
  });
}

for (const [entry, width] of [["domain", 390], ["local", 1440]]) {
  test.describe(() => {
    test.use({ entry });

    // 一条在 laptop 上说过一句的对话，laptop 刚断开，又说了一句。别处有空的设备。
    const saidToOneJustGone = async ({ page, request, site }, edited) => {
      await page.setViewportSize({ width, height: 844 });
      // 页面等回音的二十五秒快十倍，总台等设备的三十秒照旧，所以等着的时候那个时限早就过了。
      await page.addInitScript(() => {
        const real = AbortSignal.timeout.bind(AbortSignal);
        AbortSignal.timeout = (ms) => real(ms > 20_000 && ms < 30_000 ? ms / 10 : ms);
        // 那一行写过的每一种说法都记下来，闪一下的也算。
        window.wrote = new Set();
        const look = () => document.querySelectorAll("[data-sending]").forEach((it) => window.wrote.add(it.textContent));
        new MutationObserver(look).observe(document, { subtree: true, childList: true, characterData: true });
      });
      const token = await pair(request, "laptop");
      const laptop = await connect(site.hub, "laptop", token);
      await listening(page, "/");
      await box(page).fill("整理值班手册");
      await button(page, "发送").click();
      const first = await laptop.turn();
      laptop.report(first, "session.started", {});
      if (edited) laptop.report(first, "tool.completed", { id: "edit", kind: "tool", tool: "Edit", target: "手册.md", status: "ok" });
      laptop.report(first, "assistant.message", { text: "手册理好了" });
      laptop.report(first, "session.completed", {});
      const desk = await connect(site.hub, "desk", await pair(request, "desk"));
      await listening(page, "/c/" + first.thread_id);
      await expect(page.getByText("手册理好了", { exact: true })).toBeVisible();
      const posts = [];
      page.on("request", (r) => SEND.test(r.url()) && posts.push(r.postDataJSON().prompt));
      laptop.leave();
      await box(page).fill("再补一页目录");
      await button(page, "发送消息").click();
      await expect(going(page)).toContainText("laptop 刚断开，先等它连回来，最多 30 秒");
      return { first, desk, posts, back: () => connect(site.hub, "laptop", token, { seq: laptop.seq() }) };
    };
    const unsure = async (page) => [...(await page.evaluate(() => [...window.wrote]))].filter((words) => words.includes("没等到回音"));

    test(`这条对话的设备刚断开，写明在等哪台，等多久都不说没等到回音，刷新了也是，回来就在那台接着做一遍 ${entry} ${width}`, async ({ page, request, site }) => {
      const { first, desk, posts, back } = await saidToOneJustGone({ page, request, site });
      await expect(going(page)).toBeInViewport({ ratio: 1 });
      await expect(box(page)).toHaveValue("");
      await page.waitForTimeout(4000);
      await expect(going(page)).toContainText(/再补一页目录\s*laptop 刚断开，先等它连回来，最多 30 秒/);
      await expect(button(page, "再发一次")).toHaveCount(0);
      await capture(page, "waits-for-laptop-" + width);
      expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
      expect(await unsure(page)).toEqual([]);

      for (let i = 0; i < 2; i++) { // 第二次刷新时，页面正问着它送到没有
        await listening(page, "/c/" + first.thread_id);
        await expect(going(page)).toContainText(/再补一页目录\s*laptop 刚断开，先等它连回来，最多 30 秒/);
      }
      await page.waitForTimeout(4000);
      await expect(going(page)).toContainText("laptop 刚断开");
      await expect(box(page)).toHaveValue("");
      await capture(page, "still-waits-after-reload-" + width);
      expect(await unsure(page)).toEqual([]);

      const laptop = await back();
      const second = await laptop.turn();
      expect(second.thread_id).toBe(first.thread_id);
      await expect(going(page)).toHaveCount(0);
      await expect(page.locator("[data-user-message]")).toHaveText(["整理值班手册", "再补一页目录"]);
      await expect(box(page)).toHaveValue("");
      await expect(page.locator("main")).not.toContainText("换到了");
      expect(posts).toEqual(["再补一页目录"]);
      laptop.leave();
      desk.leave();
    });

    if (entry === "domain") test("原设备没回来，三十秒后同一句只换一次设备，不再多等一轮", async ({ page, request, site }) => {
      const before = Date.now();
      const { first, desk, posts } = await saidToOneJustGone({ page, request, site });
      const waiting = Date.now();
      try {
        // Start the clock after the Hub has named the missing device. Leave
        // room for the notice's 500ms delay and for a busy browser.
        const sent = desk.turn();
        let timer;
        const timeout = new Promise((_, reject) => {
          timer = setTimeout(() => reject(new Error("超过原设备等待期限，仍未换到在线设备")), 38_000);
        });
        const second = await Promise.race([sent, timeout]).finally(() => clearTimeout(timer));
        const elapsed = Date.now() - waiting;
        expect(elapsed).toBeGreaterThanOrEqual(26_000);
        expect(second.thread_id).toBe(first.thread_id);
        expect(second.user_prompt).toContain("再补一页目录");
        desk.report(second, "session.started", {});
        desk.report(second, "assistant.message", { text: "目录已经补上了。" });
        desk.report(second, "session.completed", {});
        await expect(going(page)).toHaveCount(0);
        await expect(page.locator("[data-user-message]")).toHaveText(["整理值班手册", "再补一页目录"]);
        await expect(page.getByText("目录已经补上了。", { exact: true })).toBeVisible();
        expect(posts).toEqual(["再补一页目录"]);
        expect(await unsure(page)).toEqual([]);
        console.log({ waitingToFallbackMs: elapsed, totalMs: Date.now() - before });
        await capture(page, "fallback");
      } finally {
        desk.leave();
      }
    });

    test(`改过的文件在那台上，等满三十秒没回来，写明原因，字回到框里，没有发到别处 ${entry} ${width}`, async ({ page, request, site }) => {
      const { desk, posts } = await saidToOneJustGone({ page, request, site }, true);
      await expect(page.locator("main")).toContainText("改过的文件在 laptop 上，它现在不在线。等它连上后再发一次，或者新开一条说", { timeout: 40_000 });
      await expect(going(page)).toHaveCount(0);
      await expect(box(page)).toHaveValue("再补一页目录");
      await expect(page.locator("[data-user-message]")).toHaveText(["整理值班手册"]);
      await capture(page, "laptop-did-not-return-" + width);
      expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
      expect(await unsure(page)).toEqual([]);
      expect(posts).toEqual(["再补一页目录"]);
      desk.leave();
    });
  });
}

test("一台设备都还没接入，首页说去接入一台，不提示敲命令", async ({ page }) => {
  await page.goto("/");
  const notice = page.locator("[data-no-device]");
  await expect(notice).toContainText("还没有接入设备");
  await expect(notice).not.toContainText("alex");
  await box(page).fill("先写着");
  await expect(box(page)).toHaveValue("先写着");
  await notice.getByRole("link", { name: "查看设备" }).click();
  await expect(page).toHaveURL(/\/nodes$/);
});
